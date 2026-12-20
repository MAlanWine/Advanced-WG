package core

import (
	"sync"
	"time"

	"advancedwg/internal/logbuf"
	"advancedwg/internal/xray"
)

// xrayRunner owns one xray process: it records its PID file and restarts it
// (from the current config file, which always equals the desired state) when
// it exits unexpectedly.
type xrayRunner struct {
	bin, path, pidFile string
	log                *logbuf.Buffer

	mu      sync.Mutex
	proc    *xray.Process
	stopped bool
}

func (x *xrayRunner) start() error {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.startLocked()
}

func (x *xrayRunner) startLocked() error {
	p, err := xray.Start(x.bin, x.path, x.log)
	if err != nil {
		return err
	}
	x.proc, x.stopped = p, false
	writePidFile(x.pidFile, p.Pid(), x.bin, x.path)
	go x.supervise(p)
	return nil
}

func (x *xrayRunner) current(p *xray.Process) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return !x.stopped && x.proc == p
}

func (x *xrayRunner) supervise(p *xray.Process) {
	<-p.Done()
	if !x.current(p) {
		return
	}
	_, werr := p.Exited()
	x.log.Addf(T("xray exited unexpectedly (%v), restarting in 3s", "xray 进程意外退出 (%v)，3 秒后重启"), werr)
	x.retry(p)
}

// retry restarts xray every 3s until it runs, unless it was stopped or
// replaced (p is the dead process it replaces).
func (x *xrayRunner) retry(p *xray.Process) {
	for {
		time.Sleep(3 * time.Second)
		x.mu.Lock()
		if x.stopped || x.proc != p {
			x.mu.Unlock()
			return
		}
		err := x.startLocked()
		x.mu.Unlock()
		if err == nil {
			x.log.Add(T("xray restarted", "xray 已重启"))
			return
		}
		x.log.Addf(T("xray restart failed: %v", "xray 重启失败: %v"), err)
	}
}

func (x *xrayRunner) stop() {
	x.mu.Lock()
	x.stopped = true
	p := x.proc
	x.mu.Unlock()
	p.Stop()
	removePidFile(x.pidFile)
}

// restart stops xray and starts it again from the config file. If the new
// process does not start, it keeps retrying in the background.
func (x *xrayRunner) restart() error {
	x.mu.Lock()
	p := x.proc
	x.proc = nil // the supervisor of p must not restart it
	x.mu.Unlock()
	p.Stop()
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.stopped { // stopped meanwhile
		return nil
	}
	err := x.startLocked()
	if err != nil {
		x.proc = p // dead: retry keeps trying while it is current
		go x.retry(p)
	}
	return err
}

func (x *xrayRunner) running() bool {
	x.mu.Lock()
	p := x.proc
	x.mu.Unlock()
	if p == nil {
		return false
	}
	exited, _ := p.Exited()
	return !exited
}

// pid is the current process ID (0 if none).
func (x *xrayRunner) pid() int {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.proc.Pid()
}
