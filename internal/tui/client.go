package tui

import (
	"errors"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"advancedwg/internal/api"
	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/wg"
)

// ---------------------------------------------------------------- 客户端详情

type clientScreen struct {
	id    string
	stats map[string]wg.PeerStatus
	fetch bool // 入栈后立即获取配置
}

func (s *clientScreen) Title() string { return "客户端" }

func (s *clientScreen) Help() string {
	return keys("s", "连接/断开", "f", "获取配置", "m", "切换连接方式", "e", "编辑", "l", "日志", "esc", "返回")
}

func (s *clientScreen) Init(a *App) tea.Cmd {
	if s.fetch {
		s.fetch = false
		return fetchConfig(a, s.id)
	}
	return statsCmd(a, s.id)
}

func fetchConfig(a *App, id string) tea.Cmd {
	return a.Run("正在连接服务端完成鉴权并获取配置 …", func() (string, error) {
		return a.eng.FetchClientConfig(id)
	})
}

func (s *clientScreen) Update(a *App, msg tea.Msg) tea.Cmd {
	inst, ok := a.eng.Store.Instance(s.id)
	if !ok {
		a.Pop()
		return nil
	}
	switch m := msg.(type) {
	case tickMsg:
		if !a.eng.IsRunning(s.id) {
			s.stats = nil
		}
		return statsCmd(a, s.id)
	case statsMsg:
		if m.id == s.id {
			s.stats = m.stats
		}
	case tea.KeyMsg:
		switch m.String() {
		case "esc", "q", "left":
			a.Pop()
		case "s":
			return toggleInstance(a, inst)
		case "f":
			return fetchConfig(a, s.id)
		case "e":
			return a.Push(clientForm(a, inst))
		case "l":
			return a.Push(newLogViewer("日志 · "+inst.Name, a.eng.Logs(s.id).Lines))
		case "m":
			newMode := config.ModeXray
			if inst.Client.Mode == config.ModeXray {
				newMode = config.ModeDirect
			}
			err := a.eng.Store.Update(func(d *config.Data) error {
				if in := d.Instance(s.id); in != nil {
					in.Client.Mode = newMode
				}
				return nil
			})
			if err != nil {
				a.Fail(err)
				return nil
			}
			label := modeLabel(newMode)
			if a.eng.IsRunning(s.id) {
				return a.Run("切换为「"+label+"」并重启连接 …", func() (string, error) {
					return "已切换为「" + label + "」", a.eng.Restart(s.id)
				})
			}
			a.Flash("连接方式已切换为「" + label + "」")
		}
	}
	return nil
}

func modeLabel(m config.Mode) string {
	if m == config.ModeXray {
		return "Xray 代理"
	}
	return "直连"
}

func chainNames(a *App, ids []string) string {
	if len(ids) == 0 {
		return sDim.Render("（无，Xray 直接连接服务端）")
	}
	var names []string
	for _, id := range ids {
		if n, ok := a.eng.Store.Node(id); ok {
			names = append(names, n.Name)
		} else {
			names = append(names, sErr.Render("已删除节点"))
		}
	}
	return "本机 → " + strings.Join(names, " → ") + " → 服务端"
}

