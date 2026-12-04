package engine

import (
	"bufio"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// taierEngine 引擎实现：全局互斥锁保护，同一时刻只允许一个测速任务
type taierEngine struct {
	ctrlBase string
	cache    nodeCache
	busy     sync.Mutex // 全局互斥锁：测速会占满带宽
	running  atomic.Bool
}

// New 创建引擎（默认第一个可用控制服务器）
func New() *taierEngine {
	base, _, err := FetchClient(context.Background())
	if err != nil || base == "" {
		base = ctrlServers[0]
	}
	return &taierEngine{ctrlBase: base}
}

// NewWithBase 指定控制服务器创建
func NewWithBase(base string) *taierEngine {
	return &taierEngine{ctrlBase: base}
}

// --- 协议辅助（保持原始泰尔协议不变） ---

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func enqueueToken(imei, ts string, bandwidth int) string {
	h1 := md5Hex("model=Android&imei=" + imei)
	h2 := md5Hex(fmt.Sprintf("stime=%s&band=%d&rand=%s", ts, bandwidth, randSalt))
	return md5Hex(h1 + h2)
}

func hostPort(ip string, port int) string {
	if strings.Contains(ip, ":") && !strings.HasPrefix(ip, "[") {
		return fmt.Sprintf("[%s]:%d", ip, port)
	}
	return fmt.Sprintf("%s:%d", ip, port)
}

func makeIMEI() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "TS" + strings.ToUpper(hex.EncodeToString(b))
}

// pickNode 按节点 ID / 名称关键词选择节点；空则选第一个 TCP 可达节点
func (e *taierEngine) pickNode(ctx context.Context, nodes []NodeInfo, key string) *NodeInfo {
	if key == "" {
		for i := range nodes {
			if tcpOK(nodes[i].HostIP, nodes[i].Port) {
				return &nodes[i]
			}
		}
		if len(nodes) > 0 {
			return &nodes[0]
		}
		return nil
	}
	key = strings.TrimSpace(key)
	for i := range nodes {
		if nodes[i].ID == key || strings.Contains(nodes[i].Name, key) || strings.Contains(nodes[i].PName, key) {
			return &nodes[i]
		}
	}
	return nil
}

// latencyStats 单次探测的统计结果
type latencyStats struct {
	avgMS    float64
	jitterMS float64
	lossPct  float64
}

func statsFromSamples(samples []float64, sent int) latencyStats {
	if len(samples) == 0 {
		return latencyStats{avgMS: -1, lossPct: 100}
	}
	sum := 0.0
	for _, v := range samples {
		sum += v
	}
	avg := sum / float64(len(samples))
	variance := 0.0
	for _, v := range samples {
		variance += (v - avg) * (v - avg)
	}
	variance /= float64(len(samples))
	loss := float64(sent-len(samples)) * 100 / float64(sent)
	return latencyStats{avgMS: avg, jitterMS: sqrt(variance), lossPct: loss}
}

// measureLatencyBoth 同时测量 ICMP Ping 与 TCP Ping，两者独立出结果
func measureLatencyBoth(ip string, port int, count int) (icmp, tcp latencyStats) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		icmp = icmpStats(ip, count)
	}()
	go func() {
		defer wg.Done()
		tcp = tcpStats(ip, port, count)
	}()
	wg.Wait()
	tcp = sanitizeTCP(icmp, tcp)
	if tcp.avgMS < 0 {
		// 握手值不可用（本地代理短路/失败）→ 用应用层往返兜底
		if alt := httpTCPStats(ip, port, count); alt.avgMS >= minTCPMS {
			tcp = alt
		}
	}
	return
}

// icmpStats ICMP Ping：解析 ping 输出的平均/抖动/丢包
func icmpStats(ip string, count int) latencyStats {
	args := []string{"-n", "-c", strconv.Itoa(count), "-W", "1"}
	if strings.Contains(ip, ":") {
		args = append(args, "-6")
	}
	args = append(args, ip)
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(count+2)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ping", args...)
	out, err := cmd.Output()
	if err != nil {
		return latencyStats{avgMS: -1, lossPct: 100}
	}
	var times []float64
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	for sc.Scan() {
		line := sc.Text()
		i := strings.Index(line, "time=")
		if i < 0 {
			continue
		}
		rest := strings.Fields(line[i+5:])[0]
		v, e := strconv.ParseFloat(rest, 64)
		if e == nil {
			times = append(times, v)
		}
	}
	return statsFromSamples(times, count)
}

