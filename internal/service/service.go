// Package service runs Advanced-WG in service mode: the only process that
// runs instances and writes state.json, serving the control API (IPC).
package service

import (
	"context"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
	"advancedwg/internal/ipc"
)

// Name is the service name registered with the service manager (Windows SCM,
// systemd unit name).
const Name = "advanced-wg"

// Options of service mode.
type Options struct {
	DataDir  string // data directory (state.json); empty = config.DefaultDir()
	Endpoint string // control endpoint; empty = ipc.DefaultEndpoint()
	Group    string // Linux/macOS: group allowed to connect
	SDDL     string // Windows: pipe security descriptor (empty = SYSTEM + Administrators)
	// Lang (en | zh) overrides the language stored in the settings (the
	// --lang flag of the service command line). Empty = use the settings.
	Lang string
}

// Run runs the service until it is stopped (SIGINT/SIGTERM, or the Windows
// service control manager).
func Run(o Options) error { return runPlatform(o) }

// logger writes timestamped service messages to w (safe for concurrent use).
type logger struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *logger) printf(format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintf(l.w, "%s [service] %s\n", time.Now().Format("2006-01-02 15:04:05"), strings.TrimRight(msg, "\n"))
}

// run is the platform-independent core of the service: it returns when ctx
// is cancelled (clean shutdown) or when the control server fails. ready, if
// not nil, is called once the control endpoint is listening and auto-start
// instances were started.
func run(ctx context.Context, o Options, eo core.Options, logw io.Writer, ready func()) error {
	if logw == nil {
		logw = os.Stdout
	}
	log := &logger{w: logw}
	dir := o.DataDir
	if dir == "" {
		dir = config.DefaultDir()
	}
	endpoint := o.Endpoint
	if endpoint == "" {
		endpoint = ipc.DefaultEndpoint()
	}

	st, err := config.Open(dir)
	if err != nil {
		return fmt.Errorf("%s%s: %w", i18n.T("cannot open the data directory ", "无法打开数据目录 "), dir, err)
	}
	if o.Lang != "" {
		i18n.SetLang(o.Lang)
	} else if l := st.Settings().Language; l != "" {
		i18n.SetLang(l)
	}

	eo.Mode = ctl.ModeService
	if eo.Mirror == nil {
		eo.Mirror = logw
	}
	eng, err := core.New(st, eo)
	if err != nil {
		return err
	}
	log.printf(i18n.T("starting (pid %d, data %s, endpoint %s)", "正在启动（pid %d，数据目录 %s，控制端点 %s）"), os.Getpid(), dir, endpoint)

	res := eng.CleanupOrphans()
	for _, pid := range res.KilledXray {
		log.printf(i18n.T("cleanup: killed leftover xray process %d", "清理：已结束残留的 xray 进程 %d"), pid)
	}
	for _, iface := range res.DownedWG {
		log.printf(i18n.T("cleanup: brought down leftover WireGuard interface %s", "清理：已关闭残留的 WireGuard 接口 %s"), iface)
	}
	for _, e := range res.Errors {
		log.printf(i18n.T("cleanup error: %s", "清理出错：%s"), e)
	}

	l, err := ipc.Listen(endpoint, ipc.ListenOptions{Group: o.Group, SDDL: o.SDDL})
	if err != nil {
		eng.Close()
		return fmt.Errorf("%s%s: %w", i18n.T("cannot listen on the control endpoint ", "无法监听控制端点 "), endpoint, err)
	}
	srv := ipc.NewServer(eng)
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(l) }()

	errs := eng.AutoStartAll()
	names := make([]string, 0, len(errs))
	for n := range errs {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		log.printf(i18n.T("auto-start of %s failed: %v", "自动启动 %s 失败：%v"), n, errs[n])
	}
	log.printf(i18n.T("ready, %d instance(s) running", "就绪，%d 个实例运行中"), eng.RunningCount())
	if ready != nil {
		ready()
	}

	var result error
	select {
	case <-ctx.Done():
		log.printf("%s", i18n.T("stopping", "正在停止"))
	case err := <-serveErr:
		if err != nil {
			result = fmt.Errorf("%s%w", i18n.T("control server failed: ", "控制服务出错："), err)
			log.printf("%v", result)
		}
	}
	_ = srv.Close()
	_ = l.Close()
	eng.Close()
	log.printf("%s", i18n.T("stopped", "已停止"))
	return result
}

// rotatingFile appends to a log file and truncates it when it grows past max
// bytes (used by the Windows service, which has no stdout).
type rotatingFile struct {
	mu   sync.Mutex
	path string
	max  int64
	f    *os.File
	size int64
}

func openRotating(path string, max int64) (*rotatingFile, error) {
	r := &rotatingFile{path: path, max: max}
	if err := r.open(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *rotatingFile) open() error {
	// no O_APPEND: on Windows an append-only handle cannot be truncated; this
	// process is the only writer, so seeking to the end is enough.
	f, err := os.OpenFile(r.path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		f.Close()
		return err
	}
	r.f, r.size = f, size
	if r.size > r.max {
		return r.truncate()
	}
	return nil
}

func (r *rotatingFile) truncate() error {
	if err := r.f.Truncate(0); err != nil {
		return err
	}
	if _, err := r.f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	r.size = 0
	return nil
}

func (r *rotatingFile) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		return 0, os.ErrClosed
	}
	if r.size+int64(len(p)) > r.max {
		if err := r.truncate(); err != nil {
			return 0, err
		}
	}
	n, err := r.f.Write(p)
	r.size += int64(n)
	return n, err
}

func (r *rotatingFile) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		return nil
	}
	err := r.f.Close()
	r.f = nil
	return err
}

// logFileMax is the size at which service.log is truncated.
const logFileMax = 5 << 20
