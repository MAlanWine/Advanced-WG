//go:build linux

package core

import (
	"bytes"
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// procStartTime is field 22 of /proc/<pid>/stat (clock ticks since boot).
func procStartTime(pid int) int64 {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0
	}
	f := strings.Fields(s[i+1:])
	if len(f) < 20 { // fields after ')' start at field 3
		return 0
	}
	v, _ := strconv.ParseInt(f[19], 10, 64)
	return v
}

func verifyProcess(rec pidRecord) bool {
	dir := "/proc/" + strconv.Itoa(rec.PID)
	exe, err := os.Readlink(dir + "/exe")
	if err != nil {
		return false
	}
	exe = strings.TrimSuffix(exe, " (deleted)")
	if !samePath(exe, rec.Exe) {
		return false
	}
	cmd, err := os.ReadFile(dir + "/cmdline")
	if err != nil || !bytes.Contains(cmd, []byte(rec.Config)) {
		return false
	}
	return rec.Started == 0 || procStartTime(rec.PID) == rec.Started
}

func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
