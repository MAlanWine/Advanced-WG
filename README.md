# Advanced-WG

English | [简体中文](README.zh-CN.md)

A cross-platform (Windows / macOS / Linux) tool for building **private WireGuard networks between machines you administer**, with an optional **Xray transport** that carries WireGuard over an encrypted TCP connection when UDP is throttled, deprioritized or unreliable on the path. It ships as one binary: a background system service that runs the tunnels, a terminal UI, and a scriptable command line.

**Full documentation: [docs/USAGE.md](docs/USAGE.md)** - installation on every platform, tutorials, TUI, operations, command-line and `network.yaml` reference, troubleshooting.

## Use case

**Secure remote operations across sites.** You run servers in a data center, a cloud region and an office, and want one private network between them for administration: SSH, RDP, databases, dashboards and monitoring listen **only on the VPN address**, never on a public IP. Every machine authenticates with WireGuard keys; new machines join with a one-time access token, the server assigns addresses automatically, and private keys never leave the machine that generated them.

**Staying connected when UDP is penalized.** WireGuard is UDP-only, and many ISPs, mobile carriers and enterprise networks rate-limit, deprioritize or drop UDP (QoS). Advanced-WG can switch a link to the **Xray transport**:

- **UDP over TCP** - WireGuard packets are carried inside an XTLS/VLESS TCP stream, so the link is treated like ordinary TCP traffic.
- **Encryption and traffic obfuscation** - the TCP stream is protected with REALITY (TLS 1.3), so the tunnel looks like a normal TLS session rather than an identifiable VPN protocol that some networks deprioritize. WireGuard's own encryption still runs end to end inside it.
- **Relay hops** - the TCP stream can be routed through relay nodes you control (a jump host in another region, a company egress gateway) when the direct path between two sites is poor.

> **Responsible use.** Advanced-WG is meant for connecting and administering systems that you own or are authorized to manage. You are responsible for complying with the laws, regulations and network policies that apply to you and to the networks you use.

## Features

