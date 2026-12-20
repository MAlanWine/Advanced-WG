package tui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"
)

type fieldKind int

const (
	fText fieldKind = iota
	fNumber
	fSelect
	fToggle
	fMulti
)

type option struct{ Value, Label string }

func opts(values ...string) []option {
	out := make([]option, len(values))
	for i, v := range values {
		out[i] = option{v, v}
	}
	return out
}

type field struct {
	key, label, help string
	kind             fieldKind
	input            textinput.Model
	opts             []option
	sel              int
	on               bool
	picked           []string
	ocur             int
	visible          func(f *form) bool
	warn             func(f *form) string // optional dynamic warning shown instead of help

	// What the field showed when the form opened (see changed): the text of a
	// text/number field, the value of a select, the picks of a multi-select
	// (joined), the state of a toggle.
	init   string
	initOn bool
}

// changed reports whether the user changed the field since the form opened.
// Edit forms keep the stored value of an unchanged field verbatim, so a no-op
// save never rewrites it through trimming or a substituted default (e.g. an
// empty VMess security shown as "auto").
func (fl *field) changed() bool {
	switch fl.kind {
	case fSelect:
		return len(fl.opts) > 0 && fl.opts[fl.sel].Value != fl.init
	case fToggle:
		return fl.on != fl.initOn
	case fMulti:
		return strings.Join(fl.picked, "\x00") != fl.init
	}
	return fl.input.Value() != fl.init
}

func (fl *field) when(fn func(f *form) bool) *field {
	fl.visible = fn
	return fl
}

func (fl *field) warning(fn func(f *form) string) *field {
	fl.warn = fn
	return fl
}

func (fl *field) placeholder(p string) *field {
	fl.input.Placeholder = p
	return fl
}

func textF(key, label, val, help string) *field {
	ti := textinput.New()
	ti.Prompt = ""
	ti.CharLimit = 4096
	ti.SetValue(val)
	return &field{key: key, label: label, help: help, kind: fText, input: ti, init: ti.Value()}
}

func numF(key, label string, val int, help string) *field {
	s := ""
	if val != 0 {
		s = strconv.Itoa(val)
	}
	f := textF(key, label, s, help)
	f.kind = fNumber
	f.input.CharLimit = 6
	return f
}

// showZero makes a number field show 0 instead of leaving it empty, for
// fields where 0 is a real value (e.g. VMess alterId) rather than "not set".
func (f *field) showZero() *field {
	if f.input.Value() == "" {
		f.input.SetValue("0")
		f.init = "0"
	}
	return f
}

func selectF(key, label string, o []option, cur, help string) *field {
	sel := 0
	found := false
	for i, op := range o {
		if op.Value == cur {
			sel, found = i, true
		}
	}
	if !found && cur != "" {
		o = append(o, option{cur, cur})
		sel = len(o) - 1
	}
	fl := &field{key: key, label: label, help: help, kind: fSelect, opts: o, sel: sel}
	if len(o) > 0 {
		fl.init = o[sel].Value
	}
	return fl
}

func toggleF(key, label string, on bool, help string) *field {
	return &field{key: key, label: label, help: help, kind: fToggle, on: on, initOn: on}
}

func multiF(key, label string, o []option, picked []string, help string) *field {
	var valid []string
	for _, p := range picked {
		if slices.ContainsFunc(o, func(op option) bool { return op.Value == p }) {
			valid = append(valid, p)
		}
	}
	return &field{key: key, label: label, help: help, kind: fMulti, opts: o, picked: valid, init: strings.Join(valid, "\x00")}
}

// form is a generic form screen.
type form struct {
	title  string
	note   string
	fields []*field
	focus  int
	err    string
	submit func(a *App, f *form) (tea.Cmd, error)
}

func (f *form) Title() string { return f.title }

func (f *form) Help() string {
	return keys("tab/up/down", T("field", "切换字段"), "left/right/space", T("choose", "选择"),
		"enter", T("next/submit", "下一项/提交"), "ctrl+s", T("save", "保存"), "esc", T("cancel", "取消"))
}

func (f *form) Init(a *App) tea.Cmd {
	for i := range f.fields {
		if f.visibleAt(i) {
			return f.setFocus(i)
		}
	}
	return nil
}

func (f *form) visibleAt(i int) bool {
	fl := f.fields[i]
	return fl.visible == nil || fl.visible(f)
}

func (f *form) setFocus(i int) tea.Cmd {
	for j, fl := range f.fields {
		if j != i {
			fl.input.Blur()
		}
	}
	f.focus = i
	fl := f.fields[i]
	if fl.kind == fText || fl.kind == fNumber {
		return fl.input.Focus()
	}
	return nil
}

func (f *form) move(d int) tea.Cmd {
	n := len(f.fields)
	i := f.focus
	for step := 0; step < n; step++ {
		i = (i + d + n) % n
		if f.visibleAt(i) {
			break
		}
	}
	return f.setFocus(i)
}

func (f *form) isLast() bool {
	for j := f.focus + 1; j < len(f.fields); j++ {
		if f.visibleAt(j) {
			return false
		}
	}
	return true
}

