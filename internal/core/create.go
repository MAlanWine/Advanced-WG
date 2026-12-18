package core

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/netip"
	"time"

	"advancedwg/internal/api"
	"advancedwg/internal/config"
	"advancedwg/internal/wg"
	"advancedwg/internal/xray"
)

// Version 程序版本。
const Version = "0.1.0"

// NewToken 生成随机接入令牌。
func NewToken() string {
	b := make([]byte, 18)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// NewServerInstance 生成一个带默认参数和全部密钥材料的服务端实例（尚未保存）。
func NewServerInstance() (*config.Instance, error) {
	priv, pub, err := wg.GenerateKeyPair()
	if err != nil {
		return nil, err
	}
	cert, key, fp, err := api.GenerateCert()
	if err != nil {
		return nil, err
	}
	rpriv, rpub, err := xray.RealityKeyPair()
	if err != nil {
		return nil, err
	}
	return &config.Instance{
		ID:        config.NewID(),
		Kind:      config.KindServer,
		CreatedAt: time.Now(),
		Server: &config.ServerConfig{
			APIPort: 7600, WGPort: 51820, Subnet: "10.66.0.0/24", MTU: 1420,
			Token: NewToken(), PrivateKey: priv, PublicKey: pub,
			TLSCert: cert, TLSKey: key, Fingerprint: fp,
			XrayEnabled: true, XrayPort: 8443, XraySecurity: "reality", XrayUUID: xray.NewUUID(),
			RealityPrivateKey: rpriv, RealityPublicKey: rpub,
			RealityDest: "www.microsoft.com:443", RealitySNI: "www.microsoft.com",
			RealityShortID: xray.RandomHex(8),
		},
	}, nil
}

// NewClientInstance 生成一个带默认参数和 WG 密钥的客户端实例（尚未保存）。
func NewClientInstance() (*config.Instance, error) {
	priv, pub, err := wg.GenerateKeyPair()
	if err != nil {
		return nil, err
	}
	return &config.Instance{
		ID:        config.NewID(),
		Kind:      config.KindClient,
		CreatedAt: time.Now(),
		Client: &config.ClientConfig{
			APIPort: 7600, Mode: config.ModeDirect, LocalPort: 51821,
			PrivateKey: priv, PublicKey: pub,
		},
	}, nil
}

// ValidateSubnet 校验 VPN 网段：IPv4，前缀长度 8~30。
func ValidateSubnet(s string) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return p, fmt.Errorf("网段格式错误，应类似 10.66.0.0/24")
	}
	if !p.Addr().Is4() || p.Bits() < 8 || p.Bits() > 30 {
		return p, fmt.Errorf("网段需为 IPv4，前缀长度 8~30")
	}
	return p.Masked(), nil
}

// serverAddr 服务端在网段中的地址（第一个可用地址）。
func serverAddr(p netip.Prefix) netip.Addr { return p.Masked().Addr().Next() }

// allocateIP 分配下一个未被使用的地址（跳过网络地址、服务端地址与广播地址）。
func allocateIP(p netip.Prefix, used map[string]bool) (netip.Addr, error) {
	p = p.Masked()
	for a := serverAddr(p).Next(); p.Contains(a); a = a.Next() {
		if !p.Contains(a.Next()) { // 广播地址
			break
		}
		if !used[a.String()] {
			return a, nil
		}
	}
	return netip.Addr{}, fmt.Errorf("网段 %s 已无可用地址", p)
}
