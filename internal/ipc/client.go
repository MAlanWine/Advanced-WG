package ipc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/wg"
)

// Client is the remote ctl.Controller talking to the service.
type Client struct {
	Endpoint string
	hc       *http.Client
}

var _ ctl.Controller = (*Client)(nil)

// NewClient returns a client for endpoint (no connection is made yet).
func NewClient(endpoint string) *Client {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return Dial(ctx, endpoint)
		},
		MaxIdleConns:      4,
		DisableKeepAlives: false,
	}
	return &Client{Endpoint: endpoint, hc: &http.Client{Transport: tr}}
}

// Connect returns a client after checking that the service answers.
func Connect(ctx context.Context, endpoint string) (*Client, error) {
	c := NewClient(endpoint)
	if _, err := c.Info(ctx); err != nil {
		return nil, err
	}
	return c, nil
}

// Close releases idle connections.
func (c *Client) Close() { c.hc.CloseIdleConnections() }

func esc(s string) string { return url.PathEscape(s) }

func (c *Client) req(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	r, err := http.NewRequestWithContext(ctx, method, "http://advanced-wg"+path, rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(r)
	if err != nil {
		if ce := asCtlErr(err); ce != nil {
			return nil, ce
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &ctl.Error{Code: ctl.CodeNotRunning, Err: err, Msg: "connection to the service failed: " + err.Error()}
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		var e errorBody
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if json.Unmarshal(b, &e) != nil || e.Error == "" {
			e = errorBody{Error: fmt.Sprintf("HTTP %d: %s", resp.StatusCode, bytes.TrimSpace(b)), Code: ctl.CodeGeneral}
		}
		if e.Code == "" {
			e.Code = ctl.CodeGeneral
		}
		return nil, &ctl.Error{Code: e.Code, Msg: e.Error}
	}
	return resp, nil
}

func asCtlErr(err error) *ctl.Error {
	var ce *ctl.Error
	if errors.As(err, &ce) {
		return ce
	}
	return nil
}

func (c *Client) call(ctx context.Context, method, path string, body, out any) error {
	resp, err := c.req(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("bad response from service: %w", err)
	}
	return nil
}

// Mode implements ctl.Controller.
func (c *Client) Mode() ctl.Mode { return ctl.ModeService }

// Info implements ctl.Controller.
func (c *Client) Info(ctx context.Context) (*ctl.Info, error) {
	var v ctl.Info
	return &v, c.call(ctx, "GET", "/v1/info", nil, &v)
}

// Instances implements ctl.Controller.
func (c *Client) Instances(ctx context.Context) ([]ctl.InstanceView, error) {
	var v []ctl.InstanceView
	return v, c.call(ctx, "GET", "/v1/instances", nil, &v)
}

// Instance implements ctl.Controller.
func (c *Client) Instance(ctx context.Context, ref string) (*ctl.InstanceView, error) {
	var v ctl.InstanceView
	if err := c.call(ctx, "GET", "/v1/instances/"+esc(ref), nil, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

func (c *Client) view(ctx context.Context, method, path string, body any) (*ctl.InstanceView, error) {
	var v ctl.InstanceView
	if err := c.call(ctx, method, path, body, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

// CreateServer implements ctl.Controller.
func (c *Client) CreateServer(ctx context.Context, o ctl.ServerOptions) (*ctl.InstanceView, error) {
	return c.view(ctx, "POST", "/v1/servers", o)
}

// UpdateServer implements ctl.Controller.
func (c *Client) UpdateServer(ctx context.Context, ref string, o ctl.ServerOptions) (*ctl.InstanceView, error) {
	return c.view(ctx, "PATCH", "/v1/servers/"+esc(ref), o)
}

// CreateClient implements ctl.Controller.
func (c *Client) CreateClient(ctx context.Context, o ctl.ClientOptions) (*ctl.InstanceView, error) {
	return c.view(ctx, "POST", "/v1/clients", o)
}

// UpdateClient implements ctl.Controller.
func (c *Client) UpdateClient(ctx context.Context, ref string, o ctl.ClientOptions) (*ctl.InstanceView, error) {
	return c.view(ctx, "PATCH", "/v1/clients/"+esc(ref), o)
}

// SetAutoStart implements ctl.Controller.
func (c *Client) SetAutoStart(ctx context.Context, ref string, on bool) (*ctl.InstanceView, error) {
	return c.view(ctx, "POST", "/v1/instances/"+esc(ref)+"/autostart", map[string]bool{"on": on})
}

// DeleteInstance implements ctl.Controller.
func (c *Client) DeleteInstance(ctx context.Context, ref string) error {
	return c.call(ctx, "DELETE", "/v1/instances/"+esc(ref), nil, nil)
}

// Start implements ctl.Controller.
func (c *Client) Start(ctx context.Context, ref string) error {
	return c.call(ctx, "POST", "/v1/instances/"+esc(ref)+"/start", nil, nil)
}

// Stop implements ctl.Controller.
func (c *Client) Stop(ctx context.Context, ref string) error {
	return c.call(ctx, "POST", "/v1/instances/"+esc(ref)+"/stop", nil, nil)
}

// Restart implements ctl.Controller.
func (c *Client) Restart(ctx context.Context, ref string) error {
	return c.call(ctx, "POST", "/v1/instances/"+esc(ref)+"/restart", nil, nil)
}

// WaitSynced implements ctl.Controller.
func (c *Client) WaitSynced(ctx context.Context, ref string) (*ctl.Status, error) {
	var v ctl.Status
	if err := c.call(ctx, "POST", "/v1/instances/"+esc(ref)+"/wait", nil, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

// FetchClientConfig implements ctl.Controller.
func (c *Client) FetchClientConfig(ctx context.Context, ref string, o ctl.FetchOptions) (*ctl.FetchResult, error) {
	var v ctl.FetchResult
	if err := c.call(ctx, "POST", "/v1/instances/"+esc(ref)+"/fetch", o, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

// PeerStats implements ctl.Controller.
func (c *Client) PeerStats(ctx context.Context, ref string) (map[string]wg.PeerStatus, error) {
	v := map[string]wg.PeerStatus{}
	return v, c.call(ctx, "GET", "/v1/instances/"+esc(ref)+"/peers", nil, &v)
}

// RemovePeer implements ctl.Controller.
func (c *Client) RemovePeer(ctx context.Context, ref, peer string) (*config.Peer, error) {
	var v config.Peer
	if err := c.call(ctx, "DELETE", "/v1/instances/"+esc(ref)+"/peers?peer="+url.QueryEscape(peer), nil, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

// ForwardCheck implements ctl.Controller. A service older than this route
// answers with an error, which callers treat as "nothing to show".
func (c *Client) ForwardCheck(ctx context.Context, ref string, refresh bool) (*ctl.ForwardCheck, error) {
	p := "/v1/instances/" + esc(ref) + "/forwarding"
	if refresh {
		p += "?refresh=1"
	}
	var v *ctl.ForwardCheck
	if err := c.call(ctx, "GET", p, nil, &v); err != nil {
		return nil, err
	}
	return v, nil
}

// RegenerateToken implements ctl.Controller.
func (c *Client) RegenerateToken(ctx context.Context, ref string) (string, error) {
	var v struct {
		Token string `json:"token"`
	}
	err := c.call(ctx, "POST", "/v1/instances/"+esc(ref)+"/token", nil, &v)
	return v.Token, err
}

// Logs implements ctl.Controller.
func (c *Client) Logs(ctx context.Context, ref string, lines int) ([]string, error) {
	var v struct {
		Lines []string `json:"lines"`
	}
	err := c.call(ctx, "GET", "/v1/instances/"+esc(ref)+"/logs?lines="+strconv.Itoa(lines), nil, &v)
	return v.Lines, err
}

// FollowLogs implements ctl.Controller (streams until ctx is cancelled).
func (c *Client) FollowLogs(ctx context.Context, ref string, lines int, fn func(string)) error {
	resp, err := c.req(ctx, "GET", "/v1/instances/"+esc(ref)+"/logs?follow=1&lines="+strconv.Itoa(lines), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var m struct {
			Line  *string `json:"line"`
			Error string  `json:"error"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		if m.Error != "" {
			return &ctl.Error{Code: ctl.CodeGeneral, Msg: m.Error}
		}
		if m.Line != nil {
			fn(*m.Line)
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	return sc.Err()
}

// Nodes implements ctl.Controller.
func (c *Client) Nodes(ctx context.Context) ([]*config.Node, error) {
	var v []*config.Node
	return v, c.call(ctx, "GET", "/v1/nodes", nil, &v)
}

// Node implements ctl.Controller.
func (c *Client) Node(ctx context.Context, ref string) (*config.Node, error) {
	var v config.Node
	if err := c.call(ctx, "GET", "/v1/nodes/"+esc(ref), nil, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

// SaveNode implements ctl.Controller.
func (c *Client) SaveNode(ctx context.Context, n *config.Node) (*config.Node, error) {
	var v config.Node
	if err := c.call(ctx, "PUT", "/v1/nodes", n, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

// ImportNodes implements ctl.Controller.
func (c *Client) ImportNodes(ctx context.Context, text string) (*ctl.ImportResult, error) {
	var v ctl.ImportResult
	if err := c.call(ctx, "POST", "/v1/nodes/import", map[string]string{"text": text}, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

// DeleteNode implements ctl.Controller.
func (c *Client) DeleteNode(ctx context.Context, ref string) error {
	return c.call(ctx, "DELETE", "/v1/nodes/"+esc(ref), nil, nil)
}

// Inbounds implements ctl.Controller.
func (c *Client) Inbounds(ctx context.Context) ([]*config.InboundProfile, error) {
	var v []*config.InboundProfile
	return v, c.call(ctx, "GET", "/v1/inbounds", nil, &v)
}

// Inbound implements ctl.Controller.
func (c *Client) Inbound(ctx context.Context, ref string) (*config.InboundProfile, error) {
	var v config.InboundProfile
	if err := c.call(ctx, "GET", "/v1/inbounds/"+esc(ref), nil, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

// SaveInbound implements ctl.Controller.
func (c *Client) SaveInbound(ctx context.Context, p *config.InboundProfile) (*ctl.InboundResult, error) {
	var v ctl.InboundResult
	if err := c.call(ctx, "PUT", "/v1/inbounds", p, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

// DeleteInbound implements ctl.Controller.
func (c *Client) DeleteInbound(ctx context.Context, ref string) error {
	return c.call(ctx, "DELETE", "/v1/inbounds/"+esc(ref), nil, nil)
}

// Settings implements ctl.Controller.
func (c *Client) Settings(ctx context.Context) (*config.Settings, error) {
	var v config.Settings
	if err := c.call(ctx, "GET", "/v1/settings", nil, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

// UpdateSettings implements ctl.Controller.
func (c *Client) UpdateSettings(ctx context.Context, o ctl.SettingsOptions) (*config.Settings, error) {
	var v config.Settings
	if err := c.call(ctx, "PATCH", "/v1/settings", o, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

// Apply implements ctl.Controller.
func (c *Client) Apply(ctx context.Context, n *ctl.Network, o ctl.ApplyOptions) (*ctl.ApplyResult, error) {
	var v ctl.ApplyResult
	if err := c.call(ctx, "POST", "/v1/apply", applyBody{Network: n, Options: o}, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

// Export implements ctl.Controller.
func (c *Client) Export(ctx context.Context, includeSecrets bool) (*ctl.Network, error) {
	var v ctl.Network
	q := ""
	if includeSecrets {
		q = "?secrets=1"
	}
	if err := c.call(ctx, "GET", "/v1/export"+q, nil, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

// Upgrade implements ctl.Controller.
func (c *Client) Upgrade(ctx context.Context, r ctl.UpgradeRequest) (*ctl.UpgradePlan, error) {
	var v ctl.UpgradePlan
	if err := c.call(ctx, "POST", "/v1/upgrade", r, &v); err != nil {
		return nil, err
	}
	return &v, nil
}
