# Advanced-WG

[English](README.md) | 简体中文

> 本文为中文辅助说明，以 [英文 README](README.md) 为准。

跨平台（Windows / macOS / Linux）的终端界面工具，用于在**你所管理的机器之间**建立私有 WireGuard 网络；当链路上的 UDP 被限速、降级或不稳定时，可选用 **Xray 传输**，把 WireGuard 承载在加密的 TCP 连接中。

目标是为服务器建立一个**安全、私有的运维网络**：SSH、RDP、数据库、管理后台、监控等只开放在 VPN 私网地址上，不暴露到公网；即使跨越对 UDP 做强 QoS 的运营商网络，也能保持可用。

## 使用场景

**跨地域的安全远程运维。** 你在机房、云上和办公室都有服务器，需要一张私网把它们连起来用于运维管理：

- 管理类服务（SSH、RDP、数据库端口、控制台）**只监听 VPN 地址**，不再绑定公网 IP。
- 每台机器通过 WireGuard 密钥认证，没有密钥无法访问私网中的任何服务。
- 新机器凭一次性接入令牌加入，服务端自动分配地址；私钥只保存在生成它的机器上。

**抗 UDP QoS，保持连接可用。** WireGuard 只使用 UDP，而不少宽带、移动网络和企业网络会对 UDP 限速、降低优先级甚至丢弃（QoS），导致异地之间的 WireGuard 链路又慢又不稳定。Advanced-WG 可将链路切换为 **Xray 传输**：

- **UDP over TCP**：WireGuard 数据包承载在 XTLS/VLESS 的 TCP 流中，按普通 TCP 流量对待，避开针对 UDP 的限速。
- **加密与流量混淆**：TCP 流使用 REALITY（TLS 1.3）保护，表现为普通的 TLS 会话，而不是容易被降级处理的可识别 VPN 协议；WireGuard 自身的端到端加密仍在其内部生效。
- **中转跳点**：当两地之间直连线路质量差时，TCP 流可以经由你自己控制的中转节点（例如其它地区的跳板机、公司出口网关）。

> **合规使用。** 本程序用于连接和管理你拥有或被授权管理的系统。请遵守你所在地以及所使用网络适用的法律法规和网络使用规定。

## 功能

- **服务端实例**：三个端口——本程序的服务端口（HTTPS，鉴权 + 配置下发）、WireGuard 端口、Xray（VLESS + REALITY）端口。自动分配地址、为每个客户端生成预共享密钥、新增客户端时热更新 peer 而不重启接口。
- **客户端实例**：填写服务器地址、服务端口和接入令牌即可获取配置；可选择**直连**或 **Xray 传输**，并可经由中转节点组成的代理链。
- **Xray 节点库**：导入分享链接（vless / vmess / trojan / ss / socks / http）或订阅、手动添加、测延迟、导出分享链接。节点用作中转跳点，或保存 Xray 服务器连接信息。
- WireGuard 与 Xray 的配置文件全部由程序生成和维护。
- 中英双语界面（默认英文），支持无界面 `daemon` 模式作为系统服务运行。

## 工作原理

```
直连:  客户端 WireGuard --UDP----------------------------------------------> 服务端 WireGuard :51820

Xray:  客户端 WireGuard --> 127.0.0.1:51821/udp (dokodemo-door)
                               |
                               +-- Xray --VLESS over TCP + REALITY--> [中转1] --> [中转2] --> 服务端 Xray :8443
                                                                                     |
                                                freedom (redirect 127.0.0.1:51820) --+--> 服务端 WireGuard
```

- 服务端 Xray 出站为 `freedom`，`redirect` **固定指向本机 WireGuard 端口**，并通过 `finalRules` 只放行发往 `127.0.0.1:<WG端口>` 的 UDP，无法被当作通用代理使用。
- 中转跳点通过 `sockopt.dialerProxy` 串联；Xray 方式下客户端 MTU 自动降为 1280。
- 客户端使用 Xray 方式且配置了中转节点时，**获取配置的请求也经由该链路发出**（临时启动一个本地 SOCKS5 -> 中转链的 xray）。

## 安全设计

- 配置下发服务使用自签名 TLS 证书 + **证书指纹固定**：客户端可填写服务端显示的指纹；留空则首次连接时信任并固定（TOFU），之后指纹不符将拒绝连接。
- 客户端只上传 WireGuard **公钥**，私钥不离开客户端。
- 令牌常量时间比较；1 分钟内失败 5 次封禁来源 IP 5 分钟。重置令牌不影响已注册客户端。
- 每个客户端独立的预共享密钥；在服务端移除客户端立即生效。
- `state.json`（含私钥）及所有生成的配置文件权限均为 0600。

## 依赖

