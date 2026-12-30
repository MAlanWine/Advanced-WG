package cli

import (
	"io"
	"os"
	"strings"

	"advancedwg/internal/config"
	"advancedwg/internal/ctl"
	"advancedwg/internal/i18n"
)

func (a *app) cmdClient(args []string) error {
	return a.subcommand(args, map[string]func([]string) error{
		"create": a.clientCreate,
		"set":    a.clientSet,
		"fetch":  a.clientFetch,
		"show":   a.clientShow,
	}, map[string]string{"add": "create", "update": "set", "info": "show"})
}

func clientOptFlags(f *flags) {
	f.str("name")
	f.str("iface", "interface")
	f.str("join")
	f.str("server")
	f.num("api-port")
	f.str("token")
	f.str("token-file")
	f.str("fingerprint")
	f.str("mode")
	f.num("local-port")
	f.str("chain")
	f.bool("autostart")
}

// readSecret reads a secret from a file ("-" = stdin), trimming whitespace.
func (a *app) readSecret(path string) (string, error) {
	var b []byte
	var err error
	if path == "-" {
		b, err = io.ReadAll(io.LimitReader(a.env.Stdin, 1<<20))
	} else {
		b, err = os.ReadFile(path)
	}
	if err != nil {
		return "", ctl.Wrap(ctl.CodeUsage, err)
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		return "", usageErr(i18n.T("the token file %s is empty", "令牌文件 %s 为空"), path)
	}
	return s, nil
}

// clientOpts builds client options. On create, the token may also come from
// ADVANCED_WG_TOKEN.
func (a *app) clientOpts(f *flags, create bool) (ctl.ClientOptions, error) {
	var o ctl.ClientOptions
	for _, other := range []string{"server", "api-port", "token", "token-file", "fingerprint"} {
		if err := f.exclusive("join", other); err != nil {
			return o, err
		}
	}
	if err := f.exclusive("token", "token-file"); err != nil {
		return o, err
	}
	o.Name = f.optS("name")
	o.Interface = f.optS("iface")
	o.ServerHost = f.optS("server")
	o.APIPort = f.optI("api-port")
	o.Token = f.optS("token")
	o.Fingerprint = f.optS("fingerprint")
	o.Mode = f.optS("mode")
	o.LocalPort = f.optI("local-port")
	o.AutoStart = f.optB("autostart")
	if o.Mode != nil {
		m := strings.ToLower(*o.Mode)
		if m != string(config.ModeDirect) && m != string(config.ModeXray) {
			return o, usageMsg(i18n.T("--mode must be direct or xray", "--mode 只能是 direct 或 xray"))
		}
		o.Mode = &m
	}
	if j := f.optS("join"); j != nil {
		jn, err := ctl.ParseJoin(*j)
		if err != nil {
			return o, err
		}
		o.ServerHost, o.APIPort, o.Token, o.Fingerprint = &jn.Host, &jn.Port, &jn.Token, &jn.Fingerprint
	}
	if p := f.optS("token-file"); p != nil {
		tok, err := a.readSecret(*p)
		if err != nil {
			return o, err
		}
		o.Token = &tok
	}
	if create && o.Token == nil {
		if t := strings.TrimSpace(a.env.Getenv("ADVANCED_WG_TOKEN")); t != "" {
			o.Token = &t
		}
	}
	if c := f.optS("chain"); c != nil {
		chain := []string{}
		for _, s := range strings.Split(*c, ",") {
			if s = strings.TrimSpace(s); s != "" {
				chain = append(chain, s)
			}
		}
		o.Chain = &chain
	}
	return o, nil
}

