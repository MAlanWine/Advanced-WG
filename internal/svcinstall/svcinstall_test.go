package svcinstall

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata/")

type planCase struct {
	name string
	o    Options
}

var goldenCases = map[string][]planCase{
	"linux": {
		{"default", Options{}},
		{"group, lang, custom data dir with a space, no start", Options{DataDir: "/srv/advanced wg", Lang: "zh", Group: "awg", NoStart: true}},
	},
	"darwin": {
		{"default", Options{}},
		{"group, lang, no start", Options{Lang: "zh", Group: "admin", NoStart: true}},
	},
	"windows": {
		{"default", Options{}},
		{"lang, custom data dir with a space, no start", Options{DataDir: `D:\AWG Data`, Lang: "zh", NoStart: true}},
	},
}

// normalize replaces host-dependent values (Windows environment
// variables) with their usual defaults.
func normalize(s string) string {
	if pf := programFiles("windows"); pf != `C:\Program Files` {
		s = strings.ReplaceAll(s, pf, `C:\Program Files`)
	}
	if d := config.SystemDirFor("windows"); d != `C:\ProgramData\advanced-wg` {
		s = strings.ReplaceAll(s, d, `C:\ProgramData\advanced-wg`)
	}
	return s
}

func renderCases(t *testing.T, goos string) string {
	t.Helper()
	var b strings.Builder
	for _, c := range goldenCases[goos] {
		p, err := BuildPlan(goos, c.o)
		if err != nil {
			t.Fatalf("%s/%s: %v", goos, c.name, err)
		}
		b.WriteString("######## case: " + c.name + "\n")
		b.WriteString(p.Render())
		b.WriteString("\n")
	}
	return normalize(b.String())
}

func TestPlanGolden(t *testing.T) {
	i18n.SetLang("en")
	for _, goos := range []string{"linux", "darwin", "windows"} {
		t.Run(goos, func(t *testing.T) {
			got := renderCases(t, goos)
			for i, r := range got {
				if r > 0x7e || (r < 0x20 && r != '\n' && r != '\t') {
					t.Fatalf("non-ASCII or control character %q at offset %d", r, i)
				}
			}
			path := filepath.Join("testdata", goos+".golden")
			if *update {
				if err := os.MkdirAll("testdata", 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run: go test ./internal/svcinstall -update)", err)
			}
			if w := strings.ReplaceAll(string(want), "\r\n", "\n"); got != w {
				t.Errorf("plan differs from %s (run with -update to accept):\n%s", path, firstDiff(w, got))
			}
		})
	}
}

func firstDiff(want, got string) string {
	wl, gl := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := 0; i < len(wl) || i < len(gl); i++ {
		var w, g string
		if i < len(wl) {
			w = wl[i]
		}
		if i < len(gl) {
			g = gl[i]
		}
		if w != g {
			return "line " + strconv.Itoa(i+1) + ":\n  want: " + w + "\n  got:  " + g
		}
	}
	return ""
}

