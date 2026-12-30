// Package wg handles WireGuard keys, config file generation, and driving the
// system's WireGuard tools to bring interfaces up and down.
package wg

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"

	"golang.org/x/crypto/curve25519"

	"advancedwg/internal/i18n"
)

func newPrivate() ([]byte, error) {
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return nil, err
	}
	k[0] &= 248
	k[31] &= 127
	k[31] |= 64
	return k, nil
}

// GenerateKeyPair returns a WireGuard private/public key pair (standard base64).
func GenerateKeyPair() (priv, pub string, err error) {
	k, err := newPrivate()
	if err != nil {
		return "", "", err
	}
	p, err := curve25519.X25519(k, curve25519.Basepoint)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(k), base64.StdEncoding.EncodeToString(p), nil
}

// PublicKey derives the public key from a private key.
func PublicKey(priv string) (string, error) {
	k, err := base64.StdEncoding.DecodeString(priv)
	if err != nil || len(k) != 32 {
		return "", errors.New(i18n.T("invalid private key", "无效的私钥"))
	}
	p, err := curve25519.X25519(k, curve25519.Basepoint)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(p), nil
}

// GeneratePSK returns a random preshared key.
func GeneratePSK() (string, error) {
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(k), nil
}

// ValidKey reports whether s is a valid 32-byte base64 key.
func ValidKey(s string) bool {
	// the decoder skips line breaks, but a key is written into config files
	if strings.ContainsAny(s, "\r\n") {
		return false
	}
	b, err := base64.StdEncoding.DecodeString(s)
	return err == nil && len(b) == 32
}