func (s *clientScreen) View(a *App) string {
	inst, ok := a.eng.Store.Instance(s.id)
	if !ok {
		return "  实例不存在"
	}
	cc := inst.Client
	fp := cc.Fingerprint
	if fp == "" {
		fp = sDim.Render("未固定（首次连接时自动信任并记录）")
	}
	rows := [][2]string{
		{"状态", statusText(a, s.id)},
		{"接口", inst.Interface},
		{"服务器", fmt.Sprintf("%s  服务端口 %d", cc.ServerHost, cc.APIPort)},
		{"证书指纹", fp},
		{"连接方式", modeLabel(cc.Mode)},
	}
	if cc.Mode == config.ModeXray {
		rows = append(rows,
			[2]string{"本地转发", fmt.Sprintf("127.0.0.1:%d/udp (dokodemo-door)", cc.LocalPort)},
			[2]string{"代理链", chainNames(a, cc.Chain)})
	}
	rows = append(rows, [2]string{"本机公钥", cc.PublicKey}, [2]string{"自动启动", yesNo(inst.AutoStart)})

	var b strings.Builder
	b.WriteString("  " + section("客户端 · "+inst.Name) + "\n")
	b.WriteString(kvBlock(rows))
	b.WriteString("\n\n  " + section("服务端下发的配置") + "\n")
	rc := cc.Received
	if rc == nil {
		b.WriteString(sWarn.Render("     尚未获取。按 f 连接服务端完成鉴权并获取配置。"))
		return b.String()
	}
	x := sDim.Render("服务端未启用（只能直连）")
	if rc.Xray != nil {
		x = fmt.Sprintf("%d/tcp  VLESS", rc.Xray.Port)
		if rc.Xray.Security == "reality" {
			x += " + REALITY  SNI=" + rc.Xray.SNI
		}
	}
	b.WriteString(kvBlock([][2]string{
		{"本机 VPN 地址", sAccent.Render(rc.Address)},
		{"服务端地址", rc.ServerIP + "（网段 " + rc.Subnet + "）"},
		{"WireGuard", fmt.Sprintf("%d/udp  MTU %d  Keepalive %ds", rc.WGPort, rc.MTU, rc.Keepalive)},
		{"服务端 Xray", x},
		{"服务端公钥", rc.ServerPublicKey},
		{"获取时间", rc.FetchedAt.Format("2006-01-02 15:04:05")},
	}))

	if a.eng.IsRunning(s.id) {
		b.WriteString("\n\n  " + section("连接状态") + "\n")
		st, ok := s.stats[rc.ServerPublicKey]
		switch {
		case !ok:
			b.WriteString(sDim.Render("     正在读取 …"))
		case st.LatestHandshake.IsZero():
			b.WriteString(sWarn.Render("     尚未完成握手：检查服务端是否运行、端口是否放行，或尝试切换连接方式 (m)"))
		default:
			hs := ago(st.LatestHandshake)
			if time.Since(st.LatestHandshake) < 3*time.Minute {
				hs = sOK.Render("✓ " + hs)
			} else {
				hs = sWarn.Render(hs + "（超过 3 分钟，连接可能中断）")
			}
			b.WriteString(kvBlock([][2]string{
				{"最近握手", hs},
				{"接收 / 发送", humanBytes(st.RxBytes) + " / " + humanBytes(st.TxBytes)},
				{"Endpoint", orDash(st.Endpoint)},
			}))
		}
	}
	return b.String()
}

// ---------------------------------------------------------------- 客户端表单

func nodeOptions(a *App) []option {
	var o []option
	for _, n := range a.eng.Store.Nodes() {
		o = append(o, option{n.ID, fmt.Sprintf("%s  (%s %s:%d)", n.Name, n.Protocol, n.Address, n.Port)})
	}
	return o
}

