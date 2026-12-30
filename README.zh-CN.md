# Advanced-WG

[English](README.md) | 简体中文

> 本文为中文辅助说明，以 [英文 README](README.md) 为准。

跨平台（Windows / macOS / Linux）工具，用于在**你所管理的机器之间**建立私有 WireGuard 网络；当链路上的 UDP 被限速、降级或不稳定时，可选用 **Xray 传输**，把 WireGuard 承载在加密的 TCP 连接中。程序只有一个可执行文件：负责运行隧道的后台系统服务、终端界面（TUI），以及可用于脚本的命令行。

**完整文档：[docs/USAGE.zh-CN.md](docs/USAGE.zh-CN.md)**——各平台安装、分步教程、终端界面、日常运维、命令行与 `network.yaml` 参考、故障排查。

## 使用场景

**跨地域的安全远程运维。** 你在机房、云上和办公室都有服务器，需要一张私网把它们连起来用于运维管理：SSH、RDP、数据库、控制台、监控等**只监听 VPN 地址**，不再绑定公网 IP。每台机器通过 WireGuard 密钥认证；新机器凭一次性接入令牌加入，服务端自动分配地址，私钥只保存在生成它的机器上。

**抗 UDP QoS，保持连接可用。** WireGuard 只使用 UDP，而不少宽带、移动网络和企业网络会对 UDP 限速、降低优先级甚至丢弃（QoS）。Advanced-WG 可将链路切换为 **Xray 传输**：

- **UDP over TCP**：WireGuard 数据包承载在 XTLS/VLESS 的 TCP 流中，按普通 TCP 流量对待。
- **加密与流量混淆**：TCP 流使用 REALITY（TLS 1.3）保护，表现为普通的 TLS 会话，而不是容易被降级处理的可识别 VPN 协议；WireGuard 自身的端到端加密仍在其内部生效。
- **中转跳点**：当两地之间直连线路质量差时，TCP 流可以经由你自己控制的中转节点（例如其它地区的跳板机、公司出口网关）。

> **合规使用。** 本程序用于连接和管理你拥有或被授权管理的系统。请遵守你所在地以及所使用网络适用的法律法规和网络使用规定。

## 功能

