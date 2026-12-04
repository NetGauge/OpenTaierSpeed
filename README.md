# OpenTaierSpeed

基于 Go 语言的国内网络测速工具，对接泰尔测速节点，协议还原自 `com.cnspeedtest.globalspeed` 4.4.8。

纯 Go 单二进制，**CLI + Web 双模式**，Bootstrap 5 等静态资源全部 `//go:embed` 内嵌，**零外部 CDN、零运行时依赖**，离线内网环境可用。

## 特性

- **ICMP Ping 与 TCP Ping 双探测**：每次测速同时给出两种独立结果（平均延迟、抖动、丢包率），ICMP 被墙或禁 ICMP 的环境也能拿到 TCPing 数据
- **单二进制双模式**：默认启动 Web 服务，也可用子命令在终端测速
- **Web 单页面**：SSE 实时推送进度，Bootstrap 5 响应式界面，本地内嵌无 CDN
- **中文终端表格**：go-pretty + go-runewidth，CJK 宽字符精确对齐
- **并发保护**：全局互斥锁，同一时刻仅允许一个测速任务
- **多架构镜像**：GitHub Actions 自动构建 linux/amd64 + arm64，发布到 GHCR

## 目录结构

```text
.
├── cmd/                    # cobra 子命令入口
│   ├── root.go             # 根命令（默认执行 serve）
│   ├── serve.go            # Web 服务模式
│   └── cli.go              # 终端测速模式
├── internal/
│   ├── engine/             # 测速引擎（与 UI 完全解耦）
│   │   ├── model.go        # NodeInfo / ProgressEvent / TestResult / LatencyStat
│   │   ├── nodes.go        # 泰尔节点获取、缓存、筛选
│   │   └── tester.go       # 测速调度（ICMP+TCP 双 Ping / 下载 / 上传）+ 全局互斥锁
│   ├── cli/                # 终端表现层：进度刷新 + 中文对齐表格
│   │   └── renderer.go
│   └── web/                # Web 表现层：HTTP + SSE + 内嵌静态资源
│       ├── server.go
│       ├── handler.go
│       └── static/
│           ├── index.html
│           ├── css/bootstrap.min.css
│           └── js/bootstrap.bundle.min.js
├── main.go
├── Dockerfile
├── docker-compose.yml
└── .github/workflows/      # Go CI + Docker 镜像发布
```

## 本地编译

需要 Go >= 1.26（`go.mod` 要求）：

```bash
go build -o speedtest .
```

## CLI 模式

```bash
./speedtest cli                # 交互分步菜单（TTY）
./speedtest cli --list         # 仅列出可用节点表格
./speedtest cli --node <ID或关键词>   # 指定节点，直接多线程测速
./speedtest cli --json         # 纯 JSON 输出
```

分步交互流程（每一屏都支持 **Esc 返回上一屏 · Ctrl+C 退出**）：

```
第一屏  1) 自动选择最优节点开始 IPv4 多线程测试
        2) 北京/上海/广州 × 电信/联通/移动 × IPv4+IPv6 × 多线程
        3) 手动选择城市
              → 第二屏 选择运营商（可多选）
              → 第三屏 选择网络类型（IPv4 / IPv6 / IPv4+IPv6）
              → 第四屏 选择测速模式（单线程 / 多线程 / 对照）
              → 第五屏 城市列表（按地区分组、首都直辖市省会在前，输入编号如 1,3,5-8）
```

测速进度（TTY 下单行原地刷新，非 TTY 每个子阶段一行）：

```
[1/3] 北京 · 电信 · IPv4  单线程下载 ██████░░░░░░  47%  938.4 Mbps
[1/3] 北京 · 电信 · IPv4  ✓ 延迟 21.1 ms  ↓ 940.4 ↑ 343.9 Mbps（单线程）
```

子阶段细分：延迟 → 单线程下载 → 单线程上传 → 多线程下载 → 多线程上传。
完成后按所选模式输出表格（单线程 / 多线程 / 对照四列），表头不带单位、数值形如 `21.1 ms` / `938.40 Mbps`，不可用数据以 `-` 显示。

## Web 模式（默认）

```bash
./speedtest                    # 等价于 serve
./speedtest serve --port 8080 --host 0.0.0.0
PORT=9000 ./speedtest serve    # 环境变量 PORT 也可指定
```

浏览器打开 `http://<host>:8080`：

