//go:build windows

package upgrade

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"advancedwg/internal/ctl"
)

// While the service has the result file open for reading, the helper's
// atomic write must still succeed (review finding 7).
func TestWriteResultWhileOpen(t *testing.T) {
	dir := t.TempDir()
	r := &ResultFile{UpgradeResult: ctl.UpgradeResult{Time: time.Now().UTC(), From: "1", To: "2", OK: true}}
	if err := WriteResult(dir, r); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(ResultPath(dir)) // no FILE_SHARE_DELETE: a rename over it fails
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(150 * time.Millisecond)
		f.Close()
	}()
	r.OK = false
	if err := WriteResult(dir, r); err != nil {
		t.Fatalf("write while the file is open: %v", err)
	}
	if got, _ := ReadResult(dir); got == nil || got.OK {
		t.Fatalf("result %+v", got)
	}
}

func TestJobKillsHelper(t *testing.T) {
	kill := uint32(windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE)
	cases := map[uint32]bool{
		0:    false,
		kill: true,
		kill | windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK:        false,
		kill | windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK: false,
		windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK:               false,
	}
	for flags, want := range cases {
		if got := jobKillsHelper(flags); got != want {
			t.Errorf("flags %#x: %v, want %v", flags, got, want)
		}
	}
}

// A service process inside a kill-on-close job without breakaway refuses
// the upgrade (review finding 10): a child of the test runs CheckDetachable
// after the test put it into such a job.
func TestCheckDetachableInJob(t *testing.T) {
	for _, tc := range []struct {
		flags uint32
		ok    bool
	}{
		{windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE, false},
		{windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK, true},
	} {
		job, err := windows.CreateJobObject(nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
		info.BasicLimitInformation.LimitFlags = tc.flags
		if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
			t.Fatal(err)
		}
		self, _ := os.Executable()
		cmd := exec.Command(self)
		cmd.Env = append(os.Environ(), fakeBinEnv+"=jobcheck")
		in, _ := cmd.StdinPipe()
		out, _ := cmd.StdoutPipe()
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		ph, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
		if err != nil {
			t.Fatal(err)
		}
		if err := windows.AssignProcessToJobObject(job, ph); err != nil {
			t.Skipf("cannot assign to a job here: %v", err)
		}
		windows.CloseHandle(ph)
		fmt.Fprintln(in, "go")
		line, _ := bufio.NewReader(out).ReadString('\n')
		cmd.Wait()
		windows.CloseHandle(job)
		got := strings.TrimSpace(line)
		if tc.ok && got != "ok" || !tc.ok && !strings.Contains(got, "job object") {
			t.Errorf("flags %#x: child says %q", tc.flags, got)
		}
	}
}
