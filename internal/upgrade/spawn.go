package upgrade

// HelperCommand is the hidden subcommand the service starts (from the new
// binary) to restart it and check the result.
const HelperCommand = "upgrade-helper"

// HelperArgs are the arguments of the helper (after the binary).
func HelperArgs(dataDir, endpoint string) []string {
	return []string{HelperCommand, "--data", dataDir, "--socket", endpoint}
}

// HelperUnit is the name of the transient systemd unit of the helper.
func HelperUnit(stamp string) string { return "advanced-wg-upgrade-" + stamp }

// HelperArgv is the full command line that starts the helper on goos:
//   - linux: through systemd-run, so the helper runs in its own transient
//     unit, outside the service's cgroup (KillMode=control-group would kill
//     it together with the old service);
//   - darwin: the binary itself, started in a new session (setsid) so
//     launchd's process-group kill of the stopping job does not reach it;
//   - windows: the binary itself, started detached, in a new process group
//     and outside any job object (xray's kill-on-close job is never inherited).
func HelperArgv(goos, exe string, args []string, unit string) []string {
	var argv []string
	if goos == "linux" {
		argv = []string{"systemd-run", "--unit", unit, "--collect", "--quiet",
			"--description=Advanced-WG upgrade helper"}
	}
	argv = append(argv, exe)
	return append(argv, args...)
}
