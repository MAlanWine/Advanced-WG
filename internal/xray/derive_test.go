package xray

import "testing"

func TestRealityPublicKey(t *testing.T) {
	for i := 0; i < 5; i++ {
		priv, pub, err := RealityKeyPair()
		if err != nil {
			t.Fatal(err)
		}
		got, err := RealityPublicKey(priv)
		if err != nil || got != pub {
			t.Fatalf("RealityPublicKey(%s) = %s, %v; want %s", priv, got, err, pub)
		}
	}
	for _, bad := range []string{"", "abc", "!!!!", "AAAA"} {
		if _, err := RealityPublicKey(bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
}
