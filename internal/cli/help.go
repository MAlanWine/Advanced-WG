package cli

import (
	"strings"

	"advancedwg/internal/core"
	"advancedwg/internal/i18n"
)

func exitCodesHelp() string {
	return i18n.T(`Exit codes:
  0  success                 5  network unreachable
  1  general error           6  service not running
  2  usage error             7  permission denied
  3  not found               8  conflict (duplicate name, port or interface)
  4  authentication failed
`, `退出码:
  0  成功                    5  网络不通
  1  一般错误                6  服务未运行
  2  用法错误                7  权限不足
  3  未找到                  8  冲突（名称、端口或接口重复）
  4  鉴权失败
`)
}

// helpText returns the help of a command ("" = overview); "" if unknown.
func helpText(topic string) string {
	topic = strings.TrimSpace(topic)
	if i := strings.IndexByte(topic, ' '); i > 0 {
		topic = topic[:i]
	}
	var body string
	switch topic {
	case "", "version", "info", "tui", "help":
		body = overviewHelp()
	case "server":
		body = serverHelp()
	case "client":
		body = clientHelp()
	case "node", "nodes":
		body = nodeHelp()
	case "inbound", "inbounds":
		body = inboundHelp()
	case "instance", "instances":
		body = instanceHelp()
	case "logs", "log":
		body = logsHelp()
	case "settings":
		body = settingsHelp()
	case "apply", "export":
		body = applyHelp()
	case "service", "daemon", "install", "uninstall":
		body = serviceHelp()
	case "upgrade":
		body = upgradeHelp()
	default:
		return ""
	}
	return body + "\n" + exitCodesHelp()
}

func overviewHelp() string {
	return strings.ReplaceAll(i18n.T(`Advanced-WG VERSION - WireGuard site-to-site networking with an optional Xray transport

Usage:
  advanced-wg [global flags]                      open the TUI
  advanced-wg [global flags] <command> [args]     run a command (never prompts; except
                                                  upgrade and client fetch on a terminal
                                                  without --yes)

Commands:
  server     create, change and inspect server instances; join URLs, tokens, clients
  client     create, change and inspect client instances; fetch the config
  node       Xray relay node library: import, add, set, list, show, link, test, delete
  inbound    server inbound library (Xray inbounds a server can copy): add, set, list, show, delete
  instance   list, status, start, stop, restart, enable, disable, delete
  logs       show or follow (-f) the log of an instance
  settings   show or change global settings
  apply      apply a declarative network.yaml (idempotent)
  export     export the configuration as network.yaml
  service    run the background service, or: service status|start|stop|restart
  install    install the system service (Administrator/root)
  uninstall  remove the system service (Administrator/root)
  upgrade    replace the binary and restart the service without taking the tunnels down
  info       show what the service (or this machine) detects: xray, WireGuard tools, mode
  version    print the version
  help       help [command]

Global flags (before the command; --data and --socket are also accepted after it):
  --data DIR         data directory used when the service is not running
                     (default: ADVANCED_WG_HOME, else the system data directory)
  --lang en|zh       language (default: ADVANCED_WG_LANG, else the saved setting, else English)
  --socket ENDPOINT  control endpoint of the service (default: ADVANCED_WG_SOCKET, else
                     /run/advanced-wg/control.sock, /var/run/advanced-wg/control.sock on
                     macOS, \\.\pipe\advanced-wg on Windows)

Every command talks to the background service. When the service is not running,
configuration commands (create, set, show, list, delete, import, apply, export, ...)
edit state.json directly under its file lock, and runtime commands (instance
start/stop/restart/status, logs, server peers) fail with exit code 6.
Query commands accept --json (stable output, documented in docs/USAGE.md).
Destructive commands require --yes. Instances, nodes and server inbounds can be given
by name or ID.

Environment:
  ADVANCED_WG_HOME, ADVANCED_WG_LANG, ADVANCED_WG_SOCKET
  ADVANCED_WG_TOKEN   access token for 'client create' (instead of --token-file)

Run 'advanced-wg <command> --help' for the flags of a command.
`, `Advanced-WG VERSION - WireGuard 异地组网管理程序（支持 Xray 传输）

用法:
  advanced-wg [全局参数]                          打开 TUI
  advanced-wg [全局参数] <命令> [参数]            执行命令（不弹出交互提示；在终端中
                                                  执行 upgrade 或 client fetch
                                                  且未加 --yes 时除外）

命令:
  server     创建、修改、查看服务端实例；接入串、令牌、客户端管理
  client     创建、修改、查看客户端实例；获取配置
  node       Xray 中转节点库：import、add、set、list、show、link、test、delete
  inbound    服务端入站库（服务端可复制的 Xray 入站）：add、set、list、show、delete
  instance   list、status、start、stop、restart、enable、disable、delete
  logs       查看或持续跟踪 (-f) 实例日志
  settings   查看或修改全局设置
  apply      应用声明式 network.yaml（重复执行结果不变）
  export     把配置导出为 network.yaml
  service    运行后台服务，或：service status|start|stop|restart
  install    安装系统服务（需要管理员/root）
  uninstall  卸载系统服务（需要管理员/root）
  upgrade    替换程序并重启服务，隧道不中断
  info       显示服务（或本机）检测到的 xray、WireGuard 工具与运行模式
  version    显示版本
  help       help [命令]

全局参数（放在命令之前；--data 和 --socket 也可放在命令之后）:
  --data 目录        服务未运行时使用的数据目录
                     （默认：ADVANCED_WG_HOME，否则为系统数据目录）
  --lang en|zh       语言（默认：ADVANCED_WG_LANG，否则为已保存的设置，否则英文）
  --socket 端点      服务的控制端点（默认：ADVANCED_WG_SOCKET，否则为
                     /run/advanced-wg/control.sock，macOS 为 /var/run/advanced-wg/control.sock，
                     Windows 为 \\.\pipe\advanced-wg）

所有命令都通过后台服务执行。服务未运行时，配置类命令（create、set、show、list、
delete、import、apply、export 等）在文件锁保护下直接修改 state.json；运行类命令
（instance start/stop/restart/status、logs、server peers）以退出码 6 报错。
查询命令支持 --json（输出格式稳定，见 docs/USAGE.zh-CN.md）。破坏性操作必须加 --yes。
实例、节点和服务端入站可以用名称或 ID 指定。

环境变量:
  ADVANCED_WG_HOME、ADVANCED_WG_LANG、ADVANCED_WG_SOCKET
  ADVANCED_WG_TOKEN   供 'client create' 使用的接入令牌（代替 --token-file）

运行 'advanced-wg <命令> --help' 查看命令参数。
`), "VERSION", core.Version)
}

