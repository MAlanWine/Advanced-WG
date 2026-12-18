# Advanced-WG

带 TUI 的 WireGuard 组网 + Xray 代理服务管理程序（Go，Windows / macOS / Linux）。

- **服务端实例**：一个程序服务端口（HTTPS，鉴权 + 配置下发）、一个 WireGuard 端口、一个 Xray (VLESS + REALITY) 端口。自动分配 VPN 地址、生成 PSK、热更新 peer。
- **客户端实例**：填写服务器地址、服务端口和接入令牌即可获取配置；可选择**直连**或 **Xray 代理**方式连接，Xray 方式下可经节点库中的节点组成**代理链**。
- **Xray 节点库**：导入分享链接（vless / vmess / trojan / ss / socks / http）、订阅、手动添加；可测延迟、导出分享链接。
- WireGuard 与 Xray 的配置文件全部由本程序生成和维护。

## 工作原理

```
直连:     客户端 WG ──UDP──────────────────────────────────────────▶ 服务端 WG :51820

Xray:     客户端 WG ─▶ 127.0.0.1:51821/udp (dokodemo-door)
                         └─ Xray ─VLESS+REALITY─▶ [节点1] ─▶ [节点2] ─▶ 服务端 Xray :8443
                                                                   └─ freedom(redirect 127.0.0.1:51820) ─▶ 服务端 WG
```

- 服务端 Xray 出站使用 `freedom` 的 `redirect` 固定指向本机 WG 端口，不会成为开放代理。
- 代理链通过 `sockopt.dialerProxy` 串联；经由 Xray 时客户端 MTU 自动降为 1280。
- 配置下发使用自签名 TLS 证书 + **证书指纹固定**（客户端可填写指纹；留空则首次连接时信任并记录，TOFU）。
- 客户端只上传 WG **公钥**，私钥不会离开本机；令牌校验为常量时间比较，鉴权失败 1 分钟 5 次封禁 5 分钟。
- 客户端选 Xray 方式且配置了代理链时，**获取配置的请求也会经代理链发出**（临时启动一个本地 SOCKS5 → 代理链的 xray）。

## 依赖

| 平台 | WireGuard | Xray |
|---|---|---|
| Windows | [WireGuard for Windows](https://www.wireguard.com/install/)（使用 `wireguard.exe /installtunnelservice` 与 `wg.exe`） | [Xray-core](https://github.com/XTLS/Xray-core/releases) |
| Linux | `wireguard-tools`（`wg-quick`、`wg`） | 同上 |
| macOS | `brew install wireguard-tools`（需要 Homebrew 的 bash ≥ 4） | 同上 |

xray 的查找顺序：设置中指定的路径 → PATH → 本程序所在目录 → `数据目录/bin`。只用直连方式时不需要 xray。

管理 WireGuard 接口需要**管理员（Windows）/ root（Linux、macOS）**权限。

## 使用

```sh
advanced-wg                     # 打开 TUI
advanced-wg daemon [实例名…]    # 无界面运行（默认启动所有“自动启动”实例），适合做成系统服务
advanced-wg list                # 列出实例
advanced-wg --data <目录> ...   # 指定数据目录（也可用环境变量 ADVANCED_WG_HOME）
```

默认数据目录：Windows `%AppData%\advanced-wg`，Linux `~/.config/advanced-wg`，macOS `~/Library/Application Support/advanced-wg`。
`state.json` 含私钥，权限为 0600；生成的配置位于 `wg/`、`xray/` 子目录。

### 典型流程

1. **服务端机器**：`n` 新建服务端 → 保存 → `s` 启动 → `i` 查看接入信息（令牌、指纹、需放行的端口）。
2. **客户端机器**：`c` 新建客户端 → 填服务器地址、服务端口、令牌（指纹可选）→ 保存后自动获取配置 → `s` 连接。
3. 网络受限时：在主界面 `x` 进入节点库导入机场/加速节点，然后在客户端里把连接方式改为「Xray 代理」并选择代理链（或在详情页按 `m` 快速切换）。

### 快捷键

| 页面 | 按键 |
|---|---|
| 主界面 | `↑↓` 选择 · `enter` 打开 · `n` 新建服务端 · `c` 新建客户端 · `s` 启停 · `d` 删除 · `x` 节点库 · `q` 退出 |
| 服务端 | `s` 启停 · `e` 编辑 · `i` 接入信息 · `t` 重置令牌 · `x` 移除客户端 · `l` 日志 |
| 客户端 | `s` 连接/断开 · `f` 获取配置 · `m` 切换直连/Xray · `e` 编辑 · `l` 日志 |
| 节点库 | `a` 导入链接 · `u` 订阅 · `n` 手动添加 · `e` 编辑 · `v` 分享链接 · `t` 测延迟 · `d` 删除 |
| 表单 | `tab/↑↓` 切换字段 · `←→/空格` 选择 · `ctrl+s` 保存 · `esc` 取消 |

### 作为系统服务（示例：Linux systemd）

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

- 实例的运行生命周期跟随本程序进程：退出 TUI 会停止所有实例（会先确认）。需要常驻请用 `daemon` 模式。
- xray 进程意外退出会自动重启。
- 服务端默认不开启 IP 转发，客户端之间互访需要自行开启（Linux `net.ipv4.ip_forward=1`）。
- 仅支持 IPv4 VPN 网段。

## 构建

```sh
go build -o advanced-wg ./cmd/advanced-wg
go test ./...
```

Xray 集成测试（用真实 xray 校验生成的配置，并实测 UDP 经 dokodemo-door → VLESS → 代理链 → freedom 转发的往返）：

```sh
XRAY_BIN=/path/to/xray go test ./internal/xray -run Integration -v
XRAY_BIN=/path/to/xray XRAY_REALITY=1 XRAY_REALITY_CHAIN=1 go test ./internal/xray -run TunnelReality -v   # 需要外网
```

> 注：新版 Xray 的 freedom 出站默认阻止访问回环/私有地址，服务端配置中已加入只放行 `127.0.0.1:<WG端口>/udp` 的 `finalRules`。

交叉编译：`GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" ./cmd/advanced-wg`
