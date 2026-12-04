package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"taierspeedtest/internal/engine"
)

var (
	errBack = errors.New("back")
	errExit = errors.New("exit")
)

// input 终端输入：TTY 下进入原始模式以便捕获 Esc / Ctrl+C 单键
type input struct {
	in      *bufio.Reader
	out     io.Writer
	restore func()
}

func newInput(out io.Writer) *input {
	i := &input{in: bufio.NewReader(os.Stdin), out: out, restore: func() {}}
	if restore, ok := makeCbreak(int(os.Stdin.Fd())); ok {
		i.restore = restore
	}
	return i
}

// makeCbreak 进入 cbreak 模式：关闭行缓冲与回显，但保留输出处理（OPOST/ONLCR），
// 这样 fmt.Println 的 "\n" 仍会正确回车换行，不会出现整屏阶梯状错位。
func makeCbreak(fd int) (func(), bool) {
	if !isTerminalFD(fd) {
		return nil, false
	}
	old, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return nil, false
	}
	cur := *old
	cur.Lflag &^= unix.ICANON | unix.ECHO
	cur.Cc[unix.VMIN] = 1
	cur.Cc[unix.VTIME] = 0
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &cur); err != nil {
		return nil, false
	}
	return func() { _ = unix.IoctlSetTermios(fd, unix.TCSETS, old) }, true
}

func isTerminalFD(fd int) bool {
	_, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	return err == nil
}

// Close 恢复终端模式（测速开始前调用）
func (i *input) Close() {
	i.restore()
	i.restore = func() {}
}

// readLine 读取一行；Esc → errBack，Ctrl+C → errExit
func (i *input) readLine() (string, error) {
	var buf []rune
	for {
		b, err := i.in.ReadByte()
		if err != nil {
			if errors.Is(err, io.EOF) {
				if len(buf) > 0 {
					fmt.Fprintln(i.out)
					return strings.TrimSpace(string(buf)), nil
				}
				return "", errExit
			}
			return "", err
		}
		switch b {
		case 0x1b: // Esc
			fmt.Fprintln(i.out)
			return "", errBack
		case 0x03: // Ctrl+C
			fmt.Fprintln(i.out)
			return "", errExit
		case '\r', '\n':
			fmt.Fprintln(i.out)
			return strings.TrimSpace(string(buf)), nil
		case 0x7f, 0x08:
			if len(buf) > 0 {
				buf = buf[:len(buf)-1]
				fmt.Fprint(i.out, "\b \b")
			}
		default:
			if b >= 0x20 {
				buf = append(buf, rune(b))
				fmt.Fprintf(i.out, "%c", b)
			}
		}
	}
}

const hintBack = "  Esc 返回上一屏 · Ctrl+C 退出"

// ---------- 各屏 ----------

func (i *input) screenMain() (string, error) {
	for {
		fmt.Println()
		fmt.Println("  OpenTaierSpeed 终端测速")
		fmt.Println()
		fmt.Println("  1) 自动选择最优节点开始 IPv4 多线程测试")
		fmt.Println("  2) 北京/上海/广州 × 电信/联通/移动 × IPv4+IPv6 × 多线程")
		fmt.Println("  3) 手动选择城市")
		fmt.Println()
		fmt.Println(hintBack)
		fmt.Print("  请选择 [1/2/3]: ")
		line, err := i.readLine()
		if err != nil {
			return "", err
		}
		switch line {
		case "1", "2", "3":
			return line, nil
		case "":
			return "1", nil
		default:
			fmt.Printf("  [!] 无效选择: %s\n", line)
		}
	}
}

func (i *input) screenISPs() ([]string, error) {
	for {
		fmt.Println()
		fmt.Println("  选择运营商（可多选，如 1,3；回车=全部）")
		fmt.Println("    1) 电信")
		fmt.Println("    2) 联通")
		fmt.Println("    3) 移动")
		fmt.Println()
		fmt.Println(hintBack)
		fmt.Print("  请选择: ")
		line, err := i.readLine()
		if err != nil {
			return nil, err
		}
		if line == "" {
			return []string{engine.ISPTelecom, engine.ISPUnicom, engine.ISPMobile}, nil
		}
		nums, err := parseNums(line, 3)
		if err != nil {
			fmt.Printf("  [!] %v\n", err)
			continue
		}
		all := []string{engine.ISPTelecom, engine.ISPUnicom, engine.ISPMobile}
		var out []string
		for _, n := range nums {
			out = append(out, all[n-1])
		}
		if len(out) == 0 {
			fmt.Println("  [!] 至少选择一项")
			continue
		}
		return out, nil
	}
}

