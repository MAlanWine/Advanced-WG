package tui

import (
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"advancedwg/internal/config"
	"advancedwg/internal/core"
	"advancedwg/internal/wg"
)

type statsMsg struct {
	id    string
	stats map[string]wg.PeerStatus
	err   error
}

func statsCmd(a *App, id string) tea.Cmd {
	if !a.eng.IsRunning(id) {
		return nil
	}
	return func() tea.Msg {
		st, err := a.eng.PeerStats(id)
		return statsMsg{id: id, stats: st, err: err}
	}
}

// ---------------------------------------------------------------- 服务端详情

type serverScreen struct {
	id     string
	cursor int
	stats  map[string]wg.PeerStatus
}

func (s *serverScreen) Title() string { return "服务端" }

func (s *serverScreen) Help() string {
	return keys("s", "启动/停止", "e", "编辑", "i", "接入信息", "t", "重置令牌", "↑↓", "选择客户端", "x", "移除客户端", "l", "日志", "esc", "返回")
}

func (s *serverScreen) Init(a *App) tea.Cmd { return statsCmd(a, s.id) }

func (s *serverScreen) Update(a *App, msg tea.Msg) tea.Cmd {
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
		peers := inst.Server.Peers
		switch m.String() {
		case "esc", "q", "left":
			a.Pop()
		case "s":
			return toggleInstance(a, inst)
		case "e":
			return a.Push(serverForm(a, inst))
		case "l":
			return a.Push(newLogViewer("日志 · "+inst.Name, a.eng.Logs(s.id).Lines))
		case "i":
			return a.Push(newTextViewer("接入信息 · "+inst.Name, accessInfo(inst)))
		case "up", "k":
			if s.cursor > 0 {
				s.cursor--
			}
		case "down", "j":
			if s.cursor < len(peers)-1 {
				s.cursor++
			}
		case "t":
			a.Confirm("重新生成接入令牌？\n已注册的客户端不受影响，新客户端需使用新令牌。", func() tea.Cmd {
				tok, err := a.eng.RegenerateToken(s.id)
				if err != nil {
					a.Fail(err)
				} else {
					a.Flash("新令牌: " + tok)
				}
				return nil
			})
		case "x", "delete":
			if s.cursor < len(peers) {
				p := peers[s.cursor]
				a.Confirm(fmt.Sprintf("移除客户端「%s」(%s)？\n它将无法再连接，需重新获取配置才能再次加入。", p.Name, p.IP), func() tea.Cmd {
					return a.Run("正在移除客户端 …", func() (string, error) {
						return "已移除客户端 " + p.Name, a.eng.RemovePeer(s.id, p.PublicKey)
					})
				})
			}
		}
	}
	return nil
}

func xrayServerDesc(sc *config.ServerConfig) string {
	if !sc.XrayEnabled {
		return sDim.Render("未启用（客户端只能直连）")
	}
	if sc.XraySecurity == "reality" {
		return fmt.Sprintf("%d/tcp  VLESS + REALITY  SNI=%s  目标=%s", sc.XrayPort, sc.RealitySNI, sc.RealityDest)
	}
	return fmt.Sprintf("%d/tcp  VLESS（无加密层）", sc.XrayPort)
}

func (s *serverScreen) View(a *App) string {
	inst, ok := a.eng.Store.Instance(s.id)
	if !ok {
		return "  实例不存在"
	}
	sc := inst.Server
	srvIP := ""
	if p, err := core.ValidateSubnet(sc.Subnet); err == nil {
		srvIP = p.Addr().Next().String()
	}
	var b strings.Builder
	b.WriteString("  " + section("服务端 · "+inst.Name) + "\n")
	b.WriteString(kvBlock([][2]string{
		{"状态", statusText(a, s.id)},
		{"接口", inst.Interface},
		{"服务端口", fmt.Sprintf("%d/tcp  HTTPS（鉴权 + 配置下发）", sc.APIPort)},
		{"WireGuard", fmt.Sprintf("%d/udp  网段 %s  服务端地址 %s  MTU %d", sc.WGPort, sc.Subnet, srvIP, sc.MTU)},
		{"Xray", xrayServerDesc(sc)},
		{"接入令牌", sAccent.Render(sc.Token)},
		{"证书指纹", sc.Fingerprint},
		{"WG 公钥", sc.PublicKey},
		{"自动启动", yesNo(inst.AutoStart)},
	}))
	b.WriteString("\n\n  " + section(fmt.Sprintf("客户端 (%d)", len(sc.Peers))) + "\n")
	if len(sc.Peers) == 0 {
		b.WriteString(sDim.Render("     暂无客户端。按 i 查看接入信息，在另一台机器上新建客户端实例并填写。"))
		return b.String()
	}
	b.WriteString(sDim.Render("     "+cell("名称", 22)+"  "+cell("VPN 地址", 15)+"  "+cell("最近握手", 12)+"  "+cell("接收 / 发送", 22)+"  端点") + "\n")
	if s.cursor >= len(sc.Peers) {
		s.cursor = len(sc.Peers) - 1
	}
	for i, p := range sc.Peers {
		cur := "   "
		name := cell(p.Name, 22)
		if i == s.cursor {
			cur = sAccent.Render(" ▸ ")
			name = sSel.Render(name)
		}
		hs, traffic, ep := "—", "—", sDim.Render("上次注册自 "+p.RemoteAddr)
		if st, ok := s.stats[p.PublicKey]; ok {
			hs = ago(st.LatestHandshake)
			if !st.LatestHandshake.IsZero() && time.Since(st.LatestHandshake) < 3*time.Minute {
				hs = sOK.Render(cell(hs, 12))
			} else {
				hs = cell(hs, 12)
			}
			traffic = humanBytes(st.RxBytes) + " / " + humanBytes(st.TxBytes)
			if st.Endpoint != "" {
				ep = st.Endpoint
			}
		} else {
			hs = cell(hs, 12)
		}
		b.WriteString(cur + "  " + name + "  " + cell(p.IP, 15) + "  " + hs + "  " + cell(traffic, 22) + "  " + ep + "\n")
	}
	return b.String()
}

