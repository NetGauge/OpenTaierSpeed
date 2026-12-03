package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// 控制服务器与协议常量 —— 保持与泰尔服务器通信的原始协议不变
const (
	pkgName   = "com.cnspeedtest.globalspeed"
	appName   = "globalspeed"
	randSalt  = "12345555"
	uaDalvik  = "Dalvik/2.1.0 (Linux; U; Android 14; NE2210 Build/TP1A.220624.014)"
	uaBrowser = "Mozilla/5.0 (Windows NT 10.0; WOW64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/100.0.4896.60 Safari/537.36"
	uaUpload  = "Dalvik/1.6.0 (Linux; U; Android 4.2.2; GT-I9505 Build/JDQ39)"
	boundary  = "00content0boundary00"
)

var ctrlServers = []string{
	"https://dlcv2.cnspeedtest.cn:8443",
	"http://dlc.duoweisoft.com:8096",
	"http://dlcv2.duoweisoft.com:8088",
}

// ClientInfo 出口信息
type ClientInfo struct {
	IP       string `json:"ip"`
	Province string `json:"province"`
	City     string `json:"city"`
	Oper     string `json:"oper"`
}

func httpGet(raw string, timeout time.Duration) (string, error) {
	client := &http.Client{Timeout: timeout}
	req, err := http.NewRequest(http.MethodGet, raw, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", uaDalvik)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b := make([]byte, 0, 4096)
	buf := make([]byte, 8192)
	for {
		n, err := resp.Body.Read(buf)
		b = append(b, buf[:n]...)
		if err != nil {
			break
		}
		if len(b) > 1<<20 {
			break
		}
	}
	return string(b), nil
}

// FetchClient 获取出口 IP 与归属地（带超时，防止测速卡死）
func FetchClient(ctx context.Context) (base string, info ClientInfo, err error) {
	var last error
	for _, b := range ctrlServers {
		ch := make(chan struct{ body string; err error }, 1)
		go func(b string) {
			body, e := httpGet(b+"/dataServer/getIpLocSP.php", 6*time.Second)
			ch <- struct{ body string; err error }{body, e}
		}(b)
		select {
		case <-ctx.Done():
			return "", ClientInfo{}, ctx.Err()
		case r := <-ch:
			if r.err != nil {
				last = r.err
				continue
			}
			parts := strings.Split(strings.TrimSpace(r.body), "|")
			if len(parts) == 0 || parts[0] == "" {
				continue
			}
			info.IP = parts[0]
			if len(parts) > 1 {
				var loc []string
				if json.Unmarshal([]byte(parts[1]), &loc) == nil {
					if len(loc) > 1 { info.Province = loc[1] }
					if len(loc) > 2 { info.City = loc[2] }
					if len(loc) > 4 { info.Oper = loc[4] }
				}
			}
			if info.Oper == "" && len(parts) > 3 {
				info.Oper = parts[3]
			}
			return b, info, nil
		}
	}
	if last == nil {
		last = fmt.Errorf("无法获取出口 IP")
	}
	return "", ClientInfo{}, last
}

// fetchNodes 从控制服务器拉取节点列表（原始协议）
func fetchNodes(ctx context.Context, base, ip, province, city, oper string, ipv6 bool) ([]NodeInfo, error) {
	ip6 := "0"
	if ipv6 { ip6 = "1" }
	raw := fmt.Sprintf("%s/dataServer/mobilematch_many.php?ip=%s&network=4&province=%s&city=%s&wifioper=%s&mobileoperid=&ipv6=%s&model=Android&pkg=%s",
		base, ip, province, city, oper, ip6, pkgName)
	ch := make(chan struct{ body string; err error }, 1)
	go func() {
		body, e := httpGet(raw, 10*time.Second)
		ch <- struct{ body string; err error }{body, e}
	}()
	var body string
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ch:
		if r.err != nil {
			return nil, r.err
		}
		body = r.body
	}
	var arr []map[string]any
	if err := json.Unmarshal([]byte(body), &arr); err != nil {
		return nil, err
	}
	out := make([]NodeInfo, 0, len(arr))
	for _, item := range arr {
		port := 0
		switch p := item["port"].(type) {
		case string:
			fmt.Sscanf(p, "%d", &port)
		case float64:
			port = int(p)
		}
		hostid := fmt.Sprint(item["hostid"])
		hostname := fmt.Sprint(item["hostname"])
		hostip := fmt.Sprint(item["hostip"])
		if hostip == "" || port == 0 {
			continue
		}
		pname := fmt.Sprint(item["pname"])
		ncity := fmt.Sprint(item["city"])
		// 真实归属在节点自身字段 pname/city；查询参数只是过滤条件
		if pname == "" || pname == "<nil>" {
			pname = province
		}
		if ncity == "" || ncity == "<nil>" {
			ncity = city
		}
		out = append(out, NodeInfo{
			ID:       hostid,
			Name:     hostname,
			ISP:      oper,
			Province: pname,
			City:     ncity,
			HostIP:   hostip,
			Port:     port,
			PName:    pname,
		})
	}
	return out, nil
}

// nodeCache 带锁的节点缓存
type nodeCache struct {
	mu     sync.RWMutex
	nodes  []NodeInfo
	nodes6 []NodeInfo // IPv6 节点
	base   string
	exp    time.Time
}

func (c *nodeCache) get() ([]NodeInfo, []NodeInfo, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if time.Now().Before(c.exp) && len(c.nodes) > 0 {
		return c.nodes, c.nodes6, true
	}
	return nil, nil, false
}

func (c *nodeCache) set(v4, v6 []NodeInfo, base string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nodes = v4
	c.nodes6 = v6
	c.base = base
	c.exp = time.Now().Add(7 * 24 * time.Hour) // 每周一定时刷新，此处兜底
}