- **Server instances** - service port (HTTPS; authentication + config distribution), WireGuard port and Xray (VLESS + REALITY) port; automatic address allocation, per-client preshared keys, live peer updates without restarting the interface.
- **Client instances** - join with a join URL; connect **directly** or through the **Xray transport**, optionally via a chain of relay nodes.
- **Relay node library** (client side) - import share links (vless / vmess / trojan / ss / socks / http) or subscriptions, add nodes manually, test latency, export share links.
- **Server inbound library** (server side) - besides the default automatic VLESS + REALITY inbound, a server can copy an inbound profile: VLESS / Trojan over TLS with your own certificate, WebSocket / HTTPUpgrade / XHTTP behind a CDN (separate client connect address), VLESS + REALITY over XHTTP or gRPC, Shadowsocks 2022, VMess; WireGuard UDP always travels over TCP. See [Tutorial D](docs/USAGE.md#6-tutorial-d---the-server-inbound-library).
- **System service** - `advanced-wg install` registers a systemd / launchd / Windows service; instances keep running when no one is logged in.
- **Command line for automation** - every TUI operation is also a non-interactive command with `--json` output and documented exit codes; a declarative `network.yaml` can be applied idempotently.
- **Hot updates** - relay chains, peers and the direct/Xray switch change without restarting the instance, with drift detection and automatic fallback to a restart.
- All WireGuard and Xray configuration files are generated and maintained by the program. Bilingual UI (English default, Simplified Chinese).

## How it works

```
Direct:  client WireGuard --UDP----------------------------------------> server WireGuard :51820

Xray:    client WireGuard --> 127.0.0.1:51821/udp --> client xray
           --VLESS over TCP + REALITY--> [relay 1] --> [relay 2] --> server xray :8443
           --> freedom, pinned to 127.0.0.1:51820 --> server WireGuard

Control: advanced-wg (TUI) / advanced-wg <command>  --local socket or pipe-->  advanced-wg service
```

In service mode (the normal case) the service is the only process that runs instances; the TUI and the command line are its clients. Details: [Concepts](docs/USAGE.md#1-concepts) and [Tutorial B](docs/USAGE.md#4-tutorial-b---xray-transport-with-reality).

## Requirements

| Platform | WireGuard | Xray (only for the Xray transport) |
|---|---|---|
| Windows | [WireGuard for Windows](https://www.wireguard.com/install/) (provides `wireguard.exe`, `wg.exe`) | [Xray-core](https://github.com/XTLS/Xray-core/releases) |
| Linux | `wireguard-tools` (`wg-quick`, `wg`), kernel 5.6+ or the WireGuard module | same |
| macOS | `brew install wireguard-tools` (the App Store app is not enough) | same, or `brew install xray` |

The service must be able to find the tools: the WireGuard installers and packages put them where Advanced-WG looks; for xray, the simplest choice is to place it next to the installed `advanced-wg` binary, or to set its path with `advanced-wg settings set --xray-path <path>`. Details per OS: [Installation](docs/USAGE.md#2-installation). Installing and running instances needs **Administrator (Windows) or root (Linux/macOS)**.

## Quick start

**1. Get the binary.** Download the build for your platform (`advanced-wg-<os>-<arch>`, rename it to `advanced-wg` / `advanced-wg.exe`) or build it with Go 1.26+:

```sh
go build -o advanced-wg ./cmd/advanced-wg
```

**2. Install the prerequisites and the service** on both machines (see [Requirements](#requirements)).

```powershell
# Windows, elevated PowerShell ("Run as administrator")
.\advanced-wg.exe install
# then open a NEW elevated terminal so that advanced-wg is in PATH
advanced-wg service status
advanced-wg info                   # xray and WireGuard tools must not be NOT FOUND
```

```sh
# Linux / macOS
chmod +x advanced-wg
sudo ./advanced-wg install          # add --group NAME to allow a group without sudo
sudo advanced-wg service status
sudo advanced-wg info               # xray and WireGuard tools must not be NOT FOUND
```

**3. Machine A (server, public name `vpn.example.com`):**

```sh
sudo advanced-wg server create --name s1 --autostart
sudo advanced-wg instance start s1
sudo advanced-wg server show s1                              # "Open in the firewall: 7600/tcp, 51820/udp, 8443/tcp"
sudo advanced-wg server join-url s1 --host vpn.example.com   # advwg://<token>@vpn.example.com:7600?fp=<sha256>
```

Open the listed ports in the firewall. The join URL contains the access token: pass it on like a password.

**4. Machine B (client):**

```sh
sudo advanced-wg client create --name c1 --join 'advwg://<token>@vpn.example.com:7600?fp=<sha256>' --fetch --autostart
sudo advanced-wg instance start c1
```

**5. Check:** `sudo advanced-wg instance status c1` on B, `sudo advanced-wg server peers s1` on A (shows the handshake), and `ping 10.66.0.1` from B.

**6. Optional - switch to the Xray transport** when UDP is throttled (needs xray on both machines; applied live, the interface is not rebuilt):

```sh
sudo advanced-wg client set c1 --mode xray
sudo advanced-wg node import --link 'vless://...'      # optional relay node
sudo advanced-wg client set c1 --chain hop1
```

**7. Later - upgrading:** `sudo advanced-wg upgrade ./advanced-wg-new` replaces the binary and restarts the service while the WireGuard interfaces stay up, so even an SSH session through the tunnel keeps running (Linux/macOS: the new file must belong to root); see [Upgrading](docs/USAGE.md#10-upgrading).

On Windows run the same commands without `sudo` in an elevated terminal. **Or just run `advanced-wg`** without arguments for the terminal UI, which does all of the above interactively.

## Documentation

The detailed guide is **[docs/USAGE.md](docs/USAGE.md)** ([简体中文](docs/USAGE.zh-CN.md)):

1. [Concepts](docs/USAGE.md#1-concepts) - service, instances, relay nodes and server inbounds, service / embedded / offline mode, data directory, permissions, language
2. [Installation](docs/USAGE.md#2-installation) - prerequisites and service install per OS, upgrade, migration, uninstall
3. [Tutorial A](docs/USAGE.md#3-tutorial-a---two-machines-direct-wireguard) - two machines, direct WireGuard
4. [Tutorial B](docs/USAGE.md#4-tutorial-b---xray-transport-with-reality) - Xray transport with REALITY
5. [Tutorial C](docs/USAGE.md#5-tutorial-c---relay-chains-through-nodes) - relay chains through nodes
6. [Tutorial D](docs/USAGE.md#6-tutorial-d---the-server-inbound-library) - the server inbound library: other protocols, TLS certificates, CDN
7. [Tutorial E](docs/USAGE.md#7-tutorial-e---declarative-configuration-with-apply-and-export) - declarative configuration with apply and export
8. [Using the terminal UI](docs/USAGE.md#8-using-the-terminal-ui) - screens and keys
9. [Operations](docs/USAGE.md#9-operations) - logs, status and sync fields, auto-start, restarts, file locations
10. [Upgrading](docs/USAGE.md#10-upgrading) - `advanced-wg upgrade`: how the handoff works, per-platform behaviour, health check and rollback, upgrading over SSH through the tunnel
11. [Command-line reference](docs/USAGE.md#11-command-line-reference) - all commands and flags, environment, exit codes, JSON output
12. [network.yaml reference](docs/USAGE.md#12-networkyaml-reference)
13. [Internals](docs/USAGE.md#13-internals-hot-updates-process-supervision-security) - hot updates, process supervision, security model
14. [Troubleshooting](docs/USAGE.md#14-troubleshooting)
15. [Verifying a new installation](docs/USAGE.md#15-verifying-a-new-installation) - checklist for administrators

`advanced-wg help [command]` prints the built-in help. A commented `network.yaml` example is in [examples/network.yaml](examples/network.yaml).

## Security model

- The config service uses a self-signed TLS certificate with **certificate pinning** (the join URL carries the fingerprint; otherwise the first connection is trusted and pinned).
- Clients send only their WireGuard **public key**; each client gets its own preshared key; removing a client takes effect immediately.
- A config a server sends is validated strictly, so it cannot carry commands into `wg-quick`; significant changes to it are applied only after you reviewed and confirmed them.
- Access tokens are compared in constant time; 5 failed attempts within a minute block the source IP for 5 minutes.
- `state.json` and all generated configs are mode 0600 in a data directory readable only by root / Administrators; the local control API accepts only root / Administrators (or one group chosen at install on Linux/macOS).
- Xray without REALITY is refused for public server addresses.

Full details: [Security model](docs/USAGE.md#security-model).

## Exit codes

| Code | Meaning | Code | Meaning |
|---|---|---|---|
| 0 | success | 5 | network unreachable |
| 1 | general error (also: a change could not be applied) | 6 | service not running |
| 2 | usage error | 7 | permission denied |
| 3 | not found | 8 | conflict (duplicate name, port or interface) |
| 4 | authentication failed | | |

## Testing status

Covered by automated tests: the `state.json` file lock across processes; join URL parsing and formatting; exit codes; `apply` / `export` round trips; the control API end to end with the command line (with a fake WireGuard backend), including the permission-denied path; `install --dry-run` snapshots for Linux, macOS and Windows; hot updates with a real xray binary (chain switch under traffic, fallback after a failure, kill and restart, drift repair).

**Not verified on real systems yet:** real service installation and real WireGuard interfaces (they need administrator rights); wgctrl against real interfaces; macOS and Linux at all (these builds are only cross-compiled so far). The [verification checklist](docs/USAGE.md#15-verifying-a-new-installation) describes how to test a new installation.

## Build and test

```sh
go build -o advanced-wg ./cmd/advanced-wg
go test ./...
```

Cross-compile: `GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" ./cmd/advanced-wg`

Xray integration tests validate every generated config with a real xray binary and push UDP through the full tunnel (dokodemo-door -> VLESS -> relay chain -> freedom redirect); the hot-update tests switch chains under traffic:

```sh
XRAY_BIN=/path/to/xray go test ./internal/xray -run Integration -v
XRAY_BIN=/path/to/xray go test ./internal/core -run HotChain -v
XRAY_BIN=/path/to/xray XRAY_REALITY=1 XRAY_REALITY_CHAIN=1 go test ./internal/xray -run TunnelReality -v   # needs internet
```

## License

Advanced-WG is released under the [MIT License](LICENSE).

- All Go libraries compiled into the binary are under permissive licenses (MIT, BSD-3-Clause, or MIT together with Apache-2.0 for `go.yaml.in/yaml/v3`); their notices are collected in [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md). This includes the MIT-licensed `wgctrl` library used to configure WireGuard interfaces. Ship that file together with any binaries you distribute.
- [Xray-core](https://github.com/XTLS/Xray-core) (MPL-2.0) and the WireGuard tools ([wireguard-tools](https://git.zx2c4.com/wireguard-tools/), GPL-2.0; [WireGuard for Windows](https://git.zx2c4.com/wireguard-windows/), MIT) are **not** included or linked. Advanced-WG runs separately installed copies as external programs and only writes their configuration files, so their licenses do not apply to this code. If you bundle their binaries in your own release package, follow their licenses for that redistribution (e.g. make the corresponding source available).
- "WireGuard" is a registered trademark of Jason A. Donenfeld. Advanced-WG is an independent project, not affiliated with or endorsed by the WireGuard project or Project X (Xray).
