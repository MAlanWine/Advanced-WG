package cli

import (
	"io"
	"os"
	"strings"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
	"advancedwg/internal/xray"
)

func (a *app) cmdNode(args []string) error {
	return a.subcommand(args, map[string]func([]string) error{
		"import": a.nodeImport,
		"add":    a.nodeAdd,
		"set":    a.nodeSet,
		"list":   a.nodeList,
		"show":   a.nodeShow,
		"link":   a.nodeLink,
		"delete": a.nodeDelete,
		"test":   a.nodeTest,
	}, map[string]string{"ls": "list", "rm": "delete", "remove": "delete", "create": "add", "update": "set", "info": "show"})
}

func nodeName() string { return i18n.T("node name or ID", "节点名称或 ID") }

// nodeFields are the node form fields (flag name -> config.Node field), 1:1 with the TUI form.
func nodeFlags(f *flags) {
	for _, n := range []string{"name", "protocol", "address", "uuid", "password", "username", "method", "flow",
		"network", "header-type", "security", "sni", "alpn", "fingerprint", "pin-cert-sha256", "public-key", "short-id", "spider-x", "path", "host"} {
		f.str(n)
	}
	f.num("port")
	f.num("alter-id")
	f.bool("allow-insecure")
}

// applyNodeFlags copies the given flags into n; it reports whether anything was set.
func applyNodeFlags(f *flags, n *config.Node) bool {
	strs := map[string]*string{
		"name": &n.Name, "protocol": &n.Protocol, "address": &n.Address, "uuid": &n.UUID, "password": &n.Password,
		"username": &n.Username, "method": &n.Method, "flow": &n.Flow, "network": &n.Network, "header-type": &n.HeaderType, "security": &n.Security,
		"sni": &n.SNI, "alpn": &n.ALPN, "fingerprint": &n.Fingerprint, "pin-cert-sha256": &n.PinCertSHA256, "public-key": &n.PublicKey, "short-id": &n.ShortID,
		"spider-x": &n.SpiderX, "path": &n.Path, "host": &n.Host,
	}
	changed := false
	for name, p := range strs {
		if v := f.optS(name); v != nil {
			*p = *v
			changed = true
		}
	}
	if v := f.optI("port"); v != nil {
		n.Port = *v
		changed = true
	}
	if v := f.optI("alter-id"); v != nil {
		n.AlterID = *v
		changed = true
	}
	if v := f.optB("allow-insecure"); v != nil {
		n.AllowInsecure = *v
		changed = true
	}
	if n.Protocol != "" {
		n.Protocol = strings.ToLower(n.Protocol)
	}
	n.HeaderType = strings.ToLower(n.HeaderType)
	return changed
}

func (a *app) nodeImport(args []string) error {
	f := a.newFlags(a.path)
	link := f.str("link")
	file := f.str("file", "f")
	sub := f.str("subscription")
	js := f.bool("json")
	if _, err := f.parseNone(args); err != nil {
		return err
	}
	if err := f.exclusive("link", "file", "subscription"); err != nil {
		return err
	}
	var text string
	switch {
	case f.has("link"):
		text = *link
	case f.has("file"):
		var b []byte
		var err error
		if *file == "-" {
			b, err = io.ReadAll(io.LimitReader(a.env.Stdin, 10<<20))
		} else {
			b, err = os.ReadFile(*file)
		}
		if err != nil {
			return ctl.Wrap(ctl.CodeUsage, err)
		}
		text = string(b)
	case f.has("subscription"):
		s, err := xray.FetchSubscription(a.ctx, strings.TrimSpace(*sub))
		if err != nil {
			return ctl.Wrap(ctl.CodeNetwork, err)
		}
		text = s
	default:
		return usageMsg(i18n.T("give one of --link, --file or --subscription", "请指定 --link、--file 或 --subscription 之一"))
	}
	if strings.TrimSpace(text) == "" {
		return usageMsg(i18n.T("nothing to import", "没有可导入的内容"))
	}
	c, err := a.controller(kindWrite)
	if err != nil {
		return err
	}
	res, err := c.ImportNodes(a.ctx, text)
	out := importOut{Added: []nodeOut{}, Errors: []string{}, Warnings: []string{}}
	if res != nil {
		for _, n := range res.Added {
			out.Added = append(out.Added, toNode(n))
		}
		out.Errors = append(out.Errors, res.Errors...)
		out.Warnings = append(out.Warnings, res.Warnings...)
	}
	if err != nil {
		for _, e := range out.Errors {
			a.warnf("%s", e)
		}
		return err
	}
	if *js {
		return a.printJSON(out)
	}
	for _, e := range out.Errors {
		a.warnf(i18n.T("skipped: %s", "已跳过：%s"), e)
	}
	for _, w := range out.Warnings {
		a.warnf("%s", w)
	}
	a.printf(i18n.T("Imported %d node(s).\n", "已导入 %d 个节点。\n"), len(out.Added))
	a.printNodes(res.Added)
	return nil
}

