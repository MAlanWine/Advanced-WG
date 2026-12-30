//go:build windows

package svcinstall

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

func currentIsAdmin() bool { return windows.GetCurrentProcessToken().IsElevated() }

// replaceFile renames tmp over dst. A running executable cannot be
// overwritten but can be renamed: if dst is locked it is moved aside first
// and deleted at the next reboot.
func replaceFile(tmp, dst string) error {
	err := os.Rename(tmp, dst)
	if err == nil {
		return nil
	}
	if _, serr := os.Stat(dst); serr != nil {
		return err
	}
	old := dst + ".old"
	if os.Remove(old) != nil && exists(old) {
		old = fmt.Sprintf("%s.old-%d", dst, time.Now().UnixNano())
	}
	if rerr := os.Rename(dst, old); rerr != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Rename(old, dst)
		return err
	}
	deleteLater(old)
	return nil
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// deleteLater removes p now if possible, else at the next reboot.
func deleteLater(p string) {
	if os.Remove(p) == nil {
		return
	}
	if from, err := windows.UTF16PtrFromString(p); err == nil {
		_ = windows.MoveFileEx(from, nil, windows.MOVEFILE_DELAY_UNTIL_REBOOT)
	}
}

func isAccessDenied(err error) bool { return errors.Is(err, windows.ERROR_ACCESS_DENIED) }

func scmErr(err error) error {
	if isAccessDenied(err) {
		return errNotAdmin("windows")
	}
	return err
}

// stopService stops s and waits until it has stopped.
func stopService(s *mgr.Service, out io.Writer) error {
	st, err := s.Query()
	if err != nil {
		return scmErr(err)
	}
	if st.State == svc.Stopped {
		return nil
	}
	if st.State != svc.StopPending {
		if _, err := s.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
			return scmErr(err)
		}
	}
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		if st, err = s.Query(); err != nil {
			return err
		}
		if st.State == svc.Stopped {
			fmt.Fprintf(out, i18n.T("Stopped service %s\n", "已停止服务 %s\n"), s.Name)
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return ctl.Errorf(ctl.CodeGeneral, i18n.T("service %s did not stop in time", "服务 %s 未能及时停止"), s.Name)
}

// startService starts s and waits until it runs.
func startService(s *mgr.Service) error {
	st, err := s.Query()
	if err != nil {
		return scmErr(err)
	}
	if st.State == svc.Running {
		return nil
	}
	if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return scmErr(err)
	}
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		if st, err = s.Query(); err != nil {
			return err
		}
		switch st.State {
		case svc.Running:
			return nil
		case svc.Stopped:
			return ctl.Errorf(ctl.CodeGeneral, i18n.T(
				"service %s stopped right after starting (exit code %d); see service.log in the data directory",
				"服务 %s 启动后立即停止（退出码 %d）；请查看数据目录中的 service.log"), s.Name, st.ServiceSpecificExitCode)
		}
		time.Sleep(100 * time.Millisecond)
	}
	return ctl.Errorf(ctl.CodeGeneral, i18n.T("service %s did not start in time", "服务 %s 未能及时启动"), s.Name)
}

// applyDirACL restricts dir to SYSTEM and Administrators (protected DACL,
// inherited by its contents).
func applyDirACL(dir string) error {
	sd, err := windows.SecurityDescriptorFromString(DataDirSDDL)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

const envKey = `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`

// updateSystemPath adds (or removes) dir in the machine PATH, keeping the
// value type (REG_EXPAND_SZ) and unexpanded entries.
func updateSystemPath(dir string, add bool) (bool, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, envKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return false, err
	}
	defer k.Close()
	v, typ, err := k.GetStringValue("Path")
	if errors.Is(err, registry.ErrNotExist) {
		v, typ, err = "", registry.EXPAND_SZ, nil
	}
	if err != nil {
		return false, err
	}
	var nv string
	var changed bool
	if add {
		nv, changed = pathListAdd(v, dir)
	} else {
		nv, changed = pathListRemove(v, dir)
	}
	if !changed {
		return false, nil
	}
	if typ == registry.SZ {
		err = k.SetStringValue("Path", nv)
	} else {
		err = k.SetExpandStringValue("Path", nv)
	}
	if err != nil {
		return false, err
	}
	broadcastEnvChange()
	return true, nil
}

// broadcastEnvChange tells running programs (Explorer) that the environment
// changed (best effort).
func broadcastEnvChange() {
	const (
		hwndBroadcast   = 0xffff
		wmSettingChange = 0x001A
		smtoAbortIfHung = 0x0002
	)
	env, err := windows.UTF16PtrFromString("Environment")
	if err != nil {
		return
	}
	proc := windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")
	if proc.Find() != nil {
		return
	}
	var result uintptr
	_, _, _ = proc.Call(hwndBroadcast, wmSettingChange, 0, uintptr(unsafe.Pointer(env)), smtoAbortIfHung, 5000, uintptr(unsafe.Pointer(&result)))
}

