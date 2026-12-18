package core

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"advancedwg/internal/api"
	"advancedwg/internal/config"
	"advancedwg/internal/i18n"
	"advancedwg/internal/wg"
	"advancedwg/internal/xray"
)

// Version is the program version.
const Version = "0.2.0"

// NewToken returns a random access token.
func NewToken() string {
	b := make([]byte, 18)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// NewServerInstance returns a server instance with defaults and all key material (not saved).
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

// NewClientInstance returns a client instance with defaults and a WireGuard key pair (not saved).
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

// ValidateSubnet checks the VPN subnet: IPv4 with a prefix length of 8-30.
func ValidateSubnet(s string) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return p, errors.New(i18n.T("invalid subnet, expected something like 10.66.0.0/24", "网段格式错误，应类似 10.66.0.0/24"))
	}
	if !p.Addr().Is4() || p.Bits() < 8 || p.Bits() > 30 {
		return p, errors.New(i18n.T("subnet must be IPv4 with a prefix length of 8-30", "网段需为 IPv4，前缀长度 8~30"))
	}
	return p.Masked(), nil
}

// serverAddr is the server's address in the subnet (the first usable address).
func serverAddr(p netip.Prefix) netip.Addr { return p.Masked().Addr().Next() }

// allocateIP returns the next free address (skipping network, server and broadcast addresses).
func allocateIP(p netip.Prefix, used map[string]bool) (netip.Addr, error) {
	p = p.Masked()
	for a := serverAddr(p).Next(); p.Contains(a); a = a.Next() {
		if !p.Contains(a.Next()) { // broadcast
			break
		}
		if !used[a.String()] {
			return a, nil
		}
	}
	return netip.Addr{}, fmt.Errorf(i18n.T("subnet %s has no free addresses left", "网段 %s 已无可用地址"), p)
}
