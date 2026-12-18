// Package logbuf is a thread-safe ring buffer of log lines that can be used
// directly as an io.Writer for child process output.
package logbuf

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// Buffer 保存最近 max 行日志。
type Buffer struct {
	mu      sync.Mutex
	lines   []string
	max     int
	partial string
	mirror  io.Writer
	prefix  string
}

// New 创建一个最多保存 max 行的缓冲区。
func New(max int) *Buffer {
	if max <= 0 {
		max = 500
	}
	return &Buffer{max: max}
}

// SetMirror 设置镜像输出（daemon 模式下输出到 stdout）。
func (b *Buffer) SetMirror(w io.Writer, prefix string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.mirror = w
	b.prefix = prefix
}

// Add 追加一行日志。
func (b *Buffer) Add(line string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.addLocked(line)
}

// Addf 以格式化方式追加日志。
func (b *Buffer) Addf(format string, a ...any) {
	b.Add(fmt.Sprintf(format, a...))
}

func (b *Buffer) addLocked(line string) {
	line = strings.TrimRight(line, "\r\n ")
	if line == "" {
		return
	}
	line = stripXrayTime(line)
	now := time.Now()
	b.lines = append(b.lines, now.Format("15:04:05")+"  "+line)
	if len(b.lines) > b.max {
		b.lines = append([]string(nil), b.lines[len(b.lines)-b.max:]...)
	}
	if b.mirror != nil {
		p := ""
		if b.prefix != "" {
			p = "[" + b.prefix + "] "
		}
		fmt.Fprintln(b.mirror, now.Format("2006-01-02 15:04:05")+" "+p+line)
	}
}

// stripXrayTime 去掉 xray 自带的 "2024/01/02 15:04:05.000000 " 时间前缀。
func stripXrayTime(l string) string {
	if len(l) > 20 && l[4] == '/' && l[7] == '/' && l[10] == ' ' {
		if i := strings.IndexByte(l[11:], ' '); i >= 0 {
			return l[11+i+1:]
		}
	}
	return l
}

// Lines 返回当前所有日志行的副本。
func (b *Buffer) Lines() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.lines...)
}

// Write 实现 io.Writer，按行拆分写入。
func (b *Buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.partial + strings.ReplaceAll(string(p), "\r\n", "\n")
	parts := strings.Split(s, "\n")
	b.partial = parts[len(parts)-1]
	for _, l := range parts[:len(parts)-1] {
		b.addLocked(l)
	}
	if len(b.partial) > 4096 {
		b.addLocked(b.partial)
		b.partial = ""
	}
	return len(p), nil
}
