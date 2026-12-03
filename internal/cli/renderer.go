package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"taierspeedtest/internal/engine"

	"github.com/jedib0t/go-pretty/v6/table"
	"github.com/jedib0t/go-pretty/v6/text"
)

// Renderer CLI 终端表现层
type Renderer struct {
	Out io.Writer
	Err io.Writer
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

// RunCLITest 执行一次 CLI 测速全流程
func RunCLITest(ctx context.Context, eng engine.Engine, node string, jsonOut bool) error {
	r := NewRenderer()
	nodes, err := eng.Nodes(ctx, false)
	if err != nil {
		return err
	}
	if node != "" && (node == "--list" || node == "list") {
		r.PrintNodes(nodes)
		return nil
	}
	res, err := eng.RunTest(ctx, node, func(ev engine.ProgressEvent) {
		if ev.Stage == engine.StageDone || ev.Stage == engine.StageError {
			r.ProgressDone()
		}
		if !jsonOut {
			// JSON 模式下进度走 stderr，保证 stdout 只有纯 JSON
			r.ProgressLine(ev)
		}
	})
	if err != nil {
		if err == engine.ErrBusy {
			return fmt.Errorf("当前有测速任务正在进行")
		}
		return err
	}
	if jsonOut {
		return r.PrintResultJSON(res)
	}
	fmt.Fprintln(r.Out)
	r.PrintResult(res)
	return nil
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

// TrimShort 截断字符串（表格单元格防溢出）
func TrimShort(s string, n int) string {
	if len([]rune(s)) <= n {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:n-1])) + "…"
}
