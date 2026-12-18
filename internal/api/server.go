package api

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"advancedwg/internal/config"
)

// ProtocolVersion API 协议版本。
const ProtocolVersion = 1

// RegisterRequest 客户端注册/获取配置请求。客户端只上传公钥，私钥不离开本机。
type RegisterRequest struct {
	Token     string `json:"token"`
	Name      string `json:"name"`
	PublicKey string `json:"public_key"`
	Version   string `json:"version"`
}

type errorResponse struct {
	Error string `json:"error"`
}

// ErrUnauthorized 令牌错误。
var ErrUnauthorized = errors.New("鉴权失败：令牌错误")

// BadRequestError 请求参数错误。
type BadRequestError struct{ Msg string }

func (e *BadRequestError) Error() string { return e.Msg }

// Handler 由运行时引擎实现：校验令牌、分配 IP、登记 peer。
type Handler interface {
	Register(req RegisterRequest, remoteIP string) (*config.ReceivedConfig, error)
}

// Server HTTPS 配置下发服务。
type Server struct {
	srv  *http.Server
	lim  *limiter
	logf func(string, ...any)
}

// Start 在 0.0.0.0:port 上启动 HTTPS 服务。
func Start(port int, certPEM, keyPEM string, h Handler, logf func(string, ...any)) (*Server, error) {
	cert, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		return nil, fmt.Errorf("加载 TLS 证书失败: %w", err)
	}
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return nil, fmt.Errorf("监听服务端口 %d 失败: %w", port, err)
	}
	s := &Server{lim: newLimiter(), logf: logf}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/ping", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"app": config.AppName, "protocol": ProtocolVersion})
	})
	mux.HandleFunc("/v1/register", func(w http.ResponseWriter, r *http.Request) { s.handleRegister(w, r, h) })
	s.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       20 * time.Second,
		WriteTimeout:      20 * time.Second,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	tln := tls.NewListener(ln, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	go func() { _ = s.srv.Serve(tln) }()
	return s, nil
}

// Close 关闭服务。
func (s *Server) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return s.srv.Shutdown(ctx)
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request, h Handler) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, errorResponse{"method not allowed"})
		return
	}
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	if s.lim.blocked(ip) {
		writeJSON(w, http.StatusTooManyRequests, errorResponse{"鉴权失败次数过多，请稍后再试"})
		return
	}
	var req RegisterRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{"请求格式错误"})
		return
	}
	cfg, err := h.Register(req, ip)
	var bad *BadRequestError
	switch {
	case errors.Is(err, ErrUnauthorized):
		s.lim.fail(ip)
		s.logf("来自 %s 的请求鉴权失败", ip)
		time.Sleep(500 * time.Millisecond)
		writeJSON(w, http.StatusUnauthorized, errorResponse{err.Error()})
		return
	case errors.As(err, &bad):
		writeJSON(w, http.StatusBadRequest, errorResponse{err.Error()})
		return
	case err != nil:
		s.logf("处理来自 %s 的注册失败: %v", ip, err)
		writeJSON(w, http.StatusInternalServerError, errorResponse{err.Error()})
		return
	}
	s.lim.reset(ip)
	s.logf("客户端 %q (%s) 已获取配置，地址 %s", req.Name, ip, cfg.Address)
	writeJSON(w, http.StatusOK, cfg)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// limiter 简单的失败次数限制：1 分钟内失败 5 次则封禁 5 分钟。
type limiter struct {
	mu sync.Mutex
	m  map[string]*limEntry
}

type limEntry struct {
	fails int
	first time.Time
	until time.Time
}

func newLimiter() *limiter { return &limiter{m: map[string]*limEntry{}} }

func (l *limiter) blocked(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.m[ip]
	return e != nil && time.Now().Before(e.until)
}

func (l *limiter) fail(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	e := l.m[ip]
	if e == nil || now.Sub(e.first) > time.Minute {
		e = &limEntry{first: now}
		l.m[ip] = e
	}
	e.fails++
	if e.fails >= 5 {
		e.until = now.Add(5 * time.Minute)
	}
	if len(l.m) > 10000 { // 防止内存无限增长
		for k, v := range l.m {
			if now.After(v.until) && now.Sub(v.first) > time.Minute {
				delete(l.m, k)
			}
		}
	}
}

func (l *limiter) reset(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.m, ip)
}
