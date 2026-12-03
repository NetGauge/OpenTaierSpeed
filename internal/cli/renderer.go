package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"taierspeedtest/internal/engine"

	"github.com/jedib0t/go-pretty/v6/table"
	"github.com/jedib0t/go-pretty/v6/text"
)

// Renderer CLI 终端表现层
type Renderer struct {
	Out   io.Writer
	Err   io.Writer
	IsTTY bool
}

// NewRenderer 自动检测 TTY（非 TTY 时降级为普通换行输出）
func NewRenderer() *Renderer {
	out := os.Stdout
	isTTY := false
	if st, err := out.Stat(); err == nil {
		isTTY = st.Mode()&os.ModeCharDevice != 0 && os.Getenv("TERM") != "dumb"
	}
	return &Renderer{Out: out, Err: os.Stderr, IsTTY: isTTY}
}

// PrintNodes 列出节点表格（--list）
func (r *Renderer) PrintNodes(nodes []engine.NodeInfo) {
	t := table.NewWriter()
	if r.IsTTY {
		t.SetOutputMirror(r.Out)
	} else {
		t.SetOutputMirror(r.Out)
	}
	t.AppendHeader(table.Row{"ID", "节点名称", "运营商", "省份", "城市", "地址"})
	for _, n := range nodes {
		t.AppendRow(table.Row{n.ID, n.Name, n.ISP, n.Province, n.City, n.Addr()})
	}
	t.SetStyle(table.StyleRounded)
	t.Style().Format.Header = text.FormatUpper
	t.Render()
}

// ProgressLine 单条实时进度输出（TTY 覆盖刷新，非 TTY 降级换行）
func (r *Renderer) ProgressLine(ev engine.ProgressEvent) {
	stage := map[engine.ProgressStage]string{
		engine.StageInit:     "准备",
		engine.StagePing:     "延迟",
		engine.StageDownload: "下载",
		engine.StageUpload:   "上传",
		engine.StageDone:     "完成",
		engine.StageError:    "错误",
	}[ev.Stage]
	line := fmt.Sprintf("[%s] %3d%%  %8.2f Mbps  %6.1f ms  %s",
		stage, ev.Percent, ev.RateMbps, ev.LatencyMS, ev.Message)
	// 进度始终输出到 stderr，stdout 专供结果表格 / JSON
	target := r.Err
	if r.IsTTY {
		fmt.Fprintf(target, "\r\033[2K%s", line)
	} else {
		fmt.Fprintln(target, line)
	}
}

// ProgressDone 进度行收尾
func (r *Renderer) ProgressDone() {
	if r.IsTTY {
		fmt.Fprintln(r.Out)
	}
}

// PrintResult 输出测速结果表格（中文对齐由 go-pretty 处理 CJK 宽度）
func (r *Renderer) PrintResult(res *engine.TestResult) {
	t := table.NewWriter()
	t.SetOutputMirror(r.Out)
	t.AppendHeader(table.Row{"节点名称", "运营商", "ICMP(ms)", "TCPing(ms)", "抖动(ms)", "下载(Mbps)", "上传(Mbps)", "耗时(s)"})
	icmpCell, tcpCell := "-", "-"
	if res.ICMP.AvgMS >= 0 {
		icmpCell = fmt.Sprintf("%.1f", res.ICMP.AvgMS)
	}
	if res.TCP.AvgMS >= 0 {
		tcpCell = fmt.Sprintf("%.1f", res.TCP.AvgMS)
	}
	jitter := res.JitterMS
	if jitter <= 0 && res.ICMP.AvgMS >= 0 {
		jitter = res.ICMP.JitterMS
	}
	if jitter <= 0 && res.TCP.AvgMS >= 0 {
		jitter = res.TCP.JitterMS
	}
	t.AppendRow(table.Row{
		res.Node.Name, res.Node.ISP,
		icmpCell, tcpCell,
		fmt.Sprintf("%.1f", jitter),
		fmt.Sprintf("%.2f", res.Download),
		fmt.Sprintf("%.2f", res.Upload),
		fmt.Sprintf("%.1f", res.Elapsed),
	})
	t.SetStyle(table.StyleRounded)
	t.Style().Format.Header = text.FormatUpper
	t.Render()
}

// PrintResultJSON 纯 JSON 输出（--json）
func (r *Renderer) PrintResultJSON(res *engine.TestResult) error {
	b, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return err
	}
	fmt.Fprintln(r.Out, string(b))
	return nil
}