func (a *app) nodeAdd(args []string) error {
	f := a.newFlags(a.path)
	nodeFlags(f)
	js := f.bool("json")
	pos, err := f.parse(args)
	if err != nil {
		return err
	}
	n := &config.Node{}
	applyNodeFlags(f, n)
	if len(pos) > 1 || (len(pos) == 1 && f.has("name")) {
		return usageErr(i18n.T("unexpected argument %q", "多余的参数「%s」"), pos[len(pos)-1])
	}
	if len(pos) == 1 {
		n.Name = pos[0]
	}
	if n.Protocol == "" || n.Address == "" || n.Port == 0 {
		return usageMsg(i18n.T("--protocol, --address and --port are required", "必须指定 --protocol、--address 和 --port"))
	}
	c, err := a.controller(kindWrite)
	if err != nil {
		return err
	}
	saved, err := c.SaveNode(a.ctx, n)
	if err != nil {
		return err
	}
	if *js {
		return a.printJSON(toNode(saved))
	}
	a.printf(i18n.T("Added node %s (id %s).\n", "已添加节点 %s（ID %s）。\n"), saved.Name, saved.ID)
	return nil
}

func (a *app) nodeSet(args []string) error {
	f := a.newFlags(a.path)
	nodeFlags(f)
	js := f.bool("json")
	noWait := f.bool("no-wait")
	ref, err := f.parseOne(args, nodeName())
	if err != nil {
		return err
	}
	c, err := a.controller(kindWrite)
	if err != nil {
		return err
	}
	n, err := c.Node(a.ctx, ref)
	if err != nil {
		return err
	}
	n = config.Clone(n)
	if !applyNodeFlags(f, n) {
		return usageMsg(i18n.T("nothing to change: give at least one option", "没有要修改的内容：请至少指定一个参数"))
	}
	saved, err := c.SaveNode(a.ctx, n)
	if err != nil {
		return err
	}
	// running clients that relay through this node pick the change up
	var applies []*applyOut
	var aerr error
	if vs, err := c.Instances(a.ctx); err == nil {
		for _, v := range vs {
			if v.Instance.Client == nil || !v.Status.Running || !contains(v.Instance.Client.Chain, saved.ID) {
				continue
			}
			ap, err := a.waitApplied(c, v.Instance.ID, *noWait)
			if ap != nil {
				ap.Instance = v.Instance.Name
				applies = append(applies, ap)
			}
			if err != nil && aerr == nil {
				aerr = err
			}
		}
	}
	if *js {
		if err := a.printJSON(nodeSetOut{Node: toNode(saved), Apply: applies}); err != nil {
			return err
		}
		return aerr
	}
	a.printf(i18n.T("Updated node %s.\n", "已更新节点 %s。\n"), saved.Name)
	for _, ap := range applies {
		if s := describeApply(c, ap); s != "" {
			a.printf("%s: %s\n", ap.Instance, s)
		}
	}
	return aerr
}

