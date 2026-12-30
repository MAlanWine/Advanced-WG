package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"time"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
)

// errorBody is the JSON body of every error response.
type errorBody struct {
	Error string   `json:"error"`
	Code  ctl.Code `json:"code"`
}

func statusFor(c ctl.Code) int {
	switch c {
	case ctl.CodeUsage:
		return http.StatusBadRequest
	case ctl.CodeNotFound:
		return http.StatusNotFound
	case ctl.CodeAuth:
		return http.StatusUnauthorized
	case ctl.CodePermission:
		return http.StatusForbidden
	case ctl.CodeConflict:
		return http.StatusConflict
	case ctl.CodeNotRunning:
		return http.StatusServiceUnavailable
	case ctl.CodeNetwork:
		return http.StatusBadGateway
	}
	return http.StatusInternalServerError
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, err error) {
	c := ctl.CodeOf(err)
	writeJSON(w, statusFor(c), errorBody{Error: err.Error(), Code: c})
}

func decode(r *http.Request, v any) error {
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(v); err != nil && !errors.Is(err, io.EOF) {
		return ctl.Errorf(ctl.CodeUsage, "malformed request body: %v", err)
	}
	return nil
}

// Server serves a Controller on a listener.
type Server struct {
	c   ctl.Controller
	srv *http.Server
	// privileged checks callers of routes that run programs as root/SYSTEM
	// (upgrade) or choose them (settings, apply); default RequirePrivileged.
	privileged func(*http.Request) error
}

// SetPrivilegedCheck replaces the caller check of privileged routes (tests;
// nil restores the default).
func (s *Server) SetPrivilegedCheck(fn func(*http.Request) error) {
	if fn == nil {
		fn = RequirePrivileged
	}
	s.privileged = fn
}

