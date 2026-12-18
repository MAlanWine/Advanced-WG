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
	"advancedwg/internal/i18n"
)

// ProtocolVersion is the API protocol version.
const ProtocolVersion = 1

// RegisterRequest is sent by a client to register / fetch its config.
// Only the client's public key is sent; its private key never leaves the client.
type RegisterRequest struct {
	Token     string `json:"token"`
	Name      string `json:"name"`
	PublicKey string `json:"public_key"`
	Version   string `json:"version"`
}

type errorResponse struct {
	Error string `json:"error"`
}

// ErrUnauthorized means the access token was wrong.
var ErrUnauthorized = errors.New("unauthorized")

// BadRequestError is a malformed request.
type BadRequestError struct{ Msg string }

func (e *BadRequestError) Error() string { return e.Msg }

// Handler is implemented by the runtime engine: verify token, allocate IP, record peer.
type Handler interface {
	Register(req RegisterRequest, remoteIP string) (*config.ReceivedConfig, error)
}

// Server is the HTTPS config-distribution service.
type Server struct {
	srv  *http.Server
	lim  *limiter
	logf func(string, ...any)
}

// Start serves HTTPS on 0.0.0.0:port.
func Start(port int, certPEM, keyPEM string, h Handler, logf func(string, ...any)) (*Server, error) {
	cert, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		return nil, fmt.Errorf(i18n.T("failed to load TLS certificate: %w", "加载 TLS 证书失败: %w"), err)
	}
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return nil, fmt.Errorf(i18n.T("cannot listen on service port %d: %w", "监听服务端口 %d 失败: %w"), port, err)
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

// Close shuts the service down.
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
		writeJSON(w, http.StatusTooManyRequests, errorResponse{"too many failed attempts, try again later"})
		return
	}
	var req RegisterRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{"malformed request"})
		return
	}
	cfg, err := h.Register(req, ip)
	var bad *BadRequestError
	switch {
	case errors.Is(err, ErrUnauthorized):
		s.lim.fail(ip)
		s.logf(i18n.T("authentication failed for request from %s", "来自 %s 的请求鉴权失败"), ip)
		time.Sleep(500 * time.Millisecond)
		writeJSON(w, http.StatusUnauthorized, errorResponse{"invalid access token"})
		return
	case errors.As(err, &bad):
		writeJSON(w, http.StatusBadRequest, errorResponse{err.Error()})
		return
	case err != nil:
		s.logf(i18n.T("registration from %s failed: %v", "处理来自 %s 的注册失败: %v"), ip, err)
		writeJSON(w, http.StatusInternalServerError, errorResponse{err.Error()})
		return
	}
	s.lim.reset(ip)
	s.logf(i18n.T("client %q (%s) fetched its config, address %s", "客户端 %q (%s) 已获取配置，地址 %s"), req.Name, ip, cfg.Address)
	writeJSON(w, http.StatusOK, cfg)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// limiter: 5 failures within 1 minute blocks the source IP for 5 minutes.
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
	if len(l.m) > 10000 { // bound memory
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