func accessInfo(inst *config.Instance) string {
	sc := inst.Server
	var b strings.Builder
	b.WriteString("在客户端机器上运行 Advanced-WG，按 c 新建客户端实例，填写以下信息：\n\n")
	fmt.Fprintf(&b, "  服务器地址   本机的公网 IP 或域名（本机地址：%s）\n", strings.Join(core.LocalAddresses(), ", "))
	fmt.Fprintf(&b, "  服务端口     %d\n", sc.APIPort)
	fmt.Fprintf(&b, "  接入令牌     %s\n", sc.Token)
	fmt.Fprintf(&b, "  证书指纹     %s\n", sc.Fingerprint)
	b.WriteString("               （可选；留空时客户端首次连接会自动信任并固定该指纹）\n\n")
	b.WriteString("防火墙 / 安全组需要放行：\n\n")
	fmt.Fprintf(&b, "  TCP %d   配置下发服务\n", sc.APIPort)
	fmt.Fprintf(&b, "  UDP %d   WireGuard（直连方式）\n", sc.WGPort)
	if sc.XrayEnabled {
		fmt.Fprintf(&b, "  TCP %d   Xray（Xray 代理方式）\n", sc.XrayPort)
	}
	b.WriteString("\n说明：\n")
	b.WriteString("  · 客户端只上传自己的 WireGuard 公钥，私钥不会离开客户端机器。\n")
	b.WriteString("  · 服务端自动为每个客户端分配 VPN 地址并生成预共享密钥 (PSK)。\n")
	b.WriteString("  · 网络受限时，客户端选择「Xray 代理」方式：WireGuard 的 UDP 流量经本地\n")
	b.WriteString("    dokodemo-door 进入 Xray，通过 VLESS(+REALITY) 隧道（可经节点库中的代理链）\n")
	b.WriteString("    到达本机 Xray，再转发到本机 WireGuard 端口。\n")
	return b.String()
}

// ---------------------------------------------------------------- 服务端表单

