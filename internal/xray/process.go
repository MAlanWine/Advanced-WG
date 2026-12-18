package xray

import (
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// Process 一个运行中的 xray 子进程。
type Process struct {
	cmd  *exec.Cmd
	done chan struct{}
	mu   sync.Mutex
	err  error
}

// Test 使用 `xray run -test` 校验配置。
func Test(bin, conf string) error {
	cmd := exec.Command(bin, "run", "-test", "-c", conf)
	prepareCmd(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("xray 配置校验失败: %v\n%s", err, tail(string(out), 800))
	}
	return nil
}

// Version 返回 xray 版本信息的第一行。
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

// Start 启动 xray，输出写入 logw。若进程在 800ms 内退出则返回错误。
func Start(bin, conf string, logw io.Writer) (*Process, error) {
	cmd := exec.Command(bin, "run", "-c", conf)
	cmd.Stdout = logw
	cmd.Stderr = logw
	prepareCmd(cmd)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动 xray 失败: %w", err)
	}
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
		return nil, fmt.Errorf("xray 启动后立即退出: %v（详见日志）", p.err)
	case <-time.After(800 * time.Millisecond):
	}
	return p, nil
}

// Done 进程退出时关闭。
func (p *Process) Done() <-chan struct{} { return p.done }

// Exited 返回进程是否已退出以及退出错误。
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

// Stop 结束进程。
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
		return "…" + s[len(s)-n:]
	}
	return s
}