func (a *app) clientCreate(args []string) error {
	f := a.newFlags(a.path)
	clientOptFlags(f)
	fetch := f.bool("fetch")
	ifNotExists := f.bool("if-not-exists")
	js := f.bool("json")
	f.bool("no-wait") // accepted for symmetry: a new client is not running yet
	pos, err := f.parse(args)
	if err != nil {
		return err
	}
	name, err := nameArg(f, pos)
	if err != nil {
		return err
	}
	if !f.has("join") && !f.has("server") {
		return usageMsg(i18n.T("give --join <join URL>, or --server <host> with --token-file", "请指定 --join <接入串>，或 --server <地址> 加 --token-file"))
	}
	o, err := a.clientOpts(f, true)
	if err != nil {
		return err
	}
	o.Name = name
	if o.Token == nil {
		return usageMsg(i18n.T("no access token: use --join, --token-file FILE (or - for stdin), or the ADVANCED_WG_TOKEN environment variable",
			"缺少接入令牌：请使用 --join、--token-file 文件（- 表示标准输入）或环境变量 ADVANCED_WG_TOKEN"))
	}
	c, err := a.controller(kindWrite)
	if err != nil {
		return err
	}
	if *ifNotExists {
		v, err := a.existing(c, *o.Name, config.KindClient)
		if err != nil {
			return err
		}
		if v != nil {
			if *js {
				nodes, _ := c.Nodes(a.ctx)
				return a.printJSON(mutationOut{Instance: toInstance(v, true, nodes), Created: ctl.Ptr(false)})
			}
			a.printf(i18n.T("Client %s already exists.\n", "客户端 %s 已存在。\n"), v.Instance.Name)
			nodes, _ := c.Nodes(a.ctx)
			a.printClient(v, nodes)
			return nil
		}
	}
	v, err := c.CreateClient(a.ctx, o)
	if err != nil {
		return err
	}
	if !*fetch {
		nodes, _ := c.Nodes(a.ctx)
		if *js {
			return a.printJSON(mutationOut{Instance: toInstance(v, true, nodes), Created: ctl.Ptr(true)})
		}
		a.printf(i18n.T("Created client %s.\n", "已创建客户端 %s。\n"), v.Instance.Name)
		if c.Mode() == ctl.ModeOffline {
			a.printApply(c, nil)
		}
		a.printf(i18n.T("Next: advanced-wg client fetch %s\n", "下一步：advanced-wg client fetch %s\n"), v.Instance.Name)
		return nil
	}
	if !*js {
		a.printf(i18n.T("Created client %s.\n", "已创建客户端 %s。\n"), v.Instance.Name)
	}
	fr, err := c.FetchClientConfig(a.ctx, v.Instance.ID, ctl.FetchOptions{}) // (first fetch: nothing to compare with)
	if err != nil {
		return &ctl.Error{Code: ctl.CodeOf(err), Err: err,
			Msg: i18n.T("client created, but fetching its config failed: ", "客户端已创建，但获取配置失败：") + err.Error()}
	}
	if *js {
		nv, err := c.Instance(a.ctx, v.Instance.ID)
		if err == nil {
			v = nv
		}
		nodes, _ := c.Nodes(a.ctx)
		return a.printJSON(mutationOut{Instance: toInstance(v, true, nodes), Created: ctl.Ptr(true), Fetch: fr})
	}
	a.println(fr.Message)
	return nil
}

func (a *app) clientSet(args []string) error {
	f := a.newFlags(a.path)
	clientOptFlags(f)
	js := f.bool("json")
	noWait := f.bool("no-wait")
	ref, err := f.parseOne(args, instanceName())
	if err != nil {
		return err
	}
	o, err := a.clientOpts(f, false)
	if err != nil {
		return err
	}
	if o == (ctl.ClientOptions{}) {
		return usageMsg(i18n.T("nothing to change: give at least one option", "没有要修改的内容：请至少指定一个参数"))
	}
	c, err := a.controller(kindWrite)
	if err != nil {
		return err
	}
	v, err := c.UpdateClient(a.ctx, ref, o)
	if err != nil {
		return err
	}
	return a.finishMutation(c, v, nil, *js, *noWait, nil, i18n.T("Updated client %s.\n", "已更新客户端 %s。\n"))
}

// clientView resolves ref and checks that it is a client.
func (a *app) clientView(c ctl.Controller, ref string) (*ctl.InstanceView, error) {
	v, err := c.Instance(a.ctx, ref)
	if err != nil {
		return nil, err
	}
	if v.Instance.Kind != config.KindClient || v.Instance.Client == nil {
		return nil, usageErr(i18n.T("%q is not a client instance", "「%s」不是客户端实例"), v.Instance.Name)
	}
	return v, nil
}

func (a *app) clientFetch(args []string) error {
	f := a.newFlags(a.path)
	yes := f.bool("yes", "y")
	js := f.bool("json")
	noWait := f.bool("no-wait")
	ref, err := f.parseOne(args, instanceName())
	if err != nil {
		return err
	}
	c, err := a.controller(kindWrite)
	if err != nil {
		return err
	}
	v, err := a.clientView(c, ref)
	if err != nil {
		return err
	}
	fr, err := a.fetchReviewed(c, v.Instance.ID, v.Instance.Name, *yes, *js)
	if err != nil {
		if *js && fr != nil { // pending: tell scripts what changed
			nodes, _ := c.Nodes(a.ctx)
			if perr := a.printJSON(mutationOut{Instance: toInstance(v, true, nodes), Fetch: fr}); perr != nil {
				return perr
			}
		}
		return err
	}
	return a.finishMutation(c, v, fr, *js, *noWait, nil, i18n.T("Client %s:\n", "客户端 %s：\n"))
}

func (a *app) clientShow(args []string) error {
	f := a.newFlags(a.path)
	js := f.bool("json")
	ref, err := f.parseOne(args, instanceName())
	if err != nil {
		return err
	}
	c, err := a.controller(kindRead)
	if err != nil {
		return err
	}
	v, err := a.clientView(c, ref)
	if err != nil {
		return err
	}
	nodes, err := c.Nodes(a.ctx)
	if err != nil {
		return err
	}
	if *js {
		return a.printJSON(toInstance(v, true, nodes))
	}
	a.printClient(v, nodes)
	return nil
}