// provinceCity 省份 → 省会城市映射（用于全量节点遍历）
var provinceCity = map[string]string{
	"北京": "北京", "天津": "天津", "上海": "上海", "重庆": "重庆",
	"河北": "石家庄", "山西": "太原", "内蒙古": "呼和浩特",
	"辽宁": "沈阳", "吉林": "长春", "黑龙江": "哈尔滨",
	"江苏": "南京", "浙江": "杭州", "安徽": "合肥", "福建": "福州",
	"江西": "南昌", "山东": "济南", "河南": "郑州", "湖北": "武汉",
	"湖南": "长沙", "广东": "广州", "广西": "南宁", "海南": "海口",
	"四川": "成都", "贵州": "贵阳", "云南": "昆明", "西藏": "拉萨",
	"陕西": "西安", "甘肃": "兰州", "青海": "西宁", "宁夏": "银川",
	"新疆": "乌鲁木齐", "台湾": "台北", "香港": "香港", "澳门": "澳门",
}

var ispsAll = []string{ISPTelecom, ISPUnicom, ISPMobile}

var bsgProvinces = map[string]bool{"北京": true, "上海": true, "广东": true}

func isBSG(prov string) bool { return bsgProvinces[prov] }

// fetchAllNodes 遍历 34 省 × 3 运营商拉取全量节点（含 IPv4 与 IPv6）
// 控制服务器接口按省+市+运营商查询，此处逐组合查询并去重合并
func (e *taierEngine) fetchAllNodes(ctx context.Context, ip string, ipv6 bool) ([]NodeInfo, error) {
	seenIdx := map[string]int{}
	var all []NodeInfo
	sem := make(chan struct{}, 6) // 适度并发，避免请求过猛
	var mu sync.Mutex
	var wg sync.WaitGroup
	for prov, city := range provinceCity {
		for _, isp := range ispsAll {
			wg.Add(1)
			go func(prov, city, isp string) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				ns, err := fetchNodes(ctx, e.ctrlBase, ip, prov, city, isp, ipv6)
				if err != nil {
					return
				}
				mu.Lock()
				for _, n := range ns {
					key := n.ID + "|" + n.ISP
					if idx, ok := seenIdx[key]; ok {
						// 同一节点可能被多个省市查询返回：保留归属地标签，
						// 若新归属是北上广则优先（供北上广三网快速选择）
						if isBSG(n.Province) && !isBSG(all[idx].Province) {
							all[idx].Province = n.Province
							all[idx].City = n.City
						}
						continue
					}
					seenIdx[key] = len(all)
					all = append(all, n)
				}
				mu.Unlock()
			}(prov, city, isp)
		}
	}
	wg.Wait()
	if len(all) == 0 {
		return nil, fmt.Errorf("未获取到可用节点")
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].Province != all[j].Province {
			return all[i].Province < all[j].Province
		}
		if all[i].ISP != all[j].ISP {
			return all[i].ISP < all[j].ISP
		}
		return all[i].Name < all[j].Name
	})
	return all, nil
}

// loadNodes 全量拉取并写入缓存（v4 + v6 两个列表）
func (e *taierEngine) loadNodes(ctx context.Context) error {
	_, info, err := FetchClient(ctx)
	if err != nil {
		return err
	}
	v4, err := e.fetchAllNodes(ctx, info.IP, false)
	if err != nil {
		return err
	}
	var v6 []NodeInfo
	if v6n, err := e.fetchAllNodes(ctx, info.IP, true); err == nil {
		v6 = v6n
	}
	e.cache.set(v4, v6, e.ctrlBase)
	return nil
}

// Nodes 实现 Engine.Nodes：优先读缓存，失效时全量重新拉取
// ipv6=true 返回 IPv6 节点列表
func (e *taierEngine) Nodes(ctx context.Context, refresh bool, ipv6 bool) ([]NodeInfo, error) {
	if !refresh {
		v4, v6, ok := e.cache.get()
		if ok {
			if ipv6 {
				if len(v6) > 0 {
					return v6, nil
				}
			} else {
				return v4, nil
			}
		}
	}
	if err := e.loadNodes(ctx); err != nil {
		// 缓存旧值兜底
		if v4, v6, ok := e.cache.get(); ok {
			if ipv6 && len(v6) > 0 {
				return v6, nil
			}
			if !ipv6 && len(v4) > 0 {
				return v4, nil
			}
		}
		return nil, err
	}
	v4, v6, _ := e.cache.get()
	if ipv6 {
		return v6, nil
	}
	return v4, nil
}

// StartWeeklyRefresh 启动每周一 0 点自动刷新节点的后台任务
func (e *taierEngine) StartWeeklyRefresh() {
	go func() {
		for {
			now := time.Now()
			// 距下一个周一 0 点
			next := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
			days := (int(time.Monday) - int(now.Weekday()) + 7) % 7
			if days == 0 && now.Hour() >= 0 {
				// 今天已是周一：若已过 0 点则到下周一
				days = 7
			}
			next = next.AddDate(0, 0, days)
			time.Sleep(time.Until(next))
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			_ = e.loadNodes(ctx)
			cancel()
		}
	}()
}

// RefreshNodes 手动刷新节点缓存
func (e *taierEngine) RefreshNodes(ctx context.Context) error {
	return e.loadNodes(ctx)
}

// BSGNodes 返回北上广三网节点（IPv4 或 IPv6）
func BSGNodes(all []NodeInfo) []NodeInfo {
	bsg := map[string]bool{"北京": true, "上海": true, "广东": true}
	var out []NodeInfo
	for _, n := range all {
		if bsg[n.Province] {
			out = append(out, n)
		}
	}
	return out
}