// PrintResults 输出多节点测速结果表格
func (r *Renderer) PrintResults(results []engine.TestResult) {
	t := table.NewWriter()
	t.SetOutputMirror(r.Out)
	t.AppendHeader(table.Row{"节点名称", "运营商", "省份", "ICMP(ms)", "TCPing(ms)", "抖动(ms)", "下载(Mbps)", "上传(Mbps)"})
	for _, res := range results {
		icmpCell, tcpCell := "-", "-"
		if res.ICMP.AvgMS >= 0 {
			icmpCell = fmt.Sprintf("%.1f", res.ICMP.AvgMS)
		}
		if res.TCP.AvgMS >= 0 {
			tcpCell = fmt.Sprintf("%.1f", res.TCP.AvgMS)
		}
		jitter := res.JitterMS
		if jitter <= 0 && res.ICMP.AvgMS >= 0 {
			jitter = res.ICMP.JitterMS
		}
		if jitter <= 0 && res.TCP.AvgMS >= 0 {
			jitter = res.TCP.JitterMS
		}
		t.AppendRow(table.Row{
			res.Node.Name, res.Node.ISP, res.Node.Province,
			icmpCell, tcpCell,
			fmt.Sprintf("%.1f", jitter),
			fmt.Sprintf("%.2f", res.Download),
			fmt.Sprintf("%.2f", res.Upload),
		})
	}
	t.SetStyle(table.StyleRounded)
	t.Style().Format.Header = text.FormatUpper
	t.Render()
}

// RunCLITest 执行 CLI 测速（快速模式：自动选节点）
func RunCLITest(ctx context.Context, eng engine.Engine, node string, jsonOut bool) error {
	return RunCLIBatchExport(ctx, eng, nodeIDsFromKey(eng, node), jsonOut)
}

func nodeIDsFromKey(eng engine.Engine, key string) []string {
	if key == "" {
		return nil
	}
	return []string{key}
}

// RunCLIBatch 顺序测速多个节点并输出结果（供 cmd 调用）
func RunCLIBatchExport(ctx context.Context, eng engine.Engine, nodeIDs []string, jsonOut bool) error {
	r := NewRenderer()
	results, err := eng.RunTest(ctx, nodeIDs, func(ev engine.ProgressEvent) {
		if ev.Stage == engine.StageDone || ev.Stage == engine.StageError {
			r.ProgressDone()
		}
		if !jsonOut {
			r.ProgressLine(ev)
		}
	}, nil)
	if err != nil {
		if err == engine.ErrBusy {
			return fmt.Errorf("当前有测速任务正在进行")
		}
		return err
	}
	if len(results) == 0 {
		return fmt.Errorf("全部节点测速失败")
	}
	if jsonOut {
		b, _ := json.MarshalIndent(results, "", "  ")
		fmt.Fprintln(r.Out, string(b))
		return nil
	}
	fmt.Fprintln(r.Out)
	r.PrintResults(results)
	return nil
}

// InteractiveMenu 终端交互三屏流程：
// 第一屏：快速测试 / 北上广三网 / 手动选择
// 第二屏（除快速测试外）：IPv4 / IPv6 / IPv4+IPv6
// 手动选择另有节点多选屏
func InteractiveMenu(ctx context.Context, eng engine.Engine) error {
	r := NewRenderer()
	in := bufio.NewReader(os.Stdin)

	fmt.Println()
	fmt.Println("  OpenTaierSpeed 网络测速")
	fmt.Println()
	fmt.Println("  1) 快速测试      自动选择最优节点开始测试")
	fmt.Println("  2) 北上广三网    北京/上海/广州 × 电信/联通/移动")
	fmt.Println("  3) 手动选择      从全量节点列表中多选")
	fmt.Println()
	fmt.Print("  请选择 [1/2/3]: ")
	line, _ := in.ReadString('\n')
	choice := strings.TrimSpace(line)
	if choice == "" {
		choice = "1"
	}

	var nodeIDs []string
	var needFamily bool
	var nodes []engine.NodeInfo

	switch choice {
	case "1":
		// 快速测试：直接开始
		return RunCLIBatchExport(ctx, eng, nil, false)
	case "2":
		needFamily = true
		// 北上广三网：按省份过滤
		var err error
		nodes, err = eng.Nodes(ctx, false, false)
		if err != nil {
			return err
		}
		for _, n := range engine.BSGNodes(nodes) {
			nodeIDs = append(nodeIDs, n.ID)
		}
	case "3":
		needFamily = true
		// 手动选择：展示全量节点并编号
		var err error
		nodes, err = eng.Nodes(ctx, false, false)
		if err != nil {
			return err
		}
		ids, err := pickNodesInteractive(r, in, nodes)
		if err != nil {
			return err
		}
		nodeIDs = ids
	default:
		return fmt.Errorf("无效选择: %s", choice)
	}

	// 第二屏：IPv4 / IPv6 / IPv4+IPv6
	if needFamily {
		fmt.Println()
		fmt.Println("  IP 协议版本")
		fmt.Println("    1) IPv4        (默认)")
		fmt.Println("    2) IPv6")
		fmt.Println("    3) IPv4 + IPv6")
		fmt.Println()
		fmt.Print("  请选择 [1/2/3]: ")
		fline, _ := in.ReadString('\n')
		fam := strings.TrimSpace(fline)
		if fam == "" {
			fam = "1"
		}
		switch fam {
		case "2", "3":
			// IPv6：重新拉取 IPv6 节点列表并按名称+运营商匹配同名节点
			nodes6, err := eng.Nodes(ctx, false, true)
			if err != nil || len(nodes6) == 0 {
				fmt.Println("  [!] IPv6 节点不可用，仅测 IPv4")
			} else {
				ids6 := matchNodesByName(nodeIDs, nodes, nodes6)
				if fam == "2" {
					nodeIDs = ids6
				} else {
					// 双栈：v4 与 v6 各测一轮（顺序）
					nodeIDs = append(append([]string{}, nodeIDs...), ids6...)
				}
			}
		}
	}

	return RunCLIBatchExport(ctx, eng, nodeIDs, false)
}