// screenFamilies 返回需要测试的地址族（"4"/"6"）
func (i *input) screenFamilies() ([]string, error) {
	for {
		fmt.Println()
		fmt.Println("  选择网络类型")
		fmt.Println("    1) IPv4")
		fmt.Println("    2) IPv6")
		fmt.Println("    3) IPv4 + IPv6")
		fmt.Println()
		fmt.Println(hintBack)
		fmt.Print("  请选择 [1/2/3]: ")
		line, err := i.readLine()
		if err != nil {
			return nil, err
		}
		switch line {
		case "", "3":
			return []string{"4", "6"}, nil
		case "1":
			return []string{"4"}, nil
		case "2":
			return []string{"6"}, nil
		default:
			fmt.Printf("  [!] 无效选择: %s\n", line)
		}
	}
}

func (i *input) screenMode() (engine.Mode, error) {
	for {
		fmt.Println()
		fmt.Println("  选择测速模式")
		fmt.Println("    1) 单线程")
		fmt.Println("    2) 多线程")
		fmt.Println("    3) 单线程 + 多线程（对照）")
		fmt.Println()
		fmt.Println(hintBack)
		fmt.Print("  请选择 [1/2/3]: ")
		line, err := i.readLine()
		if err != nil {
			return "", err
		}
		switch line {
		case "", "2":
			return engine.ModeMulti, nil
		case "1":
			return engine.ModeSingle, nil
		case "3":
			return engine.ModeAll, nil
		default:
			fmt.Printf("  [!] 无效选择: %s\n", line)
		}
	}
}

// cityEntry 城市条目（派生字段全部来自引擎，保证与 Web 一致）
type cityEntry struct {
	Key       string // 省|市
	Prov      string
	City      string
	Short     string // 精简城市名
	Tier      int
	Region    string
	RegionIdx int
	Pinyin    string
	ISPs      map[string]bool
	Count     int
}

// screenCities 展示按地区分组的城市编号列表，返回所选城市 Key
func (i *input) screenCities(cities []cityEntry, colorize bool) ([]string, error) {
	byRegion := map[string][]cityEntry{}
	var order []string
	seenRegion := map[string]bool{}
	for _, c := range cities {
		reg := c.Region
		if !seenRegion[reg] {
			seenRegion[reg] = true
			order = append(order, reg)
		}
		byRegion[reg] = append(byRegion[reg], c)
	}
	sort.Slice(order, func(a, b int) bool {
		return regionIndex(order[a]) < regionIndex(order[b])
	})

	idx := map[string]int{}
	n := 0
	fmt.Println()
	fmt.Println("  城市列表（加粗=首都/直辖市/省会）")
	for _, reg := range order {
		arr := byRegion[reg]
		sort.SliceStable(arr, func(a, b int) bool {
			if arr[a].Tier != arr[b].Tier {
				return arr[a].Tier < arr[b].Tier
			}
			if arr[a].Pinyin != arr[b].Pinyin {
				return arr[a].Pinyin < arr[b].Pinyin
			}
			return arr[a].Short < arr[b].Short
		})
		fmt.Printf("\n  【%s】\n", reg)
		for _, c := range arr {
			n++
			idx[c.Key] = n
			txt := padDisplay(truncateDisplay(c.Short, 8), 9)
			if colorize && c.Tier <= engine.TierProvincial {
				txt = "\033[1;96m" + txt + "\033[0m"
			}
			fmt.Printf("  %3d) %s", n, txt)
			if n%5 == 0 {
				fmt.Println()
			}
		}
		fmt.Println()
	}

	for {
		fmt.Println()
		fmt.Println("  全量节点列表（输入编号，多个用空格或逗号分隔，如 1,3,5-8；Esc返回）")
		fmt.Print("  请输入编号: ")
		line, err := i.readLine()
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(line) == "" {
			fmt.Println("  [!] 未选择任何城市")
			continue
		}
		nums, err := parseNums(line, n)
		if err != nil {
			fmt.Printf("  [!] %v\n", err)
			continue
		}
		byNum := map[int]string{}
		for k, v := range idx {
			byNum[v] = k
		}
		var keys []string
		seen := map[string]bool{}
		for _, num := range nums {
			k := byNum[num]
			if k != "" && !seen[k] {
				seen[k] = true
				keys = append(keys, k)
			}
		}
		if len(keys) == 0 {
			fmt.Println("  [!] 未选择任何城市")
			continue
		}
		return keys, nil
	}
}

