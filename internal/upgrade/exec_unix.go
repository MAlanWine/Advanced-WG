//go:build !windows

package upgrade

import (
	"io/fs"
	"os"
	"os/exec"
	"syscall"

	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

func hideWindow(*exec.Cmd) {}

// trustedOwner: root, or the user this process runs as (root: root only).
func trustedOwner(uid uint32) bool { return uid == 0 || int(uid) == os.Geteuid() }

// CheckFileTrust refuses a new binary that another user could have
// written: it must be owned by root (or, for a process that does not run
// as root, by its own user) and must not be writable by group or others.
// The service runs it as root.
func CheckFileTrust(fi fs.FileInfo) error {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return ctl.New(ctl.CodePermission, i18n.T("cannot determine the owner of the new binary", "无法确定新程序的属主"))
	}
	if !trustedOwner(st.Uid) {
		return ctl.Errorf(ctl.CodePermission, i18n.T(
			"the new binary must be owned by root (it is owned by uid %d): sudo chown root: FILE",
			"新程序的属主必须是 root（当前为 uid %d）：sudo chown root: 文件"), st.Uid)
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return ctl.Errorf(ctl.CodePermission, i18n.T(
			"the new binary must not be writable by group or others (mode %04o): sudo chmod go-w FILE",
			"新程序不得允许组或其他用户写入（权限 %04o）：sudo chmod go-w 文件"), fi.Mode().Perm())
	}
	return nil
}

// CheckDirTrust refuses to upgrade a binary whose directory another user
// can write to (e.g. a Homebrew-owned /usr/local/bin): that user could swap
// the staged copy between the check and the final rename. The directory
// must be owned by root (or this process's user) and not writable by group
// or others (a sticky directory is refused too).
func CheckDirTrust(dir string) error {
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || !trustedOwner(st.Uid) || fi.Mode().Perm()&0o022 != 0 {
		uid := -1
		if ok {
			uid = int(st.Uid)
		}
		return ctl.Errorf(ctl.CodePermission, i18n.T(
			"the directory of the installed binary, %s (owner uid %d, mode %04o), can be written by other users, who could swap the binary during the upgrade: make it root-owned and not group/world-writable (sudo chown root: DIR; sudo chmod go-w DIR), or replace the binary by hand",
			"已安装程序所在目录 %s（属主 uid %d，权限 %04o）可被其他用户写入，升级过程中程序可能被调换：请将其属主改为 root 并去掉组/其他用户写权限（sudo chown root: 目录；sudo chmod go-w 目录），或手动替换程序"),
			dir, uid, fi.Mode().Perm())
	}
	return nil
}

// CheckDetachable: on Unix the helper is always started outside the
// service's lifetime (systemd-run / setsid).
func CheckDetachable() error { return nil }
