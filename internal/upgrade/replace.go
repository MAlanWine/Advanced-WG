package upgrade

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

// Style is how the installed binary is replaced.
type Style string

const (
	// StyleRename (Linux, macOS): the new binary is copied next to the old
	// one and renamed over it; the old one is kept as <exe>.old (hard link
	// or copy). Running processes keep their (now unlinked) image.
	StyleRename Style = "rename"
	// StyleWindows: a running .exe cannot be overwritten or deleted, but it
	// can be renamed: the running binary is renamed to <exe>.old and the new
	// one is renamed into place.
	StyleWindows Style = "windows"
)

// DefaultStyle is the replacement style of this OS.
func DefaultStyle() Style { return StyleFor(runtime.GOOS) }

// StyleFor is the replacement style used on goos.
func StyleFor(goos string) Style {
	if goos == "windows" {
		return StyleWindows
	}
	return StyleRename
}

// BackupPath is the preferred backup name of exe.
func BackupPath(exe string) string { return exe + ".old" }

// stagePrefix is the name prefix of staged copies in the binary's directory.
func stagePrefix(exe string) string {
	base := filepath.Base(exe)
	return "." + strings.TrimSuffix(base, filepath.Ext(base)) + ".upgrade-"
}

func randSuffix() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Staged is a copy of the new binary in the directory of the installed one
// (same file system, so the final rename is atomic). It is what gets
// checked and installed, so a later change of the source file cannot slip in.
type Staged struct {
	Path string // the staged copy
	Exe  string // the installed binary it replaces
}

// Stage copies src next to exe. check (optional) inspects the opened
// source file (owner, mode) before anything is copied from that same handle.
func Stage(exe, src string, check func(fs.FileInfo) error) (*Staged, error) {
	f, err := os.Open(src)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ctl.Errorf(ctl.CodeUsage, i18n.T("the new binary does not exist: %s", "新程序不存在：%s"), src)
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, ctl.Errorf(ctl.CodeUsage, i18n.T("the new binary is not a regular file: %s", "新程序不是普通文件：%s"), src)
	}
	if check != nil {
		if err := check(fi); err != nil {
			return nil, err
		}
	}
	mode := fs.FileMode(0o755)
	if st, err := os.Stat(exe); err == nil {
		mode = st.Mode().Perm()
	}
	dir := filepath.Dir(exe)
	tmp := filepath.Join(dir, stagePrefix(exe)+randSuffix()+filepath.Ext(exe))
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		return nil, fmt.Errorf("%s%s: %w", i18n.T("cannot write to the directory of the installed binary ", "无法写入已安装程序所在目录 "), dir, err)
	}
	_, err = io.Copy(out, f)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, mode)
	}
	if err != nil {
		os.Remove(tmp)
		return nil, err
	}
	return &Staged{Path: tmp, Exe: exe}, nil
}

// Abort removes the staged copy.
func (s *Staged) Abort() {
	if s != nil {
		_ = os.Remove(s.Path)
	}
}

// Commit installs the staged copy over Exe and returns where the previous
// binary is kept.
func (s *Staged) Commit(style Style) (string, error) {
	var backup string
	var err error
	if style == StyleWindows {
		backup, err = commitWindows(s.Exe, s.Path)
	} else {
		backup, err = commitRename(s.Exe, s.Path)
	}
	if err != nil {
		s.Abort()
	}
	return backup, err
}

// commitRename: <exe>.old = hard link (or copy) of exe; rename tmp over exe.
func commitRename(exe, tmp string) (string, error) {
	backup := BackupPath(exe)
	if err := os.Remove(backup); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%s%s: %w", i18n.T("cannot remove the previous backup ", "无法删除旧的备份 "), backup, err)
	}
	if err := os.Link(exe, backup); err != nil {
		if err := copyFile(exe, backup); err != nil {
			return "", fmt.Errorf("%s%s: %w", i18n.T("cannot back up the installed binary to ", "无法备份已安装程序到 "), backup, err)
		}
	}
	if err := os.Rename(tmp, exe); err != nil {
		return "", fmt.Errorf("%s%s: %w", i18n.T("cannot replace ", "无法替换 "), exe, err)
	}
	syncDir(filepath.Dir(exe))
	return backup, nil
}

