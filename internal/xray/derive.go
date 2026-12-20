package xray

import (
	"encoding/base64"
	"errors"
	"strings"

	"golang.org/x/crypto/curve25519"

	"advancedwg/internal/i18n"
)

// RealityPublicKey derives the REALITY (x25519) public key from a private key,
// like `xray x25519 -i <priv>`. The private key is raw base64url (the format
// RealityKeyPair returns); padded and standard base64 are accepted too. The
// public key is returned as raw base64url.
func RealityPublicKey(priv string) (string, error) {
	priv = strings.TrimSpace(priv)
	var k []byte
	for _, enc := range []*base64.Encoding{base64.RawURLEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.StdEncoding} {
		if b, err := enc.DecodeString(priv); err == nil && len(b) == 32 {
			k = b
			break
		}
	}
	if k == nil {
		return "", errors.New(i18n.T("invalid REALITY private key (expected 32 bytes in base64url)", "无效的 REALITY 私钥（应为 base64url 编码的 32 字节）"))
	}
	// X25519 clamps the scalar itself, so an unclamped key gives the same
	// public key as its clamped form (which is what xray does).
	p, err := curve25519.X25519(k, curve25519.Basepoint)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(p), nil
}