func serverHelp() string {
	return i18n.T(`Usage:
  advanced-wg server create --name NAME [options] [--if-not-exists] [--json]
  advanced-wg server set NAME [options] [--no-wait] [--json]
  advanced-wg server show NAME [--json]          token, fingerprint, ports, firewall ports, join URL template
                                                 (running server on Linux: also the forwarding check)
  advanced-wg server join-url NAME --host ADDRESS [--port P] [--json]
  advanced-wg server token NAME [--regenerate --yes] [--json]
  advanced-wg server peers NAME [--json]         registered clients with live statistics (needs the service)
  advanced-wg server remove-peer NAME CLIENT --yes [--no-wait] [--json]
                                                 CLIENT = client name, VPN IP or public key

Options of create / set:
  --name NAME              instance name (set: rename)
  --iface NAME             WireGuard interface (default, and with "": first free awgN)
  --api-port P             TCP port of the config service (default 7600)
  --wg-port P              WireGuard UDP port (default 51820)
  --subnet CIDR            VPN subnet (default 10.66.0.0/24)
  --mtu N                  MTU (default 1420; 0 = 1420)
  --xray | --no-xray       enable or disable the Xray inbound
  --xray-port P            Xray TCP port (default 8443)
  --inbound NAME|auto      copy a server inbound library entry into the server (see
                           'advanced-wg inbound --help'); "auto" returns to the
                           automatic VLESS + REALITY inbound (the default). The copy
                           does not follow later edits of the entry: pick it again.
  --xray-security S        automatic inbound: reality | none ("none": LAN or testing only)
  --reality-dest HOST:PORT automatic inbound: REALITY target, e.g. www.microsoft.com:443
  --reality-sni NAME       automatic inbound: REALITY server name
  --autostart[=false]      start with the service
  --if-not-exists          (create) if the server exists, print it and exit 0

Changes to a running instance are applied right away; the command waits until
they are applied (up to 60s) and prints the method (hot update or restart).
--no-wait returns immediately. Exit code 1 if applying failed.
When a change alters what clients receive (inbound, Xray port, REALITY settings),
every client must run 'advanced-wg client fetch <name>' again; set prints a note.
After renewing a TLS certificate of the inbound run 'advanced-wg instance restart NAME'.
`, `用法:
  advanced-wg server create --name 名称 [选项] [--if-not-exists] [--json]
  advanced-wg server set 名称 [选项] [--no-wait] [--json]
  advanced-wg server show 名称 [--json]          令牌、指纹、端口、需放行的端口、接入串模板
                                                 （Linux 上运行中的服务端：另含转发检查）
  advanced-wg server join-url 名称 --host 地址 [--port 端口] [--json]
  advanced-wg server token 名称 [--regenerate --yes] [--json]
  advanced-wg server peers 名称 [--json]         已注册客户端及实时统计（需要服务）
  advanced-wg server remove-peer 名称 客户端 --yes [--no-wait] [--json]
                                                 客户端 = 客户端名称、VPN IP 或公钥

create / set 的选项:
  --name 名称              实例名称（set 时为改名）
  --iface 名称             WireGuard 接口（默认及 "" 时：第一个空闲的 awgN）
  --api-port 端口          配置下发服务的 TCP 端口（默认 7600）
  --wg-port 端口           WireGuard UDP 端口（默认 51820）
  --subnet CIDR            VPN 网段（默认 10.66.0.0/24）
  --mtu N                  MTU（默认 1420；0 即 1420）
  --xray | --no-xray       启用或停用 Xray 入站
  --xray-port 端口         Xray TCP 端口（默认 8443）
  --inbound 名称|auto      把服务端入站库中的条目复制到服务端（见
                           'advanced-wg inbound --help'）；auto 表示恢复为自动
                           VLESS + REALITY 入站（默认）。副本不会随条目后续的修改而变化，
                           需重新选用。
  --xray-security S        自动入站：reality | none（none 仅适用于内网或测试）
  --reality-dest 主机:端口 自动入站：REALITY 目标，如 www.microsoft.com:443
  --reality-sni 名称       自动入站：REALITY 服务器名
  --autostart[=false]      随服务启动
  --if-not-exists          （create）服务端已存在时输出它并以 0 退出

对运行中实例的修改会立即应用；命令会等待应用完成（最多 60 秒）并输出应用方式
（热更新或重启）。--no-wait 立即返回。应用失败时退出码为 1。
修改影响客户端收到的参数时（入站、Xray 端口、REALITY 设置），每个客户端都必须重新运行
'advanced-wg client fetch <名称>'；set 会输出提示。
更新入站的 TLS 证书后，请运行 'advanced-wg instance restart 名称'。
`)
}