// displayWidth 计算终端显示宽度（CJK 记 2 列）
func displayWidth(s string) int {
	w := 0
	for _, r := range s {
		if r >= 0x2E80 {
			w += 2
		} else {
			w++
		}
	}
	return w
}

// padDisplay 按显示宽度左对齐补空格
func padDisplay(s string, width int) string {
	pad := width - displayWidth(s)
	if pad < 0 {
		pad = 0
	}
	return s + strings.Repeat(" ", pad)
}

// truncateDisplay 按终端显示宽度截断
func truncateDisplay(s string, width int) string {
	if displayWidth(s) <= width {
		return s
	}
	var b strings.Builder
	w := 0
	for _, r := range s {
		rw := 1
		if r >= 0x2E80 {
			rw = 2
		}
		if w+rw > width {
			break
		}
		b.WriteRune(r)
		w += rw
	}
	return b.String()
}

func regionIndex(reg string) int {
	for i, r := range engine.RegionOrder() {
		if r == reg {
			return i
		}
	}
	return 99
}

// ---------- 主流程 ----------

// InteractiveMenu CLI 分步交互
func InteractiveMenu(ctx context.Context, eng engine.Engine) error {
	r := NewRenderer()
	in := newInput(r.Out)
	defer in.Close()

	for {
		choice, err := in.screenMain()
		if err != nil {
			return doneOrErr(err)
		}

		switch choice {
		case "1": // 自动最优节点 + IPv4 + 多线程
			fmt.Println("\n  正在测速（自动最优节点 · IPv4 · 多线程）…")
			in.Close()
			return execute(ctx, eng, r, nil, nil, []string{"4"}, engine.ModeMulti)
		case "2": // 北上广三网 × 双栈 × 多线程
			fmt.Println("\n  正在测速（北上广三网 · IPv4+IPv6 · 多线程）…")
			in.Close()
			return execute(ctx, eng, r, nil, bsgKeys(), []string{"4", "6"}, engine.ModeMulti)
		case "3":
			err := manualFlow(ctx, eng, r, in)
			if err == nil {
				return nil
			}
			if errors.Is(err, errBack) {
				continue // 返回主菜单
			}
			return doneOrErr(err)
		}
	}
}

func manualFlow(ctx context.Context, eng engine.Engine, r *Renderer, in *input) error {
	var isps []string
	var fams []string
	var mode engine.Mode
	stage := 0

	for {
		switch stage {
		case 0:
			v, err := in.screenISPs()
			if err != nil {
				return err // errBack → 回主菜单；errExit → 退出
			}
			isps = v
			stage = 1
		case 1:
			v, err := in.screenFamilies()
			if err != nil {
				if errors.Is(err, errBack) {
					stage = 0
					continue
				}
				return doneOrErr(err)
			}
			fams = v
			stage = 2
		case 2:
			v, err := in.screenMode()
			if err != nil {
				if errors.Is(err, errBack) {
					stage = 1
					continue
				}
				return doneOrErr(err)
			}
			mode = v
			stage = 3
		case 3:
			cities, err := loadCities(ctx, eng, fams)
			if err != nil {
				return err
			}
			keys, err := in.screenCities(cities, r.IsTTY)
			if err != nil {
				if errors.Is(err, errBack) {
					stage = 2
					continue
				}
				return doneOrErr(err)
			}
			in.Close()
			fmt.Println()
			fmt.Printf("  开始测速：%d 个城市 × %d 个运营商 × %d 种网络 · 模式 %s\n",
				len(keys), len(isps), len(fams), modeLabel(mode))
			return execute(ctx, eng, r, isps, keys, fams, mode)
		}
	}
}

func doneOrErr(err error) error {
	if errors.Is(err, errExit) || errors.Is(err, errBack) {
		fmt.Println("\n  已退出")
		return nil
	}
	return err
}

