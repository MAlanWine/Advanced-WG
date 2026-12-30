# Advanced-WG usage guide

English | [简体中文](USAGE.zh-CN.md)

This guide covers Advanced-WG 0.4.0 in detail: concepts, installation on every platform, step-by-step tutorials, the terminal UI, day-to-day operations, and a complete reference of the command line, the JSON output and the `network.yaml` format. For a five-minute overview, see the [Quick start in the README](../README.md#quick-start).

## Contents

1. [Concepts](#1-concepts)
2. [Installation](#2-installation)
3. [Tutorial A - two machines, direct WireGuard](#3-tutorial-a---two-machines-direct-wireguard)
4. [Tutorial B - Xray transport with REALITY](#4-tutorial-b---xray-transport-with-reality)
5. [Tutorial C - relay chains through nodes](#5-tutorial-c---relay-chains-through-nodes)
6. [Tutorial D - the server inbound library](#6-tutorial-d---the-server-inbound-library)
7. [Tutorial E - declarative configuration with apply and export](#7-tutorial-e---declarative-configuration-with-apply-and-export)
8. [Using the terminal UI](#8-using-the-terminal-ui)
9. [Operations](#9-operations)
10. [Upgrading](#10-upgrading)
11. [Command-line reference](#11-command-line-reference)
12. [network.yaml reference](#12-networkyaml-reference)
13. [Internals: hot updates, process supervision, security](#13-internals-hot-updates-process-supervision-security)
14. [Troubleshooting](#14-troubleshooting)
15. [Verifying a new installation](#15-verifying-a-new-installation)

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
                  interfaces
```

- **While the service runs, it is the only process that runs instances, and every change goes through it.** (Without it, the TUI can run instances itself and commands edit `state.json` directly: see [Modes](#modes-service-embedded-offline).) It is started by the service manager (systemd, launchd or the Windows Service Control Manager) after `advanced-wg install`.
- The **TUI** (`advanced-wg` without arguments) and the **command line** are clients of the service over a local control API: HTTP + JSON with `/v1` paths on a Unix socket or a Windows named pipe. In the source, the interface is `ctl.Controller` (`internal/ctl/ctl.go`); `core.Engine` implements it locally and `ipc.Client` remotely, so both front ends use the same operations.
- **Quitting the TUI in service mode stops nothing.** Instances keep running in the service.

### Instances

An **instance** is one WireGuard interface managed by Advanced-WG, plus its xray process when needed.

- A **server instance** has three ports: the Advanced-WG **service port** (HTTPS, default 7600/tcp; authenticates clients and hands out their configuration), the **WireGuard port** (default 51820/udp) and the **Xray port** (default 8443/tcp; automatic VLESS + REALITY, or an inbound copied from the [server inbound library](#6-tutorial-d---the-server-inbound-library)). It allocates client addresses automatically, creates a preshared key per client and adds new peers without restarting the interface.
- A **client instance** joins a server with a join URL (or server address, service port and access token), fetches its configuration and connects either **directly** (WireGuard over UDP) or through the **Xray transport** (WireGuard carried over the server's encrypted Xray TCP stream), optionally through a chain of relay nodes.
- Instances have a **name** and a short **ID**. Every command accepts either; if a name matches more than one entry, use the ID (shown by `instance list`). Interfaces are named `awg0`, `awg1`, ... unless you choose a name.
- An instance marked **auto-start** is started whenever the service starts (`--autostart`, or `instance enable|disable`).

### Relay nodes and server inbounds

There are two separate libraries, one per side:

- The **node library** (relay nodes; `advanced-wg node`, TUI "Relay nodes") is **client side**. It holds Xray outbound profiles: imported share links (vless / vmess / trojan / ss / socks / http), subscriptions, or nodes added by hand. Nodes are only used as **relay hops** in a client's chain (first hop first). Changing a node updates every running client that uses it.
- The **server inbound library** (`advanced-wg inbound`, TUI "Server inbounds") is **server side**. It holds Xray inbound profiles that a server can copy instead of the automatic VLESS + REALITY inbound. See [Tutorial D](#6-tutorial-d---the-server-inbound-library).

The two cannot be converted into each other: there is no command, menu item or YAML field that turns a relay node into a server inbound or the other way round.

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
- On Linux/macOS, `advanced-wg install --group NAME` creates the socket with mode 0660 and owner `root:NAME`, so members of that group can use the TUI and command line without sudo (log in again after joining the group). Treat the group as administrators of the VPN: its members can read every key and token. They cannot upgrade the service or change the paths of the programs it runs (`xray_path`, `wg_quick_path`, `wg_path`): that needs root.
- A client without access gets exit code 7 (permission denied); the TUI explains how to fix it.
- `--socket ENDPOINT` (or `ADVANCED_WG_SOCKET`) connects to a different endpoint.

### Language

The UI, the command line and the service logs are available in English (default) and Simplified Chinese.

- Per command: `--lang en|zh` or `ADVANCED_WG_LANG`. For the TUI it holds until you pick a language there.
- Saved setting: `settings set --lang zh`, or press `L` in the TUI. The service follows the saved setting, so changing it also changes the language of the service's logs.
- `install --lang zh` stores `zh` as the saved setting. (Earlier builds wrote `--lang` into the service command line instead, where it overrides the saved setting at every start; run `install` again to remove it.)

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
Version:             0.4.0  windows/amd64
Mode:                service (values below are what the service detects)
Data dir:            C:\ProgramData\advanced-wg
Administrator/root:  yes
xray:                C:\Program Files\Advanced-WG\xray.exe  (Xray 26.11.9 ...)
WireGuard tools:     C:\Program Files\WireGuard\wireguard.exe, C:\Program Files\WireGuard\wg.exe
WireGuard control:   wgctrl
Running instances:   2
```

(illustrative output; a missing tool shows `NOT FOUND - <reason>` on its line, see [Troubleshooting](#14-troubleshooting)).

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
- `--data DIR` uses another data directory; `--lang` stores the language as the saved setting; `--no-start` registers the service without starting it.
- `--group NAME` (Linux/macOS only) grants a group access to the control socket.
- `daemon` is a deprecated alias of `service`.

### Upgrading and migrating old data

- **Upgrade:** use `advanced-wg upgrade NEW_BINARY` (see [Upgrading](#10-upgrading)): it replaces the binary and restarts the service while the WireGuard interfaces stay up. Running `install` again with the new binary also works - it updates the binary and the service definition in place and keeps the data directory - but it restarts the service the normal way, which takes the tunnels down for a few seconds; and it rewrites the service definition from its own flags, so repeat `--data`, `--group` and `--lang`. For the first upgrade from a version without the `upgrade` command, see [Upgrading from a version without the upgrade command](#upgrading-from-a-version-without-the-upgrade-command).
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

This chapter uses the **automatic VLESS + REALITY inbound** that every server gets by default (generated keys, no certificate, zero configuration). To use another protocol, a TLS certificate of your own or a CDN in front of the server, see [Tutorial D](#6-tutorial-d---the-server-inbound-library); the client side described here stays the same.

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

A client of a server that offers Xray uses an MTU of **at most 1280**, in direct mode as well (a lower server MTU is kept). This lets a client switch between direct and Xray without rebuilding its WireGuard interface. (The server's own `--mtu`, default 1420, applies to the server interface.)

### Xray without a security layer

Xray refuses plain VLESS (security `none`) to public addresses. `none` is therefore for a LAN or for testing only:

- `server create|set --xray-security none` succeeds but prints a warning.
- A client in Xray mode whose server uses `none` fails with an explicit error unless the server address is private: private, loopback, link-local and CGNAT (100.64.0.0/10) IPs, `localhost`, single-label names, and names ending in `.local`, `.lan`, `.internal`, `.home.arpa`, `.localdomain`, `.localhost`, `.intranet`, `.corp` or `.home`.
- The same rule applies to a [server inbound library](#plaintext-is-refused-towards-public-addresses) entry with VLESS or Trojan and security `none` (checked against the address the client actually dials, including a connect address). Shadowsocks 2022 and VMess encrypt by themselves and may use `none`.

---

## 5. Tutorial C - relay chains through nodes

When the direct path between two sites is poor, a client in Xray mode can route its TCP stream through relay nodes you control (a jump host in another region, a company egress gateway, ...).

### The order of steps on a client

A client can use one or several relay nodes from the node library as its chain. The usual order is:

1. **Create / join**: `client create --join URL` (TUI: `c`).
2. **Fetch**: the client authenticates and receives the server's WireGuard and Xray parameters (`--fetch`, or `client fetch NAME`; the TUI fetches right after saving, `f` fetches again).
3. **Edit the relay chain**: switch to Xray mode and pick the relay nodes, first hop first (`client set NAME --mode xray --chain hop1,hop2`; TUI: `e` on the client page, "Relay chain").
4. **Start**: `instance start NAME` (TUI: `s`).

The chain belongs to the client and is kept when the client fetches again; fetching only replaces what the server hands out. The chain can also be changed later while the client runs ([Live chain changes](#live-chain-changes)).

To remove the chain, run `client set NAME --chain ""`, or in the TUI press `e` and untick every relay node; a running client then switches to dialing the server directly without a restart. Deleting a node from the node library also removes it from every chain that uses it.

Once a chain is set, **fetching the config also goes through it** (a temporary xray is started for the fetch). If a relay node is down, the fetch fails even though the server is fine, and on the server you see no traffic at all. The error then names the chain, probes the first hop, and suggests `node test` and `client set NAME --chain ""`; see [Troubleshooting](#14-troubleshooting).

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

Supported protocols: vless, vmess, trojan, shadowsocks (`ss://`), socks, http (`https://` = an HTTP proxy over TLS). A link that asks to skip the certificate check (`allowInsecure=1`, `skip-cert-verify`) is imported with certificate verification on and a warning, because Xray removed allowInsecure; pin a self-signed certificate with `node set NODE --pin-cert-sha256 SHA256` instead. `node show` hides credentials; `node link` prints the full share link including them; `node test` measures the TCP connect latency (exit code 5 if the node is unreachable). The subscription is downloaded by the command-line process, not by the service.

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

## 6. Tutorial D - the server inbound library

By default every server with Xray enabled gets an **automatic VLESS + REALITY inbound**: the keys, short ID and user ID are generated, no certificate is needed, and nothing has to be configured. This stays the default, and existing servers keep working unchanged.

The **server inbound library** is for operators who need something else on the server side, for example:

- a TLS certificate of their own (VLESS or Trojan over TLS) instead of borrowing another site's handshake;
- a CDN or reverse proxy in front of the server (WebSocket, HTTPUpgrade or XHTTP over TLS), so that clients connect to the CDN's address and QoS on the direct path does not matter;
- a different protocol (Shadowsocks 2022, VMess) or transport (XHTTP, gRPC) to match an existing network policy or other tools.

The point is the same as for the automatic inbound: keep WireGuard working on paths where UDP is throttled or deprioritized, while every hop stays encrypted and the server only forwards to its own WireGuard port.

### Server inbounds and relay nodes are separate

| | Relay nodes | Server inbounds |
|---|---|---|
| Side | client (outbound hops of a client's chain) | server (the Xray inbound clients connect to) |
| Command line | `advanced-wg node` | `advanced-wg inbound` |
| TUI | "Relay nodes" (`x`) | "Server inbounds" (`i`) |
| network.yaml | `nodes:` | `inbounds:` |

They are stored separately and **cannot be converted**: there is no command, menu item or YAML field that turns one into the other. Relay nodes keep their meaning from [Tutorial C](#5-tutorial-c---relay-chains-through-nodes); a client can still route through relay nodes to a server that uses a library inbound.

### Copy, not reference

Picking a library entry for a server **copies** its parameters into the server (`server set s1 --inbound cdn-ws`, or the "Xray inbound" field of the server form). The server remembers the entry's name only as information ("copied from cdn-ws").

- Editing the entry later (`inbound set`) does not change servers that copied it. `inbound set` lists those servers (`copied_by` in JSON); copy it again to use the new parameters: `server set s1 --inbound cdn-ws`.
- Deleting the entry does not change servers either; they keep their copy.
- `server set s1 --inbound auto` returns the server to the automatic VLESS + REALITY inbound (its REALITY keys from before are kept).
- If the entry has a `port`, copying it also sets the server's Xray port, unless `--xray-port` is given in the same command. The usual port checks apply (no conflict with the service port or with other servers).

### Protocols, transports and security layers

| Protocol | Security layer (first = default) | Transports (first = default) | Needed on the server | Generated when empty |
|---|---|---|---|---|
| VLESS | `reality` | `tcp`, `xhttp`, `grpc` | nothing (target defaults to `www.microsoft.com:443`) | UUID, REALITY key pair, short ID, path / gRPC service name |
| VLESS | `tls` | `tcp`, `ws`, `httpupgrade`, `xhttp`, `grpc` | `cert_file`, `key_file` | UUID, path / service name |
| VLESS | `none` (LAN / testing only) | `tcp`, `ws`, `httpupgrade`, `xhttp`, `grpc` | - | UUID, path / service name |
| Trojan | `tls` | `tcp`, `ws`, `httpupgrade`, `xhttp`, `grpc` | `cert_file`, `key_file` | password, path / service name |
| Trojan | `none` (LAN / testing only) | `tcp`, `ws`, `httpupgrade`, `xhttp`, `grpc` | - | password, path / service name |
| VMess | `none` or `tls` | `tcp`, `ws`, `xhttp` | `tls`: `cert_file`, `key_file` | UUID, path |
| Shadowsocks 2022 | `none` (the protocol encrypts) | `tcp` | `method` (default `2022-blake3-aes-128-gcm`; also `2022-blake3-aes-256-gcm`, `2022-blake3-chacha20-poly1305`) | key (base64, 16 bytes for aes-128, 32 otherwise) |

Optional fields for every entry:

| Field | Meaning |
|---|---|
| `port` | Xray TCP port set on a server that copies the entry (empty = keep the server's port) |
| `path`, `host` | ws / httpupgrade / xhttp path (generated when empty) and HTTP Host header; for gRPC, `path` is the service name |
| `alpn` | `tls`: `h2` and/or `http/1.1` (`h3` is refused) |
| `pin_cert` | `tls`: clients pin the certificate's SHA-256 (for self-signed certificates; see below) |
| `reality_dest`, `reality_server_names`, `reality_private_key`, `reality_short_id` | `reality`: target `host:port`, server names (default: the target host), x25519 key (the public key is derived), short ID |
| `sni`, `fingerprint` | server name and uTLS fingerprint clients send (`tls`: default the Host header; `reality`: one of the server names, default the first; fingerprint default `chrome`) |
| `connect_address`, `connect_port` | the address and port clients dial instead of the server's address and Xray port (a CDN domain, a port mapping) |

### WireGuard UDP always travels over TCP

Every library inbound carries WireGuard's UDP inside a TCP stream, as the automatic inbound does:

- Only TCP-based transports are offered: raw TCP, WebSocket, HTTPUpgrade, XHTTP (HTTP/1.1 or HTTP/2) and gRPC. mKCP and QUIC are not offered, and `h3` is refused in the ALPN, so XHTTP never negotiates HTTP/3.
- VLESS, VMess and Trojan carry UDP inside their TCP stream.
- Shadowsocks 2022: the server inbound accepts **TCP only** (native Shadowsocks UDP is disabled). Clients carry UDP over TCP with Xray's mux (XUDP); TCP itself is not multiplexed.

All shapes were tested end to end with real xray (26.11.9): WireGuard UDP through VLESS + REALITY (XHTTP), VLESS + TLS (WebSocket), Trojan + TLS (TCP), VLESS + TLS (XHTTP) with a separate connect address, Shadowsocks 2022 (all three methods, also through a relay chain) and VMess (WebSocket).

### Step 1: add an entry

A VLESS + REALITY entry with the XHTTP transport (no certificate needed):

```sh
sudo advanced-wg inbound add reality-xhttp --protocol vless --network xhttp \
     --reality-dest www.example.com:443
```

Real output (keys are random):

```
Added server inbound reality-xhttp (id fb7867d31b9f).
ID:                    fb7867d31b9f
Name:                  reality-xhttp
Protocol:              vless
Port:                  (the server's Xray port)
Network:               xhttp
Path:                  /8bec91eaaf84
Security:              reality
REALITY target:        www.example.com:443
REALITY server names:  www.example.com
REALITY public key:    J6HtKTknzkOWWDXOZ30SLBIRuRJumxQWpUgaE2pVsBM
REALITY short ID:      e5ec438c318033a4
Credentials:           set (handed to clients when they fetch their config)
```

`inbound list` shows the library, `inbound show NAME` one entry; credentials and the REALITY private key are never printed.

### Step 2: copy it into a server

```sh
sudo advanced-wg server set s1 --inbound reality-xhttp
sudo advanced-wg server show s1      # "Xray: enabled, 8443/tcp, vless + xhttp + reality, ... (copied from: reality-xhttp)"
```

The server's xray is restarted with the new inbound (an inbound change is never applied live). The `freedom` redirect pinned to the local WireGuard port, the `finalRules` entry and the API section are the same as for the automatic inbound.

### Step 3: clients must fetch again

Clients do **not** notice that the server's Xray parameters changed. After every change of a server's inbound (copying an entry, `--inbound auto`, another Xray port, new REALITY keys, a new certificate with `pin_cert`), run on every client:

```sh
sudo advanced-wg client fetch c1     # TUI: f on the client page
```

`server set` prints a note when this is needed and the server has clients (in JSON: `warnings`); the TUI shows it on the server page. The client's relay chain is kept.

### Confirming changes from the server

When a client fetches again, the new config is compared with the saved one:

- **Invalid values are refused**, without a way to accept them: line breaks (which could smuggle a command such as `PostUp` into the `wg-quick` file), malformed keys, addresses outside the subnet, ports out of range. Nothing is changed.
- **Significant changes need your confirmation**: the server's public key, the addresses, the subnet, the ports, the preshared key and every Xray parameter. Until you confirm, nothing is saved and a running client keeps its current config.
- Only the MTU or keepalive changed: applied without asking.

In the TUI, `f` opens a page that names what changed: `v` shows the diff, `y` applies it and reconnects, `n` keeps the current config. On the command line:

```
$ sudo advanced-wg client fetch c1
warning: the server sent a config for c1 with significant changes: server's WireGuard port
note: if you did not expect this, check the server first: it may have been replaced or compromised
Apply the new config and reconnect? [y = yes / v = view the changes / N = no] v

@@ wg_port  (server's WireGuard port)
- 51820
+ 51999
```

In a script (no terminal, or `--json`) the changes are printed and the exit code is **8**; `client fetch NAME --yes` applies them. If the config changes once more between the review and the confirmation, it is not applied and has to be reviewed again. Keys and passwords are never shown, only that they changed. The first fetch has nothing to compare with: use a join URL with `fp=` so that you know it is your server.

**Clients older than 0.4** only understand VLESS over raw TCP. Upgrade them before switching their server to a library inbound with another protocol or transport; servers on the automatic inbound keep working with old clients.

### TLS certificates

For `tls`, the certificate (PEM, full chain) and private key are **files on the server**, given by path (`--cert-file`, `--key-file`). Advanced-WG does not obtain or renew certificates; use your usual tool (an ACME client, a CDN origin certificate, an internal CA).

- The service reads the files with its own rights (root / SYSTEM). `inbound add|set` warns when a file cannot be read yet; a server whose files are missing fails to start xray with a clear error (`instance status`, `logs`).
- xray reads the files when it starts. **After renewing a certificate, restart the instance**: `sudo advanced-wg instance restart s1` (for example from the renewal tool's deploy hook).
- Clients check the certificate against their system's trusted roots with the SNI (default: the Host header). For a **self-signed** certificate set `pin_cert` (`--pin-cert`): clients then pin the certificate's SHA-256 when they fetch their config, instead of checking the roots. With `pin_cert`, clients must fetch again after every certificate change. There is no "skip certificate check" option.

### Behind a CDN

With `ws`, `httpupgrade` or `xhttp` over TLS, a CDN or reverse proxy can sit in front of the server:

```
client xray --TLS (CDN certificate)--> cdn.example.com:443 (CDN) --TLS (origin certificate)--> server Xray :443
```

1. Create a DNS name (here `cdn.example.com`) served by the CDN, with the server as origin. Enable WebSocket support (or the mode your CDN needs for XHTTP).
2. Put a certificate for that name on the server and set the CDN to connect to the origin **with TLS** (often called "full" mode).
3. Use an Xray port the CDN forwards to (many CDNs forward only a fixed set of HTTPS ports, such as 443).
4. Add the entry with the CDN name as Host and as **connect address**, then copy it:

```sh
sudo advanced-wg inbound add cdn-ws --protocol vless --security tls --network ws \
     --cert-file /etc/ssl/example/fullchain.pem --key-file /etc/ssl/example/privkey.pem \
     --host cdn.example.com --connect-address cdn.example.com --port 443
sudo advanced-wg server set s1 --inbound cdn-ws
```

Clients then dial `cdn.example.com` (port: `--connect-port`, default the server's Xray port) instead of the server address, and send `cdn.example.com` as SNI and Host. Notes:

- Only the Xray stream goes through the CDN. Clients still fetch their config from the server's **service port** directly (or through their relay chain), so 7600/tcp must stay reachable.
- Do not use `pin_cert` behind a CDN: clients see the CDN's certificate, not the origin's.
- `connect_address` also works without a CDN, for example when the server is reachable under another name or through a port mapping (`--connect-port`).

### Shadowsocks 2022 and VMess

```sh
sudo advanced-wg inbound add ss2022 --protocol shadowsocks --method 2022-blake3-aes-256-gcm
sudo advanced-wg inbound add vmess-ws --protocol vmess --network ws
```

Both encrypt by themselves, so the security layer `none` is allowed for them (VMess can also use `tls`). The Shadowsocks key is generated with the length the method needs; changing the method of an entry in the TUI generates a new key.

### Plaintext is refused towards public addresses

VLESS and Trojan with security `none` send the stream unencrypted. As for the automatic inbound with `--xray-security none`, saving such an entry prints a warning, and a client refuses to use it unless the server address is private (LAN, loopback, CGNAT, `localhost`, `.lan`, ...; see [Xray without a security layer](#xray-without-a-security-layer)). Use `reality` or `tls` for anything reachable from the Internet.

### In the TUI

1. On the home screen, open **Server inbounds** (`i`). `n` adds an entry, `enter`/`e` edits, `v` shows the details (secrets shortened), `d` deletes.
2. The form only shows the fields of the chosen protocol, security layer and transport. Leave credentials, keys and paths empty to have them generated. Warnings (an unreadable certificate file, plaintext) are shown after saving.
3. Open a server and press `e`. With "Enable Xray" on, the field **Xray inbound** offers "Auto REALITY (default)" and every library entry; a server that already holds a copy also offers "keep current copy (... copied from NAME)", which is preselected. Choosing an entry copies it on save; the REALITY fields are only shown for Auto REALITY.
4. If the server has clients and their parameters changed, the server page shows the note that every client must fetch again; on each client page press `f`.

The server page shows the inbound ("Xray") and where it came from ("Xray inbound: copied from ..."); a client page shows the protocol and transport it received.

---

## 7. Tutorial E - declarative configuration with apply and export

`advanced-wg apply -f network.yaml` makes the configuration match a YAML file; `advanced-wg export` writes the current configuration in the same format. A commented example is in [examples/network.yaml](../examples/network.yaml).

### Walk-through of the example file

The example defines:

- `settings`: xray log level and language (paths left empty = auto-detect);
- `servers`: `edge-server` with all ports, the subnet, `autostart: true` and REALITY settings; the secrets are commented out, so a new server generates its own;
- `clients`: `laptop`, which joins with a `join` URL and `fetch: true`, and `office`, given with explicit fields, a `token_file`, `mode: xray` and a two-hop `chain: [hop-link, hop-socks]`;
- `nodes`: `hop-link` given as a share link and `hop-socks` given as fields;
- `inbounds`: three server inbound library entries (`reality-xhttp`, `cdn-ws` behind a CDN, `ss2022`); `edge-server` keeps the automatic REALITY inbound, and a commented `inbound: cdn-ws` shows how to copy one.

Usually one machine runs either a server or clients; the example shows both.

### Preview, apply, re-apply

```sh
advanced-wg apply -f network.yaml --dry-run
```

Real output for the example file on an empty data directory (with `office`'s token supplied through `token_env`; two warnings that the example certificate files of `cdn-ws` cannot be read are printed first):

```
Planned changes (dry run, nothing was changed):
  create node hop-link
  create node hop-socks
  create inbound reality-xhttp
  create inbound cdn-ws
  create inbound ss2022
  create server edge-server
  create client laptop
  create client office
  fetch client laptop
```

Then apply it for real. Applying the same file again prints `No changes.` (apply is idempotent). Commands that change running instances wait until they are applied, like the other commands ([Waiting for changes](#waiting-for-changes)).

### Semantics

- Servers, clients, nodes and server inbounds are **matched by name** (case-insensitive). An entry that does not exist yet is created.
- A field that is **absent is left unchanged** (or takes its default when the entry is created). Applying the same file again changes nothing (**idempotent**).
- Everything is applied in **one transaction**: if any entry is invalid, nothing is changed. The order is settings, nodes, inbounds, servers, clients, so a client's chain can name nodes and a server can copy an inbound defined in the same file.
- `--dry-run` only prints the planned changes (as text, or with `--json`). `--prune` also deletes instances, nodes and server inbounds that are not in the file (running instances are stopped first; servers keep their copies of deleted inbounds). Combine `--prune --dry-run` to see what would be deleted.
- Unknown fields are rejected with their line number, and only one YAML document per file is allowed.
- A client's `join` URL fills `server`, `api_port`, `token` and `fingerprint`; fields given explicitly win over it.
- A client's token can be inline (`token`), read from a file (`token_file`, relative to the YAML file) or from an environment variable (`token_env`); set only one. The command line resolves `token_file` / `token_env` before sending the file to the service.
- Relative file paths (`settings` paths, `cert_file` / `key_file` of server inbounds and of `xray.inbound_copy`) are relative to the YAML file, like `token_file`. (On the command line, relative paths such as `settings set --xray-path` or `inbound add --cert-file` are relative to the current directory; both are stored as absolute paths.)
- `export` writes every field of a node or server inbound that applies to its protocol, transport and security layer, also when it is empty or zero (e.g. `sni: ""`, a VMess `alter_id: 0`, `connect_port: 0` = the server's port, `pin_cert: false`), and a client's `chain` (`[]` = no relay chain); fields that do not apply are left out. Applying an export therefore restores these entries completely, also where values were changed since. Two exceptions on purpose: a client's empty `fingerprint` (writing it would drop a pin the client made since) and empty `settings` paths (an export moved to another machine must not reset that machine's own paths). Elsewhere an absent field is unchanged; write `field: ""` to clear one.
- A node is either a share link (`link`; the entry name overrides the link's name; explicit fields next to it override the link's values) or explicit fields. Nodes are referenced from client chains by name.
- A server's `xray.inbound: NAME` copies the library entry on every apply; `export` writes the server's copy inline as `xray.inbound_copy` (see [servers](#servers)).
- `-f -` reads the file from standard input.

### Secrets and moving a server to another machine

**Secrets** (tokens, private keys, the TLS certificate and key, the REALITY private key and short ID, the Xray UUID, server peers, node UUID and password, server inbound UUID, password, REALITY private key and short ID) are only written by `export --include-secrets`. When present in a file they are applied, and the public values (WireGuard public key, certificate fingerprint, REALITY public key) are derived from them; when absent the current values are kept (a new server generates its own).

This lets you **move a server to another machine with the same identity**:

```sh
# old machine
sudo advanced-wg export --include-secrets -o s1-full.yaml
# copy s1-full.yaml to the new machine over a secure channel, then:
sudo advanced-wg apply -f s1-full.yaml --dry-run
sudo advanced-wg apply -f s1-full.yaml
sudo advanced-wg instance start s1
```

Existing clients keep working with their pinned fingerprint and keys once the address (DNS name) points at the new machine (the export carries the credentials of a copied server inbound too; certificate files named by `cert_file` / `key_file` must be copied separately). Treat such an export like the private keys it contains, and delete it when you are done.

Plain `export` (without `--include-secrets`) is safe to keep in version control as documentation of the network.

---

## 8. Using the terminal UI

```sh
advanced-wg                 # open the TUI (connects to the service)
advanced-wg --lang zh       # UI language: en | zh (press L in the TUI to switch)
```

The header shows the mode: `[Service]`, `[Embedded - quitting stops all instances]` or `[Not connected]`.

### Start screen

If the service is not running, a start screen offers: start the installed service, install the service, embedded mode (instances run inside the TUI and stop when you quit), retry, quit. If the service is running but you lack permission, the screen explains how to fix it (elevated terminal, sudo, or `install --group`).

In embedded mode, quitting with running instances asks for confirmation first. The Service screen can install or start the service from embedded mode: running embedded instances are stopped first, then the service starts the instances marked auto-start.

### Screens

- **Home:** the list of instances, plus the entries **Relay nodes**, **Server inbounds**, **Service** and **Settings**.
- **Server:** status, ports, the Xray inbound and where it came from (automatic REALITY or "copied from" a library entry), the list of registered clients (select with `up/down`, remove with `x`), join info (`i`: token, fingerprint, join URL, ports to open), new token (`t`), log (`l`). The server form (`e`) has the field "Xray inbound" ([Tutorial D](#in-the-tui)).
- **Client:** status, server, mode, chain, fetched configuration (including the protocol and transport of the server's Xray inbound); connect/disconnect, fetch, switch direct/Xray (`m`).
- **Relay nodes:** the client-side node library; import links (multi-line text box, `ctrl+s` to import), subscription, manual add, edit, share link, latency test.
- **Server inbounds:** the server inbound library; add, edit, details (secrets shortened), delete. The form only shows the fields of the chosen protocol, security layer and transport.
- **Service:** whether the service is installed and running; install, start, stop, restart.
- **Settings:** language, xray path, wg-quick / wireguard.exe path, wg path, Xray log level. It also shows the detected data directory, xray path and version, and WireGuard tools ("found" or the error). In service mode these paths are checked and used by the service process.
- **Log viewer:** the instance log, following new lines.

### Typical workflow

1. **Server machine**: press `n` to create a server, save, press `s` to start it, then `i` for the join info (token, fingerprint, join URL, ports to open).
2. **Client machine**: press `c` to create a client, enter the server address (or paste the join URL), service port and token (fingerprint optional). It fetches its config on save.
3. **Relay chain (optional)**: add relay nodes under `x` (Relay nodes), then press `e` on the client page, set "Connection mode" to "Xray tunnel" and select one or more nodes as the "Relay chain" (selection order = hop order). Save.
4. **Connect**: press `s` on the client page. `m` switches between direct and Xray at any time.
5. **Other server inbounds (optional)**: on the server machine, add an entry under `i` (Server inbounds) and pick it in the server form's "Xray inbound" field; then press `f` on every client page to fetch again.

### Keys

| Screen | Keys |
|---|---|
| Start (service not running) | `up/down` select, `enter` run, `s` start installed service, `i` install, `e` embedded mode, `r` retry, `q` quit |
| Home | `up/down` (or `k/j`) select, `enter` open, `n` new server, `c` new client, `s` start/stop, `d` delete, `x` relay nodes, `i` server inbounds, `L` language, `q` quit; the entries Service and Settings open with `enter` |
| Server | `s` start/stop, `e` edit, `i` join info, `t` new token, `f` check forwarding (Linux), `up/down` select client, `x` remove client, `l` log, `esc` back |
| Client | `s` connect/disconnect, `f` fetch config, `m` direct/Xray, `e` edit, `l` log, `esc` back |
| Review changes (after `f`) | `v` view the changes, `y` apply and reconnect, `n`/`esc` keep the current config |
| Relay nodes | `a` import links, `u` subscription, `n` add, `enter`/`e` edit, `v` share link, `t` latency, `d` delete, `esc` back |
| Server inbounds | `n` add, `enter`/`e` edit, `v` details, `d` delete, `esc` back |
| Service | `i` install, `s` start, `t` stop, `r` restart, `esc` back |
| Log viewer | `up/down/pgup/pgdn` scroll, `g`/`G` top/bottom, `esc` back |
| Forms | `tab/up/down` field, `left/right/space` choose, `enter` next/submit, `ctrl+s` save, `esc` cancel |
| Confirmation | `y`/`enter` yes, `n`/`esc` no |

`ctrl+c` quits from any screen (with the embedded-mode confirmation). The UI uses plain ASCII for all decorations (no emoji or width-ambiguous symbols) so it renders consistently on legacy Windows consoles and CJK-locale terminals.

---

## 9. Operations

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

- At service start, leftover WireGuard interfaces of instances that are not running are brought down; then the instances marked auto-start are started. The only exception is the restart during `advanced-wg upgrade`: then the new service takes the interfaces over instead (see [Upgrading](#10-upgrading)).
- xray child processes die with the service: on Windows they are in a Job object with `KILL_ON_JOB_CLOSE`, on Linux they get `Pdeathsig` = SIGKILL. On macOS (and on every OS as a second line of defense) PID files in `<data dir>/run` are used to kill leftover processes after a crash; a process is only killed after its executable, start time and (except on Windows) command line have been verified.
- A crashed xray process is restarted automatically.
- The service manager restarts a crashed service: systemd `Restart=on-failure`, launchd `KeepAlive`, Windows recovery actions (5 s / 10 s / 30 s).

### Where files live

| Path (in the data directory) | Content |
|---|---|
| `state.json` | all configuration, including private keys (mode 0600) |
| `state.lock` | the cross-process file lock |
| `wg/<interface>.conf` | generated WireGuard configs (mode 0600) |
| `xray/` | generated xray configs (validated with `xray run -test` before use) |
| `run/` | PID files and the runtime lock (only one process runs instances); `upgrade.json` (the upgrade handoff marker, only while an upgrade runs) and `upgrade-result.json` (the result of the last upgrade) |
| `bin/` | optional: place for an xray binary (searched automatically) |
| `service.log` | Windows only: the service log |
| `upgrade.log` | the log of the upgrade helper (see [Checking the result](#checking-the-result)) |

All configuration files are generated and maintained by the program; do not edit them by hand (they are overwritten).

### Notes and limitations

- In service mode, instances run independently of the TUI and the command line; quitting the TUI stops nothing. In embedded mode, instances stop when the TUI quits.
- IP forwarding is not enabled on the server; for client-to-client traffic enable it yourself (Linux: `net.ipv4.ip_forward=1`). On Linux the service checks this (read-only) each time a server starts: IP forwarding that is off, and a firewall (ufw, iptables, Docker, nftables) that drops forwarded traffic between the clients on the server's interface. Problems appear as `warning:` lines in `advanced-wg logs NAME` and in the service log, in `advanced-wg info`, in `server show NAME` (row `Forwarding check:`) and on the TUI server page (`f` checks again). The typical case - ping works between clients, SSH does not - is in [Troubleshooting](#14-troubleshooting).
- IPv4 VPN subnets only.
- Configuration commands without a running service edit the data directory directly, which is only writable by root / Administrators; run them with the same rights.
- On macOS, `wg-quick` uses `utunN` interfaces; the real name of `awg0` is in `/var/run/wireguard/awg0.name`.

---

## 10. Upgrading

`advanced-wg upgrade NEW_BINARY` replaces the installed binary and restarts the service **without taking the tunnels down**: the WireGuard interfaces stay up, only the control plane and xray are restarted. It is meant for routine updates of machines you administer over SSH - including SSH sessions that run through the tunnel itself.

```sh
sudo chown root: ./advanced-wg-new && sudo chmod 755 ./advanced-wg-new   # Linux/macOS: the new file must belong to root
sudo advanced-wg upgrade ./advanced-wg-new --dry-run       # check the new binary and print the plan; changes nothing
sudo advanced-wg upgrade ./advanced-wg-new                 # print the plan, ask y/N, start the upgrade
sudo advanced-wg upgrade ./advanced-wg-new --yes --wait    # no question; wait for the result
sudo advanced-wg info                                      # version and "Last upgrade: ... succeeded"
```

On Windows, run `advanced-wg upgrade C:\Users\me\Downloads\advanced-wg.exe` in an elevated terminal.

### What happens during an upgrade

The upgrade runs in the service and in a helper process. The command line only sends the request (`POST /v1/upgrade` on the control endpoint) and returns as soon as the service has accepted it.

1. **Hand-over.** The command refuses the binary the service runs from (exit code 2), checks the original file ([Who may upgrade](#who-may-upgrade)), copies it - from the same open file - into a private directory of the service, `<data dir>/run/incoming-<12 hex digits>/`, and sends that path: the service may not see the original (systemd's `PrivateTmp` hides `/tmp`; macOS privacy protection hides folders such as `~/Downloads` from daemons). The copy is deleted right after the request; leftovers are removed at the next service start.
2. **Check.** The service checks the directory of the installed binary, copies the file next to the installed binary (`.advanced-wg.upgrade-<12 hex digits>`, plus `.exe` on Windows; on the same file system) and runs `<copy> version --json` directly, never through a shell. The version must parse, the OS and architecture must be the same as the running ones, the binary must support the upgrade handoff (`"handoff": 1` in its `version --json`), and it must be newer than the running version (same version or downgrade: `--force`).
3. **Replace.** The checked copy replaces the installed binary atomically; the previous binary is kept as `<binary>.old` (see [Platform details](#platform-details)).
4. **Handoff marker.** The service writes `<data dir>/run/upgrade.json`: old and new version, the backup path, the identity of the service process (a random boot ID, which unlike a PID is never reused) and the running instances, complete with the hash of each interface's WireGuard configuration, its generation and whether it was in sync. Because the marker is complete at this point, the takeover stays seamless even if the old service is killed instead of stopping cleanly.
5. **Helper.** The service starts `advanced-wg upgrade-helper` (a hidden command of the **new** binary) detached from itself, so that the helper survives the service stop. The helper restarts the service through the service manager. If someone else stops or restarts the service before the helper does, the helper does nothing (see [Health check and automatic rollback](#health-check-and-automatic-rollback)).
6. **The old service stops its control plane only.** Because the marker names this process, it stops the control endpoint, the config services of servers and xray, but leaves the WireGuard interfaces up. An instance whose last change had already failed to apply (out of sync) is stopped completely instead; the new service starts it again the normal way. Without such a marker - any normal stop - the service behaves exactly as before: the interfaces go down.
7. **The new service takes over.** A marker written less than 2 minutes ago tells the new service not to clean up the listed interfaces (leftover xray processes are killed as usual). For every listed instance whose interface is still up and whose WireGuard configuration still has the recorded hash, WireGuard is not touched: only xray (reusing the config file that was already tested) and the config service are started, before the control endpoint opens, so the tunnels come back first. An instance whose configuration changed, whose interface has gone, or that was out of sync, is started the normal way (interface rebuilt). Then the auto-start instances are started as usual.
8. **Health check.** The helper checks the new service ([Health check and automatic rollback](#health-check-and-automatic-rollback)), records the result in `<data dir>/run/upgrade-result.json` and removes the marker.

### What is interrupted, and for how long

| What | During an upgrade |
|---|---|
| WireGuard interfaces, peers and addresses | stay up; not rebuilt when their configuration is unchanged |
| Direct WireGuard tunnels (UDP) | not interrupted |
| Tunnels carried by xray (client in Xray mode, relay chains, a server's Xray inbound) | pause while xray restarts: usually well under a second (about 100 ms in the automated handoff test with real xray, which runs both services in one process; a real restart adds starting the new process and the service manager's own delay). TCP connections through the tunnel, such as SSH, retransmit and continue. When a server is upgraded, its Xray-mode clients reconnect with the next packet WireGuard sends |
| Config service of a server (service port, default 7600/tcp) | unavailable while the service restarts; a `client fetch` at that moment fails and can simply be repeated |
| Control endpoint (TUI, command line) | unavailable while the service restarts; runtime commands (`instance status`, `logs`, ...) fail with exit code 6 meanwhile - run them again (configuration commands save to `state.json` directly, as when the service is not running) |
| An instance whose WireGuard configuration changed, or whose last change had failed to apply | rebuilt, which interrupts it like `instance restart` (a few seconds) |

### Platform details

| | Linux (systemd) | macOS (launchd) | Windows |
|---|---|---|---|
| Replacing the binary | copy next to it and fsync; keep the old file as `advanced-wg.old` (hard link, or a copy); `rename` the copy over `/usr/local/bin/advanced-wg`; sync the directory | same as Linux | a running `.exe` cannot be overwritten, but it can be renamed: `advanced-wg.exe` -> `advanced-wg.exe.old` (`.old.1` to `.old.9` if older backups are still locked), then the checked copy -> `advanced-wg.exe` |
| Starting the helper | `systemd-run --unit advanced-wg-upgrade-<unix seconds> --collect --quiet ...`: its own transient unit, outside the service's cgroup (`KillMode=control-group` would otherwise end it together with the old service) | in a new session (`setsid`), so that launchd's process-group kill of the stopping job does not reach it | detached: no console, a new process group, outside the service's job object where Windows allows it; never in the kill-on-close job object of the xray processes. If the service itself runs in a job object that kills its processes when it closes and allows no breakaway, the upgrade is refused (exit code 2) |
| Restarting the service | `systemctl restart advanced-wg` | `launchctl kill 15 system/com.alanwine.advanced-wg` (SIGTERM, so the old service can stop for the upgrade), wait up to 30 s until the process has changed (launchd's `KeepAlive` restarts it), then `launchctl kickstart system/com.alanwine.advanced-wg` | stop the service `advanced-wg` through the Service Control Manager, wait until it has stopped, start it |
| WireGuard during the handoff | kernel interfaces stay up | `wg-quick` and the `wireguard-go` it starts run in their own process group, so they outlive the service process | the tunnel services `WireGuardTunnel$<interface>` (registered by `wireguard.exe`) are neither stopped nor uninstalled |
| Backup after a successful upgrade | `advanced-wg.old` is kept (one generation) for a manual rollback | `advanced-wg.old` is kept | `advanced-wg.exe.old` is deleted by the helper (if it is still locked: at the next service start) |

The service accepts an upgrade only if it is the process the service manager runs (checked with `systemctl show -p MainPID`, `launchctl print`, or the process ID the Service Control Manager reports): a service started by hand in the foreground (`advanced-wg service`) refuses, because the helper could not restart it. On Linux, `systemd-run` must be available; on Linux without systemd, stop the service with your init system and replace the file in [offline mode](#when-the-service-is-not-running).

### The upgrade command

```
advanced-wg upgrade NEW_BINARY [--dry-run] [--yes|-y] [--force] [--wait] [--json]
```

| Flag | Meaning |
|---|---|
| `--dry-run` | check NEW_BINARY and print the plan; nothing is changed. With the service running, the same caller, service-manager, file and directory checks as for a real upgrade apply (steps 1-2 above; the copy next to the binary is deleted again); in offline mode a copy in a temporary directory is run as the current user. Not together with `--wait` |
| `--yes`, `-y` | do not ask. Without it, on a terminal the command prints the plan and asks `Proceed? [y/N]`. When standard input is not a terminal (scripts, `ssh host 'cmd'`), or with `--json`, `--yes` is **required** (except for `--dry-run`); without it the command stops with exit code 2 |
| `--force` | allow the same version or a downgrade |
| `--wait` | after the service has accepted the upgrade, wait until the helper recorded the result (up to 3 minutes, polling every second and reconnecting while the service restarts), and print it |
| `--json` | print the plan as JSON; with `--wait`: `{"plan": ..., "result": ...}` ([JSON output](#json-output)) |

`upgrade` is the only command that may ask a question. The plan lists the steps for this machine. Abbreviated example for Linux (illustrative versions and paths):

```
== Upgrade plan (linux) ==
Installed binary:    /usr/local/bin/advanced-wg  (0.4.0)
New binary:          /home/admin/advanced-wg-0.5.0  (0.5.0, linux/amd64)
Backup:              /usr/local/bin/advanced-wg.old
Running instances:   hq (awg0), branch (awg1)

Steps:
   1. Check the new binary: copy it to /usr/local/bin/.advanced-wg.upgrade-XXXXXXXXXXXX and run `version --json` (version, linux/amd64, handoff support)
   ...
   5. Start the helper in its own transient systemd unit (outside the service's cgroup): $ systemd-run --unit advanced-wg-upgrade-1767225600 ...
   6. Helper: $ systemctl restart advanced-wg
   7. Old service: stops the control endpoint, the config services and xray; the WireGuard interfaces awg0, awg1 stay up
   8. New service: takes awg0, awg1 over (unchanged configuration: not rebuilt; changed: rebuilt) and starts xray again right away
   9. Helper: health check within 30s: the control endpoint answers, version 0.5.0, every instance that was running is running and in sync
  10. On failure: restore /usr/local/bin/advanced-wg.old, restart once more (never a second rollback); the reason goes to /var/lib/advanced-wg/run/upgrade-result.json and the service log
  11. On success: remove the marker; /usr/local/bin/advanced-wg.old is kept for a manual rollback

Notes:
  - Kernel WireGuard interfaces stay up. A userspace wireguard-go (no kernel module) runs in the service's cgroup and stops with it: such an interface is rebuilt.
  ...
  - If the service is stopped or restarted by someone else before the helper restarts it, the helper does nothing (the new binary runs from the next start, unchecked); stopping it during the health check counts as a failure and is rolled back.
```

Once the upgrade is accepted, the command says so (`Accepted: the service is restarting now ...`) and returns; with `--wait` it then prints `upgrade <old> -> <new> succeeded` or the reason it failed.

Exit codes of `upgrade`:

| Code | When |
|---|---|
| 0 | the upgrade was accepted (without `--wait`) or succeeded (with `--wait`); `--dry-run`: the check passed; offline mode: the file was replaced |
| 1 | with `--wait`: the upgrade failed, was rolled back, or no result arrived within 3 minutes; the question was answered with "no" (`cancelled`); the running service is too old to know the upgrade - the message lists the steps ([first upgrade](#upgrading-from-a-version-without-the-upgrade-command)); the helper could not be started; offline mode: the service is installed, but the binary it runs cannot be determined; other errors |
| 2 | NEW_BINARY is missing or not a regular file; it is the binary the service runs from (offline mode: the binary that would be replaced); it is not an advanced-wg binary that runs on this system (`version --json` fails); it is for another OS or architecture; same version or older without `--force`; it does not support the upgrade handoff (service mode only); `--yes` is missing (no terminal, or `--json`); `--wait` with `--dry-run`; the service is not run by its service manager, `systemd-run` is missing, or (Windows) the service's job object would end the helper |
| 7 | the caller is not root / an elevated Administrator / SYSTEM, also for `--dry-run` ([Who may upgrade](#who-may-upgrade)); Linux/macOS: the new file or the directory of the binary that is replaced can be written by other users; offline mode: no permission to write the directory of the binary |
| 8 | another upgrade is still in progress: its marker is less than 10 minutes old (a marker older than 2 minutes that no new service has taken over is removed when the service starts) |

The hidden `upgrade-helper` exits with 3 when no upgrade is in progress. Exit code 6 does not occur: without a running service, `upgrade` switches to offline mode.

#### When the service is not running

If the service is not running (stopped, or not installed), `upgrade` replaces the file itself (offline mode): the same checks of the new file and of the binary's directory, `version --json`, platform and version (handoff support is not required here), the same replacement keeping `.old`, but no marker, no helper and no restart. `--dry-run` runs a copy in a temporary directory as the current user.

The binary that offline mode replaces is the **installed service binary**, as registered with the service manager (the `ExecStart` of the systemd unit, the program in the launchd plist, the binary path of the Windows service) - whichever `advanced-wg` you run the command with, including the new file itself:

```sh
sudo ./advanced-wg-new upgrade ./advanced-wg-new --yes     # service stopped: replaces the installed binary
```

Only when the service is not installed does it replace the program you run. If the service is installed but its binary cannot be determined, the command stops (exit code 1): replace that binary by hand. The version that is replaced is read from the installed binary (`version --json`); if that is not possible it shows as `unknown`, and any version of the new file is accepted. Afterwards start the service: `advanced-wg service start`. On Windows the `.old` file is deleted at the next service start (if it is not in use); on Linux/macOS it is kept.

### Who may upgrade

- `upgrade` makes the service run the new file as root / LocalSystem. Only **root** (Linux/macOS) or an **elevated Administrator or SYSTEM** (Windows) may request it - also for `--dry-run`, and **also when** `install --group NAME` lets a group use the control endpoint. The service checks the identity of the caller on the connection itself (Linux `SO_PEERCRED`, macOS `LOCAL_PEERCRED`, Windows the token of the named-pipe client's process); members of the group get exit code 7. If the identity cannot be determined, the request is refused.
- Linux/macOS, the new file: the command checks the **original** file - on the opened file, and the copy it hands over is made from that same open file - also in offline mode. It must be owned by root (when you run the command without root and the service is not running: by root or by you) and must not be writable by group or others. Fix it with `sudo chown root: FILE` and `sudo chmod go-w FILE` (exit code 7 otherwise). A file you downloaded as a normal user therefore has to be given to root first.
- Linux/macOS, the directory of the binary that is replaced: it must be owned by root (or by the user running the command) and must not be writable by group or others (a world-writable sticky directory is refused as well) - otherwise another user could swap the binary between the check and the final rename. Refused with exit code 7; for example a Homebrew-owned `/usr/local/bin` on an Intel Mac. Then replace the binary by hand (`service stop`, copy, `service start`).
- The binary the service runs from cannot be given as the new file (exit code 2).
- Windows: only the caller is checked, no file or directory checks; `%ProgramFiles%` and the data directory (where the hand-over copy lies) are writable only by Administrators and SYSTEM.

### Health check and automatic rollback

After restarting the service, the helper checks it for up to **30 seconds**:

- the control endpoint answers;
- the service reports the new version, from a new process (a different boot ID, shown as `boot_id` by `info --json`);
- every instance that was running **and in sync** before the upgrade is running and in sync again (`in_sync`).

Only warnings (shown with the result), never a rollback: an instance that was running but whose last change had already failed to apply before the upgrade (it is started again the normal way and may fail for the same reason), and an auto-start instance that was not running before the upgrade either.

**Someone else stops the service.** If an administrator stops or restarts the service after the upgrade was accepted but **before** the helper restarts it, the helper does nothing - no restart, no check, no rollback. The new binary is already installed and runs from the next start, unchecked; the result reads `upgrade <old> -> <new> failed: the service was stopped or restarted by someone else before the upgrade restart: ...`. Stopping the service **during** the 30-second health check counts as a failure: it is rolled back and restarted. The plan states both rules in its notes.

If the check fails, the helper rolls back **once**: it marks the handoff as `rolling_back`, restores `<binary>.old` over the installed binary (Windows: the failed binary is renamed to `advanced-wg.exe.failed-<time>` and deleted when possible, at the latest at a service start), restarts the service - the restored version takes the interfaces over in the same way - and checks the restored version. It never rolls back a second time. The result then reads `upgrade <old> -> <new> failed and was rolled back: <reason>`, and the restored service writes the reason to the service log. If restoring or restarting the old version fails too, the result adds `rollback problem: ...` (the service logs it as well): restore by hand ([Manual rollback](#manual-rollback)) and read the logs.

Typical reasons: `the control endpoint does not answer: ...` (the new version does not start; see the service log), `the service runs version X, expected Y`, `the service was not restarted (still the same process)`, `instances not healthy: c1: not in sync (<last error>)`. Typical warnings: `instance c1: ... (its last change had already failed to apply before the upgrade)`, `auto-start instance c2: not running (it was not running before the upgrade either)`.

### Manual rollback

- **Linux / macOS:** the previous binary is kept as `/usr/local/bin/advanced-wg.old`. Upgrade back to it: `sudo advanced-wg upgrade /usr/local/bin/advanced-wg.old --force`. This is seamless as long as that version supports the upgrade handoff; afterwards `.old` holds the newer version. If it does not (`... does not support the seamless upgrade handoff`), replace it in offline mode: `sudo advanced-wg service stop`, `sudo advanced-wg upgrade /usr/local/bin/advanced-wg.old --force --yes`, `sudo advanced-wg service start` - the tunnels go down while the service is stopped.
- **Windows:** `advanced-wg.exe.old` is deleted after a successful upgrade. Keep the previous release's file yourself and upgrade back to it: `advanced-wg upgrade C:\path\to\previous\advanced-wg.exe --force`.

### Checking the result

- `advanced-wg info` and `advanced-wg service status` show the running version and a row `Last upgrade:`, for example `upgrade 0.4.0 -> 0.5.0 succeeded (2026-12-20 10:15:02)` or `upgrade ... failed and was rolled back: <reason>`. With `--json`: the field `last_upgrade`; `info --json` also shows the service's `boot_id` and the binary it runs from, `exe` ([JSON output](#json-output)).
- `<data dir>/upgrade.log` is the helper's own log (restart, health check, rollback); if it is larger than 1 MiB when a helper starts, it is started anew. On Linux the same lines are in the journal of the helper's transient unit: `journalctl -u 'advanced-wg-upgrade-*'`.
- The service log ([Logs](#logs)): the old service writes `upgrade <old> -> <new> accepted ...` and `stopped for the upgrade (WireGuard interfaces left up)`; the new one `upgrade handoff from version ...`, `upgrade handoff: kept WireGuard interface awg0 up`, `upgrade handoff: running again: ...` and, when the helper has finished, `upgrade <old> -> <new> succeeded` (or the reason of the rollback). The instance log (`advanced-wg logs NAME`) says whether the interface was taken over unchanged or rebuilt.
- `<data dir>/run/upgrade-result.json` holds the last result; `<data dir>/run/upgrade.json` exists only while an upgrade is in progress.

### Upgrading over SSH through the tunnel

A common case: you reach a machine over SSH through its own Advanced-WG tunnel (for example `ssh admin@10.66.0.1` from a client).

- **The session survives.** The interface and its addresses stay. A direct WireGuard tunnel does not pause at all; a tunnel through xray pauses briefly while xray restarts. SSH runs over TCP, retransmits and continues; at most, output stalls for a moment.
- **tmux or screen is not required.** The command returns as soon as the service has accepted the upgrade; the rest runs in the service and in the detached helper. If the SSH session drops anyway, the upgrade continues. (They do no harm either.)
- **Seeing the result:** add `--wait` to see it in the same session, or log in again after about 30 seconds and run `advanced-wg info`.
- **The first time on a machine, keep a second way in** that does not depend on the tunnel - the provider's console, out-of-band access, or SSH to the public address - in case the tunnel is interrupted for longer: when an interface is rebuilt ([Limitations](#limitations)), or during a rollback (up to 30 s of health check, then a second restart). Run `--dry-run` first: the plan lists the instances that are handed over.
- **Verifying that the session survived:** before the upgrade, open a second SSH session through the tunnel and run a timestamp loop in it: `while true; do date +%T.%N; sleep 0.2; done`. Run the upgrade with `--wait` in the first session. Afterwards the loop is still printing in the same session, and the largest gap between two lines is the interruption. Alternatively run `ping -i 0.2 <VPN address>` from the other end (Windows: `ping -t <VPN address>`) and count lost replies.

### Upgrading from a version without the upgrade command

The seamless path needs the upgrade route in the **running service**. A service whose binary does not have it - `advanced-wg version --json` of the installed binary prints no `"handoff"` field, or the installed `advanced-wg upgrade` answers `unknown command "upgrade"` - must be upgraded once with the service stopped, which takes the tunnels down between the first and the last step. Run the **new** binary (as root; on Windows in an elevated terminal):

```sh
sudo ./advanced-wg-new service stop
sudo ./advanced-wg-new upgrade ./advanced-wg-new --yes    # offline mode: replaces the installed service binary
sudo ./advanced-wg-new service start
```

If you try `sudo ./advanced-wg-new upgrade ./advanced-wg-new` while the old service runs, it stops with `the running service is too old for a seamless upgrade (it has no upgrade route) ...` (exit code 1) and prints exactly these three steps with the path of the program you ran.

Stopping the old service stops all instances and brings their interfaces down; after `service start` only **auto-start** instances run again - start the others with `advanced-wg instance start NAME`. If you are connected through the tunnel, have a second way in. From then on, `advanced-wg upgrade` works seamlessly.

Alternative: `sudo ./advanced-wg-new install` also copies the new binary to the standard location and restarts the service (Windows: stops it, replaces the file, starts it), but it rewrites the service definition from its own flags: repeat the options of the first install (`--data`, `--group`, `--lang`), or they are reset to the defaults.

### Limitations

- **Linux with the userspace `wireguard-go`.** Without the kernel module, `wg-quick` falls back to `wireguard-go`, which runs in the service's cgroup and ends with the old service (`KillMode=control-group`). The interface disappears and the new service rebuilds it: an interruption like `instance restart`. Linux kernels from 5.6 on include WireGuard.
- **macOS is not yet verified on real hardware.** That `wireguard-go` (in its own process group) and the helper (in its own session) survive the restart (`launchctl kill 15`, then `launchctl kickstart`) follows from the design but has not been tested. If `wireguard-go` does end, the new service rebuilds the interface (a short interruption).
- **Binary directory writable by other users** (for example a Homebrew-owned `/usr/local/bin` on Intel Macs): `upgrade` refuses with exit code 7, also in offline mode; replace the binary by hand.
- **A changed WireGuard configuration means a rebuild.** The takeover compares a hash of the rendered WireGuard configuration of each interface. If a new version renders it differently, or the saved configuration differs from what the interface runs, that instance is rebuilt (the instance log says `the configuration of awg0 changed (or was not recorded); rebuilding the interface`).
- **An instance whose last change had failed to apply** (`instance status` shows an error, not in sync) is stopped completely by the old service and started again the normal way by the new one (interface rebuilt). If it does not come back in sync, that is only a warning, not a reason to roll back.
- **One upgrade at a time.** A new request is refused (exit code 8) while an earlier upgrade has not finished. A marker left by a helper that ended or crashed is removed at the next service start once it is older than 2 minutes (10 minutes if a new service had already taken over), and blocks new upgrades for at most 10 minutes.
- **Verification.** The upgrade is covered by automated tests (fake WireGuard backend, real xray), but the service-manager steps (systemd-run and systemctl, launchctl, the Service Control Manager), the caller checks on Linux/macOS, real WireGuard interfaces and the real interruption including process start have not yet been verified on real machines. Please report results ([verification checklist](#15-verifying-a-new-installation)).

---

## 11. Command-line reference

```
advanced-wg [global flags]                      open the TUI
advanced-wg [global flags] <command> [args]     run a command (never prompts; except
                                                upgrade and client fetch on a terminal
                                                without --yes)
advanced-wg help [command]  |  advanced-wg <command> --help
```

Commands never ask questions, so they are safe in scripts (two exceptions, both only on a terminal and without `--yes`: `upgrade` shows its plan and asks before it starts, and `client fetch` asks when the server sent [significant changes](#confirming-changes-from-the-server)). Destructive operations need `--yes`. Instances, nodes and server inbounds can be given **by name or by ID**; if a name matches more than one entry, use the ID (shown by `instance list` / `node list` / `inbound list`). `--if-not-exists` on `server|client create` makes scripts re-runnable: if the entry exists, it is printed and the exit code is 0.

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
advanced-wg server show NAME [--json]            token, fingerprint, ports, firewall ports, join URL template,
                                                 forwarding check (running server, Linux)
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
| `--iface NAME` | WireGuard interface (`""` = the first free `awgN`) | first free `awgN` |
| `--api-port P` | TCP port of the config service | 7600 |
| `--wg-port P` | WireGuard UDP port | 51820 |
| `--subnet CIDR` | VPN subnet (the server is `.1`) | 10.66.0.0/24 |
| `--mtu N` | MTU (`0` = 1420) | 1420 |
| `--xray` / `--no-xray` | enable or disable the Xray inbound | enabled |
| `--xray-port P` | Xray TCP port | 8443 |
| `--inbound NAME\|ID\|auto` | copy a [server inbound library](#inbound) entry into the server, or `auto` for the automatic VLESS + REALITY inbound; a port in the entry sets the Xray port unless `--xray-port` is given | auto |
| `--xray-security S` | automatic inbound: `reality` or `none` (LAN / testing only) | reality |
| `--reality-dest HOST:PORT` | automatic inbound: REALITY target (a real TLS 1.3 site) | www.microsoft.com:443 |
| `--reality-sni NAME` | automatic inbound: REALITY server name | www.microsoft.com |
| `--autostart[=false]` | start with the service | false |
| `--if-not-exists` | (`create`) if the server exists, print it and exit 0 | |

### client

```
advanced-wg client create --name NAME (--join URL | --server HOST [--api-port P]
      (--token-file FILE|- | env ADVANCED_WG_TOKEN) [--fingerprint SHA256])
      [--mode direct|xray] [--local-port P] [--chain n1,n2] [--autostart]
      [--fetch] [--if-not-exists] [--json]
advanced-wg client set NAME [options] [--no-wait] [--json]
advanced-wg client fetch NAME [--yes] [--no-wait] [--json]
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
| `--iface NAME` | WireGuard interface (`""` = the first free `awgN`) |
| `--autostart[=false]` | start with the service |
| `--fetch` | (`create`) fetch the config from the server right away |
| `--yes` | (`fetch`) apply [significant changes](#confirming-changes-from-the-server) without asking |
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

Fields (same as the TUI node form): `--name`, `--protocol` (vless | vmess | trojan | shadowsocks | socks | http), `--address`, `--port`, `--uuid`, `--password`, `--username`, `--method`, `--alter-id`, `--flow`, `--network` (tcp | ws | grpc | httpupgrade | xhttp), `--header-type` (none | http; tcp HTTP header obfuscation with `--host` and `--path`), `--security` (none | tls | reality), `--sni`, `--alpn`, `--fingerprint`, `--public-key`, `--short-id`, `--spider-x`, `--path`, `--host`, `--pin-cert-sha256` (TLS: SHA-256 of the server certificate, colons allowed; pins a self-signed certificate). `--name ""` sets the name to the address. `--allow-insecure` is refused (Xray removed allowInsecure; use `--pin-cert-sha256`); `--allow-insecure=false` only clears it on a node saved by an older version. `node link` fails (exit code 2) when the link format cannot carry the node's settings (e.g. TLS on a SOCKS node): use `export` for such nodes. Changing a node updates every running client that uses it. Nodes are relay hops only; server inbounds have their own command group (below) and cannot be converted to or from nodes.

### inbound

```
advanced-wg inbound add|create [NAME] --protocol P [fields] [--json]
advanced-wg inbound set|update INBOUND [fields] [--json]
advanced-wg inbound list|ls [--json]
advanced-wg inbound show|info INBOUND [--json]   (credentials and the REALITY private key are not shown)
advanced-wg inbound delete|rm INBOUND --yes [--json]
advanced-wg server create|set NAME --inbound INBOUND|auto
```

The server inbound library ([Tutorial D](#6-tutorial-d---the-server-inbound-library)). `INBOUND` is a name or an ID. A server copies an entry: `inbound set` and `inbound delete` do not change servers that copied it (`inbound set` lists them). Exit codes: 2 for invalid fields or combinations, 3 if the entry does not exist, 8 for a duplicate name.

| Field | Meaning |
|---|---|
| `--name NAME` | entry name (unique, case-insensitive; `auto` is reserved) |
| `--protocol P` | `vless`, `vmess`, `trojan` or `shadowsocks` |
| `--port P` | Xray TCP port set on a server that copies the entry (`0` or absent: keep the server's `--xray-port`) |
| `--uuid ID` | vless / vmess user ID (generated if absent or empty) |
| `--password PW` | trojan password, or the Shadowsocks 2022 key in base64 (generated if absent or empty) |
| `--method M` | `2022-blake3-aes-128-gcm`, `2022-blake3-aes-256-gcm` or `2022-blake3-chacha20-poly1305` |
| `--network N` | `tcp`, `ws`, `httpupgrade`, `xhttp` or `grpc` (allowed values depend on protocol and security) |
| `--path P` | ws / httpupgrade / xhttp path, or the gRPC service name (generated if absent or empty) |
| `--host H` | HTTP Host header (ws / httpupgrade / xhttp) |
| `--security S` | `none`, `tls` or `reality` |
| `--cert-file F`, `--key-file F` | `tls`: PEM certificate and private key files on the server |
| `--alpn LIST` | `tls`: `h2` and/or `http/1.1` (`h3` is refused) |
| `--pin-cert[=false]` | `tls`: clients pin the certificate's SHA-256 (self-signed certificates) |
| `--reality-dest HOST:PORT` | `reality`: target (default `www.microsoft.com:443`) |
| `--reality-server-names LIST` | `reality`: comma-separated server names (default: the target host) |
| `--reality-private-key K` | `reality`: x25519 private key (generated if absent or empty; the public key is derived) |
| `--reality-short-id HEX` | `reality`: short ID (generated if absent or empty) |
| `--connect-address HOST` | address clients dial instead of the server address (for example a CDN domain) |
| `--connect-port P` | port clients dial (default: the server's Xray port) |
| `--sni NAME` | server name clients send (`tls`: default the Host header; `reality`: one of the server names) |
| `--fingerprint F` | uTLS fingerprint clients present (default `chrome`) |

Real output of `inbound list`:

```
NAME           PROTOCOL     NETWORK  SECURITY  PORT  CONNECT ADDRESS  ID
cdn-ws         vless        ws       tls       443   cdn.example.com  917aa1ef88de
ss2022         shadowsocks  tcp      none      -     -                71f2240c41c3
reality-xhttp  vless        xhttp    reality   -     -                fb7867d31b9f
```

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

An empty path (`""`) in `settings set` means auto-detect. On Windows, `--wg-quick-path` is the path of `wireguard.exe`. While the service runs, only root or an elevated Administrator can change the three paths (also through `apply`), because the service runs these programs with full rights.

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

### upgrade

```
advanced-wg upgrade NEW_BINARY [--dry-run] [--yes|-y] [--force] [--wait] [--json]
                                                 (root / elevated Administrator only)
```

Replaces the installed binary and restarts the service with a handoff: WireGuard interfaces stay up, xray restarts. `--dry-run` checks and prints the plan; `--yes` is required without a terminal and with `--json` (except for `--dry-run`); `--force` allows the same version or a downgrade; `--wait` waits for the result (exit code 1 if it failed or was rolled back). When the service is not running, the installed service binary is replaced (the program you run, if the service is not installed), without a restart; NEW_BINARY may be the program you run. On Linux/macOS the new file must belong to root and not be writable by group/others, and the directory of the replaced binary must not be writable by other users. The result appears in `info` and `service status` (`Last upgrade`). Details, platform behaviour, exit codes and rollback: [Upgrading](#10-upgrading). `upgrade-helper` is a hidden command the service starts during an upgrade; do not run it yourself.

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
| 8 | conflict (duplicate name, port or interface; also: `client fetch` got significant changes that were not confirmed) |

### JSON output

Query and mutation commands accept `--json`. The shapes below are **stable**: fields may be added, but existing fields keep their names and meaning. Times are RFC 3339; fields marked "omitted if empty" are left out when they have their zero value. The output never contains WireGuard private keys, preshared keys, TLS private keys, REALITY private keys or client access tokens (only `server show` prints the server's own access token, which clients need to join). Server inbound credentials (UUID, password, Shadowsocks key, REALITY private key) are never shown either. Errors are not JSON: they go to stderr as `error: <message>` and are reported through the exit code.

```
Status      {"running": bool, "busy": bool, "since": time (omitted if empty),
             "has_xray": bool, "xray_running": bool,
             "desired_generation": int, "applied_generation": int, "in_sync": bool,
             "apply_method": "start"|"hot"|"restart"|"none" (omitted if empty),
             "last_error": string (omitted if empty), "applied_at": time (omitted if empty)}

Instance    {"id", "name", "kind": "server"|"client", "interface", "auto_start": bool,
             "status": Status, "server": Server (show only), "client": Client (show only),
             "forwarding_check": ForwardCheck (server show of a running server on Linux only,
                                 else omitted)}
            (instance list = [Instance]; instance status NAME = Instance, without NAME = [Instance])

ForwardCheck  (read-only check of a running server on Linux: IP forwarding off, or ufw /
              iptables / Docker / nftables dropping traffic between its clients; run by the
              service when the server starts, again on request when older than a minute)
            {"instance_id", "name", "interface", "checked_at": time,
             "findings": [{"kind": "forwarding_off"|"forward_dropped"|"unknown",
                           "family": "ipv4"|"ipv6"|"ipv4+ipv6",
                           "source": "sysctl"|"ufw"|"iptables"|"ip6tables"|"docker"|"nftables",
                           "message", "fix": [command], "note" (omitted if empty),
                           "text" (message, fix and note as one paragraph)}]
                         ([] = no problem found),
             "checked": [string], "skipped": [string] (both omitted if empty)}
            (texts are in the language of the service)

Server      {"api_port", "wg_port", "subnet", "mtu", "public_key", "token", "fingerprint",
             "xray": {"enabled": bool, "port", "security": "reality"|"none"|"tls", "reality_dest",
                      "reality_sni", "reality_public_key", "reality_short_id",
                      "inbound": CopiedInbound}
                     (all but "enabled" omitted if empty; the reality_* fields describe the
                      automatic inbound and are omitted when the server uses a copied inbound),
             "peers": int,
             "firewall_ports": [{"port", "protocol": "tcp"|"udp", "purpose": "service"|"wireguard"|"xray"}],
             "join_url_template": "advwg://<token>@<public-address>:<api_port>?fp=<sha256>"}

CopiedInbound  (a server inbound library entry copied into the server; omitted while the
               server uses the automatic VLESS + REALITY inbound)
            {"protocol": "vless"|"vmess"|"trojan"|"shadowsocks",
             "network": "tcp"|"ws"|"httpupgrade"|"xhttp"|"grpc", "security": "none"|"tls"|"reality",
             "method", "path", "host", "sni", "fingerprint", "cert_file", "key_file", "alpn", "pin_cert": bool,
             "reality_dest", "reality_server_names", "reality_public_key", "reality_short_id",
             "connect_address", "connect_port", "copied_from"}   (optional fields omitted if empty)

Client      {"server_host", "api_port", "fingerprint" (omitted if empty), "has_token": bool,
             "mode": "direct"|"xray", "local_port", "chain": [{"id", "name"}], "public_key",
             "fetched": bool, "address" (omitted until fetched),
             "received": {"address", "server_ip", "subnet", "server_public_key", "wg_port",
                          "mtu", "keepalive", "xray": {"port", "protocol", "security", "sni",
                          "network", "connect_address", "connect_port"} (omitted if the server
                          has no Xray; sni, network and connect_* omitted if empty),
                          "fetched_at"} (omitted until fetched)}

Apply       {"instance": name, "running": bool, "waited": bool, "in_sync": bool,
             "desired_generation", "applied_generation",
             "apply_method" (omitted if empty), "last_error" (omitted if empty)}
            (null/omitted when the service is not running and state.json was edited directly;
             "waited" is false with --no-wait or on timeout)

Mutation    server create|set, client create|set|fetch, instance enable|disable:
            {"instance": Instance (with details), "created": bool (create only; false when
             --if-not-exists found it), "fetch": {"message", "address", "pinned": bool,
             "fingerprint", "pending": bool, "digest", "changes": [Change]} (fetch only;
             pending: significant changes, nothing was applied, exit code 8),
             "apply": Apply (omitted if not applicable),
             "warnings": [string] (omitted if none; server set adds a note when the clients
             must fetch their config again)}
            Change: {"field", "old", "new", "secret": bool, "significant": bool} (old, new
             and secret omitted if empty; the values of secrets are never included)

Action      instance start|stop|restart|delete, node delete, inbound delete:
            {"action": "start"|"stop"|"restart"|"delete", "kind": "server"|"client"|"node"|"inbound",
             "id", "name", "status": Status (start/stop/restart only)}

server join-url      {"url", "host", "port", "fingerprint"}
server token         {"token", "regenerated": bool}
server peers         {"instance": name, "running": bool, "peers": [{"name", "ip", "public_key",
                      "remote_addr", "created_at", "last_seen", "endpoint", "latest_handshake",
                      "rx_bytes", "tx_bytes"}]}  (remote_addr, times and endpoint omitted if empty)
server remove-peer   {"removed": Peer (as in peers), "apply": Apply}

Node        {"id", "name", "protocol", "address", "port", "username", "method", "alter_id",
             "flow", "network", "header_type", "security", "sni", "alpn", "fingerprint", "pin_cert_sha256", "public_key",
             "short_id", "spider_x", "path", "host", "allow_insecure" (only a node saved by an older
             version; it cannot be used: Xray removed allowInsecure), "has_credentials": bool}
            (optional fields omitted if empty, except alter_id, which VMess nodes always
             carry, also when 0; UUID and password are never shown: use node link)
            node list = [Node]; node show / node add = Node
node import          {"added": [Node], "errors": [string], "warnings": [string]}  (warnings: per-node notes,
                      e.g. a link asked to skip the certificate check, which was dropped)
node set             {"node": Node, "apply": [Apply] (running clients using the node)}
node link            {"id", "name", "link"}  (exit code 2 when the link format cannot carry the
                      node's settings, e.g. TLS on a SOCKS node)
node test            {"id", "name", "ok": bool, "latency_ms": float, "error": string}

Inbound     {"id", "name", "protocol": "vless"|"vmess"|"trojan"|"shadowsocks", "port" (0 = the
             server's Xray port, omitted), "method", "network", "path", "host",
             "security": "none"|"tls"|"reality", "cert_file", "key_file", "alpn",
             "pin_cert": bool, "reality_public_key", "reality_dest", "reality_server_names",
             "reality_short_id", "connect_address", "connect_port", "sni", "fingerprint",
             "has_credentials": bool}   (optional fields omitted if empty; the UUID,
                                         password/key and REALITY private key are never shown)
            inbound list = [Inbound]; inbound show = Inbound
inbound add|set      {"inbound": Inbound, "warnings": [string] (e.g. a certificate file that
                      cannot be read), "copied_by": [server name] (set only: servers holding an
                      earlier copy, which they keep; omitted if none)}

settings show|set    {"xray_path", "wg_quick_path", "wg_path", "xray_log_level", "language"}
                     (empty paths mean auto-detect)
apply                {"dry_run": bool, "changes": [{"action": "create"|"update"|"delete"|"fetch",
                      "kind": "server"|"client"|"node"|"inbound"|"settings", "name", "fields": [yaml field
                      names] (omitted if none)}], "warnings": [string],
                      "apply": [Apply] (running instances, omitted if none)}
export               the network.yaml document as JSON (same field names)
service status       {"installed": bool, "running": bool, "detail" (omitted if empty), "endpoint",
                      "reachable": bool, "access": "ok"|"denied"|"unavailable",
                      "version", "data_dir" (both omitted unless access is ok),
                      "running_instances": int,
                      "last_upgrade": UpgradeResult (omitted if there was none)}
version              {"version", "os", "arch", "handoff": int (upgrade handoff protocol, 1;
                      missing in versions without the upgrade command)}

UpgradeResult        {"time", "from", "to", "ok": bool, "rolled_back": bool,
                      "reason" (omitted if empty), "warnings": [string] (omitted if none),
                      "rollback_error" (omitted if empty)}
                     (info --json and service status --json: "last_upgrade", omitted if none)
info (upgrade fields) "boot_id" (random ID of the service process), "exe" (the binary the
                      service runs from), both service mode only and omitted otherwise;
                      "last_upgrade": UpgradeResult (omitted if none)
info (forwarding)    "forwarding_checks": [ForwardCheck] (running servers, Linux only; omitted
                      otherwise)
upgrade              {"accepted": bool (false for --dry-run), "dry_run": bool, "offline": bool
                      (the service was not running: file replaced only), "os": "linux/amd64",
                      "exe", "backup", "new_file", "old_version", "new_version",
                      "instances": [{"id", "name", "interface"}] (running, handed over),
                      "steps": [string], "notes": [string] (omitted if none)}
upgrade --wait       {"plan": as upgrade, "result": UpgradeResult or null (no result in time)}
```

Example: wait in a script until a client is in sync.

```sh
until advanced-wg instance status c1 --json | jq -e '.status.in_sync' >/dev/null; do sleep 1; done
```

---

## 12. network.yaml reference

A file has up to five top-level keys: `settings`, `servers`, `clients`, `nodes`, `inbounds`. Fields marked "secret" are only written by `export --include-secrets`. See [Tutorial E](#7-tutorial-e---declarative-configuration-with-apply-and-export) for the semantics.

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
| `xray.enabled` | accept WireGuard carried over Xray |
| `xray.port` | Xray TCP port |
| `xray.security` | automatic inbound: `reality` or `none` (LAN / testing only) |
| `xray.reality_dest` | automatic inbound: REALITY target `host:port` (a real TLS 1.3 site) |
| `xray.reality_sni` | automatic inbound: REALITY server name |
| `xray.inbound` | name of an `inbounds:` entry to copy into the server, or `auto` for the automatic VLESS + REALITY inbound. Every apply copies the entry again, so the server follows the entry as written in the file |
| `xray.inbound_copy` | the server's copied inbound written inline: `from` (informational name of the entry it was copied from) plus the fields of an [inbounds](#inbounds) entry except `name` and `port` (the port is `xray.port`). Fields that are absent keep the current copy's values. `export` always writes this form; give either `inbound` or `inbound_copy`, not both |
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
| `link` | share link (`vless://`, `vmess://`, `trojan://`, `ss://`, `socks://`, `http://`, `https://` = HTTP proxy over TLS) |
| `protocol` | `vless`, `vmess`, `trojan`, `shadowsocks`, `socks` or `http` |
| `address`, `port` | node address and port |
| `uuid`, `password` | secret: credentials |
| `username`, `method`, `alter_id`, `flow` | protocol parameters |
| `network` | `tcp`, `ws`, `grpc`, `httpupgrade` or `xhttp` |
| `header_type` | `tcp` only: `none` (or empty) or `http` (HTTP header obfuscation; the requests carry `host` and `path`, both comma-separated lists). Imported from VMess `type` and VLESS/Trojan `headerType` |
| `security` | `none`, `tls` or `reality` |
| `sni`, `alpn`, `fingerprint`, `pin_cert_sha256` | TLS parameters (`pin_cert_sha256`: SHA-256 of the server certificate, pins a self-signed certificate) |
| `allow_insecure` | refused when `true`: Xray removed allowInsecure, use `pin_cert_sha256`. `false` clears it on a node saved by an older version; `export` never writes it. A share link (`link:`) asking for it is applied without it and with a warning |
| `public_key`, `short_id`, `spider_x` | REALITY parameters |
| `path`, `host` | transport path and host header (also the request of a `tcp` HTTP header) |

### inbounds

The server inbound library ([Tutorial D](#6-tutorial-d---the-server-inbound-library)). It is separate from `nodes:`; an entry cannot be used as a relay node or the other way round. `--prune` deletes entries that are not in the file; servers keep their copies.

| Field | Meaning |
|---|---|
| `name` | entry name (the match key; `auto` is reserved) |
| `protocol` | `vless`, `vmess`, `trojan` or `shadowsocks` |
| `port` | Xray TCP port set on a server that copies the entry (absent: keep the server's `xray.port`) |
| `uuid` | secret: vless / vmess user ID (generated when absent on create) |
| `password` | secret: trojan password, or the Shadowsocks 2022 key (base64) |
| `method` | Shadowsocks 2022 method |
| `network` | `tcp`, `ws`, `httpupgrade`, `xhttp` or `grpc` |
| `path`, `host` | transport path (gRPC: service name) and HTTP Host header |
| `security` | `none`, `tls` or `reality` |
| `cert_file`, `key_file`, `alpn`, `pin_cert` | TLS: certificate and key files on the server, ALPN (`h2`, `http/1.1`), certificate pinning |
| `reality_dest`, `reality_server_names` | REALITY target and server names |
| `reality_private_key`, `reality_short_id` | secret: REALITY key (x25519, base64url) and short ID |
| `connect_address`, `connect_port` | address and port clients dial instead of the server's (CDN) |
| `sni`, `fingerprint` | server name and uTLS fingerprint clients send |

The allowed combinations are listed in [Protocols, transports and security layers](#protocols-transports-and-security-layers). Within a file the order is settings, nodes, inbounds, servers, clients, so a server can copy an entry defined in the same file.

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
  - name: cdn-server
    api_port: 7601
    wg_port: 51830
    subnet: 10.67.0.0/24
    xray:
      inbound: cdn-ws                   # copy the library entry below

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

inbounds:
  - name: cdn-ws
    protocol: vless
    security: tls
    network: ws
    port: 443
    host: cdn.example.com
    cert_file: /etc/ssl/example/fullchain.pem
    key_file: /etc/ssl/example/privkey.pem
    connect_address: cdn.example.com
```

---

## 13. Internals: hot updates, process supervision, security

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
- Switching a client between direct and Xray only starts or stops xray and changes the peer endpoint; the interface is not rebuilt (this is why such clients use an MTU of at most 1280).

**Status.** `instance status` (and `--json`) shows `desired_generation`, `applied_generation`, `in_sync`, `apply_method` (`start`, `hot`, `restart` or `none`) and `last_error`. Commands that change a running instance wait until it is applied, unless `--no-wait` is given.

### Process supervision

- xray child processes die with the service: on Windows they are in a Job object with `KILL_ON_JOB_CLOSE`, on Linux they get `Pdeathsig` = SIGKILL.
- On every OS (and as the only mechanism on macOS) PID files in `<data dir>/run` are used to kill leftover processes after a crash. A process is only killed after its executable, start time and (except on Windows, where the first two are enough) command line have been verified.
- At service start, leftover WireGuard interfaces of instances that are not running are brought down; then the instances marked auto-start are started (`instance enable|disable` controls this). During `advanced-wg upgrade`, a fresh handoff marker (`<data dir>/run/upgrade.json`, at most 2 minutes old) makes the new service take the listed interfaces over instead; see [Upgrading](#10-upgrading).
- A crashed xray process is restarted automatically.

### Security model

- The config service uses a self-signed TLS certificate with **certificate pinning**: clients can enter the fingerprint shown on the server (a join URL carries it); if left empty, the first connection is trusted and the fingerprint is pinned (TOFU). A later mismatch is refused.
- Clients send only their WireGuard **public key**; private keys never leave the client.
- The config a client receives is checked strictly before it is stored, and again before a WireGuard file is written, because `wg-quick` runs lines such as `PostUp` as root. Significant changes need a confirmation: see [Confirming changes from the server](#confirming-changes-from-the-server).
- Access tokens are compared in constant time; 5 failed attempts within a minute block the source IP for 5 minutes. Regenerating a token does not affect already-registered clients.
- Each client gets its own WireGuard preshared key. Removing a client on the server takes effect immediately.
- `state.json` (which contains private keys) and all generated configs are written with mode 0600. The system data directory is 0700 root (Linux/macOS) or limited to SYSTEM and Administrators by ACL (Windows).
- The local control API accepts only root / Administrators by default (or one group chosen at install on Linux/macOS); see [Control endpoint and permissions](#control-endpoint-and-permissions). Command-line JSON output never contains private keys or client tokens.
- `advanced-wg upgrade` makes the service run a new binary as root / LocalSystem, so the service accepts it only from root or an elevated Administrator / SYSTEM, checked on the connection itself (also when `install --group` opened the endpoint to a group). On Linux/macOS the new file must be owned by root and not writable by group or others (checked on the original file, which is copied from the same open handle), and the directory of the binary that is replaced must not be writable by other users. The file is executed directly, never through a shell; see [Who may upgrade](#who-may-upgrade).
- Xray without an encrypting layer (automatic inbound with `none`, or a library inbound with VLESS / Trojan and `none`) is refused for public server addresses; see [Xray without a security layer](#xray-without-a-security-layer). Shadowsocks 2022 and VMess encrypt by themselves.
- A server inbound with TLS uses a certificate checked against the client's trusted roots, or pinned by SHA-256 (`pin_cert`) for self-signed certificates; there is no option to skip the check. Every library inbound carries WireGuard's UDP over TCP and, like the automatic inbound, can only reach the server's own WireGuard port.

---

## 14. Troubleshooting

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
| `node "NAME": Xray removed allowInsecure ...` (starting a client, `node add/set`, `apply`), or xray's own `The feature "allowInsecure" has been removed and migrated to "pinnedPeerCertSha256" ...` | Current Xray releases no longer accept allowInsecure (skipping the server certificate check). Advanced-WG never writes it any more; a node saved with it by an older version is listed when the service starts, flagged by `node show` / `node list` and the TUI, and a client whose chain uses it does not start. Pin the server certificate instead: get its SHA-256 with `openssl s_client -connect HOST:PORT -servername SNI </dev/null 2>/dev/null \| openssl x509 -noout -fingerprint -sha256`, then `advanced-wg node set NODE --allow-insecure=false --pin-cert-sha256 <SHA-256>` (TUI: `e` on the node, "Pinned cert SHA-256"; saving the form removes allowInsecure). With a certificate from a public CA nothing is needed: just clear the flag. |
| `cannot fetch the config through the relay chain (this host -> hop1 [...] -> server HOST:7600): cannot reach server: Post "https://HOST:7600/v1/register": EOF ...`, exit code **5** | The client has a relay chain, so the fetch went through it, and a hop failed: the server never saw the connection (a capture on the server or on port 7600 locally shows nothing). The message says whether the first hop accepts TCP connections. Check each node with `advanced-wg node test NODE`, fix or replace it (`node set`), or fetch without the chain: `advanced-wg client set NAME --chain ""` (TUI: `e`, untick every relay node), then `client fetch NAME`. The temporary xray's own log lines (prefixed `[relay-chain xray]`, at least at info level) are in `advanced-wg logs NAME` and in the service log. Older versions only printed `cannot reach server: ... EOF` here. |
| The relay chain does not clear: after unticking every node in the TUI and saving, the chain is still there | Fixed in 0.4.0. In earlier versions, the TUI talking to the service sent an empty chain as "unchanged". Workaround on old versions: `advanced-wg client set NAME --chain ""`. |
| Client is running but no handshake (`server peers` shows no HANDSHAKE, ping fails) | Direct mode: is the WireGuard UDP port open on the server and not blocked on the path? Try Xray mode. Xray mode: is the Xray TCP port open, is xray running on both sides (`instance status`: `Xray running`), does the REALITY target work from the server? Check `advanced-wg logs <name>` on both sides (raise the detail with `settings set --xray-log-level info`). Was the client removed on the server? Then fetch again. |
| Clients can ping each other, but TCP/SSH between clients times out (the server itself can SSH to every client) | The server's firewall drops forwarded traffic that enters and leaves on the WireGuard interface, but lets ping through. Typical with ufw: its default `deny (routed)` sets the iptables `FORWARD` policy to `DROP`, and ufw's `before.rules` accept forwarded ICMP echo-request (`sudo iptables -L FORWARD -v -n` shows `Chain FORWARD (policy DROP ...)`). Checking `net.ipv4.ip_forward` alone does not show this. On Linux the service detects it when the server starts: a line `warning: Traffic between clients on awg0 is dropped by the firewall ...` in `advanced-wg logs NAME` and in the service log, with the fix command; the same appears in `advanced-wg info`, `server show NAME` (`Forwarding check:`) and on the TUI server page (`f` checks again). Fix with ufw: `sudo ufw route allow in on awg0 out on awg0`. Plain iptables: `sudo iptables -I FORWARD -i awg0 -o awg0 -j ACCEPT` (not persistent: `sudo netfilter-persistent save`); on a Docker host use the `DOCKER-USER` chain instead of `FORWARD`. nftables: add `iifname "awg0" oifname "awg0" accept` to the forward chain. If IP forwarding is off as well: `sudo sysctl -w net.ipv4.ip_forward=1` and `echo net.ipv4.ip_forward=1 \| sudo tee -a /etc/sysctl.d/99-advanced-wg.conf`. |
| `the server's Xray has no security layer (none), and Xray only allows plain VLESS to private/LAN addresses, but <host> is public ...` | Enable REALITY on the server: `advanced-wg server set <name> --xray-security reality`, then `client fetch` on the client; or use a LAN address. |
| `the change was saved, but applying it failed: ...` / `... did not apply it within 60s`, exit code 1 | The configuration is saved, but the running instance could not apply it. See `instance status <name>` (`last_error`) and `logs <name>`; `instance restart <name>` often resolves it. |
| `cannot start xray: TLS certificate file ... cannot be read: ...` | The server uses a library inbound with TLS and the certificate or key file is missing or unreadable for the service (root / SYSTEM). Fix the path (`inbound set NAME --cert-file ...`, then copy it again with `server set NAME --inbound NAME`) or the file permissions, then `instance restart NAME`. |
| Clients stopped connecting after the server's inbound, Xray port or certificate changed | Clients do not notice server-side changes: run `advanced-wg client fetch NAME` (TUI: `f`) on every client. Clients older than 0.4 cannot use library inbounds other than VLESS over raw TCP: upgrade them. |
| `the server's Xray inbound is Trojan without a security layer (none) ...` | Give the server an inbound with TLS (`server set NAME --inbound PROFILE`), then `client fetch`; or use a LAN address. |
| Behind a CDN: the TLS handshake fails or the connection is closed | Check that the CDN connects to the origin with TLS ("full" mode), forwards WebSocket (or XHTTP), uses the server's Xray port, and that `pin_cert` is off. `inbound show` should list the CDN domain as Host and connect address. |
| `upgrade`: `this needs root / an elevated Administrator (caller: uid 1000, pid ...)`, exit code **7** | Only root or an elevated Administrator / SYSTEM may upgrade, also for `--dry-run` and also for members of the `install --group` group. Use `sudo`, or an elevated terminal on Windows. See [Who may upgrade](#who-may-upgrade). |
| `upgrade`: `the new binary must be owned by root (it is owned by uid 1000) ...` or `the new binary must not be writable by group or others (mode ...)`, exit code **7** | Linux/macOS: the original file is checked, also in offline mode. A file downloaded as a normal user must be given to root first: `sudo chown root: FILE`, `sudo chmod go-w FILE`. |
| `upgrade`: `the directory of the installed binary, DIR (owner uid ..., mode ...), can be written by other users ...`, exit code **7** | Linux/macOS: another user could swap the binary during the upgrade, so it is refused (for example a Homebrew-owned `/usr/local/bin` on an Intel Mac). Make the directory root-owned and not group/world-writable if nothing else depends on it, or replace the binary by hand (`service stop`, copy, `service start`). |
| `upgrade`: `the new binary is for linux/arm64, but this system is linux/amd64`, `the new file does not run as an advanced-wg binary on this system ...`, `the new binary (X) is older than the running version (Y); add --force to downgrade`, `the new binary has the same version ...`, exit code **2** | Download the build for this OS and architecture (`advanced-wg version --json` shows `os` and `arch`). For an intended downgrade or a re-install of the same version, add `--force`. `... is the installed binary itself; give the path of the new binary` (or, offline, `... is the binary that would be replaced ...`): give the path of the new file, not of the installed one. |
| `upgrade`: `upgrade replaces the installed binary and restarts the service: add --yes to confirm ...`, exit code **2** | Standard input is not a terminal (a script, `ssh host 'cmd'`) or `--json` was given: check with `--dry-run`, then add `--yes`. |
| `upgrade`: `this service process is not the one the service manager runs (...)`, `systemd-run was not found ...` or (Windows) `the service runs inside a job object that kills all its processes ...`, exit code **2** | The helper could not restart the service: it was started by hand in the foreground, Linux runs without systemd, or the Windows service runs in a job object that would end the helper. Stop the service (`advanced-wg service stop`, your init system, or Ctrl+C for a service in the foreground), run `advanced-wg upgrade NEW_BINARY` again ([offline mode](#when-the-service-is-not-running); without an installed service it replaces the program you run, so use the installed `advanced-wg`), then start the service. |
| `upgrade`: `the running service is too old for a seamless upgrade (it has no upgrade route) ...` (exit code **1**), or `unknown command "upgrade"` (exit code **2**) | The running service, or the installed binary you ran, does not have the upgrade command yet. Follow the three steps the message prints (`service stop`, `upgrade NEW_BINARY --yes`, `service start`, run with the new binary), see [Upgrading from a version without the upgrade command](#upgrading-from-a-version-without-the-upgrade-command). |
| `upgrade` (service not running): `the service is installed, but the binary it runs cannot be determined (...)`, exit code **1** | The systemd unit, launchd plist or Windows service configuration could not be read or names no program. Replace the binary by hand, or reinstall with `install`. |
| `upgrade`: `an upgrade to X is already in progress (started ...)`, exit code **8** | Wait until it has finished; `advanced-wg info` shows the result. A marker left by an interrupted upgrade is removed at the next service start once it is older than 2 minutes (10 minutes if a new service had already taken over), and blocks for at most 10 minutes. |
| `Last upgrade: upgrade X -> Y failed: the service was stopped or restarted by someone else before the upgrade restart ...` | The service was stopped or restarted (by an administrator, or the service manager) after the upgrade was accepted and before the helper restarted it, so the helper did nothing. The new binary is installed and runs from the next start, but it was not checked: check `advanced-wg info` and the instances after starting the service. |
| `Last upgrade: upgrade X -> Y failed and was rolled back: <reason>` in `info` / `service status`, or `upgrade --wait` ends with exit code **1** | The new version did not pass the [health check](#health-check-and-automatic-rollback); the old version runs again and has taken the interfaces over. The reason is in that line; the details are in `<data dir>/upgrade.log` (Linux also `journalctl -u 'advanced-wg-upgrade-*'`) and in the service log, which also holds the new version's own start errors. For `instances not healthy: NAME: ...` see `advanced-wg logs NAME`. A stop of the service during the health check also leads to a rollback. If the line adds `rollback problem: ...`, the old version could not be restored or started: [roll back by hand](#manual-rollback). `no upgrade result within 3m0s` means the result did not arrive in time: check `advanced-wg info` and `upgrade.log` later. |
| `sudo: advanced-wg: command not found` | `/usr/local/bin` is not in sudo's `secure_path`: use `/usr/local/bin/advanced-wg` or install with `--group`. |
| Windows: `advanced-wg` not found right after install | Open a new terminal; the PATH change only applies to new processes. |

---

## 15. Verifying a new installation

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
11. **Server inbound library (optional).** On A, `advanced-wg inbound add test-xhttp --protocol vless --network xhttp`, `advanced-wg server set s1 --inbound test-xhttp` (open the Xray port if it changed); the output notes that clients must fetch again. On B, `advanced-wg client fetch c1` and check that ping works again; `advanced-wg server set s1 --inbound auto` and fetch again to return to the default.
12. **Crash recovery.** Kill the service process hard and check that the service manager brings it back with the auto-start instances:
    - Windows: Task Manager > Details > `advanced-wg.exe` (user name SYSTEM) > End task, or `taskkill /F /PID <pid>` with the PID from `sc.exe queryex advanced-wg`. xray exits together with it (Job object); the service restarts after about 5 s.
    - Linux: `sudo kill -9 $(systemctl show -p MainPID --value advanced-wg)`. xray exits with it (Pdeathsig); systemd restarts the service after 3 s.
    - macOS: `sudo kill -9 <pid>` (PID from `sudo launchctl print system/com.alanwine.advanced-wg`). launchd restarts the service; leftover xray processes are cleaned up from the PID files when it starts.
    - Then: `advanced-wg service status` shows it running again, `advanced-wg instance list` shows `s1` / `c1` running (they are auto-start), and the tunnel works.
13. **Seamless upgrade.** You need a second build; a copy of the same build works too, with `--force` (same version). On Linux/macOS it must belong to root: `sudo chown root: ./advanced-wg-new && sudo chmod 755 ./advanced-wg-new`. If the installed build has no `upgrade` command yet, first do the [first upgrade](#upgrading-from-a-version-without-the-upgrade-command) (`service stop`, `./advanced-wg-new upgrade ./advanced-wg-new --yes`, `service start`) and check that `advanced-wg info` shows the new version. Do it on A first, then on B (the same steps with the roles swapped: SSH from A to B's VPN address). Keep a second way in to the machine that does not use the tunnel (the provider's console, or SSH to the public address).
    - **Traffic.** On B, keep `ping 10.66.0.1` (Windows: `ping -t 10.66.0.1`) running. From B, open two SSH sessions to A **through the tunnel** (`ssh admin@10.66.0.1`); in the second one run `while true; do date +%T.%N; sleep 0.2; done` (Windows PowerShell: `while ($true) { Get-Date -Format HH:mm:ss.fff; Start-Sleep -Milliseconds 200 }`).
    - **Plan.** In the first SSH session: `advanced-wg upgrade ./advanced-wg-new --dry-run`. The plan lists `s1 (awg0)` among the running instances and the platform's helper and restart steps.
    - **Upgrade.** `advanced-wg upgrade ./advanced-wg-new --yes --wait` (add `--force` for the same version). Expect: it ends with `upgrade <old> -> <new> succeeded`; both SSH sessions are still open; the timestamp loop never stopped (largest gap between two lines: well under a second with Xray, none for a direct tunnel); ping loses at most one or two replies.
    - **Result.** `advanced-wg info` shows the new version and `Last upgrade: ... succeeded`. The service log contains `upgrade handoff: kept WireGuard interface awg0 up` and `upgrade ... succeeded`; `advanced-wg logs s1` contains `took over WireGuard interface awg0 ... (configuration unchanged)`; `<data dir>/upgrade.log` shows the helper's steps (Linux also `journalctl -u 'advanced-wg-upgrade-*'`). `wg show` (Windows: `Get-Service 'WireGuardTunnel$awg0'` is still Running, it was not reinstalled) shows a recent handshake.
    - **Backup.** Linux/macOS: `/usr/local/bin/advanced-wg.old` exists (the previous version). Windows: `advanced-wg.exe.old` is gone. `<data dir>/run/upgrade.json` is gone.
    - **Permissions.** As a member of the `install --group` group without sudo (Linux/macOS), `advanced-wg upgrade ./advanced-wg-new --dry-run` fails with exit code 7; on Windows the same from a terminal that is not elevated. Linux/macOS: a new file owned by a normal user (`sudo chown 1000 ./copy`) is refused with exit code 7.
    - **Rollback (optional).** With a test build that cannot become healthy (for example one whose service exits right after starting, while `version --json` still works), `advanced-wg upgrade ./broken --yes --wait` ends after about 30 s with exit code 1; `advanced-wg info` shows the old version and `failed and was rolled back: <reason>`; the tunnels still work; `upgrade.log` and the service log explain the reason. Without such a build: start an upgrade with `--yes` (no `--wait`) and, a few seconds later - once `upgrade.log` says `service restarted; checking its health` - stop the service from a second session (`advanced-wg service stop`); that counts as a failure and is rolled back and restarted. (A stop before the helper's restart makes the helper do nothing instead: `failed: the service was stopped or restarted by someone else ...`.)
14. **Uninstall.** `advanced-wg uninstall` (keeps the data) or `advanced-wg uninstall --purge --yes` (deletes the data directory and all keys). Check that the service and the binary are gone (Windows: also the PATH entry).

Please report results, especially for Linux and macOS, which are not yet verified on real systems (see [Testing status](../README.md#testing-status)).