// minTCPMS TCP 探测的物理下限：远程节点握手不可能低于该值，
// 低于此值说明连接被本地代理/TUN 接管（握手在本地完成），应判为不可用
const minTCPMS = 0.2

// tcpStats TCP Ping（握手 RTT）：TCP 三次握手耗时，反映链路 RTT
func tcpStats(ip string, port, count int) latencyStats {
	var samples []float64
	addr := hostPort(ip, port)
	for i := 0; i < count; i++ {
		t0 := time.Now()
		c, err := net.DialTimeout("tcp", addr, 2*time.Second)
		if err != nil {
			continue
		}
		handshake := float64(time.Since(t0).Microseconds()) / 1000.0
		_ = c.Close()
		if handshake < minTCPMS {
			continue
		}
		samples = append(samples, handshake)
	}
	return statsFromSamples(samples, count)
}

// httpTCPStats 应用层 TCP Ping：握手 + 最小 HTTP 请求的首字节时间。
// 用于「握手被本地代理/TUN 接管」的场景（握手 < 0.2ms），此时只有把请求
// 真正打到远端才能拿到有意义的往返时延。
func httpTCPStats(ip string, port, count int) latencyStats {
	var samples []float64
	addr := hostPort(ip, port)
	req := []byte("GET / HTTP/1.1\r\nHost: " + addr + "\r\nConnection: close\r\nUser-Agent: " + uaBrowser + "\r\n\r\n")
	for i := 0; i < count; i++ {
		t0 := time.Now()
		c, err := net.DialTimeout("tcp", addr, 2*time.Second)
		if err != nil {
			continue
		}
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		if _, werr := c.Write(req); werr != nil {
			_ = c.Close()
			continue
		}
		buf := make([]byte, 64)
		n, rerr := c.Read(buf)
		d := float64(time.Since(t0).Microseconds()) / 1000.0
		_ = c.Close()
		if rerr != nil || n == 0 || d < minTCPMS {
			continue
		}
		samples = append(samples, d)
	}
	return statsFromSamples(samples, count)
}

// sanitizeTCP 对 TCP 结果做合理性校验：
// 1) 低于物理下限（本地代理接管）→ 判为不可用
// 2) 与 ICMP 严重背离（TCP 快 10 倍以上）→ 判为不可用
// 不可用时返回 -1，界面显示 "-" 而不是误导性的 0.0
func sanitizeTCP(icmp, tcp latencyStats) latencyStats {
	invalid := latencyStats{avgMS: -1, jitterMS: 0, lossPct: 100}
	if tcp.avgMS < 0 {
		return invalid
	}
	if tcp.avgMS < minTCPMS {
		return invalid
	}
	if icmp.avgMS > 5 && tcp.avgMS*10 < icmp.avgMS {
		return invalid
	}
	return tcp
}

func sqrt(x float64) float64 { return math.Sqrt(x) }

// HasIPv6 检测本机是否真正能访问 IPv6 互联网。
// 注意：UDP dial 只能验证路由存在、无法验证连通性（存在默认路由但上游不可达时会误报），
// 因此这里用 TCP 握手探测多个公共 DNS。
func HasIPv6() bool {
	targets := []string{
		"[2400:3200::1]:53",         // 阿里 DNS
		"[2402:4e00::]:53",          // DNSPod
		"[2001:4860:4860::8888]:53", // Google DNS
	}
	for _, t := range targets {
		c, err := net.DialTimeout("tcp6", t, 2*time.Second)
		if err == nil {
			_ = c.Close()
			return true
		}
	}
	return false
}

// HasIPv6Cached 带 60s 缓存的探测，避免频繁探测拖慢接口
var (
	ipv6Mu      sync.Mutex
	ipv6Last    bool
	ipv6Checked time.Time
)