func TestPlanDetails(t *testing.T) {
	i18n.SetLang("en")
	p, err := BuildPlan("linux", Options{DataDir: "/srv/advanced wg", Lang: "zh", Group: "awg"})
	if err != nil {
		t.Fatal(err)
	}
	wantArgs := []string{"--data", "/srv/advanced wg", "service", "--group", "awg"}
	if !reflect.DeepEqual(p.Args, wantArgs) {
		t.Errorf("args = %q", p.Args)
	}
	unit := p.Files[0].Content
	for _, want := range []string{
		"Type=simple", "Restart=on-failure", "RestartSec=3", "After=network-online.target", "Wants=network-online.target",
		`ExecStart=/usr/local/bin/advanced-wg --data "/srv/advanced wg" service --group awg`,
	} {
		if !strings.Contains(unit, want+"\n") {
			t.Errorf("unit lacks %q", want)
		}
	}
	for _, bad := range []string{"KillMode=mixed", "ProtectSystem=", "ProtectKernelTunables=", "DeviceAllow="} {
		if strings.Contains(unit, "\n"+bad) {
			t.Errorf("unit must not contain %q", bad)
		}
	}
	if d := DataDirFromUnit(unit); d != "/srv/advanced wg" {
		t.Errorf("DataDirFromUnit = %q", d)
	}
	if !reflect.DeepEqual(p.Commands[len(p.Commands)-1], []string{"systemctl", "restart", "advanced-wg"}) {
		t.Errorf("commands = %q", p.Commands)
	}
	// data dir under /home: no ProtectHome
	p, _ = BuildPlan("linux", Options{DataDir: "/home/me/awg"})
	if strings.Contains(p.Files[0].Content, "ProtectHome") {
		t.Error("ProtectHome with a data dir under /home")
	}

	p, err = BuildPlan("darwin", Options{DataDir: "/Library/Application Support/a&b", Group: "staff"})
	if err != nil {
		t.Fatal(err)
	}
	plist := p.Files[0].Content
	if p.Files[0].Path != "/Library/LaunchDaemons/com.alanwine.advanced-wg.plist" || !strings.Contains(plist, "<string>"+LaunchdLabel+"</string>") {
		t.Errorf("plist path/label wrong: %s", p.Files[0].Path)
	}
	if d := DataDirFromPlist(plist); d != "/Library/Application Support/a&b" {
		t.Errorf("DataDirFromPlist = %q", d)
	}
	if !strings.Contains(plist, "a&amp;b") {
		t.Error("plist not XML-escaped")
	}

	p, err = BuildPlan("windows", Options{DataDir: `D:\AWG Data`})
	if err != nil {
		t.Fatal(err)
	}
	if normalize(p.BinaryTarget) != `C:\Program Files\Advanced-WG\advanced-wg.exe` || p.ServiceName != "advanced-wg" ||
		p.DisplayName != "Advanced-WG" || p.Account != "LocalSystem" || p.StartType != "automatic" {
		t.Errorf("windows plan: %+v", p)
	}
	if !reflect.DeepEqual(p.Args, []string{"--data", `D:\AWG Data`, "service"}) {
		t.Errorf("windows args = %q", p.Args)
	}
	if d := DataDirFromCommandLine(p.CommandLine); d != `D:\AWG Data` {
		t.Errorf("DataDirFromCommandLine(%s) = %q", p.CommandLine, d)
	}
	if p.DataDirSDDL != "D:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)" {
		t.Errorf("sddl = %s", p.DataDirSDDL)
	}
}

func TestPlanChinese(t *testing.T) {
	i18n.SetLang("zh")
	defer i18n.SetLang("en")
	p, err := BuildPlan("windows", Options{})
	if err != nil {
		t.Fatal(err)
	}
	r := p.Render()
	if !strings.Contains(r, "安装计划") || !strings.Contains(r, "Windows 服务参数") {
		t.Errorf("no Chinese headings:\n%s", r)
	}
}

func TestPlanErrors(t *testing.T) {
	i18n.SetLang("en")
	for name, c := range map[string]struct {
		goos string
		o    Options
	}{
		"goos":          {"plan9", Options{}},
		"lang":          {"linux", Options{Lang: "fr"}},
		"group windows": {"windows", Options{Group: "users"}},
		"group name":    {"linux", Options{Group: "a b"}},
		"relative":      {"linux", Options{DataDir: "data"}},
		"relative win":  {"windows", Options{DataDir: `data`}},
		"unix on win":   {"windows", Options{DataDir: "/var/lib/x"}},
		"control char":  {"linux", Options{DataDir: "/a\nb"}},
	} {
		if _, err := BuildPlan(c.goos, c.o); ctl.CodeOf(err) != ctl.CodeUsage {
			t.Errorf("%s: err = %v, want usage error", name, err)
		}
	}
}

func TestQuoting(t *testing.T) {
	for _, argv := range [][]string{
		{"/usr/local/bin/advanced-wg", "--data", "/srv/a b", "service"},
		{"x", `a"b`, `c\d`, "100%", "$HOME", "it's", ""},
	} {
		q := make([]string, len(argv))
		for i, a := range argv {
			q[i] = systemdQuote(a)
		}
		if got := systemdSplit(strings.Join(q, " ")); !reflect.DeepEqual(got, argv) {
			t.Errorf("systemd round trip: %q -> %q -> %q", argv, strings.Join(q, " "), got)
		}
		if got := winSplit(winJoin(argv)); !reflect.DeepEqual(got, argv) {
			t.Errorf("windows round trip: %q -> %s -> %q", argv, winJoin(argv), got)
		}
	}
	if got := winEscapeArg(`C:\Program Files\Advanced-WG\advanced-wg.exe`); got != `"C:\Program Files\Advanced-WG\advanced-wg.exe"` {
		t.Errorf("winEscapeArg = %s", got)
	}
	if got := shQuote("it's"); got != `'it'\''s'` {
		t.Errorf("shQuote = %s", got)
	}
}

