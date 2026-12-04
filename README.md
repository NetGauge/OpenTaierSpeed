# OpenTaierSpeed

基于 Go 的国内网络测速工具，对接泰尔测速节点（协议还原自 `com.cnspeedtest.globalspeed` 4.4.8）。

单二进制、双模式（Web / CLI），Bootstrap 5 等静态资源全部 `//go:embed` 内嵌，**零外部 CDN、零运行时依赖**，离线内网可用。

## 功能

- **IPv4 / IPv6 双栈测速**：可分别或同时测试，IPv6 是核心能力（容器部署方式见下文）
- **ICMP 与 TCP 双 Ping**：同一节点同时给出 ICMP Ping 与 TCP Ping 的平均延迟、抖动、丢包率
- **单线程 / 多线程 / 对照**：单线程与多线程可任意组合，两者都选即「对照模式」，结果表按模式动态出列
- **多城市批量**：按大区分组选城市，节点按「首都 → 直辖市 → 省会 → 其他 + 拼音」排序，多个节点**顺序轮流**测速（严格禁止并发）
- **Web 单页面**：SSE 实时推送进度，亮/暗主题，响应式表格，一键复制结果
- **CLI 分步交互**：Esc 逐级返回、Ctrl+C 随时退出，进度条实时刷新，结果表 CJK 对齐
- **并发保护**：全局互斥锁，同一时刻只允许一个测速任务

## 界面预览

**Web（亮色）**

![Web 亮色界面](docs/screenshots/web-light.png)

**Web（暗色）**

![Web 暗色界面](docs/screenshots/web-dark.png)

**CLI 交互菜单**

![CLI 交互菜单](docs/screenshots/cli-menu.png)

**CLI 测速结果**

![CLI 测速结果](docs/screenshots/cli-result.png)

---

## 使用教程（Docker）

> 前提：宿主机本身具备 IPv6 上网能力。校验：`ping6 2400:3200::1` 能通。
> IPv6 测速需要容器直接使用宿主机网络栈，因此下面统一用 `--network host`。

### 1. 拉取镜像

```bash
docker pull ghcr.io/netgauge/opentaierspeed:latest
```

### 2. Web 模式（默认）

```bash
docker run -d --name speedtest \
  --network host \
  -e PORT=8080 \
  --restart unless-stopped \
  ghcr.io/netgauge/opentaierspeed:latest
```

浏览器打开 `http://<宿主机IP>:8080`。

- `--network host` 让容器共享宿主机网络栈，IPv4/IPv6 都可用；此时 `-p` 映射无效，端口由 `-e PORT=` 决定
- 换端口只改 `PORT`，例如 `-e PORT=8008`
- 首次启动会在后台拉取全量节点（约 20~60 秒），右上角显示 `IPv4 xxx城xxx节点 / IPv6 xx城xx节点`；每周一 0 点自动刷新，也可点「刷新节点列表」

**页面操作**

1. 选择**运营商**（电信 / 联通 / 移动，可多选）
2. 选择**网络**（IPv4 / IPv6，可多选，两个都选即双栈）
3. 选择**测速模式**（单线程 / 多线程，两个都选即对照）
4. 选择**城市**（按大区分组，首都/直辖市/省会在前并加粗；支持整组选/取消、全选、清空）
5. 点「开始测速」；或点「北上广三网-快速开始」一键测 北京/上海/广州 × 三网 × 双栈 × 多线程

测速中会滚动到实时状态区，显示当前节点（城市 · 运营商 · 网络）与阶段进度；结果表在开始时就铺好所有行，数据单元格先以骨架占位、到达后原位填充。不可用的数据（如该城市没有 IPv6 节点、本机无 IPv6 出口）显示 `-`，不会显示 0。

**校验容器 IPv6 是否可用**

```bash
docker exec speedtest cat /proc/net/if_inet6     # 应看到非 ::1 的地址
curl -s http://127.0.0.1:8080/api/health         # 期望 {"ipv6":true,...}
```

如果 `ipv6=false`，页面会自动提示「本机无 IPv6 出口」，此时只能测 IPv4 —— 这是宿主机没有 IPv6 导致的，容器配置无法绕过。

### 3. CLI 模式

在运行中的容器里执行（推荐，可复用已加载的节点缓存）：

```bash
docker exec -it speedtest /app/speedtest cli
```

或一次性运行：

```bash
docker run --rm -it --network host ghcr.io/netgauge/opentaierspeed:latest cli
```

进入后是分步菜单，每一屏底部都提示 **`Esc 返回上一屏 · Ctrl+C 退出`**：

```
第一屏  1) 自动选择最优节点开始 IPv4 多线程测试
        2) 北京/上海/广州 × 电信/联通/移动 × IPv4+IPv6 × 多线程
        3) 手动选择城市
              → 第二屏 运营商（可多选）
              → 第三屏 网络类型（IPv4 / IPv6 / IPv4+IPv6）
              → 第四屏 测速模式（单线程 / 多线程 / 对照）
              → 第五屏 城市列表（按大区分组，输入编号如 1,3,5-8）
```