func serviceConfig(p *Plan) mgr.Config {
	return mgr.Config{
		ServiceType:      windows.SERVICE_WIN32_OWN_PROCESS,
		StartType:        mgr.StartAutomatic,
		ErrorControl:     mgr.ErrorNormal,
		DisplayName:      p.DisplayName,
		Description:      p.Description,
		ServiceStartName: "LocalSystem",
	}
}

func installPlatform(p *Plan, o Options, src string, out io.Writer) error {
	m, err := mgr.Connect()
	if err != nil {
		return scmErr(err)
	}
	defer m.Disconnect()
	s, err := m.OpenService(ServiceName)
	existing := err == nil
	if existing {
		defer func() { s.Close() }()
		// the running service locks its executable
		if err := stopService(s, out); err != nil {
			return err
		}
	}
	if err := copyBinary(src, p.BinaryTarget, out); err != nil {
		return err
	}
	if err := os.MkdirAll(p.DataDir, 0o700); err != nil {
		return err
	}
	if err := applyDirACL(p.DataDir); err != nil {
		return fmt.Errorf("%s%s: %w", i18n.T("cannot set the ACL of ", "无法设置 ACL："), p.DataDir, err)
	}
	fmt.Fprintf(out, i18n.T("Data directory %s (SYSTEM and Administrators only)\n", "数据目录 %s（仅 SYSTEM 和 Administrators 可访问）\n"), p.DataDir)
	if err := importState(o.ImportFrom, p.DataDir, out); err != nil {
		return err
	}
	if err := saveLang(p.DataDir, p.Lang); err != nil {
		return err
	}
	cfg := serviceConfig(p)
	if existing {
		cfg.BinaryPathName = p.CommandLine
		if err := s.UpdateConfig(cfg); err != nil {
			return scmErr(err)
		}
		fmt.Fprintf(out, i18n.T("Updated service %s\n", "已更新服务 %s\n"), ServiceName)
	} else {
		s, err = m.CreateService(ServiceName, p.BinaryTarget, cfg, p.Args...)
		if err != nil {
			return scmErr(err)
		}
		defer s.Close()
		fmt.Fprintf(out, i18n.T("Registered service %s\n", "已注册服务 %s\n"), ServiceName)
	}
	var ra []mgr.RecoveryAction
	for _, d := range p.Restarts {
		ra = append(ra, mgr.RecoveryAction{Type: mgr.ServiceRestart, Delay: d})
	}
	if err := s.SetRecoveryActions(ra, uint32(p.ResetPeriod/time.Second)); err != nil {
		return err
	}
	// also restart after a clean exit with an error code, not only after a crash
	if err := s.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		return err
	}
	if changed, err := updateSystemPath(p.PathEntry, true); err != nil {
		fmt.Fprintf(out, i18n.T("Warning: could not add %s to the system PATH: %v\n", "警告：无法将 %s 加入系统 PATH：%v\n"), p.PathEntry, err)
	} else if changed {
		fmt.Fprintf(out, i18n.T("Added %s to the system PATH (open a new terminal to use it)\n", "已将 %s 加入系统 PATH（新开终端后生效）\n"), p.PathEntry)
	}
	if o.NoStart {
		fmt.Fprintln(out, i18n.T("Installed (not started). Start it with: advanced-wg service start",
			"已安装（未启动）。启动：advanced-wg service start"))
		return nil
	}
	if err := startService(s); err != nil {
		return err
	}
	fmt.Fprintln(out, i18n.T("Installed and started. Check it with: advanced-wg service status",
		"已安装并启动。查看状态：advanced-wg service status"))
	return nil
}

