// Package logbuf is a thread-safe ring buffer of log lines that can be used
// directly as an io.Writer for child process output, with live subscribers.
package logbuf

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// Buffer keeps the most recent max lines.
type Buffer struct {
	mu      sync.Mutex
	lines   []string
	max     int
	partial string
	mirror  io.Writer
	prefix  string
	subs    map[int]chan string
	nextSub int
}

// New creates a buffer holding at most max lines.
func New(max int) *Buffer {
	if max <= 0 {
		max = 500
	}
	return &Buffer{max: max, subs: map[int]chan string{}}
}

// SetMirror copies every line to w as well (service mode: stdout / log file).
func (b *Buffer) SetMirror(w io.Writer, prefix string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.mirror = w
	b.prefix = prefix
}

// Add appends a line.
func (b *Buffer) Add(line string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.addLocked(line)
}

// Addf appends a formatted line.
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
	entry := now.Format("15:04:05") + "  " + line
	b.lines = append(b.lines, entry)
	if len(b.lines) > b.max {
		b.lines = append([]string(nil), b.lines[len(b.lines)-b.max:]...)
	}
	for _, ch := range b.subs {
		select {
		case ch <- entry:
		default: // slow subscriber: drop rather than block the writer
		}
	}
	if b.mirror != nil {
		p := ""
		if b.prefix != "" {
			p = "[" + b.prefix + "] "
		}
		fmt.Fprintln(b.mirror, now.Format("2006-01-02 15:04:05")+" "+p+line)
	}
}

// StripXrayTime removes xray's own "2024/01/02 15:04:05.000000 " prefix.
func StripXrayTime(l string) string { return stripXrayTime(l) }

func stripXrayTime(l string) string {
	if len(l) > 20 && l[4] == '/' && l[7] == '/' && l[10] == ' ' {
		if i := strings.IndexByte(l[11:], ' '); i >= 0 {
			return l[11+i+1:]
		}
	}
	return l
}

// Lines returns a copy of all lines.
func (b *Buffer) Lines() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.lines...)
}

// Tail returns the last n lines (all lines if n <= 0).
func (b *Buffer) Tail(n int) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return tail(b.lines, n)
}

func tail(l []string, n int) []string {
	if n > 0 && len(l) > n {
		l = l[len(l)-n:]
	}
	return append([]string(nil), l...)
}

// Subscribe returns the last n lines and a channel receiving every new line.
// Call cancel to unsubscribe.
func (b *Buffer) Subscribe(n int) (history []string, ch <-chan string, cancel func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	c := make(chan string, 256)
	id := b.nextSub
	b.nextSub++
	b.subs[id] = c
	return tail(b.lines, n), c, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		delete(b.subs, id)
	}
}

// Write implements io.Writer, splitting the input into lines.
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
