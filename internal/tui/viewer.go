package tui

import (
	"context"
	"strings"
	"sync"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
)

// logRing collects streamed log lines (written by the FollowLogs goroutine,
// read by the viewer).
type logRing struct {
	mu    sync.Mutex
	lines []string
	max   int
	err   error
}

func (r *logRing) add(l string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines = append(r.lines, l)
	if len(r.lines) > r.max {
		r.lines = append(r.lines[:0:0], r.lines[len(r.lines)-r.max:]...)
	}
}

func (r *logRing) fail(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.err = err
}

func (r *logRing) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := append([]string(nil), r.lines...)
	if r.err != nil {
		out = append(out, sErr.Render(T("[log stream ended: ", "[日志流已结束：")+r.err.Error()+"]"))
	}
	return out
}

// viewer is a scrollable text/log page.
type viewer struct {
	title  func() string
	src    func() []string
	static bool
	vp     viewport.Model
	follow bool
	ready  bool
	lastW  int
	cancel context.CancelFunc
}

// newLogViewer streams an instance's log (FollowLogs) until the page is closed.
func newLogViewer(a *App, id, name string) *viewer {
	ring := &logRing{max: 2000}
	ctx, cancel := context.WithCancel(context.Background())
	if c := a.ctl; c != nil {
		go func() {
			if err := c.FollowLogs(ctx, id, 500, ring.add); err != nil && ctx.Err() == nil {
				ring.fail(err)
			}
		}()
	}
	return &viewer{
		title:  func() string { return T("Log: ", "日志：") + name },
		src:    ring.snapshot,
		follow: true,
		cancel: cancel,
	}
}

func newTextViewer(title func() string, text func() string) *viewer {
	return &viewer{title: title, src: func() []string { return strings.Split(text(), "\n") }, static: true}
}

// Close stops the log stream (called when the page leaves the stack).
func (v *viewer) Close() {
	if v.cancel != nil {
		v.cancel()
	}
}

func (v *viewer) Title() string { return v.title() }

func (v *viewer) Help() string {
	return keys("up/down/pgup/pgdn", T("scroll", "滚动"), "g/G", T("top/bottom", "顶部/底部"), "esc", T("back", "返回"))
}

func (v *viewer) layout(a *App) {
	w, h := a.w-2, a.BodyHeight()-2
	if h < 3 {
		h = 3
	}
	if !v.ready {
		v.vp = viewport.New(w, h)
		v.ready = true
	} else {
		v.vp.Width, v.vp.Height = w, h
	}
	if w != v.lastW {
		v.lastW = w
		v.refresh()
	}
}

func (v *viewer) refresh() {
	content := strings.Join(v.src(), "\n")
	if strings.TrimSpace(content) == "" {
		content = sDim.Render(T("(nothing yet)", "（暂无内容）"))
	}
	v.vp.SetContent(wrap(content, v.vp.Width))
	if v.follow {
		v.vp.GotoBottom()
	}
}

func (v *viewer) Init(a *App) tea.Cmd {
	v.layout(a)
	v.refresh()
	return nil
}

func (v *viewer) Update(a *App, msg tea.Msg) tea.Cmd {
	v.layout(a)
	switch m := msg.(type) {
	case tickMsg:
		v.refresh() // picks up new log lines; also re-renders static text after a language switch
		return nil
	case tea.KeyMsg:
		switch m.String() {
		case "esc", "q":
			a.Pop()
			return nil
		case "G", "end":
			v.follow = true
			v.vp.GotoBottom()
			return nil
		case "g", "home":
			v.follow = false
			v.vp.GotoTop()
			return nil
		}
	}
	var cmd tea.Cmd
	v.vp, cmd = v.vp.Update(msg)
	v.follow = v.vp.AtBottom()
	return cmd
}

func (v *viewer) View(a *App) string {
	v.layout(a)
	return "  " + section(v.title()) + "\n" + v.vp.View()
}
