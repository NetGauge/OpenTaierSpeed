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
		out = append(out, NodeInfo{
			ID:       hostid,
			Name:     hostname,
			ISP:      oper,
			Province: province,
			City:     city,
			HostIP:   hostip,
			Port:     port,
			PName:    fmt.Sprint(item["pname"]),
		})
	}
	return out, nil
}

// nodeCache 带锁的节点缓存
type nodeCache struct {
	mu    sync.RWMutex
	nodes []NodeInfo
	base  string
	exp   time.Time
}

func (c *nodeCache) get() ([]NodeInfo, string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if time.Now().Before(c.exp) && len(c.nodes) > 0 {
		return c.nodes, c.base, true
	}
	return nil, "", false
}

func (c *nodeCache) set(nodes []NodeInfo, base string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nodes = nodes
	c.base = base
	c.exp = time.Now().Add(5 * time.Minute)
}

// provinceCity 省份 → 省会城市映射（保留原 CLI 支持范围）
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

// Nodes 实现 Engine.Nodes：优先读缓存，失效时按出口信息重新拉取
func (e *taierEngine) Nodes(ctx context.Context, refresh bool) ([]NodeInfo, error) {
	if !refresh {
		if nodes, base, ok := e.cache.get(); ok {
			_ = base
			return nodes, nil
		}
	}
	_, info, err := FetchClient(ctx)
	if err != nil {
		// 缓存旧值兜底
		if nodes, _, ok := e.cache.get(); ok {
			return nodes, nil
		}
		return nil, err
	}
	prov, city := info.Province, info.City
	if prov == "" {
		prov = "北京"
	}
	if city == "" {
		city = provinceCity[prov]
	}
	var all []NodeInfo
	for _, isp := range []string{ISPTelecom, ISPUnicom, ISPMobile} {
		ns, err := fetchNodes(ctx, e.ctrlBase, info.IP, prov, city, isp, false)
		if err != nil {
			continue
		}
		all = append(all, ns...)
	}
	if len(all) == 0 {
		return nil, fmt.Errorf("未获取到可用节点")
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	e.cache.set(all, e.ctrlBase)
	return all, nil
}