// matchNodesByName 按 (节点名称, 运营商) 从 IPv4 列表映射到 IPv6 列表中的对应节点
func matchNodesByName(v4IDs []string, v4, v6 []engine.NodeInfo) []string {
	v4ByID := map[string]engine.NodeInfo{}
	for _, n := range v4 {
		v4ByID[n.ID] = n
	}
	v6ByKey := map[string]string{} // name|isp -> id
	for _, n := range v6 {
		v6ByKey[n.Name+"|"+n.ISP] = n.ID
	}
	var out []string
	seen := map[string]bool{}
	for _, id := range v4IDs {
		n, ok := v4ByID[id]
		if !ok {
			continue
		}
		if vid, ok := v6ByKey[n.Name+"|"+n.ISP]; ok && !seen[vid] {
			seen[vid] = true
			out = append(out, vid)
		}
	}
	return out
}

// pickNodesInteractive 编号展示全部节点并让用户输入数字多选
func pickNodesInteractive(r *Renderer, in *bufio.Reader, nodes []engine.NodeInfo) ([]string, error) {
	fmt.Println()
	fmt.Println("  全量节点列表（输入编号，多个用逗号分隔，如 1,3,5-8；回车取消）:")
	fmt.Println()
	t := table.NewWriter()
	t.SetOutputMirror(os.Stdout)
	t.AppendHeader(table.Row{"编号", "节点名称", "运营商", "省份", "城市", "地址"})
	for i, n := range nodes {
		t.AppendRow(table.Row{i + 1, n.Name, n.ISP, n.Province, n.City, n.Addr()})
	}
	t.SetStyle(table.StyleRounded)
	t.Render()
	fmt.Println()
	fmt.Print("  请输入节点编号: ")
	line, _ := in.ReadString('\n')
	line = strings.TrimSpace(line)
	if line == "" {
		return nil, fmt.Errorf("未选择任何节点")
	}
	// 解析 1,3,5-8 形式
	var ids []string
	for _, part := range strings.Split(line, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if strings.Contains(part, "-") {
			se := strings.SplitN(part, "-", 2)
			a, err1 := strconv.Atoi(strings.TrimSpace(se[0]))
			b, err2 := strconv.Atoi(strings.TrimSpace(se[1]))
			if err1 != nil || err2 != nil || a < 1 || b > len(nodes) || a > b {
				return nil, fmt.Errorf("无效编号范围: %s", part)
			}
			for i := a; i <= b; i++ {
				ids = append(ids, nodes[i-1].ID)
			}
		} else {
			n, err := strconv.Atoi(part)
			if err != nil || n < 1 || n > len(nodes) {
				return nil, fmt.Errorf("无效编号: %s", part)
			}
			ids = append(ids, nodes[n-1].ID)
		}
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("未选择任何节点")
	}
	return ids, nil
}

// WaitForResult CLI 下以阻塞方式执行（供 cmd 调用）
func WaitForResult(ctx context.Context, eng engine.Engine, node string, jsonOut bool) error {
	return RunCLITest(ctx, eng, node, jsonOut)
}

// Spinner 简易等待提示（非 TTY 时静默）
type Spinner struct{ stop chan struct{} }

func NewSpinner(msg string) *Spinner {
	r := NewRenderer()
	if !r.IsTTY {
		return &Spinner{}
	}
	s := &Spinner{stop: make(chan struct{})}
	go func() {
		frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
		i := 0
		for {
			select {
			case <-s.stop:
				fmt.Fprint(os.Stderr, "\r\033[2K")
				return
			default:
				fmt.Fprintf(os.Stderr, "\r%s %s", frames[i%len(frames)], msg)
				i++
				time.Sleep(80 * time.Millisecond)
			}
		}
	}()
	return s
}

func (s *Spinner) Stop() {
	if s.stop != nil {
		close(s.stop)
	}
}

// IsTTY 检测 stdin 是否为交互终端
func IsTTY() bool {
	st, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return st.Mode()&os.ModeCharDevice != 0
}

// TrimShort 截断字符串（表格单元格防溢出）
func TrimShort(s string, n int) string {
	if len([]rune(s)) <= n {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:n-1])) + "…"
}
