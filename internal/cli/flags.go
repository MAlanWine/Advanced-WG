package cli

import (
	"errors"
	"flag"
	"io"
	"path/filepath"
	"strings"

	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

var errFlagHelp = flag.ErrHelp

// flags wraps a std flag.FlagSet with: flags allowed after positional
// arguments, both -x and --x forms (std flag accepts both), aliases, and
// tracking of which flags were actually given (so that only those fields are
// sent as pointer options).
type flags struct {
	a     *app
	fs    *flag.FlagSet
	canon map[string]string // flag name (or alias) -> canonical name
	strs  map[string]*string
	ints  map[string]*int
	bools map[string]*bool
	set   map[string]bool
}

// newFlags creates the flag set of a command. --data and --socket are also
// accepted after the command name.
func (a *app) newFlags(path string) *flags {
	fs := flag.NewFlagSet("advanced-wg "+path, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	f := &flags{a: a, fs: fs, canon: map[string]string{}, strs: map[string]*string{},
		ints: map[string]*int{}, bools: map[string]*bool{}, set: map[string]bool{}}
	fs.StringVar(&a.dataDir, "data", a.dataDir, "")
	fs.StringVar(&a.socket, "socket", a.socket, "")
	return f
}

func (f *flags) names(name string, aliases []string) []string {
	all := append([]string{name}, aliases...)
	for _, n := range all {
		f.canon[n] = name
	}
	return all
}

// str registers a string flag (and aliases).
func (f *flags) str(name string, aliases ...string) *string {
	p := new(string)
	for _, n := range f.names(name, aliases) {
		f.fs.StringVar(p, n, "", "")
	}
	f.strs[name] = p
	return p
}

// num registers an int flag.
func (f *flags) num(name string, aliases ...string) *int {
	p := new(int)
	for _, n := range f.names(name, aliases) {
		f.fs.IntVar(p, n, 0, "")
	}
	f.ints[name] = p
	return p
}

// bool registers a boolean flag (--x, --x=true, --x=false).
func (f *flags) bool(name string, aliases ...string) *bool {
	p := new(bool)
	for _, n := range f.names(name, aliases) {
		f.fs.BoolVar(p, n, false, "")
	}
	f.bools[name] = p
	return p
}

// parse parses args, allowing flags after positional arguments ("--" ends
// flag parsing). It returns the positional arguments.
func (f *flags) parse(args []string) ([]string, error) {
	var pos []string
	for {
		if err := f.fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				f.a.printf("%s", helpText(f.a.path))
				return nil, errHelpShown
			}
			return nil, ctl.New(ctl.CodeUsage, i18n.T("invalid arguments: ", "参数错误：")+err.Error())
		}
		rest := f.fs.Args()
		consumed := len(args) - len(rest)
		if consumed > 0 && args[consumed-1] == "--" {
			pos = append(pos, rest...)
			break
		}
		if len(rest) == 0 {
			break
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
	f.fs.Visit(func(fl *flag.Flag) {
		if c, ok := f.canon[fl.Name]; ok {
			f.set[c] = true
		} else {
			f.set[fl.Name] = true
		}
	})
	return pos, nil
}

// parseNone parses args that must not contain positional arguments.
func (f *flags) parseNone(args []string) ([]string, error) {
	pos, err := f.parse(args)
	if err != nil {
		return nil, err
	}
	if len(pos) > 0 {
		return nil, usageErr(i18n.T("unexpected argument %q", "多余的参数「%s」"), pos[0])
	}
	return pos, nil
}

// parseOne parses args with exactly one positional argument (what = its name for the message).
func (f *flags) parseOne(args []string, what string) (string, error) {
	pos, err := f.parse(args)
	if err != nil {
		return "", err
	}
	switch len(pos) {
	case 0:
		return "", usageErr(i18n.T("missing %s", "缺少%s"), what)
	case 1:
		return pos[0], nil
	}
	return "", usageErr(i18n.T("unexpected argument %q", "多余的参数「%s」"), pos[1])
}

// parseN parses args with exactly len(what) positional arguments.
func (f *flags) parseN(args []string, what ...string) ([]string, error) {
	pos, err := f.parse(args)
	if err != nil {
		return nil, err
	}
	if len(pos) < len(what) {
		return nil, usageErr(i18n.T("missing %s", "缺少%s"), what[len(pos)])
	}
	if len(pos) > len(what) {
		return nil, usageErr(i18n.T("unexpected argument %q", "多余的参数「%s」"), pos[len(what)])
	}
	return pos, nil
}

// has reports whether the flag was given.
func (f *flags) has(name string) bool { return f.set[name] }

// optS returns the value of a string flag if it was given, else nil.
func (f *flags) optS(name string) *string {
	if !f.set[name] {
		return nil
	}
	v := strings.TrimSpace(*f.strs[name])
	return &v
}

// optPath is optS for a file path: a relative path is made absolute against
// the current directory here, because the service (or a later run from
// another directory) would otherwise resolve it against its own working
// directory. An empty value stays empty.
func (f *flags) optPath(name string) (*string, error) {
	p := f.optS(name)
	if p == nil || *p == "" || filepath.IsAbs(*p) {
		return p, nil
	}
	abs, err := filepath.Abs(*p)
	if err != nil {
		return nil, ctl.Wrap(ctl.CodeUsage, err)
	}
	return &abs, nil
}

// optI returns the value of an int flag if it was given, else nil.
func (f *flags) optI(name string) *int {
	if !f.set[name] {
		return nil
	}
	v := *f.ints[name]
	return &v
}

// optB returns the value of a bool flag if it was given, else nil.
func (f *flags) optB(name string) *bool {
	if !f.set[name] {
		return nil
	}
	v := *f.bools[name]
	return &v
}

// exclusive fails if more than one of the named flags was given.
func (f *flags) exclusive(names ...string) error {
	var got []string
	for _, n := range names {
		if f.set[n] {
			got = append(got, "--"+n)
		}
	}
	if len(got) > 1 {
		return usageErr(i18n.T("%s cannot be used together", "%s 不能同时使用"), strings.Join(got, ", "))
	}
	return nil
}

// requireYes fails with a usage error unless --yes was given.
func requireYes(yes bool, what string) error {
	if yes {
		return nil
	}
	return usageErr(i18n.T("%s is destructive: add --yes to confirm", "%s 是破坏性操作：请加 --yes 确认"), what)
}
