package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"advancedwg/internal/config"
	"advancedwg/internal/i18n"
	"advancedwg/internal/ipc"
	"advancedwg/internal/xray"
)

// The tests below go through every flag of the `set` commands (server,
// client, node, inbound, settings): set a non-default value, then the zero /
// empty / false value, then the non-default value again. After each step the
// stored value (state.json, or the service's store) and `show --json` must
// hold exactly what was asked for, and no other field may change. A zero value
// that is a real setting must be stored as such (not ignored, not reset to a
// default); a zero value that is not allowed must be refused without changing
// anything.

// flattenValue renders v as path -> value using the JSON field names but
// ignoring omitempty, so an absent field and a zero field look the same.
func flattenValue(prefix string, v reflect.Value, out map[string]any) {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			out[prefix] = nil
			return
		}
		v = v.Elem()
	}
	switch {
	case v.Kind() == reflect.Slice:
		if v.Len() == 0 {
			out[prefix] = "[]"
			return
		}
		b, _ := json.Marshal(v.Interface())
		out[prefix] = string(b)
		return
	case v.Kind() != reflect.Struct || v.Type() == reflect.TypeOf(time.Time{}):
		out[prefix] = v.Interface()
		return
	}
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if f.Anonymous && name == "" {
			flattenValue(prefix, v.Field(i), out)
			continue
		}
		if name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		if prefix != "" {
			name = prefix + "." + name
		}
		flattenValue(name, v.Field(i), out)
	}
}

func flat(v any) map[string]any {
	out := map[string]any{}
	flattenValue("", reflect.ValueOf(v), out)
	return out
}

// flattenJSON flattens decoded JSON (objects by key, arrays as JSON text).
func flattenJSON(prefix string, v any, out map[string]any) {
	switch t := v.(type) {
	case map[string]any:
		for k, e := range t {
			p := k
			if prefix != "" {
				p = prefix + "." + k
			}
			flattenJSON(p, e, out)
		}
	case []any:
		b, _ := json.Marshal(t)
		out[prefix] = string(b)
	default:
		out[prefix] = t
	}
}