func uninstallPlatform(purge bool, out io.Writer) error {
	m, err := mgr.Connect()
	if err != nil {
		return scmErr(err)
	}
	defer m.Disconnect()
	dataDir := config.SystemDirFor("windows")
	found := false
	if s, err := m.OpenService(ServiceName); err == nil {
		found = true
		if cfg, err := s.Config(); err == nil {
			if argv, err := windows.DecomposeCommandLine(cfg.BinaryPathName); err == nil {
				if d := dataDirFromArgs(argv); d != "" {
					dataDir = d
				}
			}
		}
		if err := stopService(s, out); err != nil {
			s.Close()
			return err
		}
		err := s.Delete()
		s.Close()
		if err != nil && !errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
			return scmErr(err)
		}
		fmt.Fprintf(out, i18n.T("Removed service %s\n", "已删除服务 %s\n"), ServiceName)
	}
	dir := WindowsInstallDir()
	bin := filepath.Join(dir, "advanced-wg.exe")
	if exists(bin) {
		found = true
		if err := os.Remove(bin); err != nil {
			// running (e.g. this very process): delete at the next reboot
			deleteLater(bin)
			fmt.Fprintf(out, i18n.T("%s is in use; it will be deleted at the next reboot\n", "%s 正在使用，将在下次重启时删除\n"), bin)
		} else {
			fmt.Fprintf(out, i18n.T("Removed %s\n", "已删除 %s\n"), bin)
		}
	}
	if olds, _ := filepath.Glob(bin + ".old*"); len(olds) > 0 {
		for _, f := range olds {
			deleteLater(f)
		}
	}
	_ = os.Remove(dir) // only if empty
	if changed, err := updateSystemPath(dir, false); err != nil {
		fmt.Fprintf(out, i18n.T("Warning: could not update the system PATH: %v\n", "警告：无法更新系统 PATH：%v\n"), err)
	} else if changed {
		found = true
		fmt.Fprintf(out, i18n.T("Removed %s from the system PATH\n", "已从系统 PATH 中移除 %s\n"), dir)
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

// openService opens the service with only the given rights, so that status
// works without elevation.
func openService(access uint32) (*mgr.Service, func(), error) {
	h, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return nil, nil, scmErr(err)
	}
	name, _ := windows.UTF16PtrFromString(ServiceName)
	sh, err := windows.OpenService(h, name, access)
	if err != nil {
		windows.CloseServiceHandle(h)
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return nil, nil, errNotInstalled()
		}
		return nil, nil, scmErr(err)
	}
	s := &mgr.Service{Name: ServiceName, Handle: sh}
	return s, func() { s.Close(); windows.CloseServiceHandle(h) }, nil
}

func controlPlatform(action string) error {
	s, closer, err := openService(windows.SERVICE_START | windows.SERVICE_STOP | windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return err
	}
	defer closer()
	switch action {
	case "start":
		return startService(s)
	case "stop":
		return stopService(s, io.Discard)
	default:
		if err := stopService(s, io.Discard); err != nil {
			return err
		}
		return startService(s)
	}
}

func stateName(s svc.State) string {
	switch s {
	case svc.Stopped:
		return "stopped"
	case svc.StartPending:
		return "start pending"
	case svc.StopPending:
		return "stop pending"
	case svc.Running:
		return "running"
	case svc.ContinuePending:
		return "continue pending"
	case svc.PausePending:
		return "pause pending"
	case svc.Paused:
		return "paused"
	}
	return fmt.Sprintf("state %d", s)
}

func statusPlatform() (*State, error) {
	s, closer, err := openService(windows.SERVICE_QUERY_STATUS)
	if ctl.CodeOf(err) == ctl.CodeNotFound {
		return &State{}, nil
	}
	if err != nil {
		if ctl.CodeOf(err) == ctl.CodePermission {
			return &State{Installed: true, Detail: err.Error()}, nil
		}
		return nil, err
	}
	defer closer()
	st, err := s.Query()
	if err != nil {
		return &State{Installed: true, Detail: err.Error()}, nil
	}
	return &State{Installed: true, Running: st.State == svc.Running, Detail: stateName(st.State)}, nil
}

// ManagedPID returns the PID of the installed service's process as the
// service control manager knows it (0 if it is not running).
func ManagedPID() (int, error) {
	s, closer, err := openService(windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return 0, err
	}
	defer closer()
	st, err := s.Query()
	if err != nil {
		return 0, err
	}
	return int(st.ProcessId), nil
}

// InstalledBinary returns the binary the installed service runs
// (installed false if the service is not installed).
func InstalledBinary() (path string, installed bool, err error) {
	s, closer, err := openService(windows.SERVICE_QUERY_CONFIG)
	if ctl.CodeOf(err) == ctl.CodeNotFound {
		return "", false, nil
	}
	if err != nil {
		return "", true, err
	}
	defer closer()
	cfg, err := s.Config()
	if err != nil {
		return "", true, err
	}
	if p := ExecFromCommandLine(cfg.BinaryPathName); p != "" {
		return p, true, nil
	}
	return "", true, fmt.Errorf("service %s: no program in %q", ServiceName, cfg.BinaryPathName)
}

// RestartForUpgrade restarts the installed service for `advanced-wg
// upgrade`: an SCM stop (the service gets its stop request and has up to
// its wait hint for the upgrade shutdown), then a start.
func RestartForUpgrade() error { return Control("restart") }