func clientHelp() string {
	return i18n.T(`Usage:
  advanced-wg client create --name NAME (--join URL | --server HOST [--api-port P]
        (--token-file FILE|- | env ADVANCED_WG_TOKEN) [--fingerprint SHA256])
        [--mode direct|xray] [--local-port P] [--chain n1,n2] [--autostart]
        [--fetch] [--if-not-exists] [--json]
  advanced-wg client set NAME [options] [--no-wait] [--json]
  advanced-wg client fetch NAME [--yes] [--no-wait] [--json]
  advanced-wg client show NAME [--json]

Options:
  --join URL           join URL advwg://<token>@<host>:<port>?fp=<sha256>
                       (from: advanced-wg server join-url); fills server, port, token, fingerprint
  --server HOST        server address
  --api-port P         server config service port (default 7600)
  --token-file FILE    read the access token from FILE ("-" = standard input)
  --token TOKEN        access token on the command line (visible to other users of
                       this machine: prefer --join, --token-file or ADVANCED_WG_TOKEN)
  --fingerprint FP     pin the server certificate (default: trust on first fetch)
  --mode direct|xray   WireGuard straight over UDP, or carried over Xray
  --local-port P       local UDP port of the Xray tunnel (default 51821)
  --chain n1,n2        relay nodes (names or IDs, first hop first; "" clears)
  --iface NAME         WireGuard interface ("": first free awgN)
  --autostart[=false]  start with the service
  --fetch              (create) fetch the config from the server right away
  --if-not-exists      (create) if the client exists, print it and exit 0
  --yes                (fetch) apply significant changes without asking

fetch compares the new config with the saved one. Significant changes (server key,
addresses, ports, Xray parameters) are applied only after you confirmed them: at the
prompt (v shows the changes), or with --yes. In scripts the exit code is 8 without it.
Invalid values are always refused.
`, `用法:
  advanced-wg client create --name 名称 (--join 接入串 | --server 地址 [--api-port 端口]
        (--token-file 文件|- | 环境变量 ADVANCED_WG_TOKEN) [--fingerprint SHA256])
        [--mode direct|xray] [--local-port 端口] [--chain n1,n2] [--autostart]
        [--fetch] [--if-not-exists] [--json]
  advanced-wg client set 名称 [选项] [--no-wait] [--json]
  advanced-wg client fetch 名称 [--yes] [--no-wait] [--json]
  advanced-wg client show 名称 [--json]

选项:
  --join 接入串        advwg://<令牌>@<地址>:<端口>?fp=<sha256>
                       （由 advanced-wg server join-url 生成）；一次填好地址、端口、令牌和指纹
  --server 地址        服务器地址
  --api-port 端口      服务端配置下发端口（默认 7600）
  --token-file 文件    从文件读取接入令牌（- 表示标准输入）
  --token 令牌         在命令行中给出令牌（本机其他用户可见：建议使用 --join、
                       --token-file 或 ADVANCED_WG_TOKEN）
  --fingerprint 指纹   固定服务端证书指纹（默认：首次获取时信任）
  --mode direct|xray   WireGuard 直连 UDP，或经 Xray 传输
  --local-port 端口    Xray 隧道的本地 UDP 端口（默认 51821）
  --chain n1,n2        中转节点（名称或 ID，第一跳在前；"" 表示清空）
  --iface 名称         WireGuard 接口（""：第一个空闲的 awgN）
  --autostart[=false]  随服务启动
  --fetch              （create）创建后立即从服务端获取配置
  --if-not-exists      （create）客户端已存在时输出它并以 0 退出
  --yes                （fetch）不询问，直接应用重大变动

fetch 会比较新配置与已保存的配置。重大变动（服务端公钥、地址、端口、Xray 参数）
只有在你确认后才会应用：在提示处确认（v 可查看变动），或加 --yes。脚本中未加
--yes 时退出码为 8。不合法的值一律拒绝。
`)
}