func (f *form) get(key string) *field {
	for _, fl := range f.fields {
		if fl.key == key {
			return fl
		}
	}
	panic("form: unknown field " + key)
}

func (f *form) str(key string) string { return strings.TrimSpace(f.get(key).input.Value()) }

func (f *form) choice(key string) string {
	fl := f.get(key)
	if len(fl.opts) == 0 {
		return ""
	}
	return fl.opts[fl.sel].Value
}

func (f *form) flag(key string) bool { return f.get(key).on }

// shown reports whether a field is currently visible.
func (f *form) shown(key string) bool {
	for i, fl := range f.fields {
		if fl.key == key {
			return f.visibleAt(i)
		}
	}
	panic("form: unknown field " + key)
}

// keep is the value an edit form stores for a text or select field that
// edits orig, the stored value. same tells whether the field still belongs to
// the stored variant (protocol, transport, security layer ..):
//   - hidden: orig while same (data the form does not show is never dropped
//     just because it was not shown), "" otherwise (it no longer applies);
//   - shown and unchanged: orig verbatim while same (no trimming or
//     substituted default on a no-op save);
//   - otherwise the field's value (text trimmed).
func (f *form) keep(key, orig string, same bool) string {
	fl := f.get(key)
	switch {
	case !f.shown(key):
		if same {
			return orig
		}
		return ""
	case same && !fl.changed():
		return orig
	case fl.kind == fSelect:
		return f.choice(key)
	}
	return f.str(key)
}

// keepFlag is keep for a toggle.
func (f *form) keepFlag(key string, orig, same bool) bool {
	fl := f.get(key)
	switch {
	case !f.shown(key):
		return same && orig
	case same && !fl.changed():
		return orig
	}
	return fl.on
}

// list is a multi-select's picked values. It is never nil: an empty result
// means "nothing picked" (clear), which callers send as an empty list.
func (f *form) list(key string) []string { return append([]string{}, f.get(key).picked...) }

func (f *form) port(key string) (int, error) {
	fl := f.get(key)
	v, err := strconv.Atoi(strings.TrimSpace(fl.input.Value()))
	if err != nil || v < 1 || v > 65535 {
		return 0, fmt.Errorf(T("%q must be a port number between 1 and 65535", "「%s」需为 1-65535 之间的端口号"), fl.label)
	}
	return v, nil
}

// num is a number field's value (0 when empty; the engine validates ranges).
func (f *form) num(key string) int {
	v, _ := strconv.Atoi(f.str(key))
	return v
}

func (f *form) intIn(key string, lo, hi int) (int, error) {
	fl := f.get(key)
	s := strings.TrimSpace(fl.input.Value())
	if s == "" {
		return 0, nil
	}
	v, err := strconv.Atoi(s)
	if err != nil || v < lo || v > hi {
		return 0, fmt.Errorf(T("%q must be an integer between %d and %d", "「%s」需为 %d-%d 之间的整数"), fl.label, lo, hi)
	}
	return v, nil
}

func (f *form) doSubmit(a *App) tea.Cmd {
	cmd, err := f.submit(a, f)
	if err != nil {
		f.err = err.Error()
		return nil
	}
	return cmd
}

func (f *form) Update(a *App, msg tea.Msg) tea.Cmd {
	fl := f.fields[f.focus]
	km, ok := msg.(tea.KeyMsg)
	if !ok {
		if fl.kind == fText || fl.kind == fNumber {
			var cmd tea.Cmd
			fl.input, cmd = fl.input.Update(msg)
			return cmd
		}
		return nil
	}
	k := km.String()
	switch k {
	case "esc":
		a.Pop()
		return nil
	case "ctrl+s":
		return f.doSubmit(a)
	case "tab":
		return f.move(1)
	case "shift+tab":
		return f.move(-1)
	case "enter":
		if f.isLast() {
			return f.doSubmit(a)
		}
		return f.move(1)
	case "up":
		if fl.kind == fMulti && fl.ocur > 0 {
			fl.ocur--
			return nil
		}
		return f.move(-1)
	case "down":
		if fl.kind == fMulti && fl.ocur < len(fl.opts)-1 {
			fl.ocur++
			return nil
		}
		return f.move(1)
	}
	f.err = ""
	switch fl.kind {
	case fSelect:
		n := len(fl.opts)
		switch k {
		case "left":
			fl.sel = (fl.sel - 1 + n) % n
		case "right", " ":
			fl.sel = (fl.sel + 1) % n
		}
	case fToggle:
		if k == "left" || k == "right" || k == " " {
			fl.on = !fl.on
		}
	case fMulti:
		if k == " " && len(fl.opts) > 0 {
			v := fl.opts[fl.ocur].Value
			if i := slices.Index(fl.picked, v); i >= 0 {
				fl.picked = slices.Delete(fl.picked, i, i+1)
			} else {
				fl.picked = append(fl.picked, v)
			}
		}
	default:
		if fl.kind == fNumber && km.Type == tea.KeyRunes {
			for _, r := range km.Runes {
				if r < '0' || r > '9' {
					return nil
				}
			}
		}
		var cmd tea.Cmd
		fl.input, cmd = fl.input.Update(msg)
		return cmd
	}
	return nil
}

