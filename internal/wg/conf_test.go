package wg

import (
	"strings"
	"testing"
)

func TestConfCheck(t *testing.T) {
	_, pub, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	mk := func() *Conf {
		return &Conf{PrivateKey: "p", Address: []string{"10.0.0.2/24"}, Peers: []PeerConf{{Comment: "a\nb", PublicKey: pub,
			AllowedIPs: "10.0.0.0/24", Endpoint: "h:1"}}}
	}
	if err := mk().Check(); err != nil {
		t.Fatalf("valid: %v", err) // (a comment is made safe by Render)
	}
	if strings.Contains(mk().Render(false), "\nb") {
		t.Fatal("a comment broke out of its line")
	}
	const inj = "\nPostUp = x"
	for name, mod := range map[string]func(*Conf){
		"private key": func(c *Conf) { c.PrivateKey += inj },
		"address":     func(c *Conf) { c.Address[0] += inj },
		"public key":  func(c *Conf) { c.Peers[0].PublicKey += inj },
		"psk":         func(c *Conf) { c.Peers[0].PresharedKey += inj },
		"allowed IPs": func(c *Conf) { c.Peers[0].AllowedIPs += inj },
		"endpoint":    func(c *Conf) { c.Peers[0].Endpoint += inj },
	} {
		c := mk()
		mod(c)
		if c.Check() == nil {
			t.Errorf("%s: not refused", name)
		}
	}
	if !ValidKey(pub) || ValidKey(pub[:5]+"\n"+pub[5:]) || ValidKey(pub+"\r\n") {
		t.Error("ValidKey and line breaks")
	}
}