func TestPathList(t *testing.T) {
	dir := `C:\Program Files\Advanced-WG`
	v, ch := pathListAdd(`%SystemRoot%\system32;C:\Tools`, dir)
	if !ch || v != `%SystemRoot%\system32;C:\Tools;`+dir {
		t.Errorf("add = %q %v", v, ch)
	}
	if _, ch := pathListAdd(`C:\x;c:\program files\advanced-wg\;C:\y`, dir); ch {
		t.Error("added a duplicate")
	}
	if v, ch := pathListAdd("", dir); !ch || v != dir {
		t.Errorf("add to empty = %q", v)
	}
	v, ch = pathListRemove(`C:\x;c:\program files\advanced-wg\;C:\y`, dir)
	if !ch || v != `C:\x;C:\y` {
		t.Errorf("remove = %q %v", v, ch)
	}
	if _, ch := pathListRemove(`C:\x`, dir); ch {
		t.Error("removed something absent")
	}
}

func TestImportState(t *testing.T) {
	from, dir := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(from, "state.json"), []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := importState(from, dir, &out); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "state.json")); string(b) != `{"version":1}` {
		t.Errorf("imported %q", b)
	}
	if err := importState(from, dir, &out); ctl.CodeOf(err) != ctl.CodeConflict {
		t.Errorf("second import: %v, want conflict", err)
	}
}

func TestDryRunChangesNothing(t *testing.T) {
	i18n.SetLang("en")
	dir := filepath.Join(t.TempDir(), "data")
	var out bytes.Buffer
	if err := Install(Options{DataDir: dir, DryRun: true}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Install plan") || !strings.Contains(out.String(), dir) {
		t.Errorf("dry run output:\n%s", out.String())
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("dry run created the data directory")
	}
}

func TestNotAdmin(t *testing.T) {
	i18n.SetLang("en")
	old := isAdmin
	isAdmin = func() bool { return false }
	defer func() { isAdmin = old }()

	base := t.TempDir()
	legacy := filepath.Join(base, "legacy")
	os.MkdirAll(legacy, 0o700)
	os.WriteFile(filepath.Join(legacy, "state.json"), []byte("{}"), 0o600)
	dir := filepath.Join(base, "data")
	var out bytes.Buffer
	err := Install(Options{DataDir: dir, ImportFrom: legacy}, &out)
	if ctl.CodeOf(err) != ctl.CodePermission {
		t.Fatalf("install: err = %v, want permission error", err)
	}
	if !strings.Contains(err.Error(), "root") && !strings.Contains(err.Error(), "Administrator") {
		t.Errorf("unclear message: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("install without privileges created the data directory")
	}
	if out.Len() != 0 {
		t.Errorf("unexpected output: %s", out.String())
	}
	if err := Uninstall(false, &out); ctl.CodeOf(err) != ctl.CodePermission {
		t.Errorf("uninstall: err = %v, want permission error", err)
	}
}

func TestControlAndStatus(t *testing.T) {
	if err := Control("bogus"); ctl.CodeOf(err) != ctl.CodeUsage {
		t.Errorf("Control(bogus) = %v, want usage error", err)
	}
	st, err := Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	t.Logf("status: %+v", st)
}

// The offline upgrade finds the installed binary in what install wrote.
func TestExecFromInstalledConfig(t *testing.T) {
	i18n.SetLang("en")
	for _, goos := range []string{"linux", "darwin", "windows"} {
		for _, c := range goldenCases[goos] {
			p, err := BuildPlan(goos, c.o)
			if err != nil {
				t.Fatal(err)
			}
			var got string
			switch goos {
			case "linux":
				got = ExecFromUnit(p.Files[0].Content)
			case "darwin":
				got = ExecFromPlist(p.Files[0].Content)
			case "windows":
				got = ExecFromCommandLine(p.CommandLine)
			}
			if got != p.BinaryTarget {
				t.Errorf("%s/%s: %q, want %q", goos, c.name, got, p.BinaryTarget)
			}
		}
	}
	if ExecFromCommandLine(`"C:\Program Files\X\a b.exe" --data "D:\x y" service`) != `C:\Program Files\X\a b.exe` {
		t.Error("quoted Windows path")
	}
	if ExecFromUnit("[Service]\nExecStart=\"/opt/a b/advanced-wg\" service\n") != "/opt/a b/advanced-wg" {
		t.Error("quoted unit path")
	}
	if ExecFromUnit("[Unit]\n") != "" || ExecFromPlist("<plist/>") != "" {
		t.Error("missing program")
	}
}

// install --lang stores the language as the saved setting (which the service
// follows) instead of fixing it on the service command line.
func TestSaveLang(t *testing.T) {
	dir := t.TempDir()
	lang := func() string {
		st, err := config.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		return st.Settings().Language
	}
	for _, step := range []struct{ give, want string }{{"zh", "zh"}, {"", "zh"}, {"en", "en"}} {
		if err := saveLang(dir, step.give); err != nil {
			t.Fatal(err)
		}
		if got := lang(); got != step.want {
			t.Errorf("saveLang(%q): %q, want %q", step.give, got, step.want)
		}
	}
}
