# Advanced-WG

English | [简体中文](README.zh-CN.md)

A cross-platform (Windows / macOS / Linux) terminal UI for building **private WireGuard networks between machines you administer**, with an optional **Xray transport** that carries WireGuard over an encrypted TCP connection when UDP is throttled, deprioritized or unreliable on the path.

The goal is a **secure, private operations network for your servers**: put SSH, RDP, databases, admin panels and monitoring on a private VPN subnet instead of exposing them to the public internet, and keep that network usable even across carrier networks that apply aggressive QoS to UDP.

## Use case

**Secure remote operations across sites.** You run servers in a data center, a cloud region and an office, and want one private network between them for administration:

- Management services (SSH, RDP, database ports, dashboards) listen **only on the VPN address**, never on a public IP.
- Every machine authenticates with WireGuard keys; nothing on the private network is reachable without them.
- New machines join with a one-time access token. The server assigns addresses automatically; private keys never leave the machine that generated them.

**Staying connected when UDP is penalized.** WireGuard is UDP-only. Many ISPs, mobile carriers and enterprise networks rate-limit, deprioritize or drop UDP traffic (QoS), which makes plain WireGuard links slow or unstable between sites. Advanced-WG can switch a link to the **Xray transport**:

- **UDP over TCP** - WireGuard packets are carried inside an XTLS/VLESS TCP stream, so the link is treated like ordinary TCP traffic instead of UDP that gets throttled.
- **Encryption and traffic obfuscation** - the TCP stream is protected with REALITY (TLS 1.3), so the tunnel looks like a normal TLS session rather than an identifiable VPN protocol that some networks deprioritize. WireGuard's own encryption still runs end to end inside it.
- **Relay hops** - the TCP stream can be routed through relay nodes you control (for example a jump host in another region, or a company egress gateway) when the direct path between two sites is poor.

> **Responsible use.** Advanced-WG is meant for connecting and administering systems that you own or are authorized to manage. You are responsible for complying with the laws, regulations and network policies that apply to you and to the networks you use.

## Features

- **Server instances** - three ports: the Advanced-WG service port (HTTPS; authentication + config distribution), the WireGuard port, and the Xray (VLESS + REALITY) port. Automatic address allocation, per-client preshared keys, live peer updates without restarting the interface.
- **Client instances** - enter the server address, service port and access token to obtain the configuration; connect **directly** or through the **Xray transport**, optionally via a chain of relay nodes.
- **Xray node library** - import share links (vless / vmess / trojan / ss / socks / http) or subscriptions, add nodes manually, test latency, export share links. Nodes serve as relay hops or saved Xray server profiles.
- All WireGuard and Xray configuration files are generated and maintained by the program.
- Bilingual UI (English default, Simplified Chinese), headless `daemon` mode for system services.

## How it works

```
Direct:  client WireGuard --UDP-------------------------------------------------> server WireGuard :51820

Xray:    client WireGuard --> 127.0.0.1:51821/udp (dokodemo-door)
                                 |
                                 +-- Xray --VLESS over TCP + REALITY--> [relay 1] --> [relay 2] --> server Xray :8443
                                                                                         |
                                                    freedom (redirect 127.0.0.1:51820) --+--> server WireGuard
```

- The server's Xray outbound is a `freedom` redirect **pinned to the local WireGuard port**, plus a `finalRules` entry that allows only UDP to `127.0.0.1:<wg port>`. It cannot be used as a general-purpose proxy.
- Relay hops are chained with `sockopt.dialerProxy`. In Xray mode the client MTU is lowered to 1280 automatically.
- When a client uses Xray mode with relay nodes, **the config request itself also goes through the chain** (a temporary local SOCKS5 -> chain xray is started for it).

## Security model

- The config service uses a self-signed TLS certificate with **certificate pinning**: clients can enter the fingerprint shown on the server; if left empty, the first connection is trusted and the fingerprint is pinned (TOFU). A later mismatch is refused.
- Clients send only their WireGuard **public key**; private keys never leave the client.
- Access tokens are compared in constant time; 5 failed attempts within a minute block the source IP for 5 minutes. Regenerating a token does not affect already-registered clients.
- Each client gets its own WireGuard preshared key. Removing a client on the server takes effect immediately.
- `state.json` (which contains private keys) and all generated configs are written with mode 0600.

## Requirements

