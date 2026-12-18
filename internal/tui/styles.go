package tui

// All UI decorations are plain ASCII on purpose: symbols such as "●", "→",
// "…", "·" or "⚠" are "East Asian Ambiguous" width and render as 1 or 2
// columns depending on terminal/locale, which breaks alignment (or shows
// garbage on legacy consoles). Only the user's own text and Chinese UI
// strings are non-ASCII.

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"

	"advancedwg/internal/i18n"
)

// T picks the English or Chinese string for the active language.
var T = i18n.T

var (
	cAccent = lipgloss.AdaptiveColor{Light: "#5B4BDB", Dark: "#A594FF"}
	cGreen  = lipgloss.AdaptiveColor{Light: "#1A7F37", Dark: "#3FB950"}
	cRed    = lipgloss.AdaptiveColor{Light: "#CF222E", Dark: "#F85149"}
	cYellow = lipgloss.AdaptiveColor{Light: "#9A6700", Dark: "#D29922"}
	cDim    = lipgloss.AdaptiveColor{Light: "#6E7781", Dark: "#8B949E"}

	sTitle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#FFFFFF")).Background(lipgloss.Color("#5B4BDB")).Padding(0, 1)
	sAccent  = lipgloss.NewStyle().Foreground(cAccent)
	sDim     = lipgloss.NewStyle().Foreground(cDim)
	sOK      = lipgloss.NewStyle().Foreground(cGreen)
	sErr     = lipgloss.NewStyle().Foreground(cRed)
	sWarn    = lipgloss.NewStyle().Foreground(cYellow)
	sSel     = lipgloss.NewStyle().Foreground(cAccent).Bold(true)
	sSection = lipgloss.NewStyle().Foreground(cAccent).Bold(true)
	sKey     = lipgloss.NewStyle().Foreground(cAccent).Bold(true)
	sLabel   = lipgloss.NewStyle().Foreground(cDim)
	sServer  = lipgloss.NewStyle().Foreground(lipgloss.Color("#FFFFFF")).Background(lipgloss.Color("#1F6FEB"))
	sClient  = lipgloss.NewStyle().Foreground(lipgloss.Color("#FFFFFF")).Background(lipgloss.Color("#1A7F64"))

	asciiBorder = lipgloss.Border{Top: "-", Bottom: "-", Left: "|", Right: "|", TopLeft: "+", TopRight: "+", BottomLeft: "+", BottomRight: "+"}
	sBox        = lipgloss.NewStyle().Border(asciiBorder).BorderForeground(cAccent).Padding(1, 3)
)

const (
	cursorMark = ">"
	arrow      = "->"
	ellipsis   = ".."
	sep        = "  |  "
)

// keys renders key hints: keys("up/down", "select", "enter", "open").
func keys(pairs ...string) string {
	var parts []string
	for i := 0; i+1 < len(pairs); i += 2 {
		parts = append(parts, sKey.Render(pairs[i])+" "+sDim.Render(pairs[i+1]))
	}
	return strings.Join(parts, "   ")
}

// cell truncates/pads s to a fixed display width (handles wide CJK characters).
func cell(s string, w int) string {
	return runewidth.FillRight(runewidth.Truncate(s, w, ellipsis), w)
}

// kvBlock renders a two-column "label  value" block.
func kvBlock(rows [][2]string) string {
	lw := 8
	for _, r := range rows {
		if w := runewidth.StringWidth(r[0]); w > lw {
			lw = w
		}
	}
	var b strings.Builder
	for i, r := range rows {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("  " + sLabel.Render(runewidth.FillRight(r[0], lw)) + "  " + r[1])
	}
	return b.String()
}

func section(title string) string { return sSection.Render(":: " + title) }

func cursor(on bool) string {
	if on {
		return sAccent.Render(" " + cursorMark + " ")
	}
	return "   "
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func ago(t time.Time) string {
	if t.IsZero() {
		return T("never", "从未")
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf(T("%ds ago", "%d 秒前"), int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf(T("%dm ago", "%d 分钟前"), int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf(T("%dh ago", "%d 小时前"), int(d.Hours()))
	default:
		return fmt.Sprintf(T("%dd ago", "%d 天前"), int(d.Hours()/24))
	}
}

func uptime(d time.Duration) string {
	d = d.Round(time.Second)
	h, m, s := int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60
	if h > 0 {
		return fmt.Sprintf("%dh%02dm%02ds", h, m, s)
	}
	if m > 0 {
		return fmt.Sprintf("%dm%02ds", m, s)
	}
	return fmt.Sprintf("%ds", s)
}

func yesNo(b bool) string {
	if b {
		return T("yes", "是")
	}
	return T("no", "否")
}

func orDash(s string) string {
	if s == "" {
		return sDim.Render("-")
	}
	return s
}