func clientForm(a *App, existing *config.Instance) *form {
	isNew := existing == nil
	inst := existing
	if isNew {
		var err error
		inst, err = core.NewClientInstance()
		if err != nil {
			a.Fail(err)
			inst = &config.Instance{Client: &config.ClientConfig{}}
		}
		inst.Name = "client"
		inst.Interface = nextInterface(a)
	}
	cc := inst.Client
	isXray := func(f *form) bool { return f.choice("mode") == string(config.ModeXray) }

	f := &form{title: "新建客户端"}
	if isNew {
		f.note = "保存后会立即连接服务端，用接入令牌完成鉴权并获取 WireGuard / Xray 配置。"
	} else {
		f.title = "编辑客户端 · " + inst.Name
	}
	f.fields = []*field{
		textF("name", "实例名称", inst.Name, "用于识别该实例的名称（也会作为客户端名称上报给服务端）"),
		textF("iface", "WG 接口名", inst.Interface, "WireGuard 接口/隧道名称：字母数字及 _=+.-，最长 15 字符"),
		textF("host", "服务器地址", cc.ServerHost, "服务端的公网 IP 或域名").placeholder("例如 203.0.113.10 或 vpn.example.com"),
		numF("api_port", "服务端口", cc.APIPort, "服务端 Advanced-WG 的服务端口（默认 7600）"),
		textF("token", "接入令牌", cc.Token, "服务端详情页显示的接入令牌（鉴权信息）"),
		textF("fp", "证书指纹", cc.Fingerprint, "可选：服务端证书 SHA-256 指纹。留空则首次连接时自动信任并固定").placeholder("留空 = 首次连接时信任"),
		selectF("mode", "连接方式", []option{{string(config.ModeDirect), "直连"}, {string(config.ModeXray), "Xray 代理"}}, string(cc.Mode),
			"直连：WireGuard 直接连接服务端 UDP 端口；Xray 代理：经 dokodemo-door + VLESS 隧道（可走代理链）连接，适合 UDP 受限/被干扰的网络"),
		numF("local_port", "本地转发端口", cc.LocalPort, "dokodemo-door 在 127.0.0.1 上监听的 UDP 端口，WireGuard 的 Endpoint 将指向它").when(isXray),
		multiF("chain", "代理链", nodeOptions(a), cc.Chain, "↑↓ 移动，空格选择/取消；按选择顺序组成链：本机 → [1] → [2] → … → 服务端。获取配置时也会经由该代理链").when(isXray),
		toggleF("autostart", "自动启动", inst.AutoStart, "程序启动时（TUI 或 daemon 模式）自动连接"),
	}
	id := inst.ID
	f.submit = func(a *App, f *form) (tea.Cmd, error) {
		name := f.str("name")
		if name == "" {
			return nil, errors.New("实例名称不能为空")
		}
		iface := f.str("iface")
		if !wg.ValidInterfaceName(iface) {
			return nil, errors.New("WG 接口名无效：仅限字母数字及 _=+.-，最长 15 字符")
		}
		host := strings.TrimSpace(strings.Trim(f.str("host"), "[]"))
		if host == "" {
			return nil, errors.New("服务器地址不能为空")
		}
		apiPort, err := f.port("api_port")
		if err != nil {
			return nil, err
		}
		token := f.str("token")
		if token == "" {
			return nil, errors.New("接入令牌不能为空")
		}
		fpv := api.NormalizeFingerprint(f.str("fp"))
		if fpv != "" && len(fpv) != 64 {
			return nil, errors.New("证书指纹应为 64 位十六进制（SHA-256），或留空")
		}
		mode := config.Mode(f.choice("mode"))
		localPort := cc.LocalPort
		if mode == config.ModeXray {
			if localPort, err = f.port("local_port"); err != nil {
				return nil, err
			}
		}
		var changedServer bool
		err = a.eng.Store.Update(func(d *config.Data) error {
			if d.InterfaceInUse(iface, id) {
				return fmt.Errorf("接口名 %s 已被其它实例使用", iface)
			}
			target := d.Instance(id)
			if target == nil {
				target = inst
				d.Instances = append(d.Instances, target)
			}
			t := target.Client
			changedServer = !isNew && (t.ServerHost != host || t.APIPort != apiPort)
			if changedServer && fpv == t.Fingerprint {
				fpv = "" // 换了服务器，旧指纹不再适用
			}
			target.Name, target.Interface, target.AutoStart = name, iface, f.flag("autostart")
			t.ServerHost, t.APIPort, t.Token, t.Fingerprint = host, apiPort, token, fpv
			t.Mode, t.LocalPort = mode, localPort
			if mode == config.ModeXray {
				t.Chain = f.list("chain")
			}
			if changedServer {
				t.Received = nil
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if isNew {
			return a.Replace(&clientScreen{id: id, fetch: true}), nil
		}
		a.Pop()
		msg := "已保存"
		if changedServer {
			msg += "；服务器已更改，请按 f 重新获取配置"
		} else if a.eng.IsRunning(id) {
			msg += "（连接中，按 s 断开后重新连接以应用修改）"
		}
		a.Flash(msg)
		return nil, nil
	}
	return f
}
