package api

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"advancedwg/internal/config"
	"advancedwg/internal/i18n"
)

// Error classes returned by Register (test them with errors.Is).
var (
	ErrNetwork     = errors.New("network error")
	ErrAuthFailed  = errors.New("authentication failed")
	ErrFingerprint = errors.New("certificate fingerprint mismatch")
)

type kindError struct {
	kind error
	err  error
}

func (e *kindError) Error() string   { return e.err.Error() }
func (e *kindError) Unwrap() []error { return []error{e.kind, e.err} }

// DialFunc is a custom dialer (used to reach the server through the relay chain).
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// Register connects to the server and fetches the config.
// pin is the pinned certificate fingerprint; when empty the first connection is
// trusted (TOFU) and seenFP is returned so the caller can store it.
func Register(ctx context.Context, host string, port int, pin string, req RegisterRequest, dial DialFunc) (cfg *config.ReceivedConfig, seenFP string, err error) {
	pin = NormalizeFingerprint(pin)
	tlsCfg := &tls.Config{
		// The server uses a self-signed certificate; it is verified by
		// fingerprint pinning in VerifyPeerCertificate instead of a CA chain.
		InsecureSkipVerify: true,
		MinVersion:         tls.VersionTLS12,
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 {
				return errors.New(i18n.T("server presented no certificate", "服务端未提供证书"))
			}
			seenFP = Fingerprint(raw[0])
			if pin != "" && seenFP != pin {
				return &kindError{kind: ErrFingerprint, err: fmt.Errorf(i18n.T(
					"certificate fingerprint mismatch! expected %s, got %s (possible man-in-the-middle, or the server instance was recreated)",
					"证书指纹不匹配！期望 %s，实际 %s（可能遭到中间人攻击，或服务端实例已重建）"),
					ShortFingerprint(pin), ShortFingerprint(seenFP))}
			}
			return nil
		},
	}
	tr := &http.Transport{TLSClientConfig: tlsCfg, Proxy: nil, TLSHandshakeTimeout: 15 * time.Second}
	if dial != nil {
		tr.DialContext = dial
	}
	defer tr.CloseIdleConnections()
	hc := &http.Client{Transport: tr, Timeout: 30 * time.Second}

	body, _ := json.Marshal(req)
	u := "https://" + net.JoinHostPort(host, strconv.Itoa(port)) + "/v1/register"
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, seenFP, err
	}
	hreq.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(hreq)
	if err != nil {
		if errors.Is(err, ErrFingerprint) {
			var ke *kindError
			errors.As(err, &ke)
			return nil, seenFP, ke
		}
		return nil, seenFP, &kindError{kind: ErrNetwork, err: fmt.Errorf(i18n.T("cannot reach server: %w", "连接服务端失败: %w"), err)}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, seenFP, err
	}
	if resp.StatusCode != http.StatusOK {
		var e errorResponse
		_ = json.Unmarshal(data, &e)
		if e.Error == "" {
			e.Error = http.StatusText(resp.StatusCode)
		}
		err := fmt.Errorf(i18n.T("server refused (HTTP %d): %s", "服务端拒绝 (HTTP %d): %s"), resp.StatusCode, e.Error)
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusTooManyRequests {
			return nil, seenFP, &kindError{kind: ErrAuthFailed, err: err}
		}
		return nil, seenFP, err
	}
	var rc config.ReceivedConfig
	if err := json.Unmarshal(data, &rc); err != nil {
		return nil, seenFP, fmt.Errorf(i18n.T("cannot parse server response: %w", "解析服务端响应失败: %w"), err)
	}
	if rc.Address == "" || rc.ServerPublicKey == "" || rc.WGPort == 0 {
		return nil, seenFP, errors.New(i18n.T("server returned an incomplete config", "服务端返回的配置不完整"))
	}
	rc.FetchedAt = time.Now()
	return &rc, seenFP, nil
}
