package engine

import "context"

// ISP 运营商名称
const (
	ISPTelecom = "电信"
	ISPUnicom  = "联通"
	ISPMobile  = "移动"
)

// NodeInfo 泰尔测速节点信息
type NodeInfo struct {
	ID       string `json:"id"`       // 节点 ID（hostid）
	Name     string `json:"name"`     // 节点名称（hostname）
	ISP      string `json:"isp"`      // 运营商：电信/联通/移动
	Province string `json:"province"` // 省份
	City     string `json:"city"`     // 城市
	HostIP   string `json:"host_ip"`  // 测速服务器 IP
	Port     int    `json:"port"`     // 测速服务器端口
	PName    string `json:"pname"`    // 节点展示名

	// 由引擎计算，供 CLI / Web 统一排序与展示
	CityShort string `json:"city_short"` // 精简城市名（自治州去民族后缀等）
	Tier      int    `json:"tier"`       // 0 首都 / 1 直辖市 / 2 省会 / 3 其他
	Region    string `json:"region"`     // 所属大区
	RegionIdx int    `json:"region_idx"` // 大区顺序索引
}

// Addr 测速服务器 host:port
func (n NodeInfo) Addr() string { return hostPort(n.HostIP, n.Port) }

// ProgressStage 测速阶段
type ProgressStage string

const (
	StageInit     ProgressStage = "init"
	StagePing     ProgressStage = "ping"
	StageDownload ProgressStage = "download"
	StageUpload   ProgressStage = "upload"
	StageDone     ProgressStage = "done"
	StageError    ProgressStage = "error"
)

// ProgressEvent 实时进度事件（CLI 与 Web 共用）
type ProgressEvent struct {
	Stage     ProgressStage `json:"stage"`            // 当前阶段
	Percent   int           `json:"percent"`          // 0-100
	RateMbps  float64       `json:"rate_mbps"`        // 瞬时速率 Mbps
	LatencyMS float64       `json:"latency_ms"`       // 当前延迟 ms
	JitterMS  float64       `json:"jitter_ms"`        // 抖动 ms
	Family    string        `json:"family,omitempty"` // IPv4/IPv6
	Message   string        `json:"message"`          // 提示信息
	// 当前测试节点信息（界面展示“城市+运营商+网络”）
	NodeName string `json:"node_name,omitempty"`
	Province string `json:"province,omitempty"`
	City     string `json:"city,omitempty"`
	ISP      string `json:"isp,omitempty"`
	// 节点序号与总数（CLI 进度展示用）
	Index int `json:"index,omitempty"`
	Total int `json:"total,omitempty"`
}

// TestResult 单次测速结果
type TestResult struct {
	Time        string      `json:"time"`          // 测试时间
	Node        NodeInfo    `json:"node"`          // 节点信息
	LatencyMS   float64     `json:"latency_ms"`    // 平均延迟 ms（ICMP 优先，不可用时取 TCP）
	JitterMS    float64     `json:"jitter_ms"`     // 抖动 ms（同上）
	LossPercent float64     `json:"loss_percent"`  // 丢包率 %（同上）
	Family      string      `json:"family"`        // IPv4 / IPv6
	ICMP        LatencyStat `json:"icmp"`          // ICMP Ping 独立结果
	TCP         LatencyStat `json:"tcp"`           // TCP Ping（tcping）独立结果
	Download    float64     `json:"download_mbps"` // 下载速率 Mbps
	Upload      float64     `json:"upload_mbps"`   // 上传速率 Mbps
	// 分模式速率（对照模式时全部有值）
	SingleDown float64 `json:"single_down_mbps"`
	SingleUp   float64 `json:"single_up_mbps"`
	MultiDown  float64 `json:"multi_down_mbps"`
	MultiUp    float64 `json:"multi_up_mbps"`
	Elapsed    float64 `json:"elapsed_s"`       // 耗时 s
	Error      string  `json:"error,omitempty"` // 失败原因（该行显示为 "-"）
}

// LatencyStat 单一探测方式的延迟统计
type LatencyStat struct {
	AvgMS    float64 `json:"avg_ms"`    // 平均延迟 ms（-1 = 不可用）
	JitterMS float64 `json:"jitter_ms"` // 抖动 ms
	LossPct  float64 `json:"loss_pct"`  // 丢包率 %
}

// ErrNoIPv6 本机无 IPv6 出口
var ErrNoIPv6 = errNoIPv6{}

type errNoIPv6 struct{}

func (errNoIPv6) Error() string { return "本机无 IPv6 出口，无法进行 IPv6 测速" }

// ErrBusy 已有测速任务进行中
var ErrBusy = errBusy{}

type errBusy struct{}

func (errBusy) Error() string { return "当前有测速任务正在进行" }

// Options 单次测速参数
type Options struct {
	Node      string // 节点 ID 或名称关键词；空 = 自动选择
	Province  string // 省份/城市过滤（自动选择时）
	DurationS int    // 每方向秒数
}

// Mode 测速线程模式
type Mode string

const (
	ModeSingle Mode = "single" // 单线程
	ModeMulti  Mode = "multi"  // 多线程
	ModeAll    Mode = "both"   // 单线程 + 多线程对照
)

// ParseMode 解析模式字符串，未知值回退为多线程
func ParseMode(s string) Mode {
	switch Mode(s) {
	case ModeSingle:
		return ModeSingle
	case ModeAll:
		return ModeAll
	default:
		return ModeMulti
	}
}

// Engine 抽象测速引擎，供 CLI 与 Web 消费
type Engine interface {
	// Nodes 获取（缓存）可用节点列表；ipv6=true 返回 IPv6 节点
	Nodes(ctx context.Context, refresh bool, ipv6 bool) ([]NodeInfo, error)
	// RefreshNodes 手动刷新全量节点缓存（阻塞）
	RefreshNodes(ctx context.Context) error
	// EnsureLoaded 后台异步加载（force=true 强制刷新），立即返回
	EnsureLoaded(force bool)
	// Snapshot 读取当前缓存快照（不触发加载）
	Snapshot() (v4, v6 []NodeInfo, ready, loading bool)
	// RunTest 对一个或多个节点**顺序轮流**测速（严格禁止并发）。
	// nodeIDs 为空时自动选择最优节点；onNodeResult 每个节点完成时回调。
	RunTest(ctx context.Context, nodeIDs []string, onProgress func(ProgressEvent), onNodeResult func(TestResult)) ([]TestResult, error)
	// RunTestFamily 同 RunTest，但指定 IP 族（ipv6=true 时使用 IPv6 节点列表）
	RunTestFamily(ctx context.Context, nodeIDs []string, ipv6 bool, mode Mode, onProgress func(ProgressEvent), onNodeResult func(TestResult)) ([]TestResult, error)
}