func HasIPv6Cached() bool {
	ipv6Mu.Lock()
	defer ipv6Mu.Unlock()
	if time.Since(ipv6Checked) < 60*time.Second {
		return ipv6Last
	}
	ipv6Last = HasIPv6()
	ipv6Checked = time.Now()
	return ipv6Last
}

func tcpOK(ip string, port int) bool {
	c, err := net.DialTimeout("tcp", hostPort(ip, port), 2*time.Second)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// --- 速率采样（保持原速率计算公式） ---

type byteCounter struct{ n atomic.Int64 }

func (c *byteCounter) add(n int)   { c.n.Add(int64(n)) }
func (c *byteCounter) snap() int64 { return c.n.Load() }

func calcMbps(nbytes int64, durationMS float64) float64 {
	if durationMS <= 0 {
		return 0
	}
	return ((float64(nbytes) * 8) / 1000.0 / 1000.0) / (durationMS / 1000.0)
}

func parseHTTPHeader(buf []byte) (code int, bodyOff int, ok bool) {
	idx := strings.Index(string(buf), "\r\n\r\n")
	if idx < 0 {
		return 0, 0, false
	}
	first := strings.SplitN(string(buf[:idx]), "\r\n", 2)[0]
	if !strings.HasPrefix(first, "HTTP/1.") {
		return 0, 0, false
	}
	fs := strings.Fields(first)
	if len(fs) < 2 {
		return 0, 0, false
	}
	fmt.Sscanf(fs[1], "%d", &code)
	return code, idx + 4, true
}

func downloadWorker(ctx context.Context, addr, uuid string, counter *byteCounter) {
	path := fmt.Sprintf("/speed/File(1G).dl?r=%d&key=%s", time.Now().Unix(), uuid)
	req := fmt.Sprintf("GET %s HTTP/1.1\r\nAccept: */*\r\nConnection: close\r\nUser-Agent: %s\r\nHost:%s\r\n\r\n",
		path, uaBrowser, addr)
	c, err := net.DialTimeout("tcp", addr, 8*time.Second)
	if err != nil {
		return
	}
	defer c.Close()
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	if _, err := c.Write([]byte(req)); err != nil {
		return
	}
	buf := make([]byte, 0, 8192)
	tmp := make([]byte, 65536)
	headerDone := false
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		n, err := c.Read(tmp)
		if n > 0 {
			if !headerDone {
				buf = append(buf, tmp[:n]...)
				code, off, ok := parseHTTPHeader(buf)
				if !ok {
					if err != nil {
						return
					}
					continue
				}
				if code < 200 || code >= 400 {
					return
				}
				if len(buf) > off {
					counter.add(len(buf) - off)
				}
				headerDone = true
				buf = nil
			} else {
				counter.add(n)
			}
		}
		if err != nil {
			return
		}
	}
}

func uploadWorker(ctx context.Context, addr, uuid string, counter *byteCounter) {
	fn := time.Now().Format("SPEED_20060102_150405.000")
	header := fmt.Sprintf(
		"POST /speed/doAnalsLoad.do HTTP/1.1\r\nConnection: close\r\nCache-Control: no-cache\r\nCharset: UTF-8\r\nKey: %s\r\nContent-Type: multipart/form-data;boundary=%s\r\nUser-Agent: %s\r\nHost: %s\r\nAccept-Encoding: gzip\r\nContent-Length: 900000000\r\n\r\n--%s\r\nContent-Disposition: form-data; name=\"upload\";filename=\"%s\"\r\n\r\n",
		uuid, boundary, uaUpload, addr, boundary, fn,
	)
	payload := make([]byte, 16384)
	_, _ = rand.Read(payload)
	c, err := net.DialTimeout("tcp", addr, 8*time.Second)
	if err != nil {
		return
	}
	defer c.Close()
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	n, err := c.Write([]byte(header))
	if err != nil {
		return
	}
	counter.add(n)
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		_ = c.SetWriteDeadline(time.Now().Add(3 * time.Second))
		n, err := c.Write(payload)
		if n > 0 {
			counter.add(n)
		}
		if err != nil {
			return
		}
	}
}

