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
)

// DialFunc 自定义拨号（用于经代理链访问服务端）。
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// Register 连接服务端并获取配置。
// pin 为已固定的证书指纹；为空时信任首次连接（TOFU），返回值 seenFP 供调用方保存。
func Register(ctx context.Context, host string, port int, pin string, req RegisterRequest, dial DialFunc) (cfg *config.ReceivedConfig, seenFP string, err error) {
	pin = NormalizeFingerprint(pin)
	tlsCfg := &tls.Config{
		// 服务端使用自签名证书，改用证书指纹固定进行校验（见 VerifyPeerCertificate）。
		InsecureSkipVerify: true,
		MinVersion:         tls.VersionTLS12,
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 {
				return errors.New("服务端未提供证书")
			}
			seenFP = Fingerprint(raw[0])
			if pin != "" && seenFP != pin {
				return fmt.Errorf("证书指纹不匹配！期望 %s，实际 %s（可能遭到中间人攻击，或服务端实例已重建）",
					ShortFingerprint(pin), ShortFingerprint(seenFP))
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
		return nil, seenFP, fmt.Errorf("连接服务端失败: %w", err)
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
		return nil, seenFP, fmt.Errorf("服务端拒绝 (HTTP %d): %s", resp.StatusCode, e.Error)
	}
	var rc config.ReceivedConfig
	if err := json.Unmarshal(data, &rc); err != nil {
		return nil, seenFP, fmt.Errorf("解析服务端响应失败: %w", err)
	}
	if rc.Address == "" || rc.ServerPublicKey == "" || rc.WGPort == 0 {
		return nil, seenFP, errors.New("服务端返回的配置不完整")
	}
	rc.FetchedAt = time.Now()
	return &rc, seenFP, nil
}