// NewServer builds the HTTP handler for c.
func NewServer(c ctl.Controller) *Server {
	s := &Server{c: c, privileged: RequirePrivileged}
	mux := http.NewServeMux()
	h := func(pattern string, fn func(r *http.Request) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			v, err := fn(r)
			if err != nil {
				writeErr(w, err)
				return
			}
			if v == nil {
				v = map[string]any{}
			}
			writeJSON(w, http.StatusOK, v)
		})
	}
	ref := func(r *http.Request) string { return r.PathValue("ref") }
	// callerCtx is for routes that anyone allowed to connect may use, but
	// that can also set the paths of programs the service runs: the engine
	// refuses to change those for a caller who is not privileged.
	callerCtx := func(r *http.Request) context.Context {
		return ctl.WithRestriction(r.Context(), s.privileged(r))
	}

	h("GET /v1/info", func(r *http.Request) (any, error) { return c.Info(r.Context()) })
	h("GET /v1/instances", func(r *http.Request) (any, error) {
		v, err := c.Instances(r.Context())
		if v == nil {
			v = []ctl.InstanceView{}
		}
		return v, err
	})
	h("GET /v1/instances/{ref}", func(r *http.Request) (any, error) { return c.Instance(r.Context(), ref(r)) })
	h("DELETE /v1/instances/{ref}", func(r *http.Request) (any, error) { return nil, c.DeleteInstance(r.Context(), ref(r)) })
	h("POST /v1/servers", func(r *http.Request) (any, error) {
		var o ctl.ServerOptions
		if err := decode(r, &o); err != nil {
			return nil, err
		}
		return c.CreateServer(r.Context(), o)
	})
	h("PATCH /v1/servers/{ref}", func(r *http.Request) (any, error) {
		var o ctl.ServerOptions
		if err := decode(r, &o); err != nil {
			return nil, err
		}
		return c.UpdateServer(r.Context(), ref(r), o)
	})
	h("POST /v1/clients", func(r *http.Request) (any, error) {
		var o ctl.ClientOptions
		if err := decode(r, &o); err != nil {
			return nil, err
		}
		return c.CreateClient(r.Context(), o)
	})
	h("PATCH /v1/clients/{ref}", func(r *http.Request) (any, error) {
		var o ctl.ClientOptions
		if err := decode(r, &o); err != nil {
			return nil, err
		}
		return c.UpdateClient(r.Context(), ref(r), o)
	})
	h("POST /v1/instances/{ref}/{action}", func(r *http.Request) (any, error) {
		ctx := r.Context()
		switch r.PathValue("action") {
		case "start":
			return nil, c.Start(ctx, ref(r))
		case "stop":
			return nil, c.Stop(ctx, ref(r))
		case "restart":
			return nil, c.Restart(ctx, ref(r))
		case "wait":
			return c.WaitSynced(ctx, ref(r))
		case "fetch":
			var o ctl.FetchOptions
			if err := decode(r, &o); err != nil {
				return nil, err
			}
			return c.FetchClientConfig(ctx, ref(r), o)
		case "token":
			tok, err := c.RegenerateToken(ctx, ref(r))
			return map[string]string{"token": tok}, err
		case "autostart":
			var b struct {
				On bool `json:"on"`
			}
			if err := decode(r, &b); err != nil {
				return nil, err
			}
			return c.SetAutoStart(ctx, ref(r), b.On)
		}
		return nil, ctl.Errorf(ctl.CodeNotFound, "unknown action %q", r.PathValue("action"))
	})
	h("GET /v1/instances/{ref}/peers", func(r *http.Request) (any, error) { return c.PeerStats(r.Context(), ref(r)) })
	// forwarding check: JSON null when it does not apply
	h("GET /v1/instances/{ref}/forwarding", func(r *http.Request) (any, error) {
		fc, err := c.ForwardCheck(r.Context(), ref(r), r.URL.Query().Get("refresh") == "1")
		if err != nil || fc == nil {
			return json.RawMessage("null"), err
		}
		return fc, nil
	})
	h("DELETE /v1/instances/{ref}/peers", func(r *http.Request) (any, error) {
		return c.RemovePeer(r.Context(), ref(r), r.URL.Query().Get("peer"))
	})
	mux.HandleFunc("GET /v1/instances/{ref}/logs", func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.URL.Query().Get("lines"))
		if r.URL.Query().Get("follow") != "1" {
			lines, err := c.Logs(r.Context(), ref(r), n)
			if err != nil {
				writeErr(w, err)
				return
			}
			if lines == nil {
				lines = []string{}
			}
			writeJSON(w, http.StatusOK, map[string]any{"lines": lines})
			return
		}
		// streaming: NDJSON, one {"line": ...} per log line
		if _, err := c.Instance(r.Context(), ref(r)); err != nil {
			writeErr(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		if fl != nil {
			fl.Flush()
		}
		enc := json.NewEncoder(w)
		ctx := r.Context()
		lines := make(chan string, 256)
		go func() {
			err := c.FollowLogs(ctx, ref(r), n, func(l string) {
				select {
				case lines <- l:
				case <-ctx.Done():
				}
			})
			if err != nil {
				select {
				case lines <- "\x00" + err.Error():
				case <-ctx.Done():
				}
			}
		}()
		keep := time.NewTicker(15 * time.Second)
		defer keep.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case l := <-lines:
				var err error
				if len(l) > 0 && l[0] == 0 {
					err = enc.Encode(map[string]string{"error": l[1:]})
				} else {
					err = enc.Encode(map[string]string{"line": l})
				}
				if err != nil {
					return
				}
			case <-keep.C:
				if _, err := io.WriteString(w, "{}\n"); err != nil {
					return
				}
			}
			if fl != nil {
				fl.Flush()
			}
		}
	})
	h("GET /v1/nodes", func(r *http.Request) (any, error) {
		v, err := c.Nodes(r.Context())
		if v == nil {
			v = []*config.Node{}
		}
		return v, err
	})
	h("GET /v1/nodes/{ref}", func(r *http.Request) (any, error) { return c.Node(r.Context(), ref(r)) })
	h("PUT /v1/nodes", func(r *http.Request) (any, error) {
		var n config.Node
		if err := decode(r, &n); err != nil {
			return nil, err
		}
		return c.SaveNode(r.Context(), &n)
	})
	h("POST /v1/nodes/import", func(r *http.Request) (any, error) {
		var b struct {
			Text string `json:"text"`
		}
		if err := decode(r, &b); err != nil {
			return nil, err
		}
		return c.ImportNodes(r.Context(), b.Text)
	})
	h("DELETE /v1/nodes/{ref}", func(r *http.Request) (any, error) { return nil, c.DeleteNode(r.Context(), ref(r)) })
	h("GET /v1/inbounds", func(r *http.Request) (any, error) {
		v, err := c.Inbounds(r.Context())
		if v == nil {
			v = []*config.InboundProfile{}
		}
		return v, err
	})
	h("GET /v1/inbounds/{ref}", func(r *http.Request) (any, error) { return c.Inbound(r.Context(), ref(r)) })
	h("PUT /v1/inbounds", func(r *http.Request) (any, error) {
		var p config.InboundProfile
		if err := decode(r, &p); err != nil {
			return nil, err
		}
		return c.SaveInbound(r.Context(), &p)
	})
	h("DELETE /v1/inbounds/{ref}", func(r *http.Request) (any, error) { return nil, c.DeleteInbound(r.Context(), ref(r)) })
	h("GET /v1/settings", func(r *http.Request) (any, error) { return c.Settings(r.Context()) })
	h("PATCH /v1/settings", func(r *http.Request) (any, error) {
		var o ctl.SettingsOptions
		if err := decode(r, &o); err != nil {
			return nil, err
		}
		return c.UpdateSettings(callerCtx(r), o)
	})
	h("POST /v1/apply", func(r *http.Request) (any, error) {
		var b applyBody
		if err := decode(r, &b); err != nil {
			return nil, err
		}
		if b.Network == nil {
			b.Network = &ctl.Network{}
		}
		return c.Apply(callerCtx(r), b.Network, b.Options)
	})
	h("GET /v1/export", func(r *http.Request) (any, error) {
		return c.Export(r.Context(), r.URL.Query().Get("secrets") == "1")
	})
	h("POST /v1/upgrade", func(r *http.Request) (any, error) {
		// the service runs the new binary as root/SYSTEM: privileged callers
		// only, whatever the endpoint ACL allows
		if err := s.privileged(r); err != nil {
			return nil, err
		}
		var req ctl.UpgradeRequest
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return c.Upgrade(r.Context(), req)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, ctl.Errorf(ctl.CodeNotFound, "no such endpoint: %s %s", r.Method, r.URL.Path))
	})
	s.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second, ErrorLog: log.New(io.Discard, "", 0),
		ConnContext: connContext}
	return s
}

type applyBody struct {
	Network *ctl.Network     `json:"network"`
	Options ctl.ApplyOptions `json:"options"`
}

// Handler returns the HTTP handler (tests).
func (s *Server) Handler() http.Handler { return s.srv.Handler }

// Serve serves on l until Close.
func (s *Server) Serve(l net.Listener) error {
	err := s.srv.Serve(l)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Close stops the server.
func (s *Server) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := s.srv.Shutdown(ctx)
	if errors.Is(err, context.DeadlineExceeded) {
		return s.srv.Close() // log streams never become idle
	}
	return err
}