- **城市排序**：统一由后端计算（大区 → 首都/直辖市/省会/其他 → 城市拼音），CLI 与 Web 完全一致；Web 端重点城市加粗，CLI 端高亮
- **控制区**：运营商（电信/联通/移动）、网络（IPv4/IPv6）、**测速模式（单线程 / 多线程，可多选；两者都选即对照）**、城市（按地区分组、首都直辖市省会在前、按拼音排序，支持整组选/取消、地区快速跳转）、刷新节点、北上广一键快速开始、开始/停止
- 结果表按所选模式**动态出列**：单线程模式出「单线程下载/上传」，多线程模式出「多线程下载/上传」，对照模式四列全出
- **实时状态区**：Bootstrap 进度条 + 延迟 / 下载 / 上传指标卡片
- **结果表格区**：响应式表格（ICMP / TCPing 双延迟列），支持清空记录、一键复制

### API

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/` | 内嵌单页面 |
| GET | `/static/*` | 内嵌 Bootstrap / 静态资源 |
| GET | `/api/nodes` | 节点列表（`?refresh=1` 强制刷新） |
| GET/DELETE | `/api/results` | 结果历史 / 清空 |
| GET | `/api/speedtest/stream?node_keys=省\|市\|运营商&families=4,6&mode=multi` | SSE 实时推送 `progress` 事件；`node_result` 逐节点推送；完成时 `done` 携带完整结果。`mode` 取 `single`/`multi`/`both` |

### 并发保护

测速会占满带宽，引擎层用 `sync.Mutex` + 原子运行标志保证**同一时刻只有一个测速任务**：
CLI 冲突时提示「当前有测速任务正在进行」；Web API 冲突时 SSE 推送 `error` 事件。

客户端断开 SSE 连接时，通过 `r.Context().Done()` 自动取消底层测速，锁随即释放。

## Docker

镜像由 **GitHub Actions** 自动构建并发布到 GitHub Container Registry：

- 推送到 `main` 分支 → `ghcr.io/netgauge/opentaierspeed:latest`
- 推送标签（`v1.0.0` 等）→ 额外生成版本标签 `ghcr.io/netgauge/opentaierspeed:v1.0.0`

本地手动构建（可选）：

```bash
docker build -t opentaierspeed:local .
```

多阶段构建：`golang:1.26-alpine` 编译（`CGO_ENABLED=0` + `-ldflags="-s -w"`），`alpine` 运行（含 `ca-certificates`、时区 `Asia/Shanghai`）。

**Web 模式后台运行：**

```bash
docker run -d --name speedtest -p 8080:8080 ghcr.io/netgauge/opentaierspeed:latest
```

或使用 docker-compose：

```bash
docker compose up -d
```

**容器内执行 CLI 测速：**

```bash
docker exec -it speedtest /app/speedtest cli
# 或一次性容器
docker run --rm ghcr.io/netgauge/opentaierspeed:latest cli
```

### IPv6 测速（容器）

Docker 默认 bridge 网络**不带 IPv6**，容器内只有 `::1`，此时页面会提示「本机无 IPv6 出口」并自动禁用 IPv6 选项。两种开启方式：

**方式 A：host 网络（最简单，推荐）**

```bash
docker run -d --name speedtest --network host ghcr.io/netgauge/opentaierspeed:latest
# 访问 http://<宿主机IP>:8080；改端口用 -e PORT=8008
```

> host 网络下 `-p` 映射失效，端口由 `PORT` 环境变量决定。

**方式 B：保留端口映射 + 启用 IPv6 的桥接网络**

```bash
docker network create --ipv6 --subnet=fd00:172:30::/64 speednet
docker run -d --name speedtest --network speednet -p 8008:8080 \
  ghcr.io/netgauge/opentaierspeed:latest
```

Docker 会为该网段自动添加 `ip6tables MASQUERADE` 规则（NAT66），容器即可通过宿主机 IPv6 访问外网。

**校验**

```bash
docker exec speedtest cat /proc/net/if_inet6    # 应看到非 ::1 的地址
curl -s http://127.0.0.1:8008/api/health        # {"ipv6":true,...}
```

> 前提：宿主机本身要有 IPv6 上网能力（`ping6 2400:3200::1` 可通）；宿主机没有 IPv6 时任何容器配置都无效。

> 注意：容器内 ICMP Ping 需要 `--cap-add=NET_RAW`（Alpine 镜像默认具备）；若宿主机禁用，会只显示 TCPing 结果，IPv6 侧对应字段显示 `-`。

## 说明

- ICMP 与 TCP Ping 并发独立测量，互为冗余；TCP Ping 取 TCP 三次握手 RTT
- TCP 结果有合理性校验：握手 < 0.2ms（本地代理/TUN 接管）或与 ICMP 偏差 10 倍以上时，
  自动改用「握手 + HTTP 首字节」的应用层往返；仍不合理则显示 `-`，绝不显示 0
- 仅供个人网络质量测试