func nodeHelp() string {
	return i18n.T(`Usage:
  advanced-wg node import (--link LINK | --file FILE | --file - | --subscription URL) [--json]
  advanced-wg node add --name NAME --protocol P --address HOST --port N [fields] [--json]
  advanced-wg node set NODE [fields] [--no-wait] [--json]
  advanced-wg node list [--json]
  advanced-wg node show NODE [--json]       (credentials are not shown)
  advanced-wg node link NODE [--json]       share link, including credentials
  advanced-wg node test NODE [--json]       TCP connect latency
  advanced-wg node delete NODE --yes [--json]

Fields (same as the TUI node form):
  --name --protocol (vless|vmess|trojan|shadowsocks|socks|http) --address --port
  --uuid --password --username --method --alter-id --flow
  --network (tcp|ws|grpc|httpupgrade|xhttp) --security (none|tls|reality)
  --sni --alpn --fingerprint --public-key --short-id --spider-x --path --host
  --header-type (none|http)    tcp only: HTTP header obfuscation; the requests
                               carry --host and --path (comma-separated lists)
  --pin-cert-sha256 HEX        tls: pin the server certificate (SHA-256, colons
                               allowed), e.g. for a self-signed certificate. Get it with:
                               openssl s_client -connect HOST:PORT </dev/null 2>/dev/null |
                                 openssl x509 -noout -fingerprint -sha256
  --allow-insecure=false       only clears the flag on a node saved by an older version:
                               Xray removed allowInsecure, so --allow-insecure is refused
  --name ""                    (set) the name becomes the address

'node link' refuses a node whose settings its link format cannot carry (e.g. TLS
on a SOCKS node); use 'advanced-wg export' for such nodes. Share links that ask to
skip the certificate check are imported with verification on, with a warning.

Nodes are relay/upstream hops of a client's chain only. Server inbounds are a
separate library ('advanced-wg inbound'); the two cannot be converted.
`, `用法:
  advanced-wg node import (--link 链接 | --file 文件 | --file - | --subscription URL) [--json]
  advanced-wg node add --name 名称 --protocol 协议 --address 地址 --port 端口 [字段] [--json]
  advanced-wg node set 节点 [字段] [--no-wait] [--json]
  advanced-wg node list [--json]
  advanced-wg node show 节点 [--json]       （不显示凭据）
  advanced-wg node link 节点 [--json]       分享链接（含凭据）
  advanced-wg node test 节点 [--json]       TCP 连接延迟
  advanced-wg node delete 节点 --yes [--json]

字段（与 TUI 节点表单一一对应）:
  --name --protocol (vless|vmess|trojan|shadowsocks|socks|http) --address --port
  --uuid --password --username --method --alter-id --flow
  --network (tcp|ws|grpc|httpupgrade|xhttp) --security (none|tls|reality)
  --sni --alpn --fingerprint --public-key --short-id --spider-x --path --host
  --header-type (none|http)    仅 tcp：HTTP 头伪装；请求使用 --host 和 --path
                               （均可用逗号分隔多个值）
  --pin-cert-sha256 十六进制   tls：固定服务器证书（SHA-256，可带冒号），例如自签名证书。
                               获取方法：openssl s_client -connect 主机:端口 </dev/null 2>/dev/null |
                                 openssl x509 -noout -fingerprint -sha256
  --allow-insecure=false       仅用于清除旧版本保存在节点上的该选项：Xray 已移除
                               allowInsecure，因此拒绝 --allow-insecure
  --name ""                    （set）名称改为地址

若节点的设置无法用其分享链接格式表示（例如 SOCKS 节点使用 TLS），'node link' 会拒绝；
此类节点请用 'advanced-wg export' 导出。要求跳过证书验证的分享链接按开启证书验证导入，
并给出警告。

节点只用作客户端代理链中的中转/上游节点。服务端入站是独立的库（'advanced-wg inbound'），
两者不能相互转换。
`)
}

