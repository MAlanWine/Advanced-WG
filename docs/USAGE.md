# Advanced-WG usage guide

English | [简体中文](USAGE.zh-CN.md)

This guide covers Advanced-WG 0.3.0 in detail: concepts, installation on every platform, step-by-step tutorials, the terminal UI, day-to-day operations, and a complete reference of the command line, the JSON output and the `network.yaml` format. For a five-minute overview, see the [Quick start in the README](../README.md#quick-start).

## Contents

1. [Concepts](#1-concepts)
2. [Installation](#2-installation)
3. [Tutorial A - two machines, direct WireGuard](#3-tutorial-a---two-machines-direct-wireguard)
4. [Tutorial B - Xray transport with REALITY](#4-tutorial-b---xray-transport-with-reality)
5. [Tutorial C - relay chains through nodes](#5-tutorial-c---relay-chains-through-nodes)
6. [Tutorial D - declarative configuration with apply and export](#6-tutorial-d---declarative-configuration-with-apply-and-export)
7. [Using the terminal UI](#7-using-the-terminal-ui)
8. [Operations](#8-operations)
9. [Command-line reference](#9-command-line-reference)
10. [network.yaml reference](#10-networkyaml-reference)
11. [Internals: hot updates, process supervision, security](#11-internals-hot-updates-process-supervision-security)
12. [Troubleshooting](#12-troubleshooting)
13. [Verifying a new installation](#13-verifying-a-new-installation)

Conventions: commands are shown for Linux/macOS with `sudo`. On Windows, run the same commands without `sudo` in an **elevated** terminal ("Run as administrator"). `vpn.example.com`, `203.0.113.x` and all tokens and keys shown are documentation examples.

---

## 1. Concepts

### Service, TUI and command line

Advanced-WG is one binary with three roles:

```
  advanced-wg              advanced-wg <command>          (any number of clients)
  (TUI, no arguments)      (command line, scripts)
          |                         |
          +----- HTTP + JSON, /v1 --+
                       |
        Unix socket: /run/advanced-wg/control.sock (Linux)
                     /var/run/advanced-wg/control.sock (macOS)
        named pipe:  \\.\pipe\advanced-wg (Windows)
                       |
                       v
        advanced-wg service        started by systemd / launchd / Windows SCM
          |         |          |
     state.json   WireGuard    xray child processes
     (only        interfaces
      writer)
```

- **`advanced-wg service` is the only process that runs instances and the only writer of `state.json`.** It is started by the service manager (systemd, launchd or the Windows Service Control Manager) after `advanced-wg install`.
- The **TUI** (`advanced-wg` without arguments) and the **command line** are clients of the service over a local control API: HTTP + JSON with `/v1` paths on a Unix socket or a Windows named pipe. In the source, the interface is `ctl.Controller` (`internal/ctl/ctl.go`); `core.Engine` implements it locally and `ipc.Client` remotely, so both front ends use the same operations.
- **Quitting the TUI in service mode stops nothing.** Instances keep running in the service.

### Instances

An **instance** is one WireGuard interface managed by Advanced-WG, plus its xray process when needed.

- A **server instance** has three ports: the Advanced-WG **service port** (HTTPS, default 7600/tcp; authenticates clients and hands out their configuration), the **WireGuard port** (default 51820/udp) and the **Xray port** (VLESS + REALITY, default 8443/tcp). It allocates client addresses automatically, creates a preshared key per client and adds new peers without restarting the interface.
- A **client instance** joins a server with a join URL (or server address, service port and access token), fetches its configuration and connects either **directly** (WireGuard over UDP) or through the **Xray transport** (WireGuard carried over a VLESS TCP stream), optionally through a chain of relay nodes.
- Instances have a **name** and a short **ID**. Every command accepts either; if a name matches more than one entry, use the ID (shown by `instance list`). Interfaces are named `awg0`, `awg1`, ... unless you choose a name.
- An instance marked **auto-start** is started whenever the service starts (`--autostart`, or `instance enable|disable`).

### Node library

The **node library** holds Xray outbound profiles: imported share links (vless / vmess / trojan / ss / socks / http), subscriptions, or nodes added by hand. Nodes are used as **relay hops** in a client's chain (first hop first) or kept as saved Xray server profiles. Changing a node updates every running client that uses it.

### Modes: service, embedded, offline

| Mode | When | What runs the instances |
|---|---|---|
| **Service** | the service is installed and running (normal case) | the service; the TUI and command line only send requests |
| **Embedded** | you choose "embedded mode" in the TUI because no service is running | the TUI process itself; **quitting the TUI stops all instances** |
| **Offline** | a command runs while the service is not running | nothing; configuration commands edit `state.json` directly |

When the service is not running:

- the TUI offers to start the installed service, to install it, or to run in embedded mode;
- configuration commands (create, set, show, list, delete, import, apply, export, ...) edit `state.json` directly under a cross-process file lock (`flock` on Linux/macOS, `LockFileEx` on Windows): lock, re-read, modify, write a temporary file, atomic rename;
- runtime commands (`instance start|stop|restart|status`, `logs`, `server peers`) exit with code 6.

The service polls `state.json` every 2 s and applies changes that were made while it was not reachable.

### Data directory

All configuration lives in one directory. Default: `ADVANCED_WG_HOME` if set, otherwise the system data directory (shared with the service):

| Linux | macOS | Windows |
|---|---|---|
| `/var/lib/advanced-wg` (0700, root) | `/Library/Application Support/advanced-wg` (0700, root) | `%ProgramData%\advanced-wg` (ACL: SYSTEM and Administrators only) |

It contains `state.json` (all configuration, including private keys), `state.lock`, the generated configs in `wg/` and `xray/`, and `run/` (PID files and the runtime lock that ensures only one process runs instances). `--data DIR` selects another directory for commands that run while the service is not running; the service itself uses the directory it was installed with (`install --data DIR`).

### Control endpoint and permissions

- By default only **root** (Linux/macOS) or **Administrators and SYSTEM** (Windows) can connect to the control endpoint. The Windows pipe uses the security descriptor `D:P(A;;GA;;;SY)(A;;GA;;;BA)`, so on Windows the TUI and command line must run in an elevated terminal ("Run as administrator").
- On Linux/macOS, `advanced-wg install --group NAME` creates the socket with mode 0660 and owner `root:NAME`, so members of that group can use the TUI and command line without sudo (log in again after joining the group).
- A client without access gets exit code 7 (permission denied); the TUI explains how to fix it.
- `--socket ENDPOINT` (or `ADVANCED_WG_SOCKET`) connects to a different endpoint.

### Language

The UI, the command line and the service logs are available in English (default) and Simplified Chinese.

- Per command: `--lang en|zh` or `ADVANCED_WG_LANG`.
- Saved setting: `settings set --lang zh`, or press `L` in the TUI. The service follows the saved setting, so changing it also changes the language of the service's logs.
- `install --lang zh` sets the language the service starts with.

---

## 2. Installation

Installation has two parts: the **prerequisites** (WireGuard tools, and xray if you use the Xray transport), then the **Advanced-WG service**. Every step needs Administrator (Windows, elevated terminal) or root (Linux/macOS).

### What Advanced-WG needs

| | Needed for | Requirement |
|---|---|---|
| WireGuard tools | every instance | Windows: `wireguard.exe` and `wg.exe`. Linux/macOS: `wg-quick` and `wg`, plus WireGuard support in the OS |
| xray (Xray-core) | only a server with Xray enabled, or a client in Xray mode / with a relay chain | any recent Xray-core (tested with 26.11.9), found by the **service** |
| Rights | installing the service and managing interfaces | Administrator (Windows) / root (Linux, macOS) |

**How xray is found** (in this order): the path in Settings (`settings set --xray-path`), `PATH`, the directory of the `advanced-wg` binary, `<data dir>/bin`, then (Linux/macOS) `/usr/local/bin/xray`, `/opt/homebrew/bin/xray` and `/usr/bin/xray`.

> The service runs as root / LocalSystem, so it sees the **system** `PATH`, not your user `PATH`, and its `PATH` can be shorter than your shell's. The most reliable choices are to put xray **next to the installed binary** (`C:\Program Files\Advanced-WG\xray.exe`, `/usr/local/bin/xray`) or to set its full path with `advanced-wg settings set --xray-path <full path>`.

Xray needs no geoip/geosite files (the generated configs use no geo rules). Any Xray-core version that supports the `api` config section with `listen` and the `xray api` subcommands `lso`, `lsi`, `lsrules`, `ado`, `rmo`, `adrules -append` and `rmrules` works. Official downloads are the release archives at <https://github.com/XTLS/Xray-core/releases>; verify an archive against its `.dgst` file.

**Checking what was detected.** The TUI **Settings** screen (Home > Settings) shows the data directory, the xray path and version, and the WireGuard tool paths with "found" or the reason they were not found, as seen by the service. On the command line, run `advanced-wg info` (add `--json` for scripts). When the service is running it reports what the *service* detects - it runs as root/LocalSystem and sees the system PATH, which is what matters - otherwise what the current process detects:

```
Version:             0.3.0  windows/amd64
Mode:                service (values below are what the service detects)
Data dir:            C:\ProgramData\advanced-wg
Administrator/root:  yes
xray:                C:\Program Files\Advanced-WG\xray.exe  (Xray 26.11.9 ...)
WireGuard tools:     C:\Program Files\WireGuard\wireguard.exe, C:\Program Files\WireGuard\wg.exe
WireGuard control:   wgctrl
Running instances:   2
```

(illustrative output; a missing tool shows `NOT FOUND - <reason>` on its line, see [Troubleshooting](#12-troubleshooting)).

### Windows

**Prerequisites.**

- **WireGuard:** Advanced-WG needs `wireguard.exe` and `wg.exe`, found in `PATH` or in `%ProgramFiles%\WireGuard`. The official installer from <https://www.wireguard.com/install/> puts both there and installs the WireGuardNT driver; nothing else needs to be configured. Advanced-WG creates each tunnel itself as a Windows service (`WireGuardTunnel$<interface>`, via `wireguard.exe /installtunnelservice`), so **do not import or create tunnels in the WireGuard app**. Other locations can be set with `settings set --wg-quick-path <path of wireguard.exe> --wg-path <path of wg.exe>`.
- **xray:** download `Xray-windows-64.zip` (or the ARM64 build) from the Xray-core releases page, verify it, and copy `xray.exe` to `C:\Program Files\Advanced-WG\xray.exe` after installing Advanced-WG (next to `advanced-wg.exe`). Alternatively keep it elsewhere and run `advanced-wg settings set --xray-path C:\path\to\xray.exe`. Changes to the system `PATH` may only reach Windows services after a reboot, which is another reason to prefer one of these two options.

**Install the service** in an elevated PowerShell, from the directory with the downloaded binary:

```powershell
.\advanced-wg.exe install --dry-run     # optional: show what would be written and run
.\advanced-wg.exe install
```

This copies the binary to `%ProgramFiles%\Advanced-WG\advanced-wg.exe`, adds that directory to the system `PATH`, creates `%ProgramData%\advanced-wg` (ACL: SYSTEM and Administrators only) and registers the service `advanced-wg` (LocalSystem, automatic start, restart on failure after 5 s / 10 s / 30 s). **Open a new elevated terminal** so that `advanced-wg` is found in `PATH`, then check:

```powershell
advanced-wg service status
```

The service log is `%ProgramData%\advanced-wg\service.log` (truncated at 5 MB).

### Linux with systemd

**Prerequisites.**

- **WireGuard:** Advanced-WG needs `wg-quick` and `wg` (package `wireguard-tools`) and WireGuard support in the kernel (built into Linux 5.6 and later; older kernels need the WireGuard DKMS package of your distribution). `wg-quick` also needs `ip` from iproute2. The tools are found in `PATH` or in `/opt/homebrew/bin`, `/usr/local/bin`, `/usr/bin`, `/usr/sbin`, `/sbin` and `/bin`. No `wg-quick@` systemd units need to be enabled: Advanced-WG runs `wg-quick` itself.

  ```sh
  sudo apt install wireguard-tools        # Debian, Ubuntu
  sudo dnf install wireguard-tools        # Fedora, RHEL and derivatives
  sudo pacman -S wireguard-tools          # Arch Linux
  ```

- **xray:** either unpack the release archive (`Xray-linux-64.zip`, `Xray-linux-arm64-v8a.zip`, ...) and install the binary as `/usr/local/bin/xray`, or use the official installer script from <https://github.com/XTLS/Xray-install>, which installs `/usr/local/bin/xray`. That script also installs and may start its own `xray.service`; Advanced-WG does not use it, so `sudo systemctl disable --now xray` is fine.

**Install the service:**

```sh
chmod +x advanced-wg
sudo ./advanced-wg install --dry-run    # optional: show what would be written and run
sudo ./advanced-wg install              # or: sudo ./advanced-wg install --group wgadmins
sudo advanced-wg service status
systemctl status advanced-wg
```

This copies the binary to `/usr/local/bin/advanced-wg`, creates `/var/lib/advanced-wg` (0700, root), writes `/etc/systemd/system/advanced-wg.service`, and enables and starts it. Logs: `journalctl -u advanced-wg`.

If `sudo` does not find `advanced-wg` (some distributions leave `/usr/local/bin` out of sudo's `secure_path`), call `/usr/local/bin/advanced-wg` directly, or install with `--group` and run the commands without sudo.

Example (`advanced-wg install --dry-run --os linux`, trimmed):

```
== Install plan (linux) ==
Binary:                /usr/local/bin/advanced-wg  (copy of this executable)
Data directory:        /var/lib/advanced-wg  (mode 0700)
Control endpoint:      /run/advanced-wg/control.sock
Service name:          advanced-wg
Command line:          /usr/local/bin/advanced-wg --data /var/lib/advanced-wg service

-- File: /etc/systemd/system/advanced-wg.service (mode 0644) --
[Unit]
Description=Advanced-WG service: runs WireGuard + Xray instances and serves the local control API
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=/usr/local/bin/advanced-wg --data /var/lib/advanced-wg service
Restart=on-failure
...
-- end of file --

Commands:
  $ systemctl daemon-reload
  $ systemctl enable advanced-wg
  $ systemctl restart advanced-wg

Notes:
  - Logs: journalctl -u advanced-wg
  - The data directory is created with mode 0700 (owner root).
  - Only root can use the control socket (reinstall with --group NAME to allow a group).
```

### Linux without systemd

The prerequisites are the same as above. `install` checks for `/run/systemd/system`; if it is missing, install stops with an error that lists the manual steps:

1. copy the binary: `install -m 0755 ./advanced-wg /usr/local/bin/advanced-wg`;
2. create the data directory: `mkdir -p -m 0700 /var/lib/advanced-wg`;
3. have your init system (OpenRC, runit, s6, SysV init, ...) run `/usr/local/bin/advanced-wg --data /var/lib/advanced-wg service` as root once the network is up, restarting it if it fails. The command stays in the foreground, logs to stdout and stops cleanly on SIGTERM. Add `--group NAME` after `service` to give a group access to the socket.

### macOS

**Prerequisites.**

- **WireGuard:** `brew install wireguard-tools`. It provides `wg`, `wg-quick`, `wireguard-go` and the bash 4 or later that `wg-quick` needs. Advanced-WG puts `/opt/homebrew/bin` and `/usr/local/bin` first in `PATH` for the programs it starts. The WireGuard app from the App Store does **not** provide the command-line tools and is not enough.
- **xray:** `brew install xray`, or unpack the release archive (`Xray-macos-arm64-v8a.zip` or `Xray-macos-64.zip`) and install the binary as `/usr/local/bin/xray`.

**Install the service:**

```sh
chmod +x advanced-wg
sudo ./advanced-wg install --dry-run    # optional
sudo ./advanced-wg install              # or: sudo ./advanced-wg install --group admin
sudo advanced-wg service status
sudo launchctl print system/com.alanwine.advanced-wg
```

This copies the binary to `/usr/local/bin/advanced-wg`, creates `/Library/Application Support/advanced-wg` (0700, root) and loads the launchd daemon `/Library/LaunchDaemons/com.alanwine.advanced-wg.plist` (run at load, keep alive). Logs: `/var/log/advanced-wg.log`. If macOS refuses to run a downloaded binary, remove the quarantine flag (`xattr -d com.apple.quarantine advanced-wg`) or build it yourself.

### Summary of installed files

| | Linux | macOS | Windows |
|---|---|---|---|
| Binary | `/usr/local/bin/advanced-wg` | `/usr/local/bin/advanced-wg` | `%ProgramFiles%\Advanced-WG\advanced-wg.exe` (added to the system PATH) |
| Service | systemd unit `/etc/systemd/system/advanced-wg.service` | launchd daemon `/Library/LaunchDaemons/com.alanwine.advanced-wg.plist` | service `advanced-wg` (LocalSystem, automatic start, restart on failure after 5 s / 10 s / 30 s) |
| Data directory | `/var/lib/advanced-wg` (0700, root) | `/Library/Application Support/advanced-wg` (0700, root) | `%ProgramData%\advanced-wg` (ACL: SYSTEM and Administrators only) |
| Control endpoint | `/run/advanced-wg/control.sock` | `/var/run/advanced-wg/control.sock` | `\\.\pipe\advanced-wg` |
| Service log | `journalctl -u advanced-wg` | `/var/log/advanced-wg.log` | `<data dir>\service.log` (truncated at 5 MB) |

### Install options

```sh
advanced-wg install [--data DIR] [--lang en|zh] [--group NAME] [--no-start]
                    [--import-from DIR] [--dry-run [--os linux|darwin|windows]]
advanced-wg uninstall [--purge --yes]     # the data directory is kept unless --purge
advanced-wg service status [--json]
advanced-wg service start|stop|restart    # Administrator/root
advanced-wg service [--group NAME]        # run the service in the foreground (what the service manager starts)
```

- `--dry-run` prints everything install would write and run, without changing anything; `--os` previews another platform.
- `--data DIR` uses another data directory; `--lang` sets the language the service starts with; `--no-start` registers the service without starting it.
- `--group NAME` (Linux/macOS only) grants a group access to the control socket.
- `daemon` is a deprecated alias of `service`.

### Upgrading and migrating old data

- **Upgrade:** run `install` again with the new binary. It updates the binary and the service definition in place; the data directory is kept.
- **Data from versions before 0.3:** they kept their data in the per-user config directory (`~/.config/advanced-wg`, `~/Library/Application Support/advanced-wg`, `%AppData%\advanced-wg`). If install (or a command run while the service is not running) finds such data, it prints a hint. Take it over with `advanced-wg install --import-from DIR`: this copies `state.json`, and an existing `state.json` in the target is never overwritten.

### Uninstall

```sh
sudo advanced-wg uninstall                # stops and removes the service and the installed binary
sudo advanced-wg uninstall --purge --yes  # also deletes the data directory, including all keys
```

On Windows, `uninstall` also removes the `PATH` entry. Without `--purge`, the data directory (and with it every key) stays, so a later `install` picks up where you left off.

---

## 3. Tutorial A - two machines, direct WireGuard

Goal: machine A (a server with the public name `vpn.example.com`) and machine B (a client) on one private subnet, `10.66.0.0/24`, with WireGuard over UDP. Both machines have WireGuard installed and the service installed ([Installation](#2-installation)).

### Step 1: create the server (machine A)

```sh
sudo advanced-wg server create --name s1 --autostart
```

Real output (the token and keys are random; the fingerprint in the last line is shortened here):

```
Created server s1.
Server:                   s1
ID:                       f46d94fd9d57
Interface:                awg0
Status:                   stopped
Auto-start:               yes
Service port:             7600/tcp
WireGuard port:           51820/udp
Subnet:                   10.66.0.0/24
MTU:                      1420
Public key:               7VS0Ov+wgIs+6z0j2Qvyf9sWLKR/AkB5XS1Vm8tLmFs=
Xray:                     enabled, 8443/tcp, security reality (target www.microsoft.com:443, SNI www.microsoft.com)
Clients:                  0
Access token:             a5CKLgpkfvYgenSFATY96wht
Certificate fingerprint:  37e52c71b19b4c5afb23ad900efbbf19aa892d6048c3c65d682e7ec4dd037bc3
Open in the firewall:     7600/tcp, 51820/udp, 8443/tcp
Join URL:                 advwg://a5CKLgpkfvYgenSFATY96wht@<public-address>:7600?fp=37e5...7bc3
  (get the real URL with: advanced-wg server join-url s1 --host <public address>)
```

All options have defaults (see [server options](#server)); Xray is enabled by default, which costs nothing if no client uses it. Pass `--no-xray` for a WireGuard-only server.

### Step 2: start it and open the firewall

```sh
sudo advanced-wg instance start s1
sudo advanced-wg server show s1          # "Open in the firewall: 7600/tcp, 51820/udp, 8443/tcp"
```

Open the listed ports for inbound traffic in the host firewall and in any cloud security group, for example:

```sh
sudo ufw allow 7600/tcp && sudo ufw allow 51820/udp && sudo ufw allow 8443/tcp                 # ufw
sudo firewall-cmd --permanent --add-port={7600/tcp,51820/udp,8443/tcp} && sudo firewall-cmd --reload  # firewalld
```

```powershell
New-NetFirewallRule -DisplayName "Advanced-WG" -Direction Inbound -Protocol TCP -LocalPort 7600,8443 -Action Allow
New-NetFirewallRule -DisplayName "Advanced-WG WireGuard" -Direction Inbound -Protocol UDP -LocalPort 51820 -Action Allow
```

The service port (7600/tcp) is needed whenever a client fetches its configuration; 51820/udp for direct clients; 8443/tcp for Xray clients.

### Step 3: create a join URL

```sh
sudo advanced-wg server join-url s1 --host vpn.example.com
# advwg://<token>@vpn.example.com:7600?fp=<sha256>
```

`--host` is the address clients use to reach this server (without `--host` the command fails and lists the local addresses). The port is the server's service port unless `--port` is given (for example behind port forwarding).

**Treat the join URL like a password**: it contains the access token. Send it over a channel you trust, and prefer a file or standard input over the command line on the client. If it leaked, run `sudo advanced-wg server token s1 --regenerate --yes`: already-registered clients keep working, the old join URL stops working.

### Step 4: create the client (machine B)

Pass the join URL in one of these ways (in order of preference):

```sh
sudo advanced-wg client create --name c1 --join 'advwg://<token>@vpn.example.com:7600?fp=<sha256>' --fetch --autostart
```

```sh
# token in a file (or "-" for standard input), server and fingerprint given separately
sudo advanced-wg client create --name c1 --server vpn.example.com --api-port 7600 \
     --token-file /root/s1.token --fingerprint <sha256> --fetch --autostart
```

```sh
# token in the environment (sudo needs -E or an explicit assignment to pass it on)
sudo ADVANCED_WG_TOKEN='<token>' advanced-wg client create --name c1 --server vpn.example.com --fetch
```

`--fetch` contacts the server right away: the client sends its WireGuard **public key** (the private key never leaves machine B), the server registers it and returns the address, the server's key, ports and MTU. The server certificate is pinned: with `fp=` in the join URL (or `--fingerprint`) a mismatch is refused (exit code 4); without it, the first connection is trusted and its fingerprint pinned. Without `--fetch`, run `advanced-wg client fetch c1` later.

### Step 5: connect and check

```sh
sudo advanced-wg instance start c1
sudo advanced-wg instance status c1
ping 10.66.0.1                           # the server's VPN address
```

On machine A:

```sh
sudo advanced-wg server peers s1
```

lists the registered clients (NAME, IP, ENDPOINT, HANDSHAKE, RX, TX, PUBLIC KEY). A recent HANDSHAKE time and growing RX/TX mean the tunnel works.

From now on, bind management services (SSH, RDP, databases, dashboards) on the server to `10.66.0.1` instead of a public address.

### Removing a client

```sh
sudo advanced-wg server remove-peer s1 c1 --yes        # by client name, VPN IP or public key
```

This takes effect immediately. On machine B, delete the instance with `advanced-wg instance delete c1 --yes`.

---

## 4. Tutorial B - Xray transport with REALITY

Use the Xray transport when UDP on the path is rate-limited, deprioritized or dropped. WireGuard packets are then carried inside a VLESS TCP stream protected with REALITY (TLS 1.3); WireGuard's own encryption still runs end to end inside it.

### How it works

```
Direct:  client WireGuard --UDP-------------------------------------------------> server WireGuard :51820

Xray:    client WireGuard --> 127.0.0.1:51821/udp (dokodemo-door)
                                 |
                                 +-- Xray --VLESS over TCP + REALITY--> [relay 1] --> [relay 2] --> server Xray :8443
                                                                                         |
                                                    freedom (redirect 127.0.0.1:51820) --+--> server WireGuard
```

- The client's WireGuard sends to a local `dokodemo-door` inbound (`127.0.0.1:<local port>`, default 51821/udp); the client's xray carries the packets to the server's Xray port.
- The server's Xray outbound is a `freedom` redirect **pinned to the local WireGuard port**, plus a `finalRules` entry that allows only UDP to `127.0.0.1:<wg port>`. It cannot be used as a general-purpose proxy. (Recent Xray versions block loopback/private destinations in `freedom` by default; this narrow `finalRules` allowance is what lets the redirect through.)
- Relay hops are chained with `sockopt.dialerProxy` ([Tutorial C](#5-tutorial-c---relay-chains-through-nodes)).
- When a client uses Xray mode with relay nodes, **the config request itself also goes through the chain** (a temporary local SOCKS5 -> chain xray is started for it).

### Step 1: server Xray settings

Xray is enabled by default on new servers (port 8443/tcp, security `reality`). REALITY borrows the TLS handshake of a real TLS 1.3 website; choose one that is reachable from the server:

```sh
sudo advanced-wg server set s1 --reality-dest www.example.com:443 --reality-sni www.example.com
sudo advanced-wg server set s1 --xray-port 443             # optional: another port
```

xray must be installed on the server ([prerequisites](#what-advanced-wg-needs)). Make sure the Xray port is open in the firewall.

### Step 2: switch the client

```sh
sudo advanced-wg client set c1 --mode xray
# Updated client c1.
# Applied to the running instance (method: hot update).
```

or create the client in Xray mode from the start with `client create ... --mode xray`. xray must be installed on the client too.

Switching between direct and Xray is a hot update: only xray is started or stopped and the peer endpoint changes; the WireGuard interface is not rebuilt. `--local-port P` changes the local UDP port (default 51821) if it is taken.

### MTU

A client of a server that offers Xray always uses **MTU 1280**, in direct mode as well. This lets a client switch between direct and Xray without rebuilding its WireGuard interface. (The server's own `--mtu`, default 1420, applies to the server interface.)

### Xray without a security layer

Xray refuses plain VLESS (security `none`) to public addresses. `none` is therefore for a LAN or for testing only:

- `server create|set --xray-security none` succeeds but prints a warning.
- A client in Xray mode whose server uses `none` fails with an explicit error unless the server address is private: private, loopback, link-local and CGNAT (100.64.0.0/10) IPs, `localhost`, single-label names, and names ending in `.local`, `.lan`, `.internal`, `.home.arpa`, `.localdomain`, `.localhost`, `.intranet`, `.corp` or `.home`.

---

## 5. Tutorial C - relay chains through nodes

When the direct path between two sites is poor, a client in Xray mode can route its TCP stream through relay nodes you control (a jump host in another region, a company egress gateway, ...).

### Step 1: add nodes

```sh
sudo advanced-wg node import --link 'vless://...'              # one share link
sudo advanced-wg node import --file links.txt                  # one link per line (or base64 subscription content)
cat links.txt | sudo advanced-wg node import --file -          # from standard input
sudo advanced-wg node import --subscription https://example.com/sub   # download a subscription
sudo advanced-wg node add --name hop2 --protocol socks --address 203.0.113.20 --port 1080
sudo advanced-wg node list
```

Real output of `node list`:

```
NAME  PROTOCOL  ADDRESS            NETWORK  SECURITY  ID
hop1  vless     203.0.113.10:443   tcp      reality   90e38201e51f
hop2  socks     203.0.113.20:1080  -        -         49cc8a77c584
```

Supported protocols: vless, vmess, trojan, shadowsocks (`ss://`), socks, http. `node show` hides credentials; `node link` prints the full share link including them; `node test` measures the TCP connect latency (exit code 5 if the node is unreachable). The subscription is downloaded by the command-line process, not by the service.

### Step 2: use them as the client's chain

```sh
sudo advanced-wg client set c1 --mode xray --chain hop1,hop2   # first hop first; names or IDs
sudo advanced-wg client show c1                                # "Relay chain:  hop1 -> hop2"
sudo advanced-wg client set c1 --chain ""                      # back to a direct Xray connection
```

The traffic then flows client -> hop1 -> hop2 -> server Xray port. The last hop must be able to reach the server's Xray port.

### Live chain changes

Changing the chain (or editing a node with `node set`) of a running client is applied **live** through xray's API, make-before-break, without restarting xray or the WireGuard interface:

- new outbounds are added, routing switches to them, then the old ones are removed;
- the engine then moves the client's WireGuard listen port to a new free port, so WireGuard opens a new UDP session through the new chain, and the server follows through normal WireGuard roaming.

What to expect: in tests with real xray 26.11.9, the longest gap in a 50 ms UDP stream during a chain switch was about 51 ms, i.e. at most one or two lost packets. `instance status c1` shows `Last apply: hot update`. If the live path fails, xray is restarted from the already-written file (`Last apply: restart`), which interrupts the tunnel for a moment. Details: [Hot updates and consistency](#hot-updates-and-consistency).

`node set hop1 --address 203.0.113.11` updates every running client that uses `hop1` and reports one apply result per client.

---

## 6. Tutorial D - declarative configuration with apply and export

`advanced-wg apply -f network.yaml` makes the configuration match a YAML file; `advanced-wg export` writes the current configuration in the same format. A commented example is in [examples/network.yaml](../examples/network.yaml).

### Walk-through of the example file

The example defines:

- `settings`: xray log level and language (paths left empty = auto-detect);
- `servers`: `edge-server` with all ports, the subnet, `autostart: true` and REALITY settings; the secrets are commented out, so a new server generates its own;
- `clients`: `laptop`, which joins with a `join` URL and `fetch: true`, and `office`, given with explicit fields, a `token_file`, `mode: xray` and a two-hop `chain: [hop-link, hop-socks]`;
- `nodes`: `hop-link` given as a share link and `hop-socks` given as fields.

Usually one machine runs either a server or clients; the example shows both.

### Preview, apply, re-apply

```sh
advanced-wg apply -f network.yaml --dry-run
```

Real output for the example file on an empty data directory (with `office`'s token supplied through `token_env`):

```
Planned changes (dry run, nothing was changed):
  create node hop-link
  create node hop-socks
  create server edge-server
  create client laptop
  create client office
  fetch client laptop
```

Then apply it for real. Applying the same file again prints `No changes.` (apply is idempotent). Commands that change running instances wait until they are applied, like the other commands ([Waiting for changes](#waiting-for-changes)).

### Semantics

- Servers, clients and nodes are **matched by name** (case-insensitive). An entry that does not exist yet is created.
- A field that is **absent is left unchanged** (or takes its default when the entry is created). Applying the same file again changes nothing (**idempotent**).
- Everything is applied in **one transaction**: if any entry is invalid, nothing is changed. The order is settings, nodes, servers, clients, so a client's chain can name nodes defined in the same file.
- `--dry-run` only prints the planned changes (as text, or with `--json`). `--prune` also deletes instances and nodes that are not in the file (running instances are stopped first). Combine `--prune --dry-run` to see what would be deleted.
- Unknown fields are rejected with their line number, and only one YAML document per file is allowed.
- A client's `join` URL fills `server`, `api_port`, `token` and `fingerprint`; fields given explicitly win over it.
- A client's token can be inline (`token`), read from a file (`token_file`, relative to the YAML file) or from an environment variable (`token_env`); set only one. The command line resolves `token_file` / `token_env` before sending the file to the service.
- A node is either a share link (`link`; the entry name overrides the link's name; explicit fields next to it override the link's values) or explicit fields. Nodes are referenced from client chains by name.
- `-f -` reads the file from standard input.

### Secrets and moving a server to another machine

**Secrets** (tokens, private keys, the TLS certificate and key, the REALITY private key and short ID, the Xray UUID, server peers, node UUID and password) are only written by `export --include-secrets`. When present in a file they are applied, and the public values (WireGuard public key, certificate fingerprint, REALITY public key) are derived from them; when absent the current values are kept (a new server generates its own).

This lets you **move a server to another machine with the same identity**:

```sh
# old machine
sudo advanced-wg export --include-secrets -o s1-full.yaml
# copy s1-full.yaml to the new machine over a secure channel, then:
sudo advanced-wg apply -f s1-full.yaml --dry-run
sudo advanced-wg apply -f s1-full.yaml
sudo advanced-wg instance start s1
```

Existing clients keep working with their pinned fingerprint and keys once the address (DNS name) points at the new machine. Treat such an export like the private keys it contains, and delete it when you are done.

Plain `export` (without `--include-secrets`) is safe to keep in version control as documentation of the network.

---

## 7. Using the terminal UI

```sh
advanced-wg                 # open the TUI (connects to the service)
advanced-wg --lang zh       # UI language: en | zh (press L in the TUI to switch)
```

The header shows the mode: `[Service]`, `[Embedded - quitting stops all instances]` or `[Not connected]`.

### Start screen

If the service is not running, a start screen offers: start the installed service, install the service, embedded mode (instances run inside the TUI and stop when you quit), retry, quit. If the service is running but you lack permission, the screen explains how to fix it (elevated terminal, sudo, or `install --group`).

In embedded mode, quitting with running instances asks for confirmation first. The Service screen can install or start the service from embedded mode: running embedded instances are stopped first, then the service starts the instances marked auto-start.

### Screens

- **Home:** the list of instances, plus the entries **Service** and **Settings**.
- **Server:** status, ports, the list of registered clients (select with `up/down`, remove with `x`), join info (`i`: token, fingerprint, join URL, ports to open), new token (`t`), log (`l`).
- **Client:** status, server, mode, chain, fetched configuration; connect/disconnect, fetch, switch direct/Xray (`m`).
- **Nodes:** the node library; import links (multi-line text box, `ctrl+s` to import), subscription, manual add, edit, share link, latency test.
- **Service:** whether the service is installed and running; install, start, stop, restart.
- **Settings:** language, xray path, wg-quick / wireguard.exe path, wg path, Xray log level. It also shows the detected data directory, xray path and version, and WireGuard tools ("found" or the error). In service mode these paths are checked and used by the service process.
- **Log viewer:** the instance log, following new lines.

### Typical workflow

1. **Server machine**: press `n` to create a server, save, press `s` to start it, then `i` for the join info (token, fingerprint, join URL, ports to open).
2. **Client machine**: press `c` to create a client, enter the server address, service port and token (fingerprint optional). It fetches its config on save; press `s` to connect.
3. **If UDP is throttled on the path**: switch the client to "Xray tunnel" (`m` on the client page). Optionally add relay nodes under `x` (Xray Nodes) and select them as the client's relay chain.

### Keys

| Screen | Keys |
|---|---|
| Start (service not running) | `up/down` select, `enter` run, `s` start installed service, `i` install, `e` embedded mode, `r` retry, `q` quit |
| Home | `up/down` (or `k/j`) select, `enter` open, `n` new server, `c` new client, `s` start/stop, `d` delete, `x` nodes, `L` language, `q` quit; the entries Service and Settings open with `enter` |
| Server | `s` start/stop, `e` edit, `i` join info, `t` new token, `up/down` select client, `x` remove client, `l` log, `esc` back |
| Client | `s` connect/disconnect, `f` fetch config, `m` direct/Xray, `e` edit, `l` log, `esc` back |
| Nodes | `a` import links, `u` subscription, `n` add, `enter`/`e` edit, `v` share link, `t` latency, `d` delete, `esc` back |
| Service | `i` install, `s` start, `t` stop, `r` restart, `esc` back |
| Log viewer | `up/down/pgup/pgdn` scroll, `g`/`G` top/bottom, `esc` back |
| Forms | `tab/up/down` field, `left/right/space` choose, `enter` next/submit, `ctrl+s` save, `esc` cancel |
| Confirmation | `y`/`enter` yes, `n`/`esc` no |

`ctrl+c` quits from any screen (with the embedded-mode confirmation). The UI uses plain ASCII for all decorations (no emoji or width-ambiguous symbols) so it renders consistently on legacy Windows consoles and CJK-locale terminals.

---

## 8. Operations

### Logs

```sh
sudo advanced-wg logs c1                 # last 100 lines of the instance log
sudo advanced-wg logs c1 -n 500          # more history
sudo advanced-wg logs c1 -f              # follow until Ctrl+C
```

Instance logs include WireGuard and xray events (xray's verbosity: `settings set --xray-log-level warning|info|debug|error|none`, applied to running instances automatically). The service log is separate: `journalctl -u advanced-wg` (Linux), `/var/log/advanced-wg.log` (macOS), `%ProgramData%\advanced-wg\service.log` (Windows).

### Status and sync fields

```sh
sudo advanced-wg instance list           # all instances: NAME KIND INTERFACE STATE SYNC AUTOSTART ID
sudo advanced-wg instance status c1      # one instance in detail
```

Illustrative output for a running client (the exact values depend on your instance):

```
Instance:                      c1 (client)
ID:                            1896772d1d0a
Interface:                     awg1
State:                         running
Auto-start:                    yes
Sync:                          in sync
Generation (applied/desired):  4 / 4
Last apply:                    hot update
Running since:                 2026-12-20 09:12:44
Xray running:                  yes
```

`state.json` is the **desired state**; every saved change that matters at runtime increments the instance's **generation**:

| Field (JSON) | Meaning |
|---|---|
| `desired_generation` | generation of the saved configuration |
| `applied_generation` | generation the running instance has applied |
| `in_sync` | both are equal (text: `in sync`, `in sync (with errors)`, `applying`, `error`) |
| `apply_method` | how the last change was applied: `start`, `hot` (live, no restart), `restart`, `none` (no runtime change) |
| `last_error` | the last apply error, if any |

The STATE column can also read `running (xray down)` (xray crashed and is being restarted) or `busy` (an operation is in progress).

### Waiting for changes

Commands that change a running instance (`server set`, `client set|fetch`, `node set`, `server remove-peer`, `apply`) wait until the service has applied the change (up to 60 s) and print the method, e.g. `Applied to the running instance (method: hot update).` `--no-wait` returns immediately (`Saved; the running instance is applying it.`). If applying failed or did not finish within 60 s, the exit code is 1; the change itself is saved either way. When the service is not running, the change is saved to `state.json` and takes effect when the service starts the instance.

### Auto-start

```sh
sudo advanced-wg instance enable c1      # start with the service
sudo advanced-wg instance disable c1     # do not start with the service
```

The same flag is set with `--autostart[=false]` on `server|client create|set`, or `autostart:` in `network.yaml`.

### Service restarts and crashes

- At service start, leftover WireGuard interfaces of instances that are not running are brought down; then the instances marked auto-start are started.
- xray child processes die with the service: on Windows they are in a Job object with `KILL_ON_JOB_CLOSE`, on Linux they get `Pdeathsig` = SIGKILL. On macOS (and on every OS as a second line of defense) PID files in `<data dir>/run` are used to kill leftover processes after a crash; a process is only killed after its executable, command line and start time have been verified.
- A crashed xray process is restarted automatically.
- The service manager restarts a crashed service: systemd `Restart=on-failure`, launchd `KeepAlive`, Windows recovery actions (5 s / 10 s / 30 s).

### Where files live

| Path (in the data directory) | Content |
|---|---|
| `state.json` | all configuration, including private keys (mode 0600) |
| `state.lock` | the cross-process file lock |
| `wg/<interface>.conf` | generated WireGuard configs (mode 0600) |
| `xray/` | generated xray configs (validated with `xray run -test` before use) |
| `run/` | PID files and the runtime lock (only one process runs instances) |
| `bin/` | optional: place for an xray binary (searched automatically) |
| `service.log` | Windows only: the service log |

All configuration files are generated and maintained by the program; do not edit them by hand (they are overwritten).

### Notes and limitations

- In service mode, instances run independently of the TUI and the command line; quitting the TUI stops nothing. In embedded mode, instances stop when the TUI quits.
- IP forwarding is not enabled on the server; for client-to-client traffic enable it yourself (Linux: `net.ipv4.ip_forward=1`).
- IPv4 VPN subnets only.
- Configuration commands without a running service edit the data directory directly, which is only writable by root / Administrators; run them with the same rights.
- On macOS, `wg-quick` uses `utunN` interfaces; the real name of `awg0` is in `/var/run/wireguard/awg0.name`.

---

## 9. Command-line reference

```
advanced-wg [global flags]                      open the TUI
advanced-wg [global flags] <command> [args]     run a command (never prompts)
advanced-wg help [command]  |  advanced-wg <command> --help
```

Commands never ask questions, so they are safe in scripts. Destructive operations need `--yes`. Instances and nodes can be given **by name or by ID**; if a name matches more than one entry, use the ID (shown by `instance list` / `node list`). `--if-not-exists` on `server|client create` makes scripts re-runnable: if the entry exists, it is printed and the exit code is 0.

### Global flags and environment

| Flag | Environment | Meaning |
|---|---|---|
| `--data DIR` | `ADVANCED_WG_HOME` | data directory used when the service is not running (default: the system data directory) |
| `--lang en\|zh` | `ADVANCED_WG_LANG` | language (default: the saved setting, else English) |
| `--socket ENDPOINT` | `ADVANCED_WG_SOCKET` | control endpoint of the service (default: see [Control endpoint](#control-endpoint-and-permissions)) |
| | `ADVANCED_WG_TOKEN` | access token for `client create` |

Global flags go before the command; `--data` and `--socket` are also accepted after it.

### server

```
advanced-wg server create --name NAME [options] [--if-not-exists] [--json]
advanced-wg server set NAME [options] [--no-wait] [--json]
advanced-wg server show NAME [--json]            token, fingerprint, ports, firewall ports, join URL template
advanced-wg server join-url NAME --host ADDRESS [--port P] [--json]
advanced-wg server token NAME [--regenerate --yes] [--json]
advanced-wg server peers NAME [--json]           registered clients with live statistics (needs the service)
advanced-wg server remove-peer NAME CLIENT --yes [--no-wait] [--json]
                                                 CLIENT = client name, VPN IP or public key
```

Options of `create` / `set`:

| Option | Meaning | Default |
|---|---|---|
| `--name NAME` | instance name (`set`: rename) | |
| `--iface NAME` | WireGuard interface | first free `awgN` |
| `--api-port P` | TCP port of the config service | 7600 |
| `--wg-port P` | WireGuard UDP port | 51820 |
| `--subnet CIDR` | VPN subnet (the server is `.1`) | 10.66.0.0/24 |
| `--mtu N` | MTU | 1420 |
| `--xray` / `--no-xray` | enable or disable the Xray (VLESS over TCP) inbound | enabled |
| `--xray-port P` | Xray TCP port | 8443 |
| `--xray-security S` | `reality` or `none` (LAN / testing only) | reality |
| `--reality-dest HOST:PORT` | REALITY target (a real TLS 1.3 site) | www.microsoft.com:443 |
| `--reality-sni NAME` | REALITY server name | www.microsoft.com |
| `--autostart[=false]` | start with the service | false |
| `--if-not-exists` | (`create`) if the server exists, print it and exit 0 | |

### client

```
advanced-wg client create --name NAME (--join URL | --server HOST [--api-port P]
      (--token-file FILE|- | env ADVANCED_WG_TOKEN) [--fingerprint SHA256])
      [--mode direct|xray] [--local-port P] [--chain n1,n2] [--autostart]
      [--fetch] [--if-not-exists] [--json]
advanced-wg client set NAME [options] [--no-wait] [--json]
advanced-wg client fetch NAME [--no-wait] [--json]
advanced-wg client show NAME [--json]
```

| Option | Meaning |
|---|---|
| `--join URL` | join URL `advwg://<token>@<host>:<port>?fp=<sha256>`; fills server, port, token and fingerprint |
| `--server HOST` | server address |
| `--api-port P` | server config service port (default 7600) |
| `--token-file FILE` | read the access token from FILE (`-` = standard input) |
| `--token TOKEN` | token on the command line - discouraged: visible to other users of the machine |
| `--fingerprint FP` | pin the server certificate (default: trust and pin on first fetch) |
| `--mode direct\|xray` | WireGuard straight over UDP, or carried over Xray (default direct) |
| `--local-port P` | local UDP port of the Xray tunnel (default 51821) |
| `--chain n1,n2` | relay nodes, names or IDs, first hop first (`""` clears) |
| `--iface NAME` | WireGuard interface |
| `--autostart[=false]` | start with the service |
| `--fetch` | (`create`) fetch the config from the server right away |
| `--if-not-exists` | (`create`) if the client exists, print it and exit 0 |

**Join URLs and token sources.** `advanced-wg server join-url NAME --host ADDRESS` prints `advwg://<token>@<host>:<port>?fp=<sha256>` (port = the server's service port unless `--port` is given); `client create --join URL` uses it. The URL contains the access token, so pass it on like a password. Token sources for `client create`, in order of preference: `--join`, `--token-file FILE` (or `-` for standard input), the `ADVANCED_WG_TOKEN` environment variable; `--token` works but exposes the token in the process list.

### node

```
advanced-wg node import (--link LINK | --file FILE | --file - | --subscription URL) [--json]
advanced-wg node add --name NAME --protocol P --address HOST --port N [fields] [--json]
advanced-wg node set NODE [fields] [--no-wait] [--json]
advanced-wg node list [--json]
advanced-wg node show NODE [--json]       (credentials are not shown)
advanced-wg node link NODE [--json]       share link, including credentials
advanced-wg node test NODE [--json]       TCP connect latency
advanced-wg node delete NODE --yes [--json]
```

Fields (same as the TUI node form): `--name`, `--protocol` (vless | vmess | trojan | shadowsocks | socks | http), `--address`, `--port`, `--uuid`, `--password`, `--username`, `--method`, `--alter-id`, `--flow`, `--network` (tcp | ws | grpc | httpupgrade | xhttp), `--security` (none | tls | reality), `--sni`, `--alpn`, `--fingerprint`, `--public-key`, `--short-id`, `--spider-x`, `--path`, `--host`, `--allow-insecure[=false]`. Changing a node updates every running client that uses it.

### instance, logs, settings

```
advanced-wg instance list [--json]
advanced-wg instance status [NAME] [--json]               runtime and sync state (needs the service)
advanced-wg instance start|stop|restart NAME [--json]     (needs the service)
advanced-wg instance enable|disable NAME [--json]         start with the service or not
advanced-wg instance delete NAME --yes [--json]

advanced-wg logs NAME [-f|--follow] [-n|--lines N]        (needs the service; default 100 lines)

advanced-wg settings show [--json]
advanced-wg settings set [--xray-path P] [--wg-quick-path P] [--wg-path P]
                         [--xray-log-level warning|info|debug|error|none] [--lang en|zh] [--json]
```

An empty path (`""`) in `settings set` means auto-detect. On Windows, `--wg-quick-path` is the path of `wireguard.exe`.

### apply, export, install, uninstall, service, version

```
advanced-wg apply -f FILE|- [--dry-run] [--prune] [--no-wait] [--json]
advanced-wg export [-o FILE] [--include-secrets] [--json]
advanced-wg install [--data DIR] [--lang en|zh] [--group NAME] [--no-start]
                    [--import-from DIR] [--dry-run [--os linux|darwin|windows]]
advanced-wg uninstall [--purge --yes]
advanced-wg service [--group NAME] [--sddl SDDL]
advanced-wg service status [--json]
advanced-wg service start|stop|restart
advanced-wg info [--json]
advanced-wg version [--json]
```

See [Installation](#install-options) for install, uninstall and service.

### Exit codes

| Code | Meaning |
|---|---|
| 0 | success |
| 1 | general error (also: a change could not be applied) |
| 2 | usage error |
| 3 | not found |
| 4 | authentication failed |
| 5 | network unreachable |
| 6 | service not running |
| 7 | permission denied |
| 8 | conflict (duplicate name, port or interface) |

### JSON output

Query and mutation commands accept `--json`. The shapes below are **stable**: fields may be added, but existing fields keep their names and meaning. Times are RFC 3339; fields marked "omitted if empty" are left out when they have their zero value. The output never contains WireGuard private keys, preshared keys, TLS private keys, REALITY private keys or client access tokens (only `server show` prints the server's own access token, which clients need to join). Errors are not JSON: they go to stderr as `error: <message>` and are reported through the exit code.

```
Status      {"running": bool, "busy": bool, "since": time (omitted if empty),
             "has_xray": bool, "xray_running": bool,
             "desired_generation": int, "applied_generation": int, "in_sync": bool,
             "apply_method": "start"|"hot"|"restart"|"none" (omitted if empty),
             "last_error": string (omitted if empty), "applied_at": time (omitted if empty)}

Instance    {"id", "name", "kind": "server"|"client", "interface", "auto_start": bool,
             "status": Status, "server": Server (show only), "client": Client (show only)}
            (instance list = [Instance]; instance status NAME = Instance, without NAME = [Instance])

Server      {"api_port", "wg_port", "subnet", "mtu", "public_key", "token", "fingerprint",
             "xray": {"enabled": bool, "port", "security": "reality"|"none", "reality_dest",
                      "reality_sni", "reality_public_key", "reality_short_id"}
                     (all but "enabled" omitted if empty),
             "peers": int,
             "firewall_ports": [{"port", "protocol": "tcp"|"udp", "purpose": "service"|"wireguard"|"xray"}],
             "join_url_template": "advwg://<token>@<public-address>:<api_port>?fp=<sha256>"}

Client      {"server_host", "api_port", "fingerprint" (omitted if empty), "has_token": bool,
             "mode": "direct"|"xray", "local_port", "chain": [{"id", "name"}], "public_key",
             "fetched": bool, "address" (omitted until fetched),
             "received": {"address", "server_ip", "subnet", "server_public_key", "wg_port",
                          "mtu", "keepalive", "xray": {"port", "protocol", "security", "sni"}
                          (omitted if the server has no Xray), "fetched_at"} (omitted until fetched)}

Apply       {"instance": name, "running": bool, "waited": bool, "in_sync": bool,
             "desired_generation", "applied_generation",
             "apply_method" (omitted if empty), "last_error" (omitted if empty)}
            (null/omitted when the service is not running and state.json was edited directly;
             "waited" is false with --no-wait or on timeout)

Mutation    server create|set, client create|set|fetch, instance enable|disable:
            {"instance": Instance (with details), "created": bool (create only; false when
             --if-not-exists found it), "fetch": {"message", "address", "pinned": bool,
             "fingerprint"} (fetch only), "apply": Apply (omitted if not applicable),
             "warnings": [string] (omitted if none)}

Action      instance start|stop|restart|delete, node delete:
            {"action": "start"|"stop"|"restart"|"delete", "kind": "server"|"client"|"node",
             "id", "name", "status": Status (start/stop/restart only)}

server join-url      {"url", "host", "port", "fingerprint"}
server token         {"token", "regenerated": bool}
server peers         {"instance": name, "running": bool, "peers": [{"name", "ip", "public_key",
                      "remote_addr", "created_at", "last_seen", "endpoint", "latest_handshake",
                      "rx_bytes", "tx_bytes"}]}  (remote_addr, times and endpoint omitted if empty)
server remove-peer   {"removed": Peer (as in peers), "apply": Apply}

Node        {"id", "name", "protocol", "address", "port", "username", "method", "alter_id",
             "flow", "network", "security", "sni", "alpn", "fingerprint", "public_key",
             "short_id", "spider_x", "path", "host", "allow_insecure", "has_credentials": bool}
            (optional fields omitted if empty; UUID and password are never shown: use node link)
            node list = [Node]; node show / node add = Node
node import          {"added": [Node], "errors": [string]}
node set             {"node": Node, "apply": [Apply] (running clients using the node)}
node link            {"id", "name", "link"}
node test            {"id", "name", "ok": bool, "latency_ms": float, "error": string}

settings show|set    {"xray_path", "wg_quick_path", "wg_path", "xray_log_level", "language"}
                     (empty paths mean auto-detect)
apply                {"dry_run": bool, "changes": [{"action": "create"|"update"|"delete"|"fetch",
                      "kind": "server"|"client"|"node"|"settings", "name", "fields": [yaml field
                      names] (omitted if none)}], "warnings": [string],
                      "apply": [Apply] (running instances, omitted if none)}
export               the network.yaml document as JSON (same field names)
service status       {"installed": bool, "running": bool, "detail" (omitted if empty), "endpoint",
                      "reachable": bool, "access": "ok"|"denied"|"unavailable",
                      "version", "data_dir" (both omitted unless access is ok),
                      "running_instances": int}
version              {"version", "os", "arch"}
```

Example: wait in a script until a client is in sync.

```sh
until advanced-wg instance status c1 --json | jq -e '.status.in_sync' >/dev/null; do sleep 1; done
```

---

## 10. network.yaml reference

A file has up to four top-level keys: `settings`, `servers`, `clients`, `nodes`. Fields marked "secret" are only written by `export --include-secrets`. See [Tutorial D](#6-tutorial-d---declarative-configuration-with-apply-and-export) for the semantics.

### settings

| Field | Meaning |
|---|---|
| `xray_path` | path of xray (empty = auto-detect) |
| `wg_quick_path` | path of wg-quick (Windows: path of wireguard.exe; empty = auto-detect) |
| `wg_path` | path of wg (empty = auto-detect) |
| `xray_log_level` | `warning`, `info`, `debug`, `error` or `none` |
| `language` | `en` or `zh` |

### servers

| Field | Meaning |
|---|---|
| `name` | instance name (the match key) |
| `interface` | WireGuard interface (default: first free `awgN`) |
| `api_port` | TCP port of the config distribution service (HTTPS, pinned certificate) |
| `wg_port` | WireGuard UDP port |
| `subnet` | VPN subnet; the server is `.1` |
| `mtu` | MTU |
| `autostart` | start together with the service |
| `xray.enabled` | accept WireGuard carried over Xray (VLESS) |
| `xray.port` | Xray TCP port |
| `xray.security` | `reality` or `none` (LAN / testing only) |
| `xray.reality_dest` | REALITY target `host:port` (a real TLS 1.3 site) |
| `xray.reality_sni` | REALITY server name |
| `token` | secret: access token for clients |
| `private_key` | secret: WireGuard private key (base64) |
| `tls_cert`, `tls_key` | secret: PEM certificate and key of the config service |
| `xray_uuid` | secret: VLESS user ID |
| `reality_private_key`, `reality_short_id` | secret: REALITY key (x25519, base64url) and short ID |
| `peers` | secret: registered clients (`[]` = none) |

### clients

| Field | Meaning |
|---|---|
| `name` | instance name (the match key) |
| `interface` | WireGuard interface |
| `join` | join URL `advwg://...`; fills server, api_port, token, fingerprint |
| `server` | server address |
| `api_port` | server config service port |
| `fingerprint` | pinned certificate fingerprint (sha256 hex; empty = trust and pin on first fetch) |
| `mode` | `direct` or `xray` |
| `local_port` | local UDP port WireGuard sends to in Xray mode |
| `chain` | relay node names, first hop first |
| `autostart` | start together with the service |
| `fetch` | fetch the config from the server if the client has none yet |
| `token` / `token_file` / `token_env` | access token inline (secret), from a file relative to the YAML file, or from an environment variable |
| `private_key` | secret: WireGuard private key (base64) |

### nodes

| Field | Meaning |
|---|---|
| `name` | node name (the match key; overrides the name in a link) |
| `link` | share link (`vless://`, `vmess://`, `trojan://`, `ss://`, `socks://`, `http://`) |
| `protocol` | `vless`, `vmess`, `trojan`, `shadowsocks`, `socks` or `http` |
| `address`, `port` | node address and port |
| `uuid`, `password` | secret: credentials |
| `username`, `method`, `alter_id`, `flow` | protocol parameters |
| `network` | `tcp`, `ws`, `grpc`, `httpupgrade` or `xhttp` |
| `security` | `none`, `tls` or `reality` |
| `sni`, `alpn`, `fingerprint`, `allow_insecure` | TLS parameters |
| `public_key`, `short_id`, `spider_x` | REALITY parameters |
| `path`, `host` | transport path and host header |

### Trimmed example

```yaml
settings:
  xray_log_level: warning
  language: en

servers:
  - name: edge-server
    api_port: 7600
    wg_port: 51820
    subnet: 10.66.0.0/24
    autostart: true
    xray:
      enabled: true
      port: 8443
      security: reality
      reality_dest: www.example.com:443
      reality_sni: www.example.com

clients:
  - name: office
    server: 203.0.113.1
    token_file: secrets/office.token    # relative to this file
    mode: xray
    chain: [hop-socks]
    fetch: true

nodes:
  - name: hop-socks
    protocol: socks
    address: 203.0.113.20
    port: 1080
```

---

## 11. Internals: hot updates, process supervision, security

### Hot updates and consistency

`state.json` is the **desired state**. Every saved change that matters at runtime increments the instance's **generation**. A per-instance apply queue (300 ms debounce; only the latest generation is applied) brings the running instance in line with it.

**Xray.**

- The xray configs are always regenerated, validated with `xray run -test` and then atomically replaced.
- Changes that only touch outbounds and routing (for example a new relay chain, an edited node, or server Xray parameters fetched again) are applied **live** through the `xray api` command, make-before-break: `ado` (add outbounds) -> `adrules -append` -> `rmrules` -> `rmo` (remove old outbounds).
- Outbound tags have the form `logical#hash8`. The hash also covers the tags referenced through `dialerProxy`, so changing one hop rebuilds every outbound that dials through it.
- After each change and every 60 s, the running xray is compared with the model (`lso`, `lsi`, `lsrules`) and repaired if it drifted.
- Any failure on the live path, or a change to listeners, log, API or inbound settings, restarts xray from the file that was already written.
- xray-core is not imported as a library (it is MPL-2.0); only its command line is used.
- xray keeps an existing UDP session on an outbound even after that outbound is removed, and WireGuard's 5-tuple never changes on its own. So after a live chain change, the engine moves the client's WireGuard listen port to a new free port: the new source port opens a new session through the new chain, and the server follows through normal WireGuard roaming. In tests with real xray 26.11.9, the longest gap in a 50 ms UDP stream during a chain switch was about 51 ms.

**WireGuard.**

- Peers and endpoints are changed with wgctrl (netlink on Linux, the wireguard-go UAPI socket on macOS, WireGuardNT on Windows), falling back to the `wg` command. Bringing an interface up or down still uses `wg-quick` / the WireGuard tunnel service.
- Switching a client between direct and Xray only starts or stops xray and changes the peer endpoint; the interface is not rebuilt (this is why such clients always use MTU 1280).

**Status.** `instance status` (and `--json`) shows `desired_generation`, `applied_generation`, `in_sync`, `apply_method` (`start`, `hot`, `restart` or `none`) and `last_error`. Commands that change a running instance wait until it is applied, unless `--no-wait` is given.

### Process supervision

- xray child processes die with the service: on Windows they are in a Job object with `KILL_ON_JOB_CLOSE`, on Linux they get `Pdeathsig` = SIGKILL.
- On every OS (and as the only mechanism on macOS) PID files in `<data dir>/run` are used to kill leftover processes after a crash. A process is only killed after its executable, command line and start time have been verified.
- At service start, leftover WireGuard interfaces of instances that are not running are brought down; then the instances marked auto-start are started (`instance enable|disable` controls this).
- A crashed xray process is restarted automatically.

### Security model

- The config service uses a self-signed TLS certificate with **certificate pinning**: clients can enter the fingerprint shown on the server (a join URL carries it); if left empty, the first connection is trusted and the fingerprint is pinned (TOFU). A later mismatch is refused.
- Clients send only their WireGuard **public key**; private keys never leave the client.
- Access tokens are compared in constant time; 5 failed attempts within a minute block the source IP for 5 minutes. Regenerating a token does not affect already-registered clients.
- Each client gets its own WireGuard preshared key. Removing a client on the server takes effect immediately.
- `state.json` (which contains private keys) and all generated configs are written with mode 0600. The system data directory is 0700 root (Linux/macOS) or limited to SYSTEM and Administrators by ACL (Windows).
- The local control API accepts only root / Administrators by default (or one group chosen at install on Linux/macOS); see [Control endpoint and permissions](#control-endpoint-and-permissions). Command-line JSON output never contains private keys or client tokens.
- Xray without REALITY (`none`) is refused for public server addresses; see [Xray without a security layer](#xray-without-a-security-layer).

---

## 12. Troubleshooting

| Symptom | Cause and fix |
|---|---|
| `permission denied`, exit code **7** | The control endpoint only accepts root / Administrators. Windows: open the terminal with "Run as administrator". Linux/macOS: use `sudo`, or reinstall with `install --group NAME`, add yourself to the group and log in again. When the service is not running, configuration commands need the same rights to write the data directory (or use `--data DIR`). |
| `the Advanced-WG service is not running ...`, exit code **6** | Runtime commands need the service. Check `advanced-wg service status`; start it with `advanced-wg service start`, or install it with `advanced-wg install`. Linux: `systemctl status advanced-wg`, `journalctl -u advanced-wg`. macOS: `launchctl print system/com.alanwine.advanced-wg`, `/var/log/advanced-wg.log`. Windows: `%ProgramData%\advanced-wg\service.log`. |
| `WireGuard tool wireguard.exe not found; please install WireGuard ...` (or `wg-quick` / `wg`) | Install the WireGuard tools ([prerequisites](#2-installation)) or set their paths: `settings set --wg-quick-path P --wg-path P`. On Linux also check the kernel module (`modprobe wireguard`). |
| `xray not found: install Xray-core and put it in PATH or next to this program, or set its path in Settings` | The **service** cannot find xray. Put it next to the installed binary or run `settings set --xray-path <full path>`. A path in your user `PATH` is not enough. Note: a client in Xray mode with a relay chain also needs xray to fetch its config. |
| `xray path from settings does not exist: ...` | The path set with `--xray-path` is wrong; fix it or clear it with `settings set --xray-path ""`. |
| `certificate fingerprint mismatch! expected ..., got ...`, exit code **4** | The server certificate differs from the pinned one: the server instance was re-created, or something is intercepting the connection. If the server really changed, get a fresh join URL and re-create the client (or set `--fingerprint`). Exit code 4 is also returned for a wrong or regenerated token, and after 5 failed attempts the source IP is blocked for 5 minutes. |
| Conflict, exit code **8** (`an instance named "s1" already exists`, `service port 7600 (TCP) is already used by instance "s1"`, `interface name awg0 is already used by another instance`) | Choose another name, port or interface, or use `--if-not-exists` in scripts. Also check that no other program uses the port. |
| Exit code **5** | Network unreachable: the server's service port (or a node) cannot be reached. Check the address, the firewall and cloud security groups. |
| Client is running but no handshake (`server peers` shows no HANDSHAKE, ping fails) | Direct mode: is the WireGuard UDP port open on the server and not blocked on the path? Try Xray mode. Xray mode: is the Xray TCP port open, is xray running on both sides (`instance status`: `Xray running`), does the REALITY target work from the server? Check `advanced-wg logs <name>` on both sides (raise the detail with `settings set --xray-log-level info`). Was the client removed on the server? Then fetch again. |
| `the server's Xray has no security layer (none), and Xray only allows plain VLESS to private/LAN addresses, but <host> is public ...` | Enable REALITY on the server: `advanced-wg server set <name> --xray-security reality`, then `client fetch` on the client; or use a LAN address. |
| `the change was saved, but applying it failed: ...` / `... did not apply it within 60s`, exit code 1 | The configuration is saved, but the running instance could not apply it. See `instance status <name>` (`last_error`) and `logs <name>`; `instance restart <name>` often resolves it. |
| `sudo: advanced-wg: command not found` | `/usr/local/bin` is not in sudo's `secure_path`: use `/usr/local/bin/advanced-wg` or install with `--group`. |
| Windows: `advanced-wg` not found right after install | Open a new terminal; the PATH change only applies to new processes. |

---

## 13. Verifying a new installation

A checklist for administrators testing a new build on real machines. Machine A is the server, machine B the client; run everything as Administrator / root.

1. **Prerequisites.** Install WireGuard and xray as described in [Installation](#2-installation); put xray where the service finds it (in `PATH` or, better, next to the binary after step 2).
2. **Install.** `advanced-wg install --dry-run`, read the plan, then `advanced-wg install`.
3. **Service.** `advanced-wg service status` shows `Running: yes` and `Access: ok`. `advanced-wg info` (asked through the service) shows the xray and WireGuard tool paths, not `NOT FOUND`. A **new** terminal finds `advanced-wg` in `PATH`.
   - Linux: `systemctl status advanced-wg`, `journalctl -u advanced-wg`.
   - macOS: `sudo launchctl print system/com.alanwine.advanced-wg`, `/var/log/advanced-wg.log`.
   - Windows: `Get-Service advanced-wg`, `%ProgramData%\advanced-wg\service.log`.
4. **Legacy data.** If you used a version before 0.3 on this machine, install prints a hint; take the data over with `advanced-wg install --import-from DIR`.
5. **Detection.** Open the TUI (`advanced-wg`) > Settings and check that xray (with version) and the WireGuard tools are found.
6. **Server (A).** `advanced-wg server create --name s1 --autostart`, `advanced-wg instance start s1`, open the firewall ports from `server show s1`, then `advanced-wg server join-url s1 --host <public address of A>`.
7. **Client (B).** `advanced-wg client create --name c1 --join '<URL>' --fetch --autostart`, `advanced-wg instance start c1`, `ping 10.66.0.1`.
8. **Handshake.** On A, `advanced-wg server peers s1` shows `c1` with a recent HANDSHAKE and growing RX/TX.
9. **Hot switch to Xray.** On B, `advanced-wg client set c1 --mode xray`: the output says `method: hot update`, the interface is not rebuilt, and `instance status c1` shows `Last apply: hot update`, `Xray running: yes`. Ping keeps working.
10. **Live chain change.** Import a relay node (`node import --link ...`), then, while `ping 10.66.0.1` (Windows: `ping -t 10.66.0.1`) runs, change the chain: `advanced-wg client set c1 --chain hop1`, later `--chain ""`. Expect at most one or two lost pings per switch.
11. **Crash recovery.** Kill the service process hard and check that the service manager brings it back with the auto-start instances:
    - Windows: Task Manager > Details > `advanced-wg.exe` (user name SYSTEM) > End task, or `taskkill /F /PID <pid>` with the PID from `sc.exe queryex advanced-wg`. xray exits together with it (Job object); the service restarts after about 5 s.
    - Linux: `sudo kill -9 $(systemctl show -p MainPID --value advanced-wg)`. xray exits with it (Pdeathsig); systemd restarts the service after 3 s.
    - macOS: `sudo kill -9 <pid>` (PID from `sudo launchctl print system/com.alanwine.advanced-wg`). launchd restarts the service; leftover xray processes are cleaned up from the PID files when it starts.
    - Then: `advanced-wg service status` shows it running again, `advanced-wg instance list` shows `s1` / `c1` running (they are auto-start), and the tunnel works.
12. **Uninstall.** `advanced-wg uninstall` (keeps the data) or `advanced-wg uninstall --purge --yes` (deletes the data directory and all keys). Check that the service and the binary are gone (Windows: also the PATH entry).

Please report results, especially for Linux and macOS, which are not yet verified on real systems (see [Testing status](../README.md#testing-status)).
