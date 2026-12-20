//go:build !windows

package svcinstall

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"regexp"
	"runtime"
	"strings"
	"time"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

func currentIsAdmin() bool { return os.Geteuid() == 0 }

func replaceFile(tmp, dst string) error { return os.Rename(tmp, dst) }

// runCmd runs a command and returns its combined output.
func runCmd(argv ...string) (string, error) {
	b, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
	out := strings.TrimSpace(string(b))
	if err != nil {
		if out != "" {
			return out, fmt.Errorf("%s: %w: %s", strings.Join(argv, " "), err, out)
		}
		return out, fmt.Errorf("%s: %w", strings.Join(argv, " "), err)
	}
	return out, nil
}

func hasSystemd() bool {
	st, err := os.Stat("/run/systemd/system")
	return err == nil && st.IsDir()
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func errNoSystemd(p *Plan, src string) error {
	return ctl.New(ctl.CodeGeneral, fmt.Sprintf(i18n.T(
		"systemd was not found (/run/systemd/system does not exist), so the service cannot be registered automatically.\n"+
			"Set it up by hand under your init system (OpenRC, runit, s6, SysV init, ...):\n"+
			"  1. install -m 0755 %s %s\n"+
			"  2. mkdir -p -m 0700 %s\n"+
			"  3. have the init system run this command as root once the network is up, restarting it if it fails\n"+
			"     (it stays in the foreground, logs to stdout and stops cleanly on SIGTERM):\n"+
			"     %s",
		"未找到 systemd（/run/systemd/system 不存在），无法自动注册服务。\n"+
			"请在你的 init 系统（OpenRC、runit、s6、SysV init 等）下手动配置：\n"+
			"  1. install -m 0755 %s %s\n"+
			"  2. mkdir -p -m 0700 %s\n"+
			"  3. 让 init 系统在网络就绪后以 root 身份运行以下命令，并在失败时自动重启\n"+
			"     （该命令在前台运行，日志输出到 stdout，收到 SIGTERM 时正常退出）：\n"+
			"     %s"),
		shQuote(src), p.BinaryTarget, shQuote(p.DataDir), p.CommandLine))
}

func installPlatform(p *Plan, o Options, src string, out io.Writer) error {
	if runtime.GOOS == "linux" && !hasSystemd() {
		return errNoSystemd(p, src)
	}
	if o.Group != "" {
		if _, err := user.LookupGroup(o.Group); err != nil {
			return ctl.Errorf(ctl.CodeNotFound, i18n.T("group %q does not exist", "组 %q 不存在"), o.Group)
		}
	}
	for _, c := range p.Prepare {
		_, _ = runCmd(c...)
	}
	if err := copyBinary(src, p.BinaryTarget, out); err != nil {
		return err
	}
	if err := os.MkdirAll(p.DataDir, fs.FileMode(p.DataDirMode)); err != nil {
		return err
	}
	if err := importState(o.ImportFrom, p.DataDir, out); err != nil {
		return err
	}
	for _, f := range p.Files {
		if err := writeFileAtomic(f.Path, []byte(f.Content), fs.FileMode(f.Mode)); err != nil {
			return err
		}
		fmt.Fprintf(out, i18n.T("Wrote %s\n", "已写入 %s\n"), f.Path)
	}
	for _, c := range p.Commands {
		fmt.Fprintf(out, "$ %s\n", shJoin(c))
		var err error
		if len(c) > 1 && c[0] == "launchctl" && c[1] == "bootstrap" {
			err = launchctlBootstrap()
		} else {
			_, err = runCmd(c...)
		}
		if err != nil {
			return err
		}
	}
	if o.NoStart {
		fmt.Fprintln(out, i18n.T("Installed (not started). Start it with: advanced-wg service start",
			"已安装（未启动）。启动：advanced-wg service start"))
	} else {
		fmt.Fprintln(out, i18n.T("Installed and started. Check it with: advanced-wg service status",
			"已安装并启动。查看状态：advanced-wg service status"))
	}
	return nil
}

// launchctlBootstrap loads the plist, retrying while a previous instance is
// still being unloaded.
func launchctlBootstrap() error {
	var err error
	for i := 0; i < 5; i++ {
		if _, err = runCmd("launchctl", "bootstrap", "system", DarwinPlist); err == nil {
			return nil
		}
		time.Sleep(time.Second)
	}
	return err
}

func launchdLoaded() (string, bool) {
	out, err := runCmd("launchctl", "print", "system/"+LaunchdLabel)
	return out, err == nil
}

var launchdStateRe = regexp.MustCompile(`(?m)^\s*state\s*=\s*(\S+)`)

// installedDataDir is the --data of the installed service (or the default).
func installedDataDir() string {
	var d string
	switch runtime.GOOS {
	case "linux":
		if b, err := os.ReadFile(LinuxUnit); err == nil {
			d = DataDirFromUnit(string(b))
		}
	case "darwin":
		if b, err := os.ReadFile(DarwinPlist); err == nil {
			d = DataDirFromPlist(string(b))
		}
	}
	if d == "" {
		d = config.SystemDirFor(runtime.GOOS)
	}
	return d
}

func removeFile(p string, out io.Writer) (bool, error) {
	err := os.Remove(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	fmt.Fprintf(out, i18n.T("Removed %s\n", "已删除 %s\n"), p)
	return true, nil
}

func uninstallPlatform(purge bool, out io.Writer) error {
	dataDir := installedDataDir()
	found := false
	switch runtime.GOOS {
	case "linux":
		if exists(LinuxUnit) {
			found = true
			_, _ = runCmd("systemctl", "disable", "--now", ServiceName)
			fmt.Fprintf(out, i18n.T("Stopped and disabled %s\n", "已停止并禁用 %s\n"), ServiceName)
		}
		removed, err := removeFile(LinuxUnit, out)
		if err != nil {
			return err
		}
		if removed {
			_, _ = runCmd("systemctl", "daemon-reload")
			_, _ = runCmd("systemctl", "reset-failed", ServiceName)
		}
		bin, err := removeFile(LinuxBinary, out)
		if err != nil {
			return err
		}
		found = found || bin
	case "darwin":
		if exists(DarwinPlist) {
			found = true
			_, _ = runCmd("launchctl", "bootout", "system/"+LaunchdLabel)
			fmt.Fprintf(out, i18n.T("Stopped %s\n", "已停止 %s\n"), LaunchdLabel)
		}
		if _, err := removeFile(DarwinPlist, out); err != nil {
			return err
		}
		bin, err := removeFile(DarwinBinary, out)
		if err != nil {
			return err
		}
		found = found || bin
	}
	if purge {
		return purgeDataDir(dataDir, out)
	}
	if !found {
		return errNotInstalled()
	}
	if exists(dataDir) {
		fmt.Fprintf(out, i18n.T("Kept data directory %s (use --purge to delete it)\n", "已保留数据目录 %s（使用 --purge 删除）\n"), dataDir)
	}
	return nil
}

func controlPlatform(action string) error {
	switch runtime.GOOS {
	case "linux":
		if !exists(LinuxUnit) {
			return errNotInstalled()
		}
		if !isAdmin() {
			return errNotAdmin(runtime.GOOS)
		}
		_, err := runCmd("systemctl", "--no-ask-password", action, ServiceName)
		return err
	case "darwin":
		if !exists(DarwinPlist) {
			return errNotInstalled()
		}
		if !isAdmin() {
			return errNotAdmin(runtime.GOOS)
		}
		_, loaded := launchdLoaded()
		switch action {
		case "stop":
			if !loaded {
				return nil
			}
			_, err := runCmd("launchctl", "bootout", "system/"+LaunchdLabel)
			return err
		case "restart":
			if loaded {
				_, err := runCmd("launchctl", "kickstart", "-k", "system/"+LaunchdLabel)
				return err
			}
		}
		if !loaded {
			if err := launchctlBootstrap(); err != nil {
				return err
			}
		}
		_, err := runCmd("launchctl", "kickstart", "system/"+LaunchdLabel)
		return err
	}
	return usage("the service is not supported on %s", "不支持在 %s 上使用服务", runtime.GOOS)
}

func statusPlatform() (*State, error) {
	switch runtime.GOOS {
	case "linux":
		if !exists(LinuxUnit) {
			return &State{}, nil
		}
		// is-active exits non-zero when the unit is not active; the output still tells the state
		out, err := runCmd("systemctl", "is-active", ServiceName)
		st := &State{Installed: true, Detail: firstLine(out)}
		if st.Detail == "" && err != nil {
			st.Detail = err.Error()
		}
		st.Running = st.Detail == "active"
		return st, nil
	case "darwin":
		if !exists(DarwinPlist) {
			return &State{}, nil
		}
		out, loaded := launchdLoaded()
		if !loaded {
			return &State{Installed: true, Detail: "not loaded"}, nil
		}
		st := &State{Installed: true, Detail: "loaded"}
		if m := launchdStateRe.FindStringSubmatch(out); m != nil {
			st.Detail = m[1]
			st.Running = m[1] == "running"
		}
		return st, nil
	}
	return nil, usage("the service is not supported on %s", "不支持在 %s 上使用服务", runtime.GOOS)
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(s)
}