func (fl *field) render(focused bool, width int) string {
	switch fl.kind {
	case fText, fNumber:
		fl.input.Width = width
		if !focused && fl.input.Value() == "" && fl.input.Placeholder == "" {
			return sDim.Render(T("(empty)", "（空）"))
		}
		return fl.input.View()
	case fSelect:
		if !focused {
			return fl.opts[fl.sel].Label
		}
		var parts []string
		for i, o := range fl.opts {
			if i == fl.sel {
				parts = append(parts, sSel.Render("< "+o.Label+" >"))
			} else {
				parts = append(parts, sDim.Render(o.Label))
			}
		}
		line := strings.Join(parts, "  ")
		if lipgloss.Width(line) > width {
			// too many choices for one line: show the current one and its position
			return sSel.Render("< "+fl.opts[fl.sel].Label+" >") + sDim.Render(fmt.Sprintf("  (%d/%d)", fl.sel+1, len(fl.opts)))
		}
		return line
	case fToggle:
		if fl.on {
			return sOK.Render("[x] " + T("Yes", "是"))
		}
		return sDim.Render("[ ] " + T("No", "否"))
	case fMulti:
		if len(fl.opts) == 0 {
			return sDim.Render(T("(no relay nodes yet: add them under \"Relay nodes\" on the main screen first)",
				"（还没有中转节点：请先在主界面进入「中转节点」添加）"))
		}
		if !focused {
			if len(fl.picked) == 0 {
				return sDim.Render(T("(none - Xray connects to the server directly)", "（不使用，直连服务端）"))
			}
			var names []string
			for _, p := range fl.picked {
				for _, o := range fl.opts {
					if o.Value == p {
						names = append(names, o.Label)
					}
				}
			}
			return T("this host", "本机") + " " + arrow + " " + strings.Join(names, " "+arrow+" ") + " " + arrow + " " + T("server", "服务端")
		}
		var lines []string
		for i, o := range fl.opts {
			mark := sDim.Render("[ ]")
			if idx := slices.Index(fl.picked, o.Value); idx >= 0 {
				mark = sOK.Render(fmt.Sprintf("[%d]", idx+1))
			}
			label := o.Label
			if i == fl.ocur {
				label = sSel.Render(label)
			}
			lines = append(lines, strings.TrimLeft(cursor(i == fl.ocur), " ")+mark+" "+label)
		}
		return strings.Join(lines, "\n")
	}
	return ""
}

func (f *form) View(a *App) string {
	lw := 18
	for _, fl := range f.fields {
		if w := runewidth.StringWidth(fl.label); w+1 > lw {
			lw = w + 1
		}
	}
	width := a.w - lw - 8
	if width < 20 {
		width = 20
	}
	head := []string{"  " + section(f.title)}
	if f.note != "" {
		for _, l := range strings.Split(wrap(f.note, a.w-6), "\n") {
			head = append(head, "  "+sDim.Render(l))
		}
	}
	head = append(head, "")

	var lines []string
	focusLine := 0
	for i, fl := range f.fields {
		if !f.visibleAt(i) {
			continue
		}
		focused := i == f.focus
		if focused {
			focusLine = len(lines)
		}
		lbl := sLabel.Render(runewidth.FillRight(fl.label, lw))
		if focused {
			lbl = sSel.Render(runewidth.FillRight(fl.label, lw))
		}
		vl := strings.Split(fl.render(focused, width), "\n")
		lines = append(lines, cursor(focused)+lbl+" "+vl[0])
		for _, v := range vl[1:] {
			lines = append(lines, strings.Repeat(" ", lw+4)+v)
		}
	}

	foot := []string{""}
	cur := f.fields[f.focus]
	warn := ""
	if cur.warn != nil {
		warn = cur.warn(f)
	}
	if warn != "" {
		for _, l := range strings.Split(wrap(T("Warning: ", "注意：")+warn, a.w-6), "\n") {
			foot = append(foot, "  "+sWarn.Render(l))
		}
	} else if h := cur.help; h != "" {
		for _, l := range strings.Split(wrap(T("Tip: ", "提示：")+h, a.w-6), "\n") {
			foot = append(foot, "  "+sDim.Render(l))
		}
	}
	if f.err != "" {
		for _, l := range strings.Split(wrap(T("Error: ", "错误：")+f.err, a.w-6), "\n") {
			foot = append(foot, "  "+sErr.Render(l))
		}
	}

	avail := a.BodyHeight() - len(head) - len(foot)
	if avail > 3 && len(lines) > avail {
		start := focusLine - avail/3
		if start < 0 {
			start = 0
		}
		if start > len(lines)-avail {
			start = len(lines) - avail
		}
		lines = lines[start : start+avail]
	}
	return strings.Join(append(append(head, lines...), foot...), "\n")
}