// commitWindows: rename the (running) exe to <exe>.old, then tmp to exe.
func commitWindows(exe, tmp string) (string, error) {
	backup := ""
	for i := 0; i < 10; i++ {
		cand := BackupPath(exe)
		if i > 0 {
			cand = fmt.Sprintf("%s.%d", cand, i)
		}
		if err := os.Remove(cand); err == nil || errors.Is(err, fs.ErrNotExist) {
			backup = cand
			break
		}
		// still locked (a previous binary is running from it): try the next name
	}
	if backup == "" {
		return "", ctl.Errorf(ctl.CodeGeneral, i18n.T(
			"cannot free a backup name next to %s (%s and .old.1-.old.9 are in use; reboot or delete them)",
			"无法在 %s 旁边找到可用的备份文件名（%s 和 .old.1-.old.9 均被占用；请重启或删除它们）"), exe, BackupPath(exe))
	}
	if err := os.Rename(exe, backup); err != nil {
		return "", fmt.Errorf("%s%s: %w", i18n.T("cannot move the installed binary aside: ", "无法移开已安装程序："), exe, err)
	}
	if err := os.Rename(tmp, exe); err != nil {
		_ = os.Rename(backup, exe)
		return "", fmt.Errorf("%s%s: %w", i18n.T("cannot replace ", "无法替换 "), exe, err)
	}
	return backup, nil
}

// Restore puts backup back as exe (rollback). With StyleRename the backup
// is kept; with StyleWindows the failed binary (possibly running: the
// helper) is renamed to <exe>.failed-<time> and deleted when possible.
func Restore(exe, backup string, style Style) error {
	if _, err := os.Stat(backup); err != nil {
		return fmt.Errorf("%s%s: %w", i18n.T("the backup is missing: ", "备份不存在："), backup, err)
	}
	if style == StyleWindows {
		failed := fmt.Sprintf("%s.failed-%d", exe, time.Now().UnixNano())
		moved := false
		if _, err := os.Stat(exe); err == nil {
			if err := os.Rename(exe, failed); err != nil {
				return fmt.Errorf("%s%s: %w", i18n.T("cannot move the failed binary aside: ", "无法移开失败的程序："), exe, err)
			}
			moved = true
		}
		if err := os.Rename(backup, exe); err != nil {
			if moved {
				_ = os.Rename(failed, exe)
			}
			return fmt.Errorf("%s%s: %w", i18n.T("cannot restore ", "无法恢复 "), exe, err)
		}
		if moved {
			_ = os.Remove(failed) // fails while the helper runs from it: removed at the next service start
		}
		return nil
	}
	tmp := filepath.Join(filepath.Dir(exe), stagePrefix(exe)+randSuffix()+filepath.Ext(exe))
	if err := copyFile(backup, tmp); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("%s%s: %w", i18n.T("cannot copy the backup ", "无法复制备份 "), backup, err)
	}
	if err := os.Rename(tmp, exe); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("%s%s: %w", i18n.T("cannot restore ", "无法恢复 "), exe, err)
	}
	syncDir(filepath.Dir(exe))
	return nil
}

// CleanupLeftovers removes staged copies and failed binaries left next to
// exe, and with StyleWindows and removeBackups also <exe>.old*. It returns
// the removed files (files that are still in use are skipped).
func CleanupLeftovers(exe string, style Style, removeBackups bool) []string {
	var removed []string
	try := func(pattern string) {
		files, _ := filepath.Glob(pattern)
		for _, f := range files {
			if os.Remove(f) == nil {
				removed = append(removed, f)
			}
		}
	}
	try(filepath.Join(filepath.Dir(exe), stagePrefix(exe)+"*"))
	try(exe + ".failed-*")
	if style == StyleWindows && removeBackups {
		try(BackupPath(exe))
		try(BackupPath(exe) + ".*")
	}
	return removed
}

// copyFile copies src to dst (created with src's permissions) and syncs it.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, fi.Mode().Perm())
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(dst, fi.Mode().Perm())
	}
	return err
}

// syncDir flushes a directory entry change (best effort; a no-op on Windows).
func syncDir(dir string) {
	if runtime.GOOS == "windows" {
		return
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}

// SamePath reports whether a and b name the same file (symlinks resolved;
// case-insensitive on Windows and macOS).
func SamePath(a, b string) bool {
	if ca, err := filepath.EvalSymlinks(a); err == nil {
		a = ca
	}
	if cb, err := filepath.EvalSymlinks(b); err == nil {
		b = cb
	}
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		if strings.EqualFold(a, b) {
			return true
		}
	} else if a == b {
		return true
	}
	sa, err1 := os.Stat(a)
	sb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(sa, sb)
}

// Executable is this process's binary with symlinks resolved.
func Executable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	return filepath.Abs(exe)
}