func avgTop3(speeds []float64) float64 {
	if len(speeds) == 0 {
		return 0
	}
	cp := append([]float64(nil), speeds...)
	sort.Float64s(cp)
	n := 3
	if len(cp) < n {
		n = len(cp)
	}
	sum := 0.0
	for _, v := range cp[len(cp)-n:] {
		sum += v
	}
	return sum / float64(n)
}

// runPhase 执行一个方向（下载/上传）的速率采样，progress 可选回调
func runPhase(ctx context.Context, s NodeInfo, uuid string, down bool, threads, lengthS, intervalMS int, onProgress func(rateMbps float64, pct int)) float64 {
	pctx, cancel := context.WithCancel(ctx)
	defer cancel()
	addr := hostPort(s.HostIP, s.Port)
	var counter byteCounter
	var wg sync.WaitGroup
	for i := 0; i < threads; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if down {
				downloadWorker(pctx, addr, uuid, &counter)
			} else {
				uploadWorker(pctx, addr, uuid, &counter)
			}
		}()
		time.Sleep(40 * time.Millisecond)
	}
	points := (lengthS * 1000) / intervalMS
	if points < 1 {
		points = 1
	}
	preheat := 2000 / intervalMS
	if preheat < 1 {
		preheat = 1
	}
	var lastDelta, lastTotal int64
	var samples []float64
	ticker := time.NewTicker(time.Duration(intervalMS) * time.Millisecond)
	defer ticker.Stop()
	for index := 1; index <= points+preheat; index++ {
		select {
		case <-ctx.Done():
			cancel()
			go func() { wg.Wait() }()
			return 0
		case <-ticker.C:
		}
		total := counter.snap()
		delta := total - lastTotal
		if delta < 0 {
			delta = 0
		}
		lastTotal = total
		var speed float64
		if lastDelta > 0 {
			speed = calcMbps(lastDelta+delta, float64(intervalMS*2))
		} else {
			speed = calcMbps(delta, float64(intervalMS))
		}
		lastDelta = delta
		if index > preheat {
			samples = append(samples, speed)
		}
		if onProgress != nil && index > preheat {
			pct := (index - preheat) * 100 / points
			if pct > 100 {
				pct = 100
			}
			onProgress(speed, pct)
		}
	}
	cancel()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(1 * time.Second):
	}
	return avgTop3(samples)
}

// enqueue/dequeue 排队（原始协议）
func enqueue(s NodeInfo, imei string, bandwidth int) (string, error) {
	ts := fmt.Sprintf("%d", time.Now().Unix())
	token := enqueueToken(imei, ts, bandwidth)
	raw := fmt.Sprintf(
		"http://%s/speed/dovalid?key=&flag=true&bandwidth=%d&model=Android&imei=%s&time=%s&app=%s&token=%s&pkg=%s",
		hostPort(s.HostIP, s.Port), bandwidth, url.QueryEscape(imei), ts, appName, token, pkgName,
	)
	var last string
	for i := 0; i < 3; i++ {
		body, err := httpGet(raw, 5*time.Second)
		if err != nil {
			last = err.Error()
			time.Sleep(200 * time.Millisecond)
			continue
		}
		body = strings.TrimSpace(body)
		last = body
		if strings.HasPrefix(body, "0") {
			return "", fmt.Errorf("服务器忙")
		}
		if strings.HasPrefix(body, "2") {
			time.Sleep(400 * time.Millisecond)
			continue
		}
		if strings.HasPrefix(body, "-1") {
			return "", fmt.Errorf("dovalid 参数错误")
		}
		if len(body) > 2 {
			return body[2:], nil
		}
	}
	return "", fmt.Errorf("enqueue 失败: %s", last)
}

func dequeue(s NodeInfo, uuid string) {
	client := &http.Client{Timeout: 5 * time.Second}
	req, _ := http.NewRequest(http.MethodPost, "http://"+hostPort(s.HostIP, s.Port)+"/speed/dovalid?key="+uuid, nil)
	_, _ = client.Do(req)
}

