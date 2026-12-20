//go:build !windows

package upgrade

import (
	"os"
	"path/filepath"
	"testing"

	"advancedwg/internal/ctl"
)

func TestCheckFileTrust(t *testing.T) {
	p := filepath.Join(t.TempDir(), "advanced-wg")
	if err := os.WriteFile(p, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.Chmod(p, 0o755)
	fi, _ := os.Stat(p)
	// owned by this process's user (root: root only)
	if err := CheckFileTrust(fi); err != nil {
		t.Fatalf("own 0755 file: %v", err)
	}
	for _, mode := range []os.FileMode{0o775, 0o757} {
		os.Chmod(p, mode)
		fi, _ = os.Stat(p)
		if err := CheckFileTrust(fi); ctl.CodeOf(err) != ctl.CodePermission {
			t.Errorf("mode %o: %v", mode, err)
		}
	}
}

// The directory of the replaced binary must not be writable by others
// (review finding 11): a user could swap the staged copy.
func TestCheckDirTrust(t *testing.T) {
	dir := t.TempDir() // owned by this user
	os.Chmod(dir, 0o755)
	if err := CheckDirTrust(dir); err != nil {
		t.Fatalf("own 0755 directory: %v", err)
	}
	for _, mode := range []os.FileMode{0o775, 0o777, 0o1777} {
		os.Chmod(dir, mode)
		if err := CheckDirTrust(dir); ctl.CodeOf(err) != ctl.CodePermission {
			t.Errorf("mode %o: %v", mode, err)
		}
	}
	os.Chmod(dir, 0o755)
	// a root-owned system directory is fine
	if err := CheckDirTrust("/"); err != nil && os.Geteuid() == 0 {
		t.Errorf("/: %v", err)
	}
}

// A file owned by this (non-root) user passes only for a non-root process.
func TestCheckFileTrustOwnUser(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	os.WriteFile(p, []byte("x"), 0o644)
	os.Chmod(p, 0o644)
	fi, _ := os.Stat(p)
	if err := CheckFileTrust(fi); err != nil {
		t.Fatalf("own file (euid %d): %v", os.Geteuid(), err)
	}
}
