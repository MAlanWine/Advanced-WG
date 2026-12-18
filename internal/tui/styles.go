package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"
)

var (
	cAccent = lipgloss.AdaptiveColor{Light: "#5B4BDB", Dark: "#A594FF"}
	cGreen  = lipgloss.AdaptiveColor{Light: "#1A7F37", Dark: "#3FB950"}
	cRed    = lipgloss.AdaptiveColor{Light: "#CF222E", Dark: "#F85149"}
	cYellow = lipgloss.AdaptiveColor{Light: "#9A6700", Dark: "#D29922"}
	cDim    = lipgloss.AdaptiveColor{Light: "#6E7781", Dark: "#8B949E"}

	sTitle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#FFFFFF")).Background(lipgloss.Color("#5B4BDB")).Padding(0, 1)
	sAccent  = lipgloss.NewStyle().Foreground(cAccent)
	sBold    = lipgloss.NewStyle().Bold(true)
	sDim     = lipgloss.NewStyle().Foreground(cDim)
	sOK      = lipgloss.NewStyle().Foreground(cGreen)
	sErr     = lipgloss.NewStyle().Foreground(cRed)
	sWarn    = lipgloss.NewStyle().Foreground(cYellow)
	sSel     = lipgloss.NewStyle().Foreground(cAccent).Bold(true)
	sSection = lipgloss.NewStyle().Foreground(cAccent).Bold(true)
	sKey     = lipgloss.NewStyle().Foreground(cAccent).Bold(true)
	sLabel   = lipgloss.NewStyle().Foreground(cDim)
	sBox     = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(cAccent).Padding(1, 3)
	sServer  = lipgloss.NewStyle().Foreground(lipgloss.Color("#FFFFFF")).Background(lipgloss.Color("#1F6FEB"))
	sClient  = lipgloss.NewStyle().Foreground(lipgloss.Color("#FFFFFF")).Background(lipgloss.Color("#1A7F64"))
)

// keys 渲染快捷键提示：keys("↑↓", "选择", "enter", "打开")
func keys(pairs ...string) string {
	var parts []string
	for i := 0; i+1 < len(pairs); i += 2 {
		parts = append(parts, sKey.Render(pairs[i])+" "+sDim.Render(pairs[i+1]))
	}
	return strings.Join(parts, sDim.Render("  "))
}

// cell 把字符串截断/填充到固定显示宽度（正确处理中文宽字符）。
func cell(s string, w int) string {
	return runewidth.FillRight(runewidth.Truncate(s, w, "…"), w)
}

// kvBlock 渲染两列的“标签 值”块。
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

func section(title string) string { return sSection.Render("▌" + title) }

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
		return "从未"
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d 秒前", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	default:
		return fmt.Sprintf("%d 天前", int(d.Hours()/24))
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
		return "是"
	}
	return "否"
}

func orDash(s string) string {
	if s == "" {
		return sDim.Render("—")
	}
	return s
}
