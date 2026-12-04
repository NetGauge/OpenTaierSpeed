package cli

import (
	"fmt"
	"io"
	"strings"

	"taierspeedtest/internal/engine"
)

// progressUI CLI 进度展示：
//   - TTY：单行原地刷新，含节点序号、节点标识、子阶段、进度条、瞬时指标
//   - 非 TTY：按“节点 + 子阶段”变化输出整行，避免刷屏
type progressUI struct {
	out     io.Writer
	tty     bool
	lastKey string
	prev    string
	lineLen int
}

func newProgressUI(out io.Writer, tty bool) *progressUI {
	return &progressUI{out: out, tty: tty}
}

const barWidth = 12

func barOf(pct int) string {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	fill := pct * barWidth / 100
	return strings.Repeat("█", fill) + strings.Repeat("░", barWidth-fill)
}

// stageLabel 细分阶段：延迟 / 单线程下载 / 单线程上传 / 多线程下载 / 多线程上传
func stageLabel(ev engine.ProgressEvent) string {
	switch ev.Stage {
	case engine.StageInit:
		return "准备"
	case engine.StagePing:
		return "延迟"
	case engine.StageDownload:
		if strings.Contains(ev.Message, "单线程") {
			return "单线程下载"
		}
		return "多线程下载"
	case engine.StageUpload:
		if strings.Contains(ev.Message, "单线程") {
			return "单线程上传"
		}
		return "多线程上传"
	case engine.StageDone:
		return "完成"
	case engine.StageError:
		return "错误"
	}
	return string(ev.Stage)
}

// metric 当前阶段的即时指标
func metric(ev engine.ProgressEvent) string {
	switch ev.Stage {
	case engine.StagePing:
		if ev.LatencyMS > 0 {
			return fmt.Sprintf("%.1f ms", ev.LatencyMS)
		}
	case engine.StageDownload, engine.StageUpload:
		if ev.RateMbps > 0 {
			return fmt.Sprintf("%.1f Mbps", ev.RateMbps)
		}
	}
	return ""
}

func nodeLabel(ev engine.ProgressEvent) string {
	name := ev.City
	if name == "" {
		name = ev.NodeName
	}
	if name == "" {
		name = ev.City + ev.ISP
	}
	if name == "" {
		return ""
	}
	parts := []string{name}
	if ev.ISP != "" {
		parts = append(parts, ev.ISP)
	}
	if ev.Family != "" {
		parts = append(parts, ev.Family)
	}
	return strings.Join(parts, " · ")
}

// Event 处理一条进度事件
func (p *progressUI) Event(ev engine.ProgressEvent) {
	if ev.Stage == engine.StageDone || ev.Stage == engine.StageError {
		return // 由 NodeDone / Finish 处理
	}
	if ev.Index == 0 && ev.Total == 0 {
		return // 引擎的全局“准备”提示，无节点上下文
	}
	stage := stageLabel(ev)
	line := ""
	if ev.Index > 0 {
		line = fmt.Sprintf("[%d/%d] ", ev.Index, ev.Total)
	}
	if lbl := nodeLabel(ev); lbl != "" {
		line += lbl + "  "
	}
	line += fmt.Sprintf("%s %s %3d%%", stage, barOf(ev.Percent), ev.Percent)
	if m := metric(ev); m != "" {
		line += "  " + m
	}

	if p.tty {
		p.render(line)
		return
	}
	key := fmt.Sprintf("%d|%s", ev.Index, stage)
	if key != p.lastKey {
		p.lastKey = key
		fmt.Fprintln(p.out, strings.TrimRight(line, " "))
	}
}

// render TTY 单行覆盖刷新（内容未变化则跳过）
func (p *progressUI) render(line string) {
	if line == p.prev {
		return
	}
	p.prev = line
	pad := ""
	if n := p.lineLen - len([]rune(line)); n > 0 {
		pad = strings.Repeat(" ", n)
	}
	fmt.Fprintf(p.out, "\r%s%s", line, pad)
	p.lineLen = len([]rune(line))
}

// NodeDone 单个节点完成：TTY 清行后打印结果摘要；非 TTY 也打印一行
func (p *progressUI) NodeDone(res engine.TestResult, idx, total int) {
	name := res.Node.City
	if name == "" {
		name = res.Node.Name
	}
	line := fmt.Sprintf("[%d/%d] %s", idx, total, name)
	if res.Node.ISP != "" {
		line += " · " + res.Node.ISP
	}
	if res.Family != "" {
		line += " · " + res.Family
	}
	if res.Error != "" {
		line += "  × " + res.Error
	} else {
		lat := "-"
		if res.ICMP.AvgMS >= 0 {
			lat = fmt.Sprintf("%.1f ms", res.ICMP.AvgMS)
		}
		line += fmt.Sprintf("  ✓ 延迟 %s", lat)
		if res.SingleDown > 0 || res.SingleUp > 0 {
			line += fmt.Sprintf("  ↓ %.1f ↑ %.1f Mbps（单线程）", res.SingleDown, res.SingleUp)
		}
		if res.MultiDown > 0 || res.MultiUp > 0 {
			line += fmt.Sprintf("  ↓ %.1f ↑ %.1f Mbps（多线程）", res.MultiDown, res.MultiUp)
		}
	}
	if p.tty {
		// 清掉正在刷新的进度行
		fmt.Fprintf(p.out, "\r%s\r", strings.Repeat(" ", p.lineLen))
		p.lineLen = 0
	}
	fmt.Fprintln(p.out, line)
	p.lastKey = ""
}

// Finish 收尾：清掉残留的进度行
func (p *progressUI) Finish() {
	if p.tty && p.lineLen > 0 {
		fmt.Fprintf(p.out, "\r%s\r", strings.Repeat(" ", p.lineLen))
		p.lineLen = 0
	}
}