// matchNodeKeyword 按节点名 / 城市+运营商 / 展示名 关键词匹配
func matchNodeKeyword(nodes []NodeInfo, key string) *NodeInfo {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil
	}
	for i := range nodes {
		n := &nodes[i]
		if n.ID == key || n.Name == key || n.City+n.ISP == key {
			return n
		}
	}
	for i := range nodes {
		n := &nodes[i]
		if strings.Contains(n.Name, key) || strings.Contains(n.City+n.ISP, key) || strings.Contains(n.PName, key) {
			return n
		}
	}
	return nil
}

// RunTestSingle 对单个节点执行一轮完整测速（调用方须已持锁）
func (e *taierEngine) RunTestSingle(ctx context.Context, node *NodeInfo, mode Mode, onProgress func(ProgressEvent)) (*TestResult, error) {
	if mode == "" {
		mode = ModeMulti
	}
	start := time.Now()
	emit := func(stage ProgressStage, pct int, rate, lat, jit float64, msg string) {
		if onProgress != nil {
			onProgress(ProgressEvent{Stage: stage, Percent: pct, RateMbps: rate, LatencyMS: lat, JitterMS: jit, Message: msg})
		}
	}
	emit(StageInit, 0, 0, 0, 0, "准备测速 ["+node.Name+"]")

	uuid, err := enqueue(*node, makeIMEI(), 200)
	if err != nil {
		emit(StageError, 0, 0, 0, 0, err.Error())
		return nil, err
	}
	defer dequeue(*node, uuid)

	// 延迟：ICMP 与 TCP Ping 同时独立测量
	emit(StagePing, 5, 0, 0, 0, "测量延迟")
	icmpSt, tcpSt := measureLatencyBoth(node.HostIP, node.Port, 5)
	lat, jit, loss := icmpSt.avgMS, icmpSt.jitterMS, icmpSt.lossPct
	if lat < 0 {
		lat, jit, loss = tcpSt.avgMS, tcpSt.jitterMS, tcpSt.lossPct
	}
	emit(StagePing, 15, 0, lat, jit, "延迟完成")

	var singleDown, singleUp, multiDown, multiUp float64
	switch mode {
	case ModeSingle:
		singleDown = runPhase(ctx, *node, uuid, true, 1, 8, 500, func(rate float64, pct int) {
			emit(StageDownload, 15+pct*40/100, rate, lat, jit, "单线程下载测速中")
		})
		singleUp = runPhase(ctx, *node, uuid, false, 1, 8, 500, func(rate float64, pct int) {
			emit(StageUpload, 55+pct*40/100, rate, lat, jit, "单线程上传测速中")
		})
	case ModeAll:
		singleDown = runPhase(ctx, *node, uuid, true, 1, 8, 500, func(rate float64, pct int) {
			emit(StageDownload, 10+pct*20/100, rate, lat, jit, "单线程下载测速中")
		})
		singleUp = runPhase(ctx, *node, uuid, false, 1, 8, 500, func(rate float64, pct int) {
			emit(StageUpload, 30+pct*20/100, rate, lat, jit, "单线程上传测速中")
		})
		multiDown = runPhase(ctx, *node, uuid, true, 8, 8, 500, func(rate float64, pct int) {
			emit(StageDownload, 50+pct*25/100, rate, lat, jit, "多线程下载测速中")
		})
		multiUp = runPhase(ctx, *node, uuid, false, 4, 8, 500, func(rate float64, pct int) {
			emit(StageUpload, 75+pct*20/100, rate, lat, jit, "多线程上传测速中")
		})
	default: // ModeMulti
		multiDown = runPhase(ctx, *node, uuid, true, 8, 8, 500, func(rate float64, pct int) {
			emit(StageDownload, 15+pct*40/100, rate, lat, jit, "多线程下载测速中")
		})
		multiUp = runPhase(ctx, *node, uuid, false, 4, 8, 500, func(rate float64, pct int) {
			emit(StageUpload, 55+pct*40/100, rate, lat, jit, "多线程上传测速中")
		})
	}
	down, up := multiDown, multiUp
	if mode == ModeSingle {
		down, up = singleDown, singleUp
	}

	res := &TestResult{
		Time:        time.Now().Format("2006-01-02 15:04:05"),
		Node:        *node,
		LatencyMS:   lat,
		JitterMS:    jit,
		LossPercent: loss,
		ICMP:        LatencyStat{AvgMS: icmpSt.avgMS, JitterMS: icmpSt.jitterMS, LossPct: icmpSt.lossPct},
		TCP:         LatencyStat{AvgMS: tcpSt.avgMS, JitterMS: tcpSt.jitterMS, LossPct: tcpSt.lossPct},
		Download:    down,
		Upload:      up,
		SingleDown:  singleDown,
		SingleUp:    singleUp,
		MultiDown:   multiDown,
		MultiUp:     multiUp,
		Elapsed:     time.Since(start).Seconds(),
	}
	emit(StageDone, 100, 0, lat, jit, "测速完成")
	return res, nil
}