func inboundHelp() string {
	return i18n.T(`Usage:
  advanced-wg inbound add --name NAME --protocol P [fields] [--json]
  advanced-wg inbound set INBOUND [fields] [--json]
  advanced-wg inbound list [--json]
  advanced-wg inbound show INBOUND [--json]   (credentials and the REALITY private key are not shown)
  advanced-wg inbound delete INBOUND --yes [--json]
  advanced-wg server create|set NAME --inbound INBOUND|auto

The server inbound library holds Xray inbounds a server can use instead of the
automatic VLESS + REALITY inbound. It is separate from the relay node library
('advanced-wg node'); the two cannot be converted. A server COPIES an entry
(server set NAME --inbound INBOUND): later edits or deletion of the entry do not
change the server; pick it again to use the new parameters, or --inbound auto
to return to automatic REALITY. Clients must fetch their config again afterwards.

Protocol, security layer and transport (the first is the default):
  vless        reality: tcp, xhttp, grpc
               tls:     tcp, ws, httpupgrade, xhttp, grpc
               none:    tcp, ws, httpupgrade, xhttp, grpc (LAN or testing only)
  trojan       tls:     tcp, ws, httpupgrade, xhttp, grpc
               none:    (LAN or testing only)
  vmess        none or tls: tcp, ws, xhttp
  shadowsocks  none: tcp (Shadowsocks 2022)
WireGuard UDP always travels over TCP: no kcp/quic, no h3, Shadowsocks clients
carry UDP over TCP (XUDP).

Fields:
  --name NAME                   entry name (unique; "auto" is reserved)
  --protocol P                  vless | vmess | trojan | shadowsocks
  --port P                      Xray TCP port set on a server that copies the entry
                                (0 or absent: keep the server's --xray-port)
  --uuid ID                     vless/vmess (generated if absent or empty)
  --password PW                 trojan password, or Shadowsocks key (base64; generated if absent or empty)
  --method M                    2022-blake3-aes-128-gcm | 2022-blake3-aes-256-gcm |
                                2022-blake3-chacha20-poly1305
  --network N                   tcp | ws | httpupgrade | xhttp | grpc
  --path P                      ws/httpupgrade/xhttp path or gRPC service name (generated if absent or empty)
  --host H                      HTTP Host header (ws/httpupgrade/xhttp)
  --security S                  none | tls | reality
  --cert-file F --key-file F    tls: PEM certificate and key files on the server
  --alpn LIST                   tls: h2 and/or http/1.1 (h3 is refused)
  --pin-cert[=false]            tls: clients pin the certificate's SHA-256 (self-signed certificates;
                                clients must fetch again after the certificate changes)
  --reality-dest HOST:PORT      reality target (default www.microsoft.com:443)
  --reality-server-names LIST   reality server names (default: the target host)
  --reality-private-key K       reality key (generated if absent or empty; the public key is derived)
  --reality-short-id HEX        reality short ID (generated if absent or empty)
  --connect-address HOST        address clients dial instead of the server address (CDN domain)
  --connect-port P              port clients dial (default: the server's Xray port)
  --sni NAME                    TLS server name clients send (tls: default Host; reality:
                                default the first server name)
  --fingerprint F               client TLS fingerprint (default chrome)

Example (behind a CDN that forwards to the server's port 443 with TLS):
  advanced-wg inbound add cdn-ws --protocol vless --security tls --network ws \
      --cert-file /etc/ssl/cdn.pem --key-file /etc/ssl/cdn.key \
      --host cdn.example.com --connect-address cdn.example.com --port 443
  advanced-wg server set edge --inbound cdn-ws
`, `用法:
  advanced-wg inbound add --name 名称 --protocol 协议 [字段] [--json]
  advanced-wg inbound set 入站 [字段] [--json]
  advanced-wg inbound list [--json]
  advanced-wg inbound show 入站 [--json]      （不显示凭据和 REALITY 私钥）
  advanced-wg inbound delete 入站 --yes [--json]
  advanced-wg server create|set 名称 --inbound 入站|auto

服务端入站库保存服务端可用来代替自动 VLESS + REALITY 入站的 Xray 入站。它与中转节点库
（'advanced-wg node'）相互独立，两者不能相互转换。服务端会“复制”条目
（server set 名称 --inbound 入站）：之后修改或删除条目不会影响该服务端；要使用新参数请
重新选用，或用 --inbound auto 恢复为自动 REALITY。之后客户端必须重新获取配置。

协议、安全层与传输方式（第一个为默认值）:
  vless        reality：tcp、xhttp、grpc
               tls：    tcp、ws、httpupgrade、xhttp、grpc
               none：   tcp、ws、httpupgrade、xhttp、grpc（仅限内网或测试）
  trojan       tls：    tcp、ws、httpupgrade、xhttp、grpc
               none：   （仅限内网或测试）
  vmess        none 或 tls：tcp、ws、xhttp
  shadowsocks  none：tcp（Shadowsocks 2022）
WireGuard 的 UDP 始终经 TCP 传输：不提供 kcp/quic，不允许 h3，Shadowsocks 客户端以
UDP over TCP（XUDP）方式传输 UDP。

字段:
  --name 名称                   条目名称（唯一；auto 为保留名称）
  --protocol 协议               vless | vmess | trojan | shadowsocks
  --port 端口                   复制该条目的服务端所使用的 Xray TCP 端口
                                （0 或不填：沿用服务端的 --xray-port）
  --uuid ID                     vless/vmess（不填或为空则自动生成）
  --password 密码               trojan 密码，或 Shadowsocks 密钥（base64；不填或为空则自动生成）
  --method 方式                 2022-blake3-aes-128-gcm | 2022-blake3-aes-256-gcm |
                                2022-blake3-chacha20-poly1305
  --network 传输                tcp | ws | httpupgrade | xhttp | grpc
  --path 路径                   ws/httpupgrade/xhttp 路径或 gRPC 服务名（不填或为空则自动生成）
  --host 主机                   HTTP Host 头（ws/httpupgrade/xhttp）
  --security 安全层             none | tls | reality
  --cert-file 文件 --key-file 文件
                                tls：服务器上的 PEM 证书和私钥文件
  --alpn 列表                   tls：h2 和/或 http/1.1（拒绝 h3）
  --pin-cert[=false]            tls：客户端固定证书的 SHA-256（自签名证书；证书变更后
                                客户端必须重新获取配置）
  --reality-dest 主机:端口      reality 目标（默认 www.microsoft.com:443）
  --reality-server-names 列表   reality 服务器名（默认：目标主机）
  --reality-private-key 私钥    reality 私钥（不填或为空则自动生成；公钥自动推导）
  --reality-short-id 十六进制   reality short ID（不填或为空则自动生成）
  --connect-address 主机        客户端代替服务器地址去连接的地址（CDN 域名）
  --connect-port 端口           客户端连接的端口（默认：服务端的 Xray 端口）
  --sni 名称                    客户端发送的 TLS 服务器名（tls：默认为 Host；reality：
                                默认为第一个服务器名）
  --fingerprint 指纹            客户端 TLS 指纹（默认 chrome）

示例（位于 CDN 之后，CDN 以 TLS 回源到服务器的 443 端口）:
  advanced-wg inbound add cdn-ws --protocol vless --security tls --network ws \
      --cert-file /etc/ssl/cdn.pem --key-file /etc/ssl/cdn.key \
      --host cdn.example.com --connect-address cdn.example.com --port 443
  advanced-wg server set edge --inbound cdn-ws
`)
}

