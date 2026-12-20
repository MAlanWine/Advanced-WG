package xray

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"advancedwg/internal/i18n"
)

// APIClient drives a running xray through the `xray api` command line. The
// xray-core library is deliberately not imported (it is MPL-2.0 and large):
// only its documented command line is used.
type APIClient struct {
	Bin     string
	Addr    string        // 127.0.0.1:<port>
	Timeout time.Duration // per call, default 5s
}

// NewAPIClient returns a client for the API listening on 127.0.0.1:port.
func NewAPIClient(bin string, port int) *APIClient {
	return &APIClient{Bin: bin, Addr: "127.0.0.1:" + strconv.Itoa(port), Timeout: 5 * time.Second}
}

func (c *APIClient) run(ctx context.Context, args ...string) ([]byte, error) {
	to := c.Timeout
	if to <= 0 {
		to = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, to+2*time.Second)
	defer cancel()
	full := append([]string{"api", args[0], "--server=" + c.Addr, "--timeout=" + strconv.Itoa(int(to.Seconds()))}, args[1:]...)
	cmd := exec.CommandContext(ctx, c.Bin, full...)
	// Run in an empty directory: rmo treats an argument naming an existing
	// file as a config file instead of a tag.
	dir, err := os.MkdirTemp("", "advwg-api-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	cmd.Dir = dir
	prepareCmd(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return out, fmt.Errorf(i18n.T("xray api %s failed: %v %s", "xray api %s 失败: %v %s"), args[0], err, tail(string(out), 400))
	}
	return out, nil
}

func (c *APIClient) withFile(ctx context.Context, content any, args ...string) error {
	b, err := json.Marshal(content)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp("", "advwg-api-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	f.Close()
	abs, _ := filepath.Abs(f.Name())
	_, err = c.run(ctx, append(args, abs)...)
	return err
}

// AddOutbounds adds outbounds (ado).
func (c *APIClient) AddOutbounds(ctx context.Context, items []json.RawMessage) error {
	if len(items) == 0 {
		return nil
	}
	return c.withFile(ctx, map[string]any{"outbounds": items}, "ado")
}

// RemoveOutbounds removes outbounds by tag (rmo).
func (c *APIClient) RemoveOutbounds(ctx context.Context, tags []string) error {
	if len(tags) == 0 {
		return nil
	}
	_, err := c.run(ctx, append([]string{"rmo"}, tags...)...)
	return err
}

// AddRules appends routing rules (adrules -append).
func (c *APIClient) AddRules(ctx context.Context, rules []json.RawMessage) error {
	if len(rules) == 0 {
		return nil
	}
	return c.withFile(ctx, map[string]any{"routing": map[string]any{"rules": rules}}, "adrules", "-append")
}

// RemoveRules removes routing rules by ruleTag (rmrules).
func (c *APIClient) RemoveRules(ctx context.Context, tags []string) error {
	if len(tags) == 0 {
		return nil
	}
	_, err := c.run(ctx, append([]string{"rmrules"}, tags...)...)
	return err
}

// List returns the running inbounds, outbounds (with their dialerProxy) and rules.
func (c *APIClient) List(ctx context.Context) (*Actual, error) {
	a := &Actual{}
	out, err := c.run(ctx, "lso")
	if err != nil {
		return nil, err
	}
	var lso struct {
		Outbounds []struct {
			Tag            string `json:"tag"`
			SenderSettings struct {
				StreamSettings struct {
					SocketSettings struct {
						DialerProxy string `json:"dialerProxy"`
					} `json:"socketSettings"`
				} `json:"streamSettings"`
			} `json:"senderSettings"`
		} `json:"outbounds"`
	}
	if err := json.Unmarshal(jsonPart(out), &lso); err != nil {
		return nil, fmt.Errorf("parse lso: %w", err)
	}
	for _, o := range lso.Outbounds {
		it := Item{Tag: o.Tag}
		if dp := o.SenderSettings.StreamSettings.SocketSettings.DialerProxy; dp != "" {
			it.Deps = []string{dp}
		}
		a.Outbounds = append(a.Outbounds, it)
	}
	out, err = c.run(ctx, "lsi", "--isOnlyTags=true")
	if err != nil {
		return nil, err
	}
	var lsi struct {
		Inbounds []struct {
			Tag string `json:"tag"`
		} `json:"inbounds"`
	}
	if err := json.Unmarshal(jsonPart(out), &lsi); err != nil {
		return nil, fmt.Errorf("parse lsi: %w", err)
	}
	for _, i := range lsi.Inbounds {
		a.Inbounds = append(a.Inbounds, i.Tag)
	}
	out, err = c.run(ctx, "lsrules")
	if err != nil {
		return nil, err
	}
	var lsr struct {
		Rules []struct {
			RuleTag string `json:"ruleTag"`
		} `json:"rules"`
	}
	if err := json.Unmarshal(jsonPart(out), &lsr); err != nil {
		return nil, fmt.Errorf("parse lsrules: %w", err)
	}
	for _, r := range lsr.Rules {
		a.Rules = append(a.Rules, r.RuleTag)
	}
	return a, nil
}

// jsonPart drops anything printed before the first '{'.
func jsonPart(b []byte) []byte {
	s := string(b)
	if i := strings.IndexByte(s, '{'); i >= 0 {
		return []byte(s[i:])
	}
	return b
}
