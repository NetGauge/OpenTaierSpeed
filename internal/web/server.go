package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"taierspeedtest/internal/engine"
)

//go:embed static
var staticFS embed.FS

// version 由构建注入或默认 dev
var version = "dev"

// ResultHistory 内存结果历史（带锁保护）
type ResultHistory struct {
	mu   sync.Mutex
	rows []engine.TestResult
}

// Append 在当前一轮中追加单节点结果
func (h *ResultHistory) Append(r engine.TestResult) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.rows = append(h.rows, r)
}

func (h *ResultHistory) List() []engine.TestResult {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]engine.TestResult, len(h.rows))
	copy(out, h.rows)
	return out
}

func (h *ResultHistory) Clear() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.rows = nil
}

// Server Web 服务
type Server struct {
	Eng     engine.Engine
	history ResultHistory
}

// NewServer 构造
func NewServer(eng engine.Engine) *Server { return &Server{Eng: eng} }

// Handler 注册所有路由
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	// 注意：embed FS 中以 static 为根，StripPrefix 后路径为 css/…，需从 sub FS 提供
	mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.FS(staticSub()))))
	mux.HandleFunc("/api/nodes", s.handleNodes)
	mux.HandleFunc("/api/health", s.handleHealth)
	mux.HandleFunc("/api/results", s.handleResults)
	mux.HandleFunc("/api/speedtest/stream", s.handleStream)
	return mux
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	b, err := staticFS.ReadFile("static/index.html")
	if err != nil {
		http.Error(w, "index missing", http.StatusInternalServerError)
		return
	}
	_, _ = w.Write(b)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) handleNodes(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	// 刷新：触发后台重新拉取，立即返回当前缓存（不阻塞请求）
	if q.Get("refresh") == "1" {
		s.Eng.EnsureLoaded(true)
	}
	v4, v6, ready, loading := s.Eng.Snapshot()
	if !ready && !loading {
		s.Eng.EnsureLoaded(false)
		loading = true
	}
	resp := map[string]any{
		"ready":   ready,
		"loading": loading,
		"ipv4":    v4,
		"ipv6":    v6,
		"count":   len(v4),
		"count6":  len(v6),
	}
	// 兼容旧调用：?ipv6=1 时额外给出 nodes 字段
	if q.Get("ipv6") == "1" {
		resp["nodes"] = v6
	} else {
		resp["nodes"] = v4
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleHealth 运行环境探测（前端据此禁用 IPv6 选项）
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ipv6":    engine.HasIPv6Cached(),
		"version": version,
	})
}

// handleResults 返回**当前一轮**的测速结果（每轮开始时清空，不保存历史）
func (s *Server) handleResults(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"results": s.history.List()})
	case http.MethodDelete:
		s.history.Clear()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleStream SSE 实时推送测速进度；客户端断开时通过 ctx 自动取消底层测速
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	// 多选节点：优先 node_keys=省|市|运营商（跨 IPv4/IPv6 稳定），其次 node_ids
	nodeIDs := []string{}
	if v := r.URL.Query().Get("node_keys"); v != "" {
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				nodeIDs = append(nodeIDs, p)
			}
		}
	}
	if len(nodeIDs) == 0 {
		if v := r.URL.Query().Get("node_ids"); v != "" {
			for _, p := range strings.Split(v, ",") {
				p = strings.TrimSpace(p)
				if p != "" {
					nodeIDs = append(nodeIDs, p)
				}
			}
		}
	}
	// 网络：families=4 / 6 / 4,6（双栈时按顺序两轮）
	// 测速模式：single / multi / both（默认多线程）
	mode := engine.ParseMode(r.URL.Query().Get("mode"))
	var families []string
	for _, f := range strings.Split(r.URL.Query().Get("families"), ",") {
		f = strings.TrimSpace(f)
		if f == "4" || f == "6" {
			families = append(families, f)
		}
	}
	if len(families) == 0 {
		families = []string{"4"}
	}
	// 每轮测速开始时清空上一轮结果（不保存历史）
	s.history.Clear()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	done := make(chan struct{})
	var mu sync.Mutex
	send := func(event string, data any) bool {
		mu.Lock()
		defer mu.Unlock()
		select {
		case <-r.Context().Done():
			return false // 客户端已断开，禁止再写响应
		default:
		}
		b, err := json.Marshal(data)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b); err != nil {
			return false
		}
		fl.Flush()
		return true
	}

	go func() {
		defer func() {
			// 客户端断开引起的响应写入 panic 兜底，避免整个进程崩溃
			_ = recover()
		}()
		var all []engine.TestResult
		var runErr error
		var notice string
		for _, fam := range families {
			ipv6 := fam == "6"
			res, err := s.Eng.RunTestFamily(r.Context(), nodeIDs, ipv6, mode,
				func(ev engine.ProgressEvent) {
					ev.Family = famFamily(ipv6)
					send("progress", ev)
				},
				func(nodeRes engine.TestResult) {
					nodeRes.Family = famFamily(ipv6)
					s.history.Append(nodeRes)
					send("node_result", nodeRes)
				})
			// IPv6 不可用属于“降级”：仍收集横杠占位行，并给出提示
			if errors.Is(err, engine.ErrNoIPv6) {
				notice = err.Error()
			} else if err != nil && !errors.Is(err, engine.ErrBusy) {
				runErr = err
				break
			}
			all = append(all, res...)
		}
		if runErr != nil {
			if errors.Is(runErr, engine.ErrBusy) {
				send("error", map[string]string{"error": "当前有测速任务正在进行"})
			} else {
				send("error", map[string]string{"error": runErr.Error()})
			}
		} else {
			if notice != "" {
				send("notice", map[string]string{"message": notice})
			}
			send("meta", map[string]string{"mode": string(mode)})
			send("done", map[string]any{"results": all})
		}
		close(done)
	}()

	select {
	case <-done:
	case <-r.Context().Done():
	}
}

// Run 启动 HTTP 服务并监听 SIGINT/SIGTERM 优雅退出
func Run(host string, port int) error {
	eng := engine.New()
	// 程序启动即拉取全量节点；每周一 0 点自动刷新
	eng.StartWeeklyRefresh()
	srv := NewServer(eng)
	httpSrv := &http.Server{
		Addr:              fmt.Sprintf("%s:%d", host, port),
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      0, // SSE 长连接需要
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		fmt.Printf("Web 服务已启动: http://%s:%d\n", host, port)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	select {
	case err := <-errCh:
		return err
	case <-sig:
		fmt.Println("\n正在优雅关闭...")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return httpSrv.Shutdown(ctx)
	}
}

func famFamily(ipv6 bool) string {
	if ipv6 {
		return "IPv6"
	}
	return "IPv4"
}

// staticSub 返回以 static 为根的子 FS
func staticSub() fs.FS {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(err)
	}
	return sub
}

// StaticFS 暴露内嵌静态资源（供测试或外部路由）
func StaticFS() fs.FS { return staticSub() }

// TrimPath 清洗静态资源路径
func TrimPath(p string) string { return strings.TrimPrefix(p, "/static/") }

var _ io.Reader = (*strings.Reader)(nil)