func instanceHelp() string {
	return i18n.T(`Usage:
  advanced-wg instance list [--json]
  advanced-wg instance status [NAME] [--json]     runtime status, sync state (needs the service)
  advanced-wg instance start|stop|restart NAME [--json]   (needs the service)
  advanced-wg instance enable|disable NAME [--json]       start with the service or not
  advanced-wg instance delete NAME --yes [--json]

The status shows desired_generation, applied_generation, in_sync, apply_method
and last_error.
`, `用法:
  advanced-wg instance list [--json]
  advanced-wg instance status [名称] [--json]     运行状态、同步状态（需要服务）
  advanced-wg instance start|stop|restart 名称 [--json]   （需要服务）
  advanced-wg instance enable|disable 名称 [--json]       是否随服务启动
  advanced-wg instance delete 名称 --yes [--json]

状态包含 desired_generation、applied_generation、in_sync、apply_method 和 last_error。
`)
}

func logsHelp() string {
	return i18n.T(`Usage:
  advanced-wg logs NAME [-f] [--lines N]

  -f, --follow   keep printing new lines until Ctrl+C
  -n, --lines N  number of past lines (default 100)

Needs the service (exit code 6 when it is not running).
`, `用法:
  advanced-wg logs 名称 [-f] [--lines N]

  -f, --follow   持续输出新日志，直到 Ctrl+C
  -n, --lines N  历史行数（默认 100）

需要服务（服务未运行时退出码为 6）。
`)
}

