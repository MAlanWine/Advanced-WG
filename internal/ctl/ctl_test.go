package ctl

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestJoinRoundTrip(t *testing.T) {
	fp := strings.Repeat("ab", 32)
	cases := []Join{
		{Token: "tok_EN-123", Host: "203.0.113.10", Port: 7600, Fingerprint: fp},
		{Token: "t", Host: "vpn.example.com", Port: 443},
		{Token: "t", Host: "2001:db8::1", Port: 7600, Fingerprint: fp},
	}
	for _, j := range cases {
		s := j.String()
		if !strings.HasPrefix(s, "advwg://") {
			t.Fatalf("bad scheme: %s", s)
		}
		got, err := ParseJoin(s)
		if err != nil {
			t.Fatalf("%s: %v", s, err)
		}
		if got != j {
			t.Fatalf("round trip %s: got %+v want %+v", s, got, j)
		}
	}
	// fingerprint with colons / upper case is normalized
	got, err := ParseJoin("advwg://t@h:1?fp=" + strings.ToUpper(strings.Repeat("ab:", 31)) + "AB")
	if err != nil || got.Fingerprint != fp {
		t.Fatalf("normalize: %+v %v", got, err)
	}
}

func TestJoinInvalid(t *testing.T) {
	for _, s := range []string{
		"awg://t@h:1", "advwg://h:1", "advwg://t@h", "advwg://t@h:0", "advwg://t@h:99999",
		"advwg://t@:1", "advwg://t@h:1?fp=abc", "not a url",
	} {
		_, err := ParseJoin(s)
		if err == nil {
			t.Fatalf("%q: expected error", s)
		}
		if ExitCode(err) != ExitUsage {
			t.Fatalf("%q: exit code %d, want usage", s, ExitCode(err))
		}
	}
}

func TestExitCodes(t *testing.T) {
	want := map[Code]int{
		CodeGeneral: 1, CodeUsage: 2, CodeNotFound: 3, CodeAuth: 4, CodeNetwork: 5,
		CodeNotRunning: 6, CodePermission: 7, CodeConflict: 8,
	}
	for c, n := range want {
		if got := ExitCode(New(c, "x")); got != n {
			t.Fatalf("%s -> %d, want %d", c, got, n)
		}
		// codes survive wrapping
		if got := ExitCode(fmt.Errorf("ctx: %w", Errorf(c, "x %d", 1))); got != n {
			t.Fatalf("wrapped %s -> %d, want %d", c, got, n)
		}
	}
	if ExitCode(nil) != 0 || ExitCode(errors.New("plain")) != 1 {
		t.Fatal("nil / unclassified")
	}
	// Wrap keeps an existing classification
	if CodeOf(Wrap(CodeNetwork, New(CodeAuth, "x"))) != CodeAuth {
		t.Fatal("Wrap must not reclassify")
	}
}