测速进度（TTY 下单行原地刷新，重定向到文件时每个子阶段一行）：

```
[1/3] 北京 · 电信 · IPv4  单线程下载 ██████░░░░░░  47%  938.4 Mbps
[1/3] 北京 · 电信 · IPv4  ✓ 延迟 21.1 ms  ↓ 940.4 ↑ 343.9 Mbps（单线程）
```

完成后输出结果表（表头不带单位，数值形如 `21.1 ms` / `938.40 Mbps`，不可用为 `-`）。

非交互用法：

```bash
docker exec speedtest /app/speedtest cli --list          # 仅列出节点
docker exec speedtest /app/speedtest cli --json          # JSON 输出（stdout 纯净）
docker exec speedtest /app/speedtest cli --node 5        # 指定节点直接测
```

> `--json` 时不打印进度，stdout 只输出 JSON，方便脚本消费。

### 4. 更新镜像

```bash
docker pull ghcr.io/netgauge/opentaierspeed:latest
docker rm -f speedtest
# 重新执行第 2 步的 docker run
```

---

## 项目结构

```text
.
├── cmd/                    # cobra 子命令：root / serve（默认）/ cli
├── internal/
│   ├── engine/             # 测速引擎（与界面解耦）
│   │   ├── model.go        # NodeInfo / ProgressEvent / TestResult 等数据结构
│   │   ├── nodes.go        # 节点拉取、缓存、大区/行政级别排序
│   │   ├── pinyin.go       # 城市名精简、行政级别、大区、拼音排序
│   │   ├── pinyin_table.go # 固化拼音表（多音字按地名修正）
│   │   └── tester.go       # ICMP/TCP 双 Ping、下载/上传、并发互斥
│   ├── cli/                # 终端表现层
│   │   ├── renderer.go     # 结果表格 / 节点列表
│   │   ├── progress.go     # 单行刷新进度条
│   │   └── interactive.go  # 分步交互菜单（Esc/Ctrl+C）
│   └── web/                # Web 表现层
│       ├── server.go       # HTTP、SSE、静态资源内嵌、优雅退出
│       ├── handler.go
│       └── static/         # index.html + 本地 Bootstrap 5
├── Dockerfile              # 多阶段构建
├── docker-compose.yml
└── .github/workflows/      # 构建校验 + GHCR 多架构镜像发布
```

### 引擎（internal/engine）

- **节点**：遍历 34 省 × 3 运营商拉取全量节点（含 IPv6），带缓存与后台加载；启动后每周一 0 点自动刷新
- **排序**：大区 → 行政级别（首都 / 直辖市 / 省会 / 其他）→ 城市全拼 → 运营商；结果字段随节点下发（`city_short` / `tier` / `region`）
- **延迟**：ICMP 与 TCP 并发测量；TCP 取三次握手 RTT，若检测到本地代理接管（< 0.2 ms）或与 ICMP 严重背离，自动回退到「握手 + HTTP 首字节」的应用层往返，仍不合理则判为不可用
- **速率**：下载 8 线程 / 上传 4 线程（多线程）、1 线程（单线程），每方向 8 秒，2 秒预热后取采样 Top3 平均
- **并发保护**：`sync.Mutex` + 原子标志，同一时刻只允许一个测速任务；SSE 断开时通过 `context` 取消并释放锁

### Web（internal/web）

- `GET /`：内嵌单页面；`GET /static/*`：本地 Bootstrap 5
- `GET /api/nodes`：节点列表（`?refresh=1` 触发后台刷新，立即返回缓存快照）
- `GET /api/health`：`{"ipv6":true|false}`，前端据此提示 IPv6 可用性
- `GET /api/speedtest/stream?node_keys=省|市|运营商&families=4,6&mode=multi`：SSE 推送 `progress` / `node_result` / `notice` / `done`

### CLI（internal/cli）

分步菜单 + 进度条 + 结果表；TTY 下用 cbreak 模式读取 `Esc` / `Ctrl+C`（保留输出处理，避免换行错位），支持 `--list` / `--json` / `--node` / `--interactive`。

---

## 自行编译

需要 Go >= 1.26（见 `go.mod`）：

```bash
go build -trimpath -ldflags="-s -w" -o speedtest .
./speedtest          # Web 模式
./speedtest cli      # CLI 模式
```

本地构建镜像：

```bash
docker build -t opentaierspeed:local .
docker run -d --name speedtest --network host -e PORT=8080 opentaierspeed:local
```

镜像由 GitHub Actions 自动发布：推送到 `main` → `ghcr.io/netgauge/opentaierspeed:latest`；推送版本标签（形如 `1.0.0`，**不带 v 前缀**）→ 额外生成镜像标签 `ghcr.io/netgauge/opentaierspeed:1.0.0`，同时创建 GitHub Release 并附 Linux amd64/arm64 二进制。

---

## 说明

- 测速会占满带宽，请在空闲时段进行
- 结果只反映当前网络到所选节点的质量，不代表运营商全域水平
- 仅供个人网络质量测试使用