func serverForm(a *App, existing *config.Instance) *form {
	isNew := existing == nil
	inst := existing
	if isNew {
		var err error
		inst, err = core.NewServerInstance()
		if err != nil {
			a.Fail(err)
			inst = &config.Instance{Server: &config.ServerConfig{}}
		}
		inst.Name = "server"
		inst.Interface = nextInterface(a)
	}
	sc := inst.Server
	xrayOn := func(f *form) bool { return f.flag("xray") }
	reality := func(f *form) bool { return f.flag("xray") && f.choice("xray_sec") == "reality" }

	f := &form{title: "新建服务端"}
	if !isNew {
		f.title = "编辑服务端 · " + inst.Name
		f.note = "修改端口、网段、Xray 等参数后，需要重启实例才能生效。"
	} else {
		f.note = "WireGuard 密钥、TLS 证书、REALITY 密钥与接入令牌已自动生成。"
	}
	f.fields = []*field{
		textF("name", "实例名称", inst.Name, "用于识别该实例的名称"),
		textF("iface", "WG 接口名", inst.Interface, "WireGuard 接口/隧道名称：字母数字及 _=+.-，最长 15 字符"),
		numF("api_port", "服务端口", sc.APIPort, "本程序的鉴权/配置下发端口（TCP，HTTPS 自签名证书 + 指纹固定）"),
		numF("wg_port", "WireGuard 端口", sc.WGPort, "WireGuard 监听端口（UDP）"),
		textF("subnet", "VPN 网段", sc.Subnet, "服务端使用网段内第一个地址，客户端从第二个地址开始自动分配，如 10.66.0.0/24"),
		numF("mtu", "MTU", sc.MTU, "WireGuard 接口 MTU，默认 1420"),
		toggleF("xray", "启用 Xray", sc.XrayEnabled, "开启后客户端可选择通过 Xray (VLESS) 隧道连接，用于穿越复杂网络环境"),
		numF("xray_port", "Xray 端口", sc.XrayPort, "Xray VLESS 入站监听端口（TCP）。使用 REALITY 时建议 443").when(xrayOn),
		selectF("xray_sec", "Xray 安全层", []option{{"reality", "REALITY（推荐）"}, {"none", "无（仅测试）"}}, sc.XraySecurity,
			"REALITY 无需证书即可伪装成目标网站的 TLS 流量").when(xrayOn),
		textF("reality_dest", "REALITY 目标", sc.RealityDest, "伪装目标 host:port，需为支持 TLS1.3 + H2 的境外网站，如 www.microsoft.com:443").when(reality),
		textF("reality_sni", "REALITY SNI", sc.RealitySNI, "目标网站证书中包含的域名，通常与目标 host 相同").when(reality),
		toggleF("autostart", "自动启动", inst.AutoStart, "程序启动时（TUI 或 daemon 模式）自动启动该实例"),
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
		apiPort, err := f.port("api_port")
		if err != nil {
			return nil, err
		}
		wgPort, err := f.port("wg_port")
		if err != nil {
			return nil, err
		}
		pfx, err := core.ValidateSubnet(f.str("subnet"))
		if err != nil {
			return nil, err
		}
		mtu, err := f.intIn("mtu", 1280, 9000)
		if err != nil {
			return nil, err
		}
		if mtu == 0 {
			mtu = 1420
		}
		xrayOn := f.flag("xray")
		xrayPort := sc.XrayPort
		if xrayOn {
			if xrayPort, err = f.port("xray_port"); err != nil {
				return nil, err
			}
			if xrayPort == apiPort {
				return nil, errors.New("Xray 端口与服务端口冲突（都是 TCP）")
			}
		}
		sec := f.choice("xray_sec")
		dest, sni := f.str("reality_dest"), f.str("reality_sni")
		if xrayOn && sec == "reality" {
			if !strings.Contains(dest, ":") {
				return nil, errors.New("REALITY 目标需为 host:port 格式，如 www.microsoft.com:443")
			}
			if sni == "" {
				return nil, errors.New("REALITY SNI 不能为空")
			}
		}

		err = a.eng.Store.Update(func(d *config.Data) error {
			if d.InterfaceInUse(iface, id) {
				return fmt.Errorf("接口名 %s 已被其它实例使用", iface)
			}
			for _, o := range d.Instances {
				if o.ID == id || o.Server == nil {
					continue
				}
				if o.Server.APIPort == apiPort || o.Server.WGPort == wgPort || (xrayOn && o.Server.XrayEnabled && o.Server.XrayPort == xrayPort) {
					return fmt.Errorf("端口与服务端实例「%s」冲突", o.Name)
				}
			}
			target := d.Instance(id)
			if target == nil {
				target = inst
				d.Instances = append(d.Instances, target)
			}
			t := target.Server
			if len(t.Peers) > 0 && t.Subnet != pfx.String() {
				if old, err := netip.ParsePrefix(t.Subnet); err != nil || old.Masked() != pfx {
					return errors.New("已有客户端时不能修改网段，请先移除所有客户端")
				}
			}
			target.Name, target.Interface, target.AutoStart = name, iface, f.flag("autostart")
			t.APIPort, t.WGPort, t.Subnet, t.MTU = apiPort, wgPort, pfx.String(), mtu
			t.XrayEnabled, t.XrayPort, t.XraySecurity = xrayOn, xrayPort, sec
			t.RealityDest, t.RealitySNI = dest, sni
			return nil
		})
		if err != nil {
			return nil, err
		}
		if isNew {
			a.Flash("已创建服务端实例 " + name + "，按 s 启动")
			return a.Replace(&serverScreen{id: id}), nil
		}
		a.Pop()
		msg := "已保存"
		if a.eng.IsRunning(id) {
			msg += "（实例运行中，按 s 停止后再启动以应用修改）"
		}
		a.Flash(msg)
		return nil, nil
	}
	return f
}

func nextInterface(a *App) string {
	used := map[string]bool{}
	for _, in := range a.eng.Store.Instances() {
		used[in.Interface] = true
	}
	for i := 0; ; i++ {
		n := "awg" + strconv.Itoa(i)
		if !used[n] {
			return n
		}
	}
}