func str(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

// changedKeys lists the keys whose values differ (ignoring generation).
func changedKeys(a, b map[string]any) []string {
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	var out []string
	for k := range keys {
		if k == "generation" {
			continue
		}
		if str(a[k]) != str(b[k]) {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func hasPrefixAny(k string, prefixes []string) bool {
	for _, p := range prefixes {
		if k == p || strings.HasPrefix(k, p+".") {
			return true
		}
	}
	return false
}

// zcase is one flag of a set command.
type zcase struct {
	flag    string
	isBool  bool
	set     string  // non-default value
	zero    string  // zero value (default "" / "0" / "false")
	key     string  // stored key
	showKey string  // key in `show --json` ("" = not shown)
	wantSet *string // stored value after set (nil = set)
	// wantZero is the stored value after the zero value (nil = the zero value
	// itself); zeroOK checks it instead when the value is generated.
	wantZero *string
	zeroOK   func(v string) bool
	zeroErr  bool     // the zero value is refused
	also     []string // keys (prefixes) that may change as a side effect
	restore  []string // flags run after the case
}

func sp(s string) *string { return &s }

// zeroCases runs cases against one entity. cmd is the set command (with the
// reference), show the show command (with --json), get returns the stored
// entity flattened.
func zeroCases(t *testing.T, r *runner, cmd, show []string, get func() map[string]any, cases []zcase) {
	t.Helper()
	for _, c := range cases {
		zero := c.zero
		if zero == "" && c.isBool {
			zero = "false"
		}
		args := func(v string) []string {
			a := append([]string{}, cmd...)
			if c.isBool {
				return append(a, c.flag+"="+v)
			}
			return append(a, c.flag, v)
		}
		checkStep := func(step, want string, ok func(string) bool, before map[string]any) map[string]any {
			t.Helper()
			after := get()
			got := str(after[c.key])
			if ok != nil {
				if !ok(got) {
					t.Errorf("%s %s (%s): stored %s = %q, not acceptable", strings.Join(cmd[:2], " "), c.flag, step, c.key, got)
				}
			} else if got != want {
				t.Errorf("%s %s (%s): stored %s = %q, want %q", strings.Join(cmd[:2], " "), c.flag, step, c.key, got, want)
			}
			for _, k := range changedKeys(before, after) {
				if k != c.key && !hasPrefixAny(k, c.also) {
					t.Errorf("%s %s (%s): %s changed too: %q -> %q", strings.Join(cmd[:2], " "), c.flag, step, k, str(before[k]), str(after[k]))
				}
			}
			if c.showKey != "" && ok == nil {
				var v any
				if err := json.Unmarshal([]byte(r.want(0, show...).out), &v); err != nil {
					t.Fatal(err)
				}
				m := map[string]any{}
				flattenJSON("", v, m)
				sv, present := m[c.showKey]
				switch {
				case !present && (want == "" || want == "0" || want == "false" || want == "[]"):
					// omitted because empty
				case str(sv) != want:
					t.Errorf("%s %s (%s): show --json %s = %q, want %q", strings.Join(cmd[:2], " "), c.flag, step, c.showKey, str(sv), want)
				}
			}
			return after
		}
		wantSet := c.set
		if c.wantSet != nil {
			wantSet = *c.wantSet
		}
		wantZero := zero
		if c.wantZero != nil {
			wantZero = *c.wantZero
		}
		if wantZero == "0" && !c.isBool && c.wantZero == nil && zero == "0" {
			wantZero = "0"
		}

		before := get()
		r.want(0, args(c.set)...)
		afterSet := checkStep("set", wantSet, nil, before)

		if c.zeroErr {
			res := r.run(args(zero)...)
			if res.code == 0 {
				t.Errorf("%s %s %q: accepted, want an error", strings.Join(cmd[:2], " "), c.flag, zero)
			}
			if ch := changedKeys(afterSet, get()); len(ch) > 0 {
				t.Errorf("%s %s %q: refused but changed %v", strings.Join(cmd[:2], " "), c.flag, zero, ch)
			}
		} else {
			r.want(0, args(zero)...)
			checkStep("zero", wantZero, c.zeroOK, afterSet)
		}

		mid := get()
		r.want(0, args(c.set)...)
		again := checkStep("set again", wantSet, nil, mid)
		if ch := changedKeys(afterSet, again); len(ch) > 0 {
			t.Errorf("%s %s: setting the same value twice gave different results: %v", strings.Join(cmd[:2], " "), c.flag, ch)
		}
		if len(c.restore) > 0 {
			r.want(0, append(append([]string{}, cmd...), c.restore...)...)
		}
	}
}

func nonEmpty(v string) bool { return v != "" }

func zeroValueCommands(t *testing.T, r *runner, data func() *config.Data) {
	t.Helper()
	defer i18n.SetLang(i18n.EN)
	id := func(kind, name string) string {
		t.Helper()
		var v struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(r.want(0, kind, "show", name, "--json").out), &v); err != nil || v.ID == "" {
			t.Fatalf("%s show %s: %v", kind, name, err)
		}
		return v.ID
	}
	instance := func(ref string) func() map[string]any {
		return func() map[string]any {
			for _, in := range data().Instances {
				if in.ID == ref {
					return flat(in)
				}
			}
			t.Fatalf("instance %s not found", ref)
			return nil
		}
	}

	r.want(0, "node", "add", "n1", "--protocol", "socks", "--address", "127.0.0.1", "--port", "21080")
	r.want(0, "node", "add", "n2", "--protocol", "socks", "--address", "127.0.0.1", "--port", "21081")
	n1, n2 := id("node", "n1"), id("node", "n2")
	r.want(0, "inbound", "add", "ibase", "--protocol", "trojan", "--security", "none")

	// ---------------------------------------------------------------- server
	r.want(0, "server", "create", "s1")
	sid := id("server", "s1")
	zeroCases(t, r, []string{"server", "set", sid}, []string{"server", "show", sid, "--json"}, instance(sid), []zcase{
		{flag: "--name", set: "s1b", key: "name", showKey: "name", zeroErr: true},
		{flag: "--iface", set: "awg9", key: "interface", showKey: "interface", zeroOK: nonEmpty},
		{flag: "--api-port", set: "7701", zero: "0", key: "server.api_port", showKey: "server.api_port", zeroErr: true},
		{flag: "--wg-port", set: "51901", zero: "0", key: "server.wg_port", showKey: "server.wg_port", zeroErr: true},
		{flag: "--subnet", set: "10.71.0.0/24", key: "server.subnet", showKey: "server.subnet", zeroErr: true},
		{flag: "--mtu", set: "1380", zero: "0", key: "server.mtu", showKey: "server.mtu", wantZero: sp("1420")},
		{flag: "--xray-port", set: "9444", zero: "0", key: "server.xray_port", showKey: "server.xray.port", zeroErr: true},
		{flag: "--reality-dest", set: "example.org:443", key: "server.reality_dest", showKey: "server.xray.reality_dest", zeroErr: true},
		{flag: "--reality-sni", set: "example.org", key: "server.reality_sni", showKey: "server.xray.reality_sni", zeroErr: true},
		{flag: "--autostart", isBool: true, set: "true", key: "auto_start", showKey: "auto_start"},
		{flag: "--xray", isBool: true, set: "true", key: "server.xray_enabled", showKey: "server.xray.enabled"},
		{flag: "--no-xray", isBool: true, set: "true", key: "server.xray_enabled", showKey: "server.xray.enabled",
			wantSet: sp("false"), wantZero: sp("true")},
		// picking an entry enables Xray (documented)
		{flag: "--inbound", set: "ibase", key: "server.xray_inbound_from", showKey: "server.xray.inbound.copied_from", zeroErr: true,
			also: []string{"server.xray_inbound", "server.xray_enabled"}, restore: []string{"--inbound", "auto"}},
		{flag: "--xray-security", set: "none", key: "server.xray_security", showKey: "server.xray.security", zeroErr: true,
			restore: []string{"--xray-security", "reality"}},
	})

	// ---------------------------------------------------------------- client
	r.want(0, "client", "create", "c1", "--server", "127.0.0.1", "--token-file", "-")
	cid := id("client", "c1")
	fp := strings.Repeat("ab", 32)
	zeroCases(t, r, []string{"client", "set", cid}, []string{"client", "show", cid, "--json"}, instance(cid), []zcase{
		{flag: "--name", set: "c1b", key: "name", showKey: "name", zeroErr: true},
		{flag: "--iface", set: "awg8", key: "interface", showKey: "interface", zeroOK: nonEmpty},
		{flag: "--fingerprint", set: fp, key: "client.fingerprint", showKey: "client.fingerprint"},
		{flag: "--server", set: "host2.example", key: "client.server_host", showKey: "client.server_host", zeroErr: true,
			also: []string{"client.fingerprint", "client.received"}},
		{flag: "--api-port", set: "7702", zero: "0", key: "client.api_port", showKey: "client.api_port", zeroErr: true,
			also: []string{"client.fingerprint", "client.received"}},
		{flag: "--token", set: "tok2", key: "client.token", zeroErr: true},
		{flag: "--mode", set: "xray", key: "client.mode", showKey: "client.mode", zeroErr: true},
		{flag: "--local-port", set: "51841", zero: "0", key: "client.local_port", showKey: "client.local_port", zeroErr: true},
		{flag: "--chain", set: "n1,n2", key: "client.chain", wantSet: sp(`["` + n1 + `","` + n2 + `"]`), wantZero: sp("[]")},
		{flag: "--autostart", isBool: true, set: "true", key: "auto_start", showKey: "auto_start"},
	})

	// ---------------------------------------------------------------- node
	u1, u2 := xray.NewUUID(), xray.NewUUID()
	r.want(0, "node", "add", "v1", "--protocol", "vmess", "--address", "127.0.0.1", "--port", "10086", "--uuid", u1)
	vid := id("node", "v1")
	node := func() map[string]any {
		if n := data().Node(vid); n != nil {
			return flat(n)
		}
		t.Fatal("node v1 not found")
		return nil
	}
	zeroCases(t, r, []string{"node", "set", vid}, []string{"node", "show", vid, "--json"}, node, []zcase{
		{flag: "--name", set: "v1b", key: "name", showKey: "name", wantZero: sp("127.0.0.1")}, // empty name = the address
		{flag: "--address", set: "127.0.0.2", key: "address", showKey: "address", zeroErr: true},
		{flag: "--port", set: "10087", zero: "0", key: "port", showKey: "port", zeroErr: true},
		{flag: "--uuid", set: u2, key: "uuid", zeroErr: true},
		{flag: "--method", set: "aes-128-gcm", key: "method", showKey: "method"},
		{flag: "--alter-id", set: "4", zero: "0", key: "alter_id", showKey: "alter_id"},
		{flag: "--network", set: "ws", key: "network", showKey: "network"},
		{flag: "--header-type", set: "http", key: "header_type", showKey: "header_type"},
		{flag: "--path", set: "/p", key: "path", showKey: "path"},
		{flag: "--host", set: "h.example", key: "host", showKey: "host"},
		{flag: "--security", set: "tls", key: "security", showKey: "security"},
		{flag: "--sni", set: "sni.example", key: "sni", showKey: "sni"},
		{flag: "--alpn", set: "h2,http/1.1", key: "alpn", showKey: "alpn"},
		{flag: "--fingerprint", set: "chrome", key: "fingerprint", showKey: "fingerprint"},
		{flag: "--pin-cert-sha256", set: strings.Repeat("ab", 32), key: "pin_cert_sha256", showKey: "pin_cert_sha256"},
		{flag: "--flow", set: "xtls-rprx-vision", key: "flow", showKey: "flow"},
		{flag: "--public-key", set: "pk", key: "public_key", showKey: "public_key"},
		{flag: "--short-id", set: "ab", key: "short_id", showKey: "short_id"},
		{flag: "--spider-x", set: "/sp", key: "spider_x", showKey: "spider_x"},
		{flag: "--username", set: "user", key: "username", showKey: "username"},
		{flag: "--password", set: "pass", key: "password"},
	})

	// ---------------------------------------------------------------- inbounds
	inbound := func(ref string) func() map[string]any {
		return func() map[string]any {
			if p := data().Inbound(ref); p != nil {
				return flat(p)
			}
			t.Fatalf("inbound %s not found", ref)
			return nil
		}
	}
	certDir := t.TempDir()
	cert, key := filepath.Join(certDir, "c.pem"), filepath.Join(certDir, "k.pem")
	r.want(0, "inbound", "add", "ib1", "--protocol", "vless", "--network", "ws", "--security", "tls", "--cert-file", cert, "--key-file", key)
	ib1 := id("inbound", "ib1")
	zeroCases(t, r, []string{"inbound", "set", ib1}, []string{"inbound", "show", ib1, "--json"}, inbound(ib1), []zcase{
		{flag: "--name", set: "ib1b", key: "name", showKey: "name", zeroErr: true},
		{flag: "--uuid", set: u2, key: "uuid", zeroOK: nonEmpty}, // empty = generate
		{flag: "--path", set: "/abc", key: "path", showKey: "path", zeroOK: func(v string) bool { return strings.HasPrefix(v, "/") && len(v) > 1 }},
		{flag: "--host", set: "cdn.example", key: "host", showKey: "host"},
		{flag: "--cert-file", set: cert + "2", key: "cert_file", showKey: "cert_file", zeroErr: true},
		{flag: "--key-file", set: key + "2", key: "key_file", showKey: "key_file", zeroErr: true},
		{flag: "--alpn", set: "h2", key: "alpn", showKey: "alpn"},
		{flag: "--pin-cert", isBool: true, set: "true", key: "pin_cert", showKey: "pin_cert"},
		{flag: "--port", set: "8444", zero: "0", key: "port", showKey: "port"},
		{flag: "--connect-port", set: "443", zero: "0", key: "connect_port", showKey: "connect_port"},
		{flag: "--connect-address", set: "cdn.example", key: "connect_address", showKey: "connect_address"},
		{flag: "--sni", set: "sni.example", key: "sni", showKey: "sni"},
		{flag: "--fingerprint", set: "firefox", key: "fingerprint", showKey: "fingerprint"},
	})

	priv, _, err := xray.RealityKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	r.want(0, "inbound", "add", "ib2", "--protocol", "vless", "--security", "reality")
	ib2 := id("inbound", "ib2")
	zeroCases(t, r, []string{"inbound", "set", ib2}, []string{"inbound", "show", ib2, "--json"}, inbound(ib2), []zcase{
		{flag: "--reality-dest", set: "example.org:443", key: "reality_dest", showKey: "reality_dest", wantZero: sp(xray.DefaultRealityDest)},
		{flag: "--reality-server-names", set: "a.example,b.example", key: "reality_server_names", showKey: "reality_server_names", zeroOK: nonEmpty},
		{flag: "--reality-short-id", set: "abcd", key: "reality_short_id", showKey: "reality_short_id", zeroOK: nonEmpty},
		{flag: "--reality-private-key", set: priv, key: "reality_private_key", zeroOK: nonEmpty, also: []string{"reality_public_key"}},
		{flag: "--sni", set: "a.example", key: "sni", showKey: "sni"},
		{flag: "--fingerprint", set: "safari", key: "fingerprint", showKey: "fingerprint"},
	})

	r.want(0, "inbound", "add", "ib3", "--protocol", "shadowsocks")
	ib3 := id("inbound", "ib3")
	zeroCases(t, r, []string{"inbound", "set", ib3}, []string{"inbound", "show", ib3, "--json"}, inbound(ib3), []zcase{
		{flag: "--password", set: xray.NewSSKey(xray.SS2022Methods[0]), key: "password", zeroOK: nonEmpty},
	})

	// ---------------------------------------------------------------- settings
	dir := t.TempDir()
	files := map[string]string{}
	for _, n := range []string{"xray", "wg-quick", "wg"} {
		files[n] = filepath.Join(dir, n+".exe")
		if err := os.WriteFile(files[n], []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	settings := func() map[string]any { return flat(data().Settings) }
	zeroCases(t, r, []string{"settings", "set"}, []string{"settings", "show", "--json"}, settings, []zcase{
		{flag: "--xray-path", set: files["xray"], key: "xray_path", showKey: "xray_path"},
		{flag: "--wg-quick-path", set: files["wg-quick"], key: "wg_quick_path", showKey: "wg_quick_path"},
		{flag: "--wg-path", set: files["wg"], key: "wg_path", showKey: "wg_path"},
		{flag: "--xray-log-level", set: "debug", key: "xray_log_level", showKey: "xray_log_level", zeroErr: true},
		{flag: "--lang", set: "zh", key: "language", showKey: "language", zeroErr: true, restore: []string{"--lang", "en"}},
	})
}

func TestZeroValuesOffline(t *testing.T) {
	dir := t.TempDir()
	r := &runner{t: t, base: []string{"--socket", nowhere(t), "--data", dir}, stdin: "tok"}
	zeroValueCommands(t, r, func() *config.Data {
		st, err := config.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		return st.Snapshot()
	})
}

func TestZeroValuesThroughService(t *testing.T) {
	ep, eng := startService(t, ipc.CurrentUserSDDL())
	r := &runner{t: t, base: []string{"--socket", ep, "--data", t.TempDir()}, stdin: "tok"}
	zeroValueCommands(t, r, eng.Store.Snapshot)
}

// TestRelativePathFlags: relative paths given on the command line are stored
// absolute (the service would resolve them against its own directory).
func TestRelativePathFlags(t *testing.T) {
	for _, service := range []bool{false, true} {
		dir := t.TempDir()
		var data func() *config.Data
		base := []string{"--socket", nowhere(t), "--data", dir}
		if service {
			ep, eng := startService(t, ipc.CurrentUserSDDL())
			base, data = []string{"--socket", ep, "--data", dir}, eng.Store.Snapshot
		} else {
			data = func() *config.Data {
				st, err := config.Open(dir)
				if err != nil {
					t.Fatal(err)
				}
				return st.Snapshot()
			}
		}
		r := &runner{t: t, base: base}
		wd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		r.want(0, "settings", "set", "--xray-path", "cli.go") // a file in the package directory
		if got := data().Settings.XrayPath; got != filepath.Join(wd, "cli.go") {
			t.Errorf("service=%v: xray path stored as %q", service, got)
		}
		r.want(0, "inbound", "add", "t", "--protocol", "trojan", "--cert-file", "c.pem", "--key-file", filepath.Join("k", "k.pem"))
		p := data().Inbounds[0]
		if p.CertFile != filepath.Join(wd, "c.pem") || p.KeyFile != filepath.Join(wd, "k", "k.pem") {
			t.Errorf("service=%v: cert files stored as %q %q", service, p.CertFile, p.KeyFile)
		}
	}
}
