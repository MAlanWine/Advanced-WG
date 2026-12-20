package fwcheck

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Runner abstracts the only two kinds of side effect-free access the checker
// needs: reading small files under /proc and running read-only listing
// commands. Tests substitute a fake; production code uses OSRunner.
type Runner interface {
	// ReadFile returns the contents of a file (used for /proc/sys/...).
	ReadFile(path string) ([]byte, error)
	// Run executes name (as returned by LookPath) with args, without a
	// shell, and returns its standard output. A non-nil error should carry
	// the command's standard error text so permission problems can be told
	// apart from other failures.
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
	// LookPath finds an executable like exec.LookPath.
	LookPath(name string) (string, error)
}

// OSRunner is the real Runner. It runs commands directly (no shell) in the C
// locale, so that the output of tools such as ufw is not translated.
type OSRunner struct{}

// ReadFile implements Runner.
func (OSRunner) ReadFile(path string) ([]byte, error) { return os.ReadFile(path) }

// sbinDirs are searched when a tool is not on PATH: services and non-login
// shells often run without /usr/sbin in PATH, where the firewall tools live.
var sbinDirs = []string{"/usr/sbin", "/sbin", "/usr/local/sbin", "/usr/bin", "/bin"}

// LookPath implements Runner. It falls back to the usual sbin directories.
func (OSRunner) LookPath(name string) (string, error) {
	p, err := exec.LookPath(name)
	if err == nil {
		return p, nil
	}
	if strings.ContainsRune(name, '/') {
		return "", err
	}
	for _, d := range sbinDirs {
		c := d + "/" + name
		if st, e := os.Stat(c); e == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
			return c, nil
		}
	}
	return "", err
}

// Run implements Runner.
func (OSRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = cLocaleEnv(os.Environ())
	cmd.WaitDelay = time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return out, fmt.Errorf("%w: %s", err, msg)
		}
		return out, err
	}
	return out, nil
}

// cLocaleEnv drops locale variables and forces LC_ALL=C.
func cLocaleEnv(env []string) []string {
	out := make([]string, 0, len(env)+2)
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if k == "LANG" || k == "LANGUAGE" || strings.HasPrefix(k, "LC_") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "LC_ALL=C", "LANG=C")
}

// isPermission reports whether err looks like "you must be root".
func isPermission(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, fs.ErrPermission) {
		return true
	}
	s := strings.ToLower(err.Error())
	for _, k := range []string{
		"permission denied",
		"operation not permitted",
		"must be root",
		"need to be root",
		"are you root",
		"requires root",
	} {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}
