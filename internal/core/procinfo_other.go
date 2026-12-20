//go:build !linux && !windows

package core

import (
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

func ps(pid int, field string) string {
	out, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", field+"=").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// procStartTime: the start time as printed by ps (seconds resolution is
// enough to tell a reused PID apart), hashed into an int64.
func procStartTime(pid int) int64 {
	s := ps(pid, "lstart")
	if s == "" {
		return 0
	}
	var h int64 = 1469598103934665603
	for _, c := range []byte(s) {
		h = (h ^ int64(c)) * 1099511628211
	}
	if h == 0 {
		h = 1
	}
	return h
}

func verifyProcess(rec pidRecord) bool {
	// On macOS "comm" is the full path of the executable.
	if comm := ps(rec.PID, "comm"); comm == "" || !samePath(comm, rec.Exe) {
		return false
	}
	if args := ps(rec.PID, "args"); !strings.Contains(args, rec.Config) {
		return false
	}
	return rec.Started == 0 || procStartTime(rec.PID) == rec.Started
}

func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