// execute 依次对每个地址族执行测速，最后合并输出表格
func execute(ctx context.Context, eng engine.Engine, r *Renderer, isps, cityKeys, fams []string, mode engine.Mode) error {
	// 全局节点总数（IPv4/IPv6 分别计数）
	perFam := len(cityKeys)
	if cityKeys == nil {
		perFam = 1
	}
	total := perFam * len(fams)
	done := 0
	ui := newProgressUI(r.Out, r.IsTTY)
	defer ui.Finish()

	var all []engine.TestResult
	for _, fam := range fams {
		ipv6 := fam == "6"
		var keys []string
		if cityKeys != nil {
			keys = expandKeys(cityKeys, isps)
		}
		res, err := eng.RunTestFamily(ctx, keys, ipv6, mode, func(ev engine.ProgressEvent) {
			ev.Index, ev.Total = done+1, total
			ui.Event(ev)
		}, func(nr engine.TestResult) {
			done++
			ui.NodeDone(nr, done, total)
		})
		if err != nil {
			if errors.Is(err, context.Canceled) {
				fmt.Println("\n  已中断测速")
				if len(all) > 0 {
					break
				}
				return nil
			}
			if errors.Is(err, engine.ErrBusy) {
				return fmt.Errorf("当前有测速任务正在进行")
			}
			if errors.Is(err, engine.ErrNoIPv6) {
				fmt.Println("  [!] 本机无 IPv6 出口，IPv6 结果以 - 显示")
				all = append(all, res...)
				continue
			}
			return err
		}
		all = append(all, res...)
	}
	ui.Finish()
	if len(all) == 0 {
		return fmt.Errorf("全部节点测速失败")
	}
	fmt.Fprintln(r.Out)
	r.PrintResults(all, mode)
	return nil
}

// expandKeys 城市键（省|市） × 运营商 → 引擎稳定键（省|市|运营商）
func expandKeys(cityKeys, isps []string) []string {
	var out []string
	for _, ck := range cityKeys {
		for _, isp := range isps {
			out = append(out, ck+"|"+isp)
		}
	}
	return out
}

// bsgKeys 北上广 × 三网的稳定键
func bsgKeys() []string {
	var out []string
	for _, rc := range [][2]string{{"北京", "北京"}, {"上海", "上海"}, {"广东", "广州"}} {
		for _, isp := range []string{engine.ISPTelecom, engine.ISPUnicom, engine.ISPMobile} {
			out = append(out, rc[0]+"|"+rc[1]+"|"+isp)
		}
	}
	return out
}

func modeLabel(m engine.Mode) string {
	switch m {
	case engine.ModeSingle:
		return "单线程"
	case engine.ModeAll:
		return "单线程+多线程"
	default:
		return "多线程"
	}
}

// ---------- 城市数据 ----------

// loadCities 按所选地址族汇总城市（派生字段直接用引擎计算结果）
func loadCities(ctx context.Context, eng engine.Engine, fams []string) ([]cityEntry, error) {
	ipv6 := len(fams) == 1 && fams[0] == "6"
	fmt.Println("\n  正在获取节点列表…")
	nodes, err := eng.Nodes(ctx, false, ipv6)
	if err != nil {
		return nil, err
	}
	seen := map[string]*cityEntry{}
	var out []cityEntry
	for _, n := range nodes {
		city := n.City
		if city == "" {
			city = n.Province
		}
		key := n.Province + "|" + city
		e := seen[key]
		if e == nil {
			e = &cityEntry{
				Key: key, Prov: n.Province, City: city,
				Short: n.CityShort, Tier: n.Tier, Region: n.Region, RegionIdx: n.RegionIdx,
				Pinyin: engine.CityPinyin(city), ISPs: map[string]bool{},
			}
			seen[key] = e
			out = append(out, *e)
		}
		e.ISPs[n.ISP] = true
		e.Count++
	}
	for i := range out {
		if e := seen[out[i].Key]; e != nil {
			out[i] = *e
		}
	}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].RegionIdx != out[b].RegionIdx {
			return out[a].RegionIdx < out[b].RegionIdx
		}
		if out[a].Tier != out[b].Tier {
			return out[a].Tier < out[b].Tier
		}
		if out[a].Pinyin != out[b].Pinyin {
			return out[a].Pinyin < out[b].Pinyin
		}
		return out[a].Short < out[b].Short
	})
	return out, nil
}

// parseNums 解析 "1,3,5-8" / "1 3 5-8" 形式的编号
func parseNums(line string, max int) ([]int, error) {
	fields := strings.FieldsFunc(line, func(r rune) bool {
		return r == ',' || r == '，' || r == ' ' || r == '、' || r == ';' || r == '；'
	})
	var out []int
	for _, f := range fields {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		if strings.Contains(f, "-") {
			parts := strings.SplitN(f, "-", 2)
			a, e1 := strconv.Atoi(strings.TrimSpace(parts[0]))
			b, e2 := strconv.Atoi(strings.TrimSpace(parts[1]))
			if e1 != nil || e2 != nil || a < 1 || b > max || a > b {
				return nil, fmt.Errorf("无效编号范围: %s", f)
			}
			for i := a; i <= b; i++ {
				out = append(out, i)
			}
			continue
		}
		n, err := strconv.Atoi(f)
		if err != nil || n < 1 || n > max {
			return nil, fmt.Errorf("无效编号: %s", f)
		}
		out = append(out, n)
	}
	return out, nil
}