func settingsHelp() string {
	return i18n.T(`Usage:
  advanced-wg settings show [--json]
  advanced-wg settings set [--xray-path P] [--wg-quick-path P] [--wg-path P]
                           [--xray-log-level warning|info|debug|error|none] [--lang en|zh] [--json]

An empty path ("") means auto-detect.
`, `用法:
  advanced-wg settings show [--json]
  advanced-wg settings set [--xray-path 路径] [--wg-quick-path 路径] [--wg-path 路径]
                           [--xray-log-level warning|info|debug|error|none] [--lang en|zh] [--json]

路径为空（""）表示自动检测。
`)
}

func applyHelp() string {
	return i18n.T(`Usage:
  advanced-wg apply -f FILE|- [--dry-run] [--prune] [--no-wait] [--json]
  advanced-wg export [-o FILE] [--include-secrets] [--json]

apply makes the configuration match a network.yaml (settings, servers, clients,
nodes, inbounds; matched by name). Applying the same file again changes nothing.
  --dry-run   only print the planned changes
  --prune     also delete instances, nodes and server inbounds that are not in the file
token_file (relative to the YAML file) and token_env are read by this command.

export writes YAML to standard output (or -o FILE). Private keys, tokens and
node/inbound credentials are only included with --include-secrets. See examples/network.yaml.
`, `用法:
  advanced-wg apply -f 文件|- [--dry-run] [--prune] [--no-wait] [--json]
  advanced-wg export [-o 文件] [--include-secrets] [--json]

apply 让配置与 network.yaml 一致（settings、servers、clients、nodes、inbounds，
按名称匹配），重复执行结果不变。
  --dry-run   只输出计划的变更
  --prune     同时删除文件中没有的实例、节点和服务端入站
token_file（相对于 YAML 文件）和 token_env 由本命令读取。

export 把 YAML 输出到标准输出（或 -o 文件）。私钥、令牌和节点/入站凭据只有加
--include-secrets 才会导出。示例见 examples/network.yaml。
`)
}

func serviceHelp() string {
	return i18n.T(`Usage:
  advanced-wg service [--group NAME]       run the background service (used by systemd,
                                           launchd and the Windows service manager)
                     [--sddl SDDL]         Windows: security descriptor of the control pipe
                                           (default: SYSTEM and Administrators only)
  advanced-wg service status [--json]
  advanced-wg service start|stop|restart   (Administrator/root)
  advanced-wg install [--data DIR] [--lang en|zh] [--group NAME] [--no-start]
                      [--import-from DIR] [--dry-run [--os linux|darwin|windows]]
  advanced-wg uninstall [--purge --yes]    the data directory is kept unless --purge

install copies this binary to the standard location, registers the service and
starts it. --group (Linux/macOS) lets members of that group use the command line
and the TUI without sudo. --import-from copies state.json from an older per-user
data directory. --dry-run only prints what would be written.
'daemon' is a deprecated alias of 'service'.
`, `用法:
  advanced-wg service [--group 组名]       运行后台服务（由 systemd、launchd 或
                                           Windows 服务管理器启动）
                     [--sddl SDDL]         Windows：控制管道的安全描述符
                                           （默认仅 SYSTEM 和 Administrators）
  advanced-wg service status [--json]
  advanced-wg service start|stop|restart   （需要管理员/root）
  advanced-wg install [--data 目录] [--lang en|zh] [--group 组名] [--no-start]
                      [--import-from 目录] [--dry-run [--os linux|darwin|windows]]
  advanced-wg uninstall [--purge --yes]    默认保留数据目录，--purge 才删除

install 把本程序复制到标准位置、注册服务并启动。--group（Linux/macOS）让该组成员
无需 sudo 即可使用命令行和 TUI。--import-from 从旧版本的用户数据目录导入 state.json。
--dry-run 只打印将要写入的内容。
'daemon' 是 'service' 的已弃用别名。
`)
}