| 平台 | WireGuard | Xray（仅 Xray 方式需要） |
|---|---|---|
| Windows | [WireGuard for Windows](https://www.wireguard.com/install/)（使用 `wireguard.exe /installtunnelservice` 与 `wg.exe`） | [Xray-core](https://github.com/XTLS/Xray-core/releases) |
| Linux | `wireguard-tools`（`wg-quick`、`wg`） | 同上 |
| macOS | `brew install wireguard-tools`（需要 Homebrew 的 bash >= 4） | 同上 |

xray 的查找顺序：设置中指定的路径 -> `PATH` -> 本程序所在目录 -> `数据目录/bin`。

管理 WireGuard 接口需要**管理员（Windows）/ root（Linux、macOS）**权限。

## 使用

```sh
advanced-wg                      # 打开 TUI
advanced-wg daemon [实例名...]   # 无界面运行（默认启动所有“自动启动”实例），适合系统服务
advanced-wg list                 # 列出实例
advanced-wg --data 目录 ...      # 指定数据目录（或环境变量 ADVANCED_WG_HOME）
advanced-wg --lang zh ...        # 界面语言 en | zh（或环境变量 ADVANCED_WG_LANG；TUI 中按 L 切换）
```

默认数据目录：Windows `%AppData%\advanced-wg`，Linux `~/.config/advanced-wg`，macOS `~/Library/Application Support/advanced-wg`。

### 典型流程

1. **服务端机器**：按 `n` 新建服务端 -> 保存 -> `s` 启动 -> `i` 查看接入信息（令牌、指纹、需放行的端口）。
2. **客户端机器**：按 `c` 新建客户端 -> 填写服务器地址、服务端口、令牌（指纹可选）-> 保存后自动获取配置 -> `s` 连接。
3. **链路上 UDP 受限时**：在客户端详情页按 `m` 切换为「Xray 代理」；如需中转，在主界面 `x` 进入节点库添加中转节点，并在客户端中选为代理链。

### 快捷键

| 页面 | 按键 |
|---|---|
| 主界面 | `up/down` 选择、`enter` 打开、`n` 新建服务端、`c` 新建客户端、`s` 启停、`d` 删除、`x` 节点库、`L` 切换语言、`q` 退出 |
| 服务端 | `s` 启停、`e` 编辑、`i` 接入信息、`t` 重置令牌、`x` 移除客户端、`l` 日志 |
| 客户端 | `s` 连接/断开、`f` 获取配置、`m` 切换直连/Xray、`e` 编辑、`l` 日志 |
| 节点库 | `a` 导入链接、`u` 订阅、`n` 手动添加、`e` 编辑、`v` 分享链接、`t` 测延迟、`d` 删除 |
| 表单 | `tab/up/down` 切换字段、`left/right/空格` 选择、`ctrl+s` 保存、`esc` 取消 |

界面装饰全部使用 ASCII 字符（无 emoji、无宽度歧义符号），在旧版 Windows 控制台和中文环境终端中显示一致、不会错位或乱码。

### 作为系统服务（示例：systemd）

```ini
[Unit]
Description=Advanced-WG
After=network-online.target

[Service]
ExecStart=/usr/local/bin/advanced-wg --data /etc/advanced-wg daemon
Restart=on-failure

[Install]
WantedBy=multi-user.target
```

## 说明与限制

- 实例生命周期跟随本程序进程：退出 TUI 会停止所有实例（会先确认）。需要常驻请使用 `daemon` 模式。
- xray 进程意外退出会自动重启。
- 服务端默认不开启 IP 转发，客户端之间互访需自行开启（Linux：`net.ipv4.ip_forward=1`）。
- 仅支持 IPv4 VPN 网段。
- 新版 Xray 的 `freedom` 默认阻止访问回环/私有地址，生成的服务端配置已加入上述最小范围的 `finalRules` 放行规则。

## 构建与测试

```sh
go build -o advanced-wg ./cmd/advanced-wg
go test ./...
```

交叉编译：`GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" ./cmd/advanced-wg`

Xray 集成测试（用真实 xray 校验所有生成的配置，并实测 UDP 经 dokodemo-door -> VLESS -> 中转链 -> freedom 转发的往返）：

```sh
XRAY_BIN=/path/to/xray go test ./internal/xray -run Integration -v
XRAY_BIN=/path/to/xray XRAY_REALITY=1 XRAY_REALITY_CHAIN=1 go test ./internal/xray -run TunnelReality -v   # 需要外网
```

## 开源协议

Advanced-WG 以 [MIT 协议](LICENSE) 发布。

- 编译进程序的 Go 依赖库均为宽松协议（MIT 或 BSD-3-Clause），其版权声明与协议全文汇总在 [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md)。分发二进制时请一并附带该文件。
- [Xray-core](https://github.com/XTLS/Xray-core)（MPL-2.0）和 WireGuard 工具（[wireguard-tools](https://git.zx2c4.com/wireguard-tools/) 为 GPL-2.0，[WireGuard for Windows](https://git.zx2c4.com/wireguard-windows/) 为 MIT）**没有**被包含或链接。本程序只是以外部程序方式调用用户另行安装的副本并生成它们的配置文件，因此这些协议不约束本项目代码。如果你在自己的发行包中捆绑它们的二进制，则需按其协议处理这部分再分发（例如提供对应源码）。
- 「WireGuard」是 Jason A. Donenfeld 的注册商标。Advanced-WG 是独立项目，与 WireGuard 项目及 Project X (Xray) 无隶属或背书关系。
