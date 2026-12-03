# TaierSpeedtest（OpenTaierSpeed）

全球网测（泰尔测速）Linux 客户端。协议还原自 `com.cnspeedtest.globalspeed` 4.4.8。

纯 Go 单二进制，**双模式**（CLI 终端测速 + Web 单页面服务），静态资源（Bootstrap 5、字体）全部 `//go:embed` 内嵌，**零外部 CDN / 零运行时依赖**，离线内网可用。

## 目录结构

```text
.
├── cmd/                    # 命令行入口（cobra 子命令）
│   ├── root.go             # 根命令（默认执行 serve）
│   ├── serve.go            # Web 服务模式
│   └── cli.go              # 终端测速模式
├── internal/
│   ├── engine/             # 【核心层】测速引擎（与 UI 完全解耦）
│   │   ├── model.go        # NodeInfo / ProgressEvent / TestResult
│   │   ├── nodes.go        # 泰尔节点获取、缓存、筛选
│   │   └── tester.go       # 测速调度（Ping/下载/上传）+ 全局互斥锁
│   ├── cli/                # 【终端表现层】进度条 + 中文对齐表格
│   │   └── renderer.go
│   └── web/                # 【Web 表现层】HTTP + SSE + 内嵌静态资源
│       ├── server.go
│       ├── handler.go
│       └── static/         # 本地 Bootstrap 5.3 + index.html
│           ├── index.html
│           ├── css/bootstrap.min.css
│           └── js/bootstrap.bundle.min.js
├── main.go
├── Dockerfile              # 多阶段极简构建
└── docker-compose.yml
```

## 本地编译

```bash
go build -o speedtest .
```

## CLI 模式

```bash
./speedtest cli                # 自动选择最优节点测速
./speedtest cli --list         # 仅列出可用节点表格
./speedtest cli --node <ID或关键词>   # 指定节点
./speedtest cli --json         # 纯 JSON 输出
```

测速过程实时刷新进度（阶段 / 百分比 / 瞬时速率 / 延迟）；完成后输出支持东亚宽字符对齐的表格（基于 `go-pretty` + `go-runewidth`，中文节点名不会导致竖线错位）。非 TTY（日志重定向）时自动降级为换行输出。

## Web 模式（默认）

```bash
./speedtest                    # 等价于 serve
./speedtest serve --port 8080 --host 0.0.0.0
PORT=9000 ./speedtest serve    # 环境变量 PORT 也可指定
```

浏览器打开 `http://<host>:8080`：

- 控制区：节点下拉框（自动最优 + 按运营商分组）、刷新节点、开始/停止
- 实时状态区：Bootstrap 进度条 + 延迟 / 下载 / 上传指标卡片
- 结果表格区：响应式表格，支持清空记录、一键复制

### API

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/` | 内嵌单页面 |
| GET | `/static/*` | 内嵌 Bootstrap / 静态资源 |
| GET | `/api/nodes` | 节点列表（`?refresh=1` 强制刷新） |
| GET/DELETE | `/api/results` | 结果历史 / 清空 |
| GET | `/api/speedtest/stream?node_id=` | SSE 实时推送 `progress` 事件，完成时 `done` 事件携带完整结果 |

### 并发保护

测速会占满带宽，引擎层用 `sync.Mutex` + 原子运行标志保证**同一时刻只有一个测速任务**：
CLI 冲突时提示「当前有测速任务正在进行」；Web API 冲突时 SSE 推送 `error` 事件（HTTP 层由握手后的 SSE 事件承载语义）。

客户端断开 SSE 连接时，通过 `r.Context().Done()` 自动取消底层测速，锁随即释放。

## Docker

### 构建

镜像由 **GitHub Actions** 自动构建并发布到 GitHub Container Registry (ghcr.io)，无需手动构建：

- 推送到 `main` 分支 → 构建并推送 `ghcr.io/netgauge/opentaierspeed:latest`
- 推送标签（`v1.0.0` 等）→ 额外生成版本标签 `ghcr.io/netgauge/opentaierspeed:v1.0.0`

本地手动构建（可选）：

```bash
docker build -t opentaierspeed:local .
```

多阶段构建：`golang:1.23-alpine` 编译（`CGO_ENABLED=0` + `-ldflags="-s -w"`），`alpine:latest` 运行（含 `ca-certificates`、时区 `Asia/Shanghai`），目标镜像 < 25MB。

### 运行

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

## 说明

- 延迟优先 ICMP Ping，否则 HTTP tcping；同时输出抖动与丢包率
- 仅供个人网络质量测试