| Platform | WireGuard | Xray (only for Xray mode) |
|---|---|---|
| Windows | [WireGuard for Windows](https://www.wireguard.com/install/) (`wireguard.exe /installtunnelservice`, `wg.exe`) | [Xray-core](https://github.com/XTLS/Xray-core/releases) |
| Linux | `wireguard-tools` (`wg-quick`, `wg`) | same |
| macOS | `brew install wireguard-tools` (needs Homebrew bash >= 4) | same |

xray is looked up in: the path set in Settings, `PATH`, the directory of this program, then `<data dir>/bin`.

Managing WireGuard interfaces requires **Administrator (Windows) or root (Linux/macOS)**.

## Usage

```sh
advanced-wg                      # open the TUI
advanced-wg daemon [name...]     # headless: start instances (default: all auto-start ones); for system services
advanced-wg list                 # list instances
advanced-wg --data DIR ...       # use another data directory (or env ADVANCED_WG_HOME)
advanced-wg --lang zh ...        # UI language: en | zh (or env ADVANCED_WG_LANG; press L in the TUI)
```

Default data directory: Windows `%AppData%\advanced-wg`, Linux `~/.config/advanced-wg`, macOS `~/Library/Application Support/advanced-wg`. Generated configs live in its `wg/` and `xray/` subdirectories.

### Typical workflow

1. **Server machine**: press `n` to create a server, save, press `s` to start it, then `i` for the join info (token, fingerprint, ports to open).
2. **Client machine**: press `c` to create a client, enter the server address, service port and token (fingerprint optional). It fetches its config on save; press `s` to connect.
3. **If UDP is throttled on the path**: switch the client to "Xray tunnel" (`m` on the client page). Optionally add relay nodes under `x` (Xray Nodes) and select them as the client's relay chain.

### Keys

| Screen | Keys |
|---|---|
| Home | `up/down` select, `enter` open, `n` new server, `c` new client, `s` start/stop, `d` delete, `x` nodes, `L` language, `q` quit |
| Server | `s` start/stop, `e` edit, `i` join info, `t` new token, `x` remove client, `l` log |
| Client | `s` connect/disconnect, `f` fetch config, `m` direct/Xray, `e` edit, `l` log |
| Nodes | `a` import links, `u` subscription, `n` add, `e` edit, `v` share link, `t` latency, `d` delete |
| Forms | `tab/up/down` field, `left/right/space` choose, `ctrl+s` save, `esc` cancel |

The UI uses plain ASCII for all decorations (no emoji or width-ambiguous symbols) so it renders consistently on legacy Windows consoles and CJK-locale terminals.

### Running as a service (example: systemd)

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

## Notes and limitations

- Instances live as long as the program: quitting the TUI stops them (after confirmation). Use `daemon` mode for always-on hosts.
- A crashed xray process is restarted automatically.
- IP forwarding is not enabled on the server; for client-to-client traffic enable it yourself (Linux: `net.ipv4.ip_forward=1`).
- IPv4 VPN subnets only.
- Recent Xray versions block loopback/private destinations in `freedom` by default; the generated server config adds the narrow `finalRules` allowance described above.

## Build and test

```sh
go build -o advanced-wg ./cmd/advanced-wg
go test ./...
```

Cross-compile: `GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" ./cmd/advanced-wg`

Xray integration tests validate every generated config with a real xray binary and push UDP through the full tunnel (dokodemo-door -> VLESS -> relay chain -> freedom redirect):

```sh
XRAY_BIN=/path/to/xray go test ./internal/xray -run Integration -v
XRAY_BIN=/path/to/xray XRAY_REALITY=1 XRAY_REALITY_CHAIN=1 go test ./internal/xray -run TunnelReality -v   # needs internet
```

## License

Advanced-WG is released under the [MIT License](LICENSE).

- All Go libraries compiled into the binary are under permissive licenses (MIT or BSD-3-Clause); their notices are collected in [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md). Ship that file together with any binaries you distribute.
- [Xray-core](https://github.com/XTLS/Xray-core) (MPL-2.0) and the WireGuard tools ([wireguard-tools](https://git.zx2c4.com/wireguard-tools/), GPL-2.0; [WireGuard for Windows](https://git.zx2c4.com/wireguard-windows/), MIT) are **not** included or linked. Advanced-WG runs separately installed copies as external programs and only writes their configuration files, so their licenses do not apply to this code. If you bundle their binaries in your own release package, follow their licenses for that redistribution (e.g. make the corresponding source available).
- "WireGuard" is a registered trademark of Jason A. Donenfeld. Advanced-WG is an independent project, not affiliated with or endorsed by the WireGuard project or Project X (Xray).