// RunTest 实现 Engine.RunTest：默认 IPv4
func (e *taierEngine) RunTest(ctx context.Context, nodeIDs []string, onProgress func(ProgressEvent), onNodeResult func(TestResult)) ([]TestResult, error) {
	return e.RunTestFamily(ctx, nodeIDs, false, ModeMulti, onProgress, onNodeResult)
}

// RunTestFamily 对一个或多个节点**顺序轮流**测速（严格禁止并发），指定 IP 族。
// nodeIDs 为空时自动选择一个最优节点。
func (e *taierEngine) RunTestFamily(ctx context.Context, nodeIDs []string, ipv6 bool, mode Mode, onProgress func(ProgressEvent), onNodeResult func(TestResult)) ([]TestResult, error) {
	if mode == "" {
		mode = ModeMulti
	}
	// 非阻塞抢锁：已运行则立即返回 ErrBusy
	if !e.running.CompareAndSwap(false, true) {
		return nil, ErrBusy
	}
	e.busy.Lock()
	defer func() {
		e.busy.Unlock()
		e.running.Store(false)
	}()

	emit := func(stage ProgressStage, pct int, rate, lat, jit float64, msg string) {
		if onProgress != nil {
			onProgress(ProgressEvent{Stage: stage, Percent: pct, RateMbps: rate, LatencyMS: lat, JitterMS: jit, Message: msg})
		}
	}
	emit(StageInit, 0, 0, 0, 0, "准备测速")

	nodes, err := e.Nodes(ctx, false, ipv6)
	if err != nil {
		emit(StageError, 0, 0, 0, 0, err.Error())
		return nil, err
	}
	family := "IPv4"
	if ipv6 {
		family = "IPv6"
	}

	// IPv6 前置检查：本机无 IPv6 出口时，仍为每个请求节点输出横杠占位行
	if ipv6 && !HasIPv6() {
		emit(StageError, 0, 0, 0, 0, ErrNoIPv6.Error())
		var rows []TestResult
		now := time.Now().Format("2006-01-02 15:04:05")
		for _, ref := range nodeIDs {
			parts := strings.Split(ref, "|")
			n := NodeInfo{}
			if len(parts) > 0 {
				n.Province = parts[0]
			}
			if len(parts) > 1 {
				n.City = parts[1]
			}
			if len(parts) > 2 {
				n.ISP = parts[2]
			}
			n.Name = n.City + n.ISP
			r := TestResult{
				Time: now, Node: n, Family: "IPv6", Error: ErrNoIPv6.Error(),
				LatencyMS: -1, JitterMS: -1, LossPercent: 100,
				ICMP: LatencyStat{AvgMS: -1, LossPct: 100},
				TCP:  LatencyStat{AvgMS: -1, LossPct: 100},
			}
			rows = append(rows, r)
			if onNodeResult != nil {
				onNodeResult(r)
			}
		}
		return rows, ErrNoIPv6
	}

	// 解析待测节点：支持稳定键 "省|市|运营商"（跨 IPv4/IPv6 通用）或节点 ID。
	// 该族不存在对应节点时生成占位结果（界面显示 "-"），而不是静默丢弃。
	var targets []*NodeInfo
	var missing []NodeInfo
	if len(nodeIDs) == 0 {
		n := e.pickNode(ctx, nodes, "")
		if n == nil {
			emit(StageError, 0, 0, 0, 0, "无可用节点")
			return nil, fmt.Errorf("无可用节点")
		}
		targets = append(targets, n)
	} else {
		byID := map[string]*NodeInfo{}
		byKey := map[string]*NodeInfo{}
		for i := range nodes {
			byID[nodes[i].ID] = &nodes[i]
			byKey[nodes[i].Province+"|"+nodes[i].City+"|"+nodes[i].ISP] = &nodes[i]
		}
		for _, ref := range nodeIDs {
			if strings.Contains(ref, "|") {
				if n, ok := byKey[ref]; ok {
					targets = append(targets, n)
				} else {
					parts := strings.Split(ref, "|")
					miss := NodeInfo{ISP: parts[len(parts)-1]}
					if len(parts) > 0 {
						miss.Province = parts[0]
					}
					if len(parts) > 1 {
						miss.City = parts[1]
					}
					miss.Name = miss.City + miss.ISP
					missing = append(missing, miss)
				}
				continue
			}
			if n, ok := byID[ref]; ok {
				targets = append(targets, n)
				continue
			}
			// 支持按名称/城市+运营商关键词匹配（CLI --node 上海电信）
			if n := matchNodeKeyword(nodes, ref); n != nil {
				targets = append(targets, n)
				continue
			}
			missing = append(missing, NodeInfo{Name: ref})
		}
		if len(targets) == 0 && len(missing) == 0 {
			emit(StageError, 0, 0, 0, 0, "未找到任何指定节点")
			return nil, fmt.Errorf("未找到任何指定节点")
		}
	}

	var results []TestResult
	// 该族无对应节点：输出占位行（"-"），不参与测速
	for _, miss := range missing {
		r := TestResult{
			Time:   time.Now().Format("2006-01-02 15:04:05"),
			Node:   miss,
			Family: family,
			Error:  "该城市无 " + family + " 节点",
		}
		r.LatencyMS, r.JitterMS = -1, -1
		r.ICMP = LatencyStat{AvgMS: -1}
		r.TCP = LatencyStat{AvgMS: -1}
		results = append(results, r)
		if onNodeResult != nil {
			onNodeResult(r)
		}
	}
	total := len(targets)
	for i, node := range targets {
		select {
		case <-ctx.Done():
			return results, ctx.Err()
		default:
		}
		base := i * 100 / total
		emit(StageInit, base, 0, 0, 0, fmt.Sprintf("[%d/%d] %s", i+1, total, node.Name))
		cur := *node
		res, err := e.RunTestSingle(ctx, node, mode, func(ev ProgressEvent) {
			// 单节点内部进度映射到总体进度区间
			ev.Percent = base + ev.Percent*(100/total)/100
			ev.Family = family
			ev.NodeName, ev.Province, ev.City, ev.ISP = cur.Name, cur.Province, cur.City, cur.ISP
			ev.Index, ev.Total = i+1, total
			if onProgress != nil {
				onProgress(ev)
			}
		})
		if err != nil {
			// 单节点失败：输出占位行（"-"），继续下一个
			fail := TestResult{
				Time:   time.Now().Format("2006-01-02 15:04:05"),
				Node:   *node,
				Family: family,
				Error:  err.Error(),
			}
			fail.LatencyMS, fail.JitterMS, fail.LossPercent = -1, -1, 100
			fail.ICMP = LatencyStat{AvgMS: -1, LossPct: 100}
			fail.TCP = LatencyStat{AvgMS: -1, LossPct: 100}
			results = append(results, fail)
			if onNodeResult != nil {
				onNodeResult(fail)
			}
			continue
		}
		res.Family = family
		results = append(results, *res)
		if onNodeResult != nil {
			onNodeResult(*res)
		}
	}
	emit(StageDone, 100, 0, 0, 0, fmt.Sprintf("测速完成（%d/%d 节点成功）", len(results), total))
	return results, nil
}