// nodeSetOut is the JSON shape of `node set --json`.
type nodeSetOut struct {
	Node  nodeOut     `json:"node"`
	Apply []*applyOut `json:"apply"`
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func (a *app) nodeList(args []string) error {
	f := a.newFlags(a.path)
	js := f.bool("json")
	if _, err := f.parseNone(args); err != nil {
		return err
	}
	c, err := a.controller(kindRead)
	if err != nil {
		return err
	}
	ns, err := c.Nodes(a.ctx)
	if err != nil {
		return err
	}
	if *js {
		out := []nodeOut{}
		for _, n := range ns {
			out = append(out, toNode(n))
		}
		return a.printJSON(out)
	}
	a.printNodes(ns)
	return nil
}

func (a *app) nodeShow(args []string) error {
	f := a.newFlags(a.path)
	js := f.bool("json")
	ref, err := f.parseOne(args, nodeName())
	if err != nil {
		return err
	}
	c, err := a.controller(kindRead)
	if err != nil {
		return err
	}
	n, err := c.Node(a.ctx, ref)
	if err != nil {
		return err
	}
	if *js {
		if n.AllowInsecure {
			a.warnf("%s", xray.AllowInsecureError(n))
		}
		return a.printJSON(toNode(n))
	}
	a.printNode(n)
	return nil
}

// linkOut is the JSON shape of `node link --json`.
type linkOut struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Link string `json:"link"`
}

func (a *app) nodeLink(args []string) error {
	f := a.newFlags(a.path)
	js := f.bool("json")
	ref, err := f.parseOne(args, nodeName())
	if err != nil {
		return err
	}
	c, err := a.controller(kindRead)
	if err != nil {
		return err
	}
	n, err := c.Node(a.ctx, ref)
	if err != nil {
		return err
	}
	l, err := xray.ToLink(n)
	if err != nil { // never print a link that leaves settings out
		return ctl.Wrap(ctl.CodeUsage, err)
	}
	if *js {
		return a.printJSON(linkOut{ID: n.ID, Name: n.Name, Link: l})
	}
	a.println(l)
	return nil
}

func (a *app) nodeDelete(args []string) error {
	f := a.newFlags(a.path)
	yes := f.bool("yes", "y")
	js := f.bool("json")
	ref, err := f.parseOne(args, nodeName())
	if err != nil {
		return err
	}
	if err := requireYes(*yes, i18n.T("deleting a node", "删除节点")); err != nil {
		return err
	}
	c, err := a.controller(kindWrite)
	if err != nil {
		return err
	}
	n, err := c.Node(a.ctx, ref)
	if err != nil {
		return err
	}
	if err := c.DeleteNode(a.ctx, n.ID); err != nil {
		return err
	}
	if *js {
		return a.printJSON(actionOut{Action: "delete", Kind: "node", ID: n.ID, Name: n.Name})
	}
	a.printf(i18n.T("Deleted node %s (it was also removed from every relay chain).\n", "已删除节点 %s（并已从所有代理链中移除）。\n"), n.Name)
	return nil
}

// latencyOut is the JSON shape of `node test --json`.
type latencyOut struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	OK        bool    `json:"ok"`
	LatencyMS float64 `json:"latency_ms,omitempty"`
	Error     string  `json:"error,omitempty"`
}

func (a *app) nodeTest(args []string) error {
	f := a.newFlags(a.path)
	js := f.bool("json")
	ref, err := f.parseOne(args, nodeName())
	if err != nil {
		return err
	}
	c, err := a.controller(kindRead)
	if err != nil {
		return err
	}
	n, err := c.Node(a.ctx, ref)
	if err != nil {
		return err
	}
	d, terr := core.TestNodeLatency(n)
	out := latencyOut{ID: n.ID, Name: n.Name, OK: terr == nil}
	if terr == nil {
		out.LatencyMS = float64(d.Microseconds()) / 1000
	} else {
		out.Error = terr.Error()
	}
	if *js {
		if err := a.printJSON(out); err != nil {
			return err
		}
	} else if terr == nil {
		a.printf(i18n.T("%s: TCP connect %.1f ms\n", "%s：TCP 连接 %.1f 毫秒\n"), n.Name, out.LatencyMS)
	}
	if terr != nil {
		return ctl.Wrap(ctl.CodeNetwork, terr)
	}
	return nil
}