func upgradeHelp() string {
	return i18n.T(`Usage:
  advanced-wg upgrade NEW_BINARY [--dry-run] [--yes] [--force] [--wait] [--json]

Replaces the installed advanced-wg with NEW_BINARY and restarts the service
without taking the tunnels down (Administrator/root):
  1. the service copies NEW_BINARY next to the installed binary and runs
     '<copy> version --json': the version must parse, the os/arch must match,
     and it must be newer (same version or downgrade: --force);
  2. it replaces the binary atomically and keeps the previous one as <exe>.old
     (Windows: the running .exe is renamed to <exe>.old, deleted after success);
  3. a helper process, detached from the service, restarts the service through
     systemd / launchd / the Windows service manager. The old service stops
     only its control plane: WireGuard interfaces stay up, xray stops. The new
     service takes the interfaces over (no rebuild if their configuration is
     unchanged) and restarts xray right away: a tunnel carried by xray pauses
     for a moment, a direct WireGuard tunnel does not;
  4. the helper checks the new service within about 30 s (control endpoint,
     version, every instance that was running and in sync is so again). If that
     fails it restores <exe>.old and restarts once more (never a second rollback).
     The result is shown by 'advanced-wg info' and 'service status' and written
     to the service log.

The command returns as soon as the service accepted the upgrade, so a lost SSH
session (for example one that goes through the tunnel) does not stop it.
When the service is not running (stop a service too old for this command first),
the binary is only replaced, without a restart: the installed service binary (as registered
with systemd, launchd or the Windows service manager), or this program when the
service is not installed. NEW_BINARY may be this program itself, e.g.
  sudo ./advanced-wg-new upgrade ./advanced-wg-new --yes

  --dry-run   check NEW_BINARY and print the plan, change nothing
  --yes, -y   do not ask (required when stdin is not a terminal, and with --json)
  --force     allow the same version or a downgrade
  --wait      wait for the result (reconnecting while the service restarts);
              exit code 1 if the upgrade failed or was rolled back
  --json      print the plan as JSON (with --wait: {"plan", "result"})
On Linux/macOS NEW_BINARY must not be writable by group/others and must be owned by
root (run without root and without the service: by root or by you); the directory
of the binary that is replaced must not be writable by group/others either.
`, `用法:
  advanced-wg upgrade 新程序 [--dry-run] [--yes] [--force] [--wait] [--json]

用 新程序 替换已安装的 advanced-wg，并在不中断隧道的情况下重启服务（需要管理员/root）：
  1. 服务把新程序复制到已安装程序所在目录并运行 '<副本> version --json'：版本号必须
     能解析、os/arch 必须一致，且必须比当前版本新（相同版本或降级需加 --force）；
  2. 原子替换程序，并把旧程序保留为 <exe>.old（Windows：运行中的 .exe 改名为
     <exe>.old，成功后删除）；
  3. 一个脱离服务的辅助进程通过 systemd / launchd / Windows 服务管理器重启服务。
     旧服务只停止控制面：WireGuard 接口保持运行，xray 停止。新服务接管这些接口
     （配置未变则不重建）并立即重新启动 xray：经 xray 传输的隧道会短暂停顿，
     直连的 WireGuard 隧道不受影响；
  4. 辅助进程在约 30 秒内检查新服务（控制端点、版本、升级前运行且已同步的实例都恢复
     运行并已同步）。不通过则恢复 <exe>.old 并再重启一次（不会再次回滚）。结果显示在
     'advanced-wg info' 和 'service status' 中，并写入服务日志。

服务受理升级后命令立即返回，因此 SSH 会话断开（例如经过隧道的会话）不会中断升级。
服务未运行时（服务版本过旧、不支持本命令时请先停止服务）只替换程序、不重启：替换的是已安装的服务程序
（即在 systemd、launchd 或 Windows 服务管理器中登记的程序），服务未安装时替换当前程序。
新程序可以就是当前程序本身，例如：
  sudo ./advanced-wg-new upgrade ./advanced-wg-new --yes

  --dry-run   检查新程序并打印计划，不做任何修改
  --yes, -y   不询问（标准输入不是终端时，以及使用 --json 时必须加）
  --force     允许相同版本或降级
  --wait      等待结果（服务重启期间自动重连）；升级失败或已回滚时退出码为 1
  --json      以 JSON 输出计划（加 --wait 时为 {"plan", "result"}）
Linux/macOS 上新程序不允许组或其他用户写入，且属主必须是 root（不以 root 运行且服务未运行时：
root 或你自己）；被替换程序所在的目录也不允许组或其他用户写入。
`)
}
