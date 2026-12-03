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

// ResultHistory 内存结果历史（带锁保护）
type ResultHistory struct {
	mu sync.Mutex
	rows []engine.TestResult
}

func (h *ResultHistory) Add(r engine.TestResult) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.rows = append(h.rows, r)
	if len(h.rows) > 100 {
		h.rows = h.rows[len(h.rows)-100:]
	}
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
	refresh := r.URL.Query().Get("refresh") == "1"
	nodes, err := s.Eng.Nodes(r.Context(), refresh)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"nodes": nodes})
}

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
	nodeID := r.URL.Query().Get("node_id")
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
		res, err := s.Eng.RunTest(r.Context(), nodeID, func(ev engine.ProgressEvent) {
			send("progress", ev)
		})
		if err != nil {
			if errors.Is(err, engine.ErrBusy) {
				send("error", map[string]string{"error": "当前有测速任务正在进行"})
			} else {
				send("error", map[string]string{"error": err.Error()})
			}
		} else {
			s.history.Add(*res)
			send("done", res)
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
