package cli

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

func (a *app) cmdInstance(args []string) error {
	return a.subcommand(args, map[string]func([]string) error{
		"list":    a.instanceList,
		"status":  a.instanceStatus,
		"start":   func(args []string) error { return a.instanceRun("start", args) },
		"stop":    func(args []string) error { return a.instanceRun("stop", args) },
		"restart": func(args []string) error { return a.instanceRun("restart", args) },
		"enable":  func(args []string) error { return a.instanceAutoStart(true, args) },
		"disable": func(args []string) error { return a.instanceAutoStart(false, args) },
		"delete":  a.instanceDelete,
	}, map[string]string{"ls": "list", "rm": "delete", "remove": "delete"})
}

func (a *app) instanceList(args []string) error {
	f := a.newFlags(a.path)
	js := f.bool("json")
	if _, err := f.parseNone(args); err != nil {
		return err
	}
	c, err := a.controller(kindRead)
	if err != nil {
		return err
	}
	vs, err := c.Instances(a.ctx)
	if err != nil {
		return err
	}
	if *js {
		out := []*instanceOut{}
		for i := range vs {
			out = append(out, toInstance(&vs[i], false, nil))
		}
		return a.printJSON(out)
	}
	a.printInstanceList(vs)
	if c.Mode() == ctl.ModeOffline {
		a.notef("%s", i18n.T("the service is not running: no runtime state is shown", "服务未运行：不显示运行状态"))
	}
	return nil
}

// instanceStatus shows one instance, or every instance without an argument.
func (a *app) instanceStatus(args []string) error {
	f := a.newFlags(a.path)
	js := f.bool("json")
	pos, err := f.parse(args)
	if err != nil {
		return err
	}
	if len(pos) > 1 {
		return usageErr(i18n.T("unexpected argument %q", "多余的参数「%s」"), pos[1])
	}
	c, err := a.controller(kindRun)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		vs, err := c.Instances(a.ctx)
		if err != nil {
			return err
		}
		if *js {
			out := []*instanceOut{}
			for i := range vs {
				out = append(out, toInstance(&vs[i], false, nil))
			}
			return a.printJSON(out)
		}
		a.printInstanceList(vs)
		return nil
	}
	v, err := c.Instance(a.ctx, pos[0])
	if err != nil {
		return err
	}
	if *js {
		return a.printJSON(toInstance(v, false, nil))
	}
	a.printInstanceStatus(v)
	return nil
}

func (a *app) instanceRun(action string, args []string) error {
	f := a.newFlags(a.path)
	js := f.bool("json")
	ref, err := f.parseOne(args, instanceName())
	if err != nil {
		return err
	}
	c, err := a.controller(kindRun)
	if err != nil {
		return err
	}
	v, err := c.Instance(a.ctx, ref)
	if err != nil {
		return err
	}
	id := v.Instance.ID
	switch action {
	case "start":
		err = c.Start(a.ctx, id)
	case "stop":
		err = c.Stop(a.ctx, id)
	default:
		err = c.Restart(a.ctx, id)
	}
	if err != nil {
		return err
	}
	if nv, err := c.Instance(a.ctx, id); err == nil {
		v = nv
	}
	if *js {
		st := v.Status
		return a.printJSON(actionOut{Action: action, Kind: string(v.Instance.Kind), ID: id, Name: v.Instance.Name, Status: &st})
	}
	switch action {
	case "start":
		a.printf(i18n.T("Started %s.\n", "已启动 %s。\n"), v.Instance.Name)
	case "stop":
		a.printf(i18n.T("Stopped %s.\n", "已停止 %s。\n"), v.Instance.Name)
	default:
		a.printf(i18n.T("Restarted %s.\n", "已重启 %s。\n"), v.Instance.Name)
	}
	if v.Status.LastError != "" {
		a.warnf("%s", v.Status.LastError)
	}
	return nil
}

func (a *app) instanceAutoStart(on bool, args []string) error {
	f := a.newFlags(a.path)
	js := f.bool("json")
	ref, err := f.parseOne(args, instanceName())
	if err != nil {
		return err
	}
	c, err := a.controller(kindWrite)
	if err != nil {
		return err
	}
	v, err := c.SetAutoStart(a.ctx, ref, on)
	if err != nil {
		return err
	}
	if *js {
		nodes, _ := c.Nodes(a.ctx)
		return a.printJSON(mutationOut{Instance: toInstance(v, true, nodes)})
	}
	if on {
		a.printf(i18n.T("%s will start with the service.\n", "%s 将随服务启动。\n"), v.Instance.Name)
	} else {
		a.printf(i18n.T("%s will no longer start with the service.\n", "%s 不再随服务启动。\n"), v.Instance.Name)
	}
	return nil
}

func (a *app) instanceDelete(args []string) error {
	f := a.newFlags(a.path)
	yes := f.bool("yes", "y")
	js := f.bool("json")
	ref, err := f.parseOne(args, instanceName())
	if err != nil {
		return err
	}
	if err := requireYes(*yes, i18n.T("deleting an instance", "删除实例")); err != nil {
		return err
	}
	c, err := a.controller(kindWrite)
	if err != nil {
		return err
	}
	v, err := c.Instance(a.ctx, ref)
	if err != nil {
		return err
	}
	if err := c.DeleteInstance(a.ctx, v.Instance.ID); err != nil {
		return err
	}
	if *js {
		return a.printJSON(actionOut{Action: "delete", Kind: string(v.Instance.Kind), ID: v.Instance.ID, Name: v.Instance.Name})
	}
	a.printf(i18n.T("Deleted %s %s.\n", "已删除%s %s。\n"), kindText(v.Instance.Kind), v.Instance.Name)
	return nil
}

// ---------------------------------------------------------------- logs

func (a *app) cmdLogs(args []string) error {
	f := a.newFlags(a.path)
	follow := f.bool("follow", "f")
	lines := f.num("lines", "n")
	ref, err := f.parseOne(args, instanceName())
	if err != nil {
		return err
	}
	n := 100
	if f.has("lines") {
		if *lines < 0 {
			return usageMsg(i18n.T("--lines must not be negative", "--lines 不能为负数"))
		}
		n = *lines
	}
	c, err := a.controller(kindRun)
	if err != nil {
		return err
	}
	if !*follow {
		ls, err := c.Logs(a.ctx, ref, n)
		if err != nil {
			return err
		}
		for _, l := range ls {
			fmt.Fprintln(a.out(), l)
		}
		return nil
	}
	ctx, stop := signal.NotifyContext(a.ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	err = c.FollowLogs(ctx, ref, n, func(l string) { fmt.Fprintln(a.out(), l) })
	if ctx.Err() != nil {
		return nil // stopped by Ctrl+C or the caller
	}
	return err
}
