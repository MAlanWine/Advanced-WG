package xray

import (
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"

	"advancedwg/internal/i18n"
)

// Process is a running xray child process.
type Process struct {
	cmd  *exec.Cmd
	done chan struct{}
	mu   sync.Mutex
	err  error
}

// Test validates a config with `xray run -test`.
func Test(bin, conf string) error {
	cmd := exec.Command(bin, "run", "-test", "-c", conf)
	prepareCmd(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf(i18n.T("xray config check failed: %v\n%s", "xray 配置校验失败: %v\n%s"), err, tail(string(out), 800))
	}
	return nil
}

// Version returns the first line of `xray version`.
func Version(bin string) (string, error) {
	cmd := exec.Command(bin, "version")
	prepareCmd(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	return strings.TrimSpace(line), nil
}

// Start launches xray, writing its output to logw. It fails if the process
// exits within 800ms.
func Start(bin, conf string, logw io.Writer) (*Process, error) {
	cmd := exec.Command(bin, "run", "-c", conf)
	cmd.Stdout = logw
	cmd.Stderr = logw
	prepareCmd(cmd)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf(i18n.T("failed to start xray: %w", "启动 xray 失败: %w"), err)
	}
	postStart(cmd)
	p := &Process{cmd: cmd, done: make(chan struct{})}
	go func() {
		err := cmd.Wait()
		p.mu.Lock()
		p.err = err
		p.mu.Unlock()
		close(p.done)
	}()
	select {
	case <-p.done:
		return nil, fmt.Errorf(i18n.T("xray exited right after start: %v (see log)", "xray 启动后立即退出: %v（详见日志）"), p.err)
	case <-time.After(800 * time.Millisecond):
	}
	return p, nil
}

// Pid is the process ID.
func (p *Process) Pid() int {
	if p == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// Done is closed when the process exits.
func (p *Process) Done() <-chan struct{} { return p.done }

// Exited reports whether the process has exited, and its exit error.
func (p *Process) Exited() (bool, error) {
	select {
	case <-p.done:
		p.mu.Lock()
		defer p.mu.Unlock()
		return true, p.err
	default:
		return false, nil
	}
}

// Stop terminates the process.
func (p *Process) Stop() {
	if p == nil {
		return
	}
	if exited, _ := p.Exited(); exited {
		return
	}
	_ = p.cmd.Process.Kill()
	select {
	case <-p.done:
	case <-time.After(3 * time.Second):
	}
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return "..." + s[len(s)-n:]
	}
	return s
}