- **服务端实例**：服务端口（HTTPS，鉴权 + 配置下发）、WireGuard 端口、Xray（VLESS + REALITY）端口；自动分配地址、为每个客户端生成预共享密钥、新增客户端时热更新 peer 而不重启接口。
- **客户端实例**：用接入串即可加入；可选择**直连**或 **Xray 传输**，并可经由中转节点组成的代理链。
- **中转节点库**（客户端）：导入分享链接（vless / vmess / trojan / ss / socks / http）或订阅、手动添加、测延迟、导出分享链接。
- **服务端入站库**（服务端）：除默认的自动 VLESS + REALITY 入站外，服务端还可以复制入站配置：使用自己证书的 VLESS / Trojan over TLS、放在 CDN 后面的 WebSocket / HTTPUpgrade / XHTTP（客户端使用独立的连接地址）、基于 XHTTP 或 gRPC 的 VLESS + REALITY、Shadowsocks 2022、VMess；WireGuard 的 UDP 始终经 TCP 传输。见[教程 D](docs/USAGE.zh-CN.md#6-教程-d---服务端入站库)。
- **系统服务**：`advanced-wg install` 注册 systemd / launchd / Windows 服务；即使没有用户登录，实例也会持续运行。
- **面向自动化的命令行**：TUI 中的每个操作都有对应的非交互命令，支持 `--json` 输出并有明确的退出码；还可以幂等地应用声明式的 `network.yaml`。
- **热更新**：中转链、peer、直连/Xray 切换无需重启实例即可生效，并带有偏差检测，必要时自动退回到重启。
- WireGuard 与 Xray 的配置文件全部由程序生成和维护。中英双语界面（默认英文）。

## 工作原理

```
直连:  客户端 WireGuard --UDP---------------------------------------> 服务端 WireGuard :51820

Xray:  客户端 WireGuard --> 127.0.0.1:51821/udp --> 客户端 xray
         --VLESS over TCP + REALITY--> [中转1] --> [中转2] --> 服务端 xray :8443
         --> freedom，固定转发到 127.0.0.1:51820 --> 服务端 WireGuard

控制:  advanced-wg (TUI) / advanced-wg <命令>  --本地 socket 或命名管道-->  advanced-wg service
```

在服务模式下（正常情况），服务是唯一运行实例的进程，TUI 和命令行都是它的客户端。详见[基本概念](docs/USAGE.zh-CN.md#1-基本概念)和[教程 B](docs/USAGE.zh-CN.md#4-教程-b---使用-reality-的-xray-传输)。

## 依赖

| 平台 | WireGuard | Xray（仅 Xray 传输需要） |
|---|---|---|
| Windows | [WireGuard for Windows](https://www.wireguard.com/install/)（提供 `wireguard.exe`、`wg.exe`） | [Xray-core](https://github.com/XTLS/Xray-core/releases) |
| Linux | `wireguard-tools`（`wg-quick`、`wg`），内核 5.6+ 或 WireGuard 内核模块 | 同上 |
| macOS | `brew install wireguard-tools`（仅装 App Store 版应用不够） | 同上，或 `brew install xray` |

这些工具需要能被服务找到：WireGuard 的官方安装程序和软件包会把工具装在 Advanced-WG 查找的位置；xray 最简单的做法是放在已安装的 `advanced-wg` 程序同目录，或用 `advanced-wg settings set --xray-path <路径>` 指定。各平台的详细说明见[安装](docs/USAGE.zh-CN.md#2-安装)。安装服务和运行实例需要**管理员（Windows）或 root（Linux/macOS）**权限。

## 快速入门

**1. 获取程序。** 下载对应平台的构建（`advanced-wg-<系统>-<架构>`，重命名为 `advanced-wg` / `advanced-wg.exe`），或用 Go 1.26+ 自行编译：

```sh
go build -o advanced-wg ./cmd/advanced-wg
```

**2. 在两台机器上安装依赖和服务**（见[依赖](#依赖)）。

```powershell
# Windows，已提升权限的 PowerShell（“以管理员身份运行”）
.\advanced-wg.exe install
# 然后重新打开一个已提升权限的终端，让 advanced-wg 出现在 PATH 中
advanced-wg service status
advanced-wg info                   # xray 和 WireGuard 工具不能显示「未找到」
```

```sh
# Linux / macOS
chmod +x advanced-wg
sudo ./advanced-wg install          # 加 --group 组名 可让该组成员免 sudo 使用
sudo advanced-wg service status
sudo advanced-wg info               # xray 和 WireGuard 工具不能显示「未找到」
```

**3. 机器 A（服务端，公网域名 `vpn.example.com`）：**

```sh
sudo advanced-wg server create --name s1 --autostart
sudo advanced-wg instance start s1
sudo advanced-wg server show s1                              # 「Open in the firewall: 7600/tcp, 51820/udp, 8443/tcp」
sudo advanced-wg server join-url s1 --host vpn.example.com   # advwg://<令牌>@vpn.example.com:7600?fp=<sha256>
```

在防火墙中放行列出的端口。接入串里包含接入令牌，请像对待密码一样传递。

**4. 机器 B（客户端）：**

```sh
sudo advanced-wg client create --name c1 --join 'advwg://<令牌>@vpn.example.com:7600?fp=<sha256>' --fetch --autostart
sudo advanced-wg instance start c1
```

**5. 检查：** 在 B 上执行 `sudo advanced-wg instance status c1`，在 A 上执行 `sudo advanced-wg server peers s1`（可以看到握手），并在 B 上 `ping 10.66.0.1`。

**6. 可选：链路上 UDP 受限时切换到 Xray 传输**（两台机器都需要 xray；在线生效，不重建接口）：

```sh
sudo advanced-wg client set c1 --mode xray
sudo advanced-wg node import --link 'vless://...'      # 可选：中转节点
sudo advanced-wg client set c1 --chain hop1
```

**7. 以后升级：** `sudo advanced-wg upgrade ./advanced-wg-new` 替换程序并重启服务，WireGuard 接口保持运行，即使经隧道的 SSH 会话也不会断开（Linux/macOS：新文件的属主必须是 root）；见[升级](docs/USAGE.zh-CN.md#10-升级)。

Windows 上在已提升权限的终端中执行同样的命令，去掉 `sudo` 即可。**也可以直接运行不带参数的 `advanced-wg`**，在终端界面中交互完成以上所有操作。

## 文档

详细教程见 **[docs/USAGE.zh-CN.md](docs/USAGE.zh-CN.md)**（[English](docs/USAGE.md)）：

1. [基本概念](docs/USAGE.zh-CN.md#1-基本概念)——服务、实例、中转节点与服务端入站、服务/嵌入/离线模式、数据目录、权限、语言
2. [安装](docs/USAGE.zh-CN.md#2-安装)——各平台的依赖和服务安装、升级、迁移、卸载
3. [教程 A](docs/USAGE.zh-CN.md#3-教程-a---两台机器直连-wireguard)——两台机器直连 WireGuard
4. [教程 B](docs/USAGE.zh-CN.md#4-教程-b---使用-reality-的-xray-传输)——使用 REALITY 的 Xray 传输
5. [教程 C](docs/USAGE.zh-CN.md#5-教程-c---经由节点的中转链)——经由节点的中转链
6. [教程 D](docs/USAGE.zh-CN.md#6-教程-d---服务端入站库)——服务端入站库：其它协议、TLS 证书、CDN
7. [教程 E](docs/USAGE.zh-CN.md#7-教程-e---用-apply-和-export-做声明式配置)——用 apply 和 export 做声明式配置
8. [使用终端界面](docs/USAGE.zh-CN.md#8-使用终端界面)——各界面与快捷键
9. [日常运维](docs/USAGE.zh-CN.md#9-日常运维)——日志、状态与同步字段、自动启动、重启与崩溃、文件位置
10. [升级](docs/USAGE.zh-CN.md#10-升级)——`advanced-wg upgrade`：交接原理、各平台行为、健康检查与回滚、经隧道的 SSH 中升级
11. [命令行参考](docs/USAGE.zh-CN.md#11-命令行参考)——全部命令和参数、环境变量、退出码、JSON 输出
12. [network.yaml 参考](docs/USAGE.zh-CN.md#12-networkyaml-参考)
13. [内部机制](docs/USAGE.zh-CN.md#13-内部机制)——热更新、进程守护、安全设计
14. [故障排查](docs/USAGE.zh-CN.md#14-故障排查)
15. [新安装的验证清单](docs/USAGE.zh-CN.md#15-新安装的验证清单)——供管理员使用

`advanced-wg help [命令]` 可查看内置帮助。带注释的 `network.yaml` 示例见 [examples/network.yaml](examples/network.yaml)。

## 安全设计

- 配置下发服务使用自签名 TLS 证书 + **证书指纹固定**（接入串中带有指纹；没有时首次连接即信任并固定）。
- 客户端只上传 WireGuard **公钥**；每个客户端独立的预共享密钥；在服务端移除客户端立即生效。
- 客户端会严格校验服务端下发的配置，配置无法把命令带进 `wg-quick`；重大变动必须经你查看并确认后才会应用。
- 令牌常量时间比较；1 分钟内失败 5 次封禁来源 IP 5 分钟。
- `state.json` 及所有生成的配置文件权限均为 0600，所在数据目录只有 root / 管理员可读；本地控制 API 只接受 root / 管理员（Linux/macOS 上也可在安装时指定一个组）。
- 服务器地址为公网地址时，不允许使用不带 REALITY 的 Xray。

完整说明见[安全设计](docs/USAGE.zh-CN.md#安全设计)。

## 退出码

| 退出码 | 含义 | 退出码 | 含义 |
|---|---|---|---|
| 0 | 成功 | 5 | 网络不通 |
| 1 | 一般错误（包括变更未能成功应用） | 6 | 服务未运行 |
| 2 | 用法错误 | 7 | 权限不足 |
| 3 | 未找到 | 8 | 冲突（名称、端口或接口重复） |
| 4 | 鉴权失败 | | |

## 测试状态

已有自动化测试覆盖：`state.json` 的跨进程文件锁；接入串的解析与生成；退出码；`apply` / `export` 的往返一致性；控制 API 与命令行的端到端测试（使用模拟的 WireGuard 后端），包括权限不足的情况；Linux、macOS、Windows 三个平台的 `install --dry-run` 快照；使用真实 xray 的热更新（有流量时切换中转链、失败后的回退、进程被杀后重启、偏差修复）。

**尚未在真实系统上验证：** 真实的服务安装和真实的 WireGuard 接口（需要管理员权限）；wgctrl 对真实接口的操作；macOS 和 Linux 整体（目前只做过交叉编译）。如何测试新安装，见[验证清单](docs/USAGE.zh-CN.md#15-新安装的验证清单)。

## 构建与测试

```sh
go build -o advanced-wg ./cmd/advanced-wg
go test ./...
```

交叉编译：`GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" ./cmd/advanced-wg`

Xray 集成测试（用真实 xray 校验所有生成的配置，并实测 UDP 经 dokodemo-door -> VLESS -> 中转链 -> freedom 转发的往返；热更新测试会在有流量时切换中转链）：

```sh
XRAY_BIN=/path/to/xray go test ./internal/xray -run Integration -v
XRAY_BIN=/path/to/xray go test ./internal/core -run HotChain -v
XRAY_BIN=/path/to/xray XRAY_REALITY=1 XRAY_REALITY_CHAIN=1 go test ./internal/xray -run TunnelReality -v   # 需要外网
```

## 开源协议

Advanced-WG 以 [MIT 协议](LICENSE) 发布。

- 编译进程序的 Go 依赖库均为宽松协议（MIT、BSD-3-Clause，以及 `go.yaml.in/yaml/v3` 所用的 MIT 加 Apache-2.0），其版权声明与协议全文汇总在 [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md)，其中包括用于配置 WireGuard 接口的 MIT 协议库 `wgctrl`。分发二进制时请一并附带该文件。
- [Xray-core](https://github.com/XTLS/Xray-core)（MPL-2.0）和 WireGuard 工具（[wireguard-tools](https://git.zx2c4.com/wireguard-tools/) 为 GPL-2.0，[WireGuard for Windows](https://git.zx2c4.com/wireguard-windows/) 为 MIT）**没有**被包含或链接。本程序只是以外部程序方式调用用户另行安装的副本并生成它们的配置文件，因此这些协议不约束本项目代码。如果你在自己的发行包中捆绑它们的二进制，则需按其协议处理这部分再分发（例如提供对应源码）。
- 「WireGuard」是 Jason A. Donenfeld 的注册商标。Advanced-WG 是独立项目，与 WireGuard 项目及 Project X (Xray) 无隶属或背书关系。
