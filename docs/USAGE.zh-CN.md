# Advanced-WG 使用教程

[English](USAGE.md) | 简体中文

> 本文为中文辅助说明，以 [英文版 USAGE.md](USAGE.md) 为准。

本文详细介绍 Advanced-WG 0.4.0：基本概念、各平台的安装、分步教程、终端界面、日常运维，以及命令行、JSON 输出和 `network.yaml` 的完整参考。只想快速上手，请看 [README 中的快速入门](../README.zh-CN.md#快速入门)。

## 目录

1. [基本概念](#1-基本概念)
2. [安装](#2-安装)
3. [教程 A - 两台机器直连 WireGuard](#3-教程-a---两台机器直连-wireguard)
4. [教程 B - 使用 REALITY 的 Xray 传输](#4-教程-b---使用-reality-的-xray-传输)
5. [教程 C - 经由节点的中转链](#5-教程-c---经由节点的中转链)
6. [教程 D - 服务端入站库](#6-教程-d---服务端入站库)
7. [教程 E - 用 apply 和 export 做声明式配置](#7-教程-e---用-apply-和-export-做声明式配置)
8. [使用终端界面](#8-使用终端界面)
9. [日常运维](#9-日常运维)
10. [命令行参考](#10-命令行参考)
11. [network.yaml 参考](#11-networkyaml-参考)
12. [内部机制](#12-内部机制)
13. [故障排查](#13-故障排查)
14. [新安装的验证清单](#14-新安装的验证清单)

约定：文中命令以 Linux/macOS 加 `sudo` 的写法给出；在 Windows 上，请在**已提升权限**的终端（“以管理员身份运行”）中执行同样的命令，去掉 `sudo` 即可。`vpn.example.com`、`203.0.113.x` 以及文中出现的令牌和密钥都只是示例。

---

## 1. 基本概念

### 服务、TUI 与命令行

Advanced-WG 是一个可执行文件，承担三种角色：

```
  advanced-wg              advanced-wg <命令>             （任意数量的客户端）
  （TUI，不带参数）        （命令行、脚本）
          |                         |
          +----- HTTP + JSON, /v1 --+
                       |
        Unix socket: /run/advanced-wg/control.sock (Linux)
                     /var/run/advanced-wg/control.sock (macOS)
        命名管道:    \\.\pipe\advanced-wg (Windows)
                       |
                       v
        advanced-wg service        由 systemd / launchd / Windows SCM 启动
          |         |          |
     state.json   WireGuard    xray 子进程
     （唯一的     接口
      写入者）
```

- **`advanced-wg service` 是唯一运行实例的进程，也是 `state.json` 唯一的写入者。** 执行 `advanced-wg install` 后，由服务管理器（systemd、launchd 或 Windows 服务控制管理器）启动。
- **TUI**（不带参数运行 `advanced-wg`）和**命令行**都通过本地控制 API 作为服务的客户端：在 Unix socket 或 Windows 命名管道上使用 HTTP + JSON，路径以 `/v1` 开头。源码中的接口是 `ctl.Controller`（`internal/ctl/ctl.go`）；`core.Engine` 是本地实现，`ipc.Client` 是远程实现，因此两个前端使用的是同一套操作。
- **服务模式下退出 TUI 不会停止任何实例**，实例继续在服务中运行。

### 实例

**实例**就是由 Advanced-WG 管理的一个 WireGuard 接口，需要时再加上它的 xray 进程。

- **服务端实例**有三个端口：Advanced-WG 的**服务端口**（HTTPS，默认 7600/tcp，负责客户端鉴权和配置下发）、**WireGuard 端口**（默认 51820/udp）和 **Xray 端口**（默认 8443/tcp；自动 VLESS + REALITY，或从[服务端入站库](#6-教程-d---服务端入站库)复制的入站）。它会自动为客户端分配地址、为每个客户端生成预共享密钥，新增 peer 时不需要重启接口。
- **客户端实例**用接入串（或服务器地址、服务端口和接入令牌）加入服务端，获取配置后可以**直连**（WireGuard 走 UDP），也可以经 **Xray 传输**（WireGuard 承载在服务端提供的加密 Xray TCP 流中），还可以再经过一条由中转节点组成的代理链。
- 实例有**名称**和一个简短的 **ID**，所有命令两者都接受；如果一个名称匹配到多项，请改用 ID（`instance list` 中可以看到）。接口默认命名为 `awg0`、`awg1` ……，也可以自己指定。
- 标记为**自动启动**的实例会在服务每次启动时一同启动（`--autostart`，或 `instance enable|disable`）。

### 中转节点与服务端入站

系统中有两个相互独立的库，分别属于两端：

- **节点库**（中转节点；`advanced-wg node`，TUI 中的「中转节点」）属于**客户端**。它保存 Xray 出站配置：导入的分享链接（vless / vmess / trojan / ss / socks / http）、订阅，或手动添加的节点。节点只用作客户端代理链中的**中转跳点**（第一跳在前）。修改节点会同步更新所有正在使用它的运行中客户端。
- **服务端入站库**（`advanced-wg inbound`，TUI 中的「服务端入站」）属于**服务端**。它保存服务端可以复制、用来代替自动 VLESS + REALITY 入站的 Xray 入站配置。见[教程 D](#6-教程-d---服务端入站库)。

两者不能相互转换：没有任何命令、菜单项或 YAML 字段能把中转节点变成服务端入站，反之亦然。

### 三种模式：服务、嵌入、离线

| 模式 | 何时出现 | 由谁运行实例 |
|---|---|---|
| **服务模式** | 服务已安装并在运行（常规情况） | 服务；TUI 和命令行只发送请求 |
| **嵌入模式** | 服务未运行时，在 TUI 中选择“嵌入模式” | TUI 进程本身；**退出 TUI 即停止所有实例** |
| **离线模式** | 服务未运行时执行命令 | 无；配置类命令直接修改 `state.json` |

服务未运行时：

- TUI 提供三个选择：启动已安装的服务、安装服务，或进入嵌入模式；
- 配置类命令（create、set、show、list、delete、import、apply、export 等）在跨进程文件锁（Linux/macOS 为 `flock`，Windows 为 `LockFileEx`）保护下直接修改 `state.json`：加锁、重新读取、修改、写入临时文件、原子重命名；
- 运行类命令（`instance start|stop|restart|status`、`logs`、`server peers`）以退出码 6 退出。

服务每 2 秒轮询一次 `state.json`，并应用它不可达期间别人做的修改。

### 数据目录

所有配置都放在一个目录中。默认：若设置了 `ADVANCED_WG_HOME` 则使用它，否则使用系统数据目录（与服务共用）：

| Linux | macOS | Windows |
|---|---|---|
| `/var/lib/advanced-wg`（0700，root） | `/Library/Application Support/advanced-wg`（0700，root） | `%ProgramData%\advanced-wg`（ACL：仅 SYSTEM 和 Administrators） |

其中包含 `state.json`（全部配置，含私钥）、`state.lock`、`wg/` 和 `xray/` 下生成的配置文件，以及 `run/`（PID 文件和运行锁，保证同一时间只有一个进程运行实例）。`--data 目录` 可为服务未运行时执行的命令指定其它目录；服务本身使用安装时指定的目录（`install --data 目录`）。

### 控制端点与权限

- 默认只有 **root**（Linux/macOS）或 **Administrators 和 SYSTEM**（Windows）可以连接控制端点。Windows 命名管道的安全描述符为 `D:P(A;;GA;;;SY)(A;;GA;;;BA)`，所以在 Windows 上 TUI 和命令行必须在已提升权限的终端（“以管理员身份运行”）中使用。
- 在 Linux/macOS 上，`advanced-wg install --group 组名` 会以 0660 权限、属主 `root:组名` 创建 socket，该组成员无需 sudo 即可使用 TUI 和命令行（加入组后需重新登录）。
- 没有权限的客户端会得到退出码 7（权限不足）；TUI 会说明如何解决。
- `--socket 端点`（或 `ADVANCED_WG_SOCKET`）用于连接其它控制端点。

### 语言

界面、命令行和服务日志都支持英文（默认）和简体中文。

- 单条命令：`--lang en|zh` 或 `ADVANCED_WG_LANG`。
- 保存的设置：`settings set --lang zh`，或在 TUI 中按 `L`。服务跟随已保存的设置，因此修改它也会同时改变服务日志的语言。
- `install --lang zh` 设置服务启动时使用的语言。

---

## 2. 安装

安装分两部分：先准备**依赖**（WireGuard 工具；使用 Xray 传输时还需要 xray），再安装 **Advanced-WG 服务**。每一步都需要管理员权限（Windows，已提升权限的终端）或 root（Linux/macOS）。

### Advanced-WG 需要什么

| | 用途 | 要求 |
|---|---|---|
| WireGuard 工具 | 所有实例 | Windows：`wireguard.exe` 和 `wg.exe`。Linux/macOS：`wg-quick` 和 `wg`，以及系统对 WireGuard 的支持 |
| xray（Xray-core） | 仅在服务端启用 Xray，或客户端使用 Xray 模式 / 中转链时需要 | 较新的 Xray-core（已用 26.11.9 测试），并且要能被**服务**找到 |
| 权限 | 安装服务、管理网络接口 | 管理员（Windows）/ root（Linux、macOS） |

**xray 的查找顺序**：设置中指定的路径（`settings set --xray-path`）-> `PATH` -> `advanced-wg` 程序所在目录 -> `数据目录/bin` -> （Linux/macOS）`/usr/local/bin/xray`、`/opt/homebrew/bin/xray`、`/usr/bin/xray`。

> 服务以 root / LocalSystem 身份运行，看到的是**系统**的 `PATH`，而不是你当前用户的 `PATH`，而且可能比你的 shell 中的 `PATH` 短。最稳妥的做法是把 xray **放在已安装程序的同目录**（`C:\Program Files\Advanced-WG\xray.exe`、`/usr/local/bin/xray`），或用 `advanced-wg settings set --xray-path <完整路径>` 指定。

xray 不需要 geoip/geosite 文件（生成的配置不使用 geo 规则）。只要 Xray-core 支持带 `listen` 的 `api` 配置段，以及 `xray api` 的 `lso`、`lsi`、`lsrules`、`ado`、`rmo`、`adrules -append`、`rmrules` 子命令即可。官方下载地址为 <https://github.com/XTLS/Xray-core/releases> 上的发布压缩包，请用对应的 `.dgst` 文件校验。

**如何确认已被检测到。** TUI 的**设置**界面（主界面 > 设置）会显示服务所见的数据目录、xray 路径和版本，以及 WireGuard 工具路径（“已找到”或找不到的原因）。命令行可运行 `advanced-wg info`（脚本可加 `--json`）。服务运行时显示的是**服务**检测到的结果（服务以 root/LocalSystem 身份运行，看到的是系统 PATH，这才是关键），否则显示当前进程的检测结果：

```
版本:                0.4.0  windows/amd64
模式:                服务（以下为服务检测到的结果）
数据目录:            C:\ProgramData\advanced-wg
管理员/root:         是
xray:                C:\Program Files\Advanced-WG\xray.exe  (Xray 26.11.9 ...)
WireGuard 工具:      C:\Program Files\WireGuard\wireguard.exe, C:\Program Files\WireGuard\wg.exe
WireGuard 控制方式:  wgctrl
运行中的实例:        2
```

（示意输出；缺少的工具会在该行显示「未找到 - 原因」，见[故障排查](#13-故障排查)。）

### Windows

**依赖**

- **WireGuard：** Advanced-WG 需要 `wireguard.exe` 和 `wg.exe`，会在 `PATH` 或 `%ProgramFiles%\WireGuard` 中查找。从 <https://www.wireguard.com/install/> 下载的官方安装程序会把两者装到这里，并安装 WireGuardNT 驱动，除此之外无需任何配置。Advanced-WG 会自己通过 `wireguard.exe /installtunnelservice` 把每条隧道创建为 Windows 服务（`WireGuardTunnel$<接口名>`），所以**不要在 WireGuard 应用里导入或新建隧道**。如果装在其它位置，可以用 `settings set --wg-quick-path <wireguard.exe 的路径> --wg-path <wg.exe 的路径>` 指定。
- **xray：** 从 Xray-core 发布页下载 `Xray-windows-64.zip`（或 ARM64 版本）并校验，安装 Advanced-WG 之后把 `xray.exe` 复制到 `C:\Program Files\Advanced-WG\xray.exe`（与 `advanced-wg.exe` 同目录）。也可以放在其它位置，再执行 `advanced-wg settings set --xray-path C:\path\to\xray.exe`。修改系统 `PATH` 后，Windows 服务可能要重启系统才能看到新的 `PATH`，这也是推荐上述两种方式的原因。

**安装服务：** 在已提升权限的 PowerShell 中，进入下载程序所在的目录：

```powershell
.\advanced-wg.exe install --dry-run     # 可选：查看将要写入的文件和执行的命令
.\advanced-wg.exe install
```

这一步会把程序复制到 `%ProgramFiles%\Advanced-WG\advanced-wg.exe` 并把该目录加入系统 `PATH`，创建 `%ProgramData%\advanced-wg`（ACL：仅 SYSTEM 和 Administrators），注册服务 `advanced-wg`（LocalSystem，自动启动，失败后分别在 5 秒 / 10 秒 / 30 秒后重启）。**重新打开一个已提升权限的终端**，让 `PATH` 生效，然后检查：

```powershell
advanced-wg service status
```

服务日志为 `%ProgramData%\advanced-wg\service.log`（超过 5 MB 时清空）。

### 使用 systemd 的 Linux

**依赖**

- **WireGuard：** Advanced-WG 需要 `wg-quick` 和 `wg`（`wireguard-tools` 软件包），以及内核对 WireGuard 的支持（Linux 5.6 及以上已内置；更老的内核需要发行版提供的 WireGuard DKMS 包）。`wg-quick` 还依赖 iproute2 中的 `ip`。程序会在 `PATH` 以及 `/opt/homebrew/bin`、`/usr/local/bin`、`/usr/bin`、`/usr/sbin`、`/sbin`、`/bin` 中查找这些工具。不需要启用任何 `wg-quick@` systemd 单元：Advanced-WG 会自己调用 `wg-quick`。

  ```sh
  sudo apt install wireguard-tools        # Debian、Ubuntu
  sudo dnf install wireguard-tools        # Fedora、RHEL 及其衍生版
  sudo pacman -S wireguard-tools          # Arch Linux
  ```

- **xray：** 可以解压发布包（`Xray-linux-64.zip`、`Xray-linux-arm64-v8a.zip` 等），把程序安装为 `/usr/local/bin/xray`；也可以使用 <https://github.com/XTLS/Xray-install> 中的官方安装脚本，它会安装 `/usr/local/bin/xray`。该脚本还会安装（并可能启动）它自己的 `xray.service`，Advanced-WG 用不到它，执行 `sudo systemctl disable --now xray` 停用即可。

**安装服务：**

```sh
chmod +x advanced-wg
sudo ./advanced-wg install --dry-run    # 可选：查看将要写入的文件和执行的命令
sudo ./advanced-wg install              # 或：sudo ./advanced-wg install --group wgadmins
sudo advanced-wg service status
systemctl status advanced-wg
```

这一步会把程序复制到 `/usr/local/bin/advanced-wg`，创建 `/var/lib/advanced-wg`（0700，root），写入 `/etc/systemd/system/advanced-wg.service` 并启用、启动它。日志：`journalctl -u advanced-wg`。

如果 `sudo` 找不到 `advanced-wg`（部分发行版的 sudo `secure_path` 不含 `/usr/local/bin`），可以直接调用 `/usr/local/bin/advanced-wg`，或安装时加上 `--group`，之后无需 sudo 即可执行。

示例（`advanced-wg install --dry-run --os linux`，以英文输出为例，有删节）：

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

### 没有 systemd 的 Linux

依赖与上面相同。`install` 会检查 `/run/systemd/system`，不存在时会报错并列出手动步骤：

1. 复制程序：`install -m 0755 ./advanced-wg /usr/local/bin/advanced-wg`；
2. 创建数据目录：`mkdir -p -m 0700 /var/lib/advanced-wg`；
3. 让你的 init 系统（OpenRC、runit、s6、SysV init 等）在网络就绪后以 root 身份运行 `/usr/local/bin/advanced-wg --data /var/lib/advanced-wg service`，并在失败时自动重启。该命令在前台运行，日志输出到 stdout，收到 SIGTERM 时正常退出。如需让某个组访问 socket，在 `service` 后加上 `--group 组名`。

### macOS

**依赖**

- **WireGuard：** `brew install wireguard-tools`。它提供 `wg`、`wg-quick`、`wireguard-go`，以及 `wg-quick` 所需的 bash 4 或更高版本。Advanced-WG 启动子进程时会把 `/opt/homebrew/bin` 和 `/usr/local/bin` 放在 `PATH` 最前面。App Store 中的 WireGuard 应用**不**提供命令行工具，仅有它是不够的。
- **xray：** `brew install xray`，或者解压发布包（`Xray-macos-arm64-v8a.zip` 或 `Xray-macos-64.zip`），把程序安装为 `/usr/local/bin/xray`。

**安装服务：**

```sh
chmod +x advanced-wg
sudo ./advanced-wg install --dry-run    # 可选
sudo ./advanced-wg install              # 或：sudo ./advanced-wg install --group admin
sudo advanced-wg service status
sudo launchctl print system/com.alanwine.advanced-wg
```

这一步会把程序复制到 `/usr/local/bin/advanced-wg`，创建 `/Library/Application Support/advanced-wg`（0700，root），并加载 launchd 守护进程 `/Library/LaunchDaemons/com.alanwine.advanced-wg.plist`（加载即运行，退出后自动拉起）。日志：`/var/log/advanced-wg.log`。如果 macOS 拒绝运行下载的程序，可以去掉隔离属性（`xattr -d com.apple.quarantine advanced-wg`），或者自行编译。

### 安装位置汇总

| | Linux | macOS | Windows |
|---|---|---|---|
| 程序 | `/usr/local/bin/advanced-wg` | `/usr/local/bin/advanced-wg` | `%ProgramFiles%\Advanced-WG\advanced-wg.exe`（加入系统 PATH） |
| 服务 | systemd 单元 `/etc/systemd/system/advanced-wg.service` | launchd 守护进程 `/Library/LaunchDaemons/com.alanwine.advanced-wg.plist` | 服务 `advanced-wg`（LocalSystem，自动启动，失败后分别在 5 秒 / 10 秒 / 30 秒后重启） |
| 数据目录 | `/var/lib/advanced-wg`（0700，root） | `/Library/Application Support/advanced-wg`（0700，root） | `%ProgramData%\advanced-wg`（ACL：仅 SYSTEM 和 Administrators） |
| 控制端点 | `/run/advanced-wg/control.sock` | `/var/run/advanced-wg/control.sock` | `\\.\pipe\advanced-wg` |
| 服务日志 | `journalctl -u advanced-wg` | `/var/log/advanced-wg.log` | `<数据目录>\service.log`（超过 5 MB 时清空） |

### 安装选项

```sh
advanced-wg install [--data 目录] [--lang en|zh] [--group 组名] [--no-start]
                    [--import-from 目录] [--dry-run [--os linux|darwin|windows]]
advanced-wg uninstall [--purge --yes]     # 默认保留数据目录，--purge 才删除
advanced-wg service status [--json]
advanced-wg service start|stop|restart    # 需要管理员/root
advanced-wg service [--group 组名]        # 在前台运行服务（即服务管理器启动的命令）
```

- `--dry-run` 只打印 install 将要写入的文件和执行的命令，不做任何修改；配合 `--os` 可预览其它平台。
- `--data 目录` 指定其它数据目录；`--lang` 设置服务启动时的语言；`--no-start` 只注册服务、不启动。
- `--group 组名`（仅 Linux/macOS）允许该组访问控制 socket。
- `daemon` 是 `service` 的已弃用别名。

### 升级与迁移旧数据

- **升级：** 用新版本程序再执行一次 `install`，会原地更新程序和服务定义，数据目录保持不变。
- **0.3 之前版本的数据：** 旧版本把数据放在用户配置目录（`~/.config/advanced-wg`、`~/Library/Application Support/advanced-wg`、`%AppData%\advanced-wg`）。install（以及服务未运行时执行的命令）发现这类数据时会打印提示。用 `advanced-wg install --import-from 目录` 迁移：它会复制 `state.json`，目标中已有的 `state.json` 绝不会被覆盖。

### 卸载

```sh
sudo advanced-wg uninstall                # 停止并删除服务及已安装的程序
sudo advanced-wg uninstall --purge --yes  # 同时删除数据目录，包括所有密钥
```

Windows 上 `uninstall` 还会移除 `PATH` 条目。不加 `--purge` 时数据目录（以及其中所有密钥）会保留，之后重新 `install` 即可继续使用。

---

## 3. 教程 A - 两台机器直连 WireGuard

目标：让机器 A（服务端，公网域名 `vpn.example.com`）和机器 B（客户端）处在同一个私网 `10.66.0.0/24` 中，WireGuard 走 UDP。两台机器都已安装 WireGuard 和服务（见[安装](#2-安装)）。

### 第 1 步：创建服务端（机器 A）

```sh
sudo advanced-wg server create --name s1 --autostart
```

真实输出（以英文输出为例；令牌和密钥是随机生成的，最后一行的指纹此处做了缩写）：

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

所有选项都有默认值（见 [server 选项](#server)）。新建服务端默认启用 Xray，没有客户端使用时也没有额外开销；只想用 WireGuard 的话可以加 `--no-xray`。

### 第 2 步：启动并放行防火墙

```sh
sudo advanced-wg instance start s1
sudo advanced-wg server show s1          # 「Open in the firewall: 7600/tcp, 51820/udp, 8443/tcp」
```

在主机防火墙以及云服务商的安全组中放行列出的入站端口，例如：

```sh
sudo ufw allow 7600/tcp && sudo ufw allow 51820/udp && sudo ufw allow 8443/tcp                 # ufw
sudo firewall-cmd --permanent --add-port={7600/tcp,51820/udp,8443/tcp} && sudo firewall-cmd --reload  # firewalld
```

```powershell
New-NetFirewallRule -DisplayName "Advanced-WG" -Direction Inbound -Protocol TCP -LocalPort 7600,8443 -Action Allow
New-NetFirewallRule -DisplayName "Advanced-WG WireGuard" -Direction Inbound -Protocol UDP -LocalPort 51820 -Action Allow
```

客户端获取配置时需要服务端口（7600/tcp）；直连客户端需要 51820/udp；Xray 客户端需要 8443/tcp。

### 第 3 步：生成接入串

```sh
sudo advanced-wg server join-url s1 --host vpn.example.com
# advwg://<令牌>@vpn.example.com:7600?fp=<sha256>
```

`--host` 是客户端访问本服务端使用的地址（不加 `--host` 时命令会报错，并列出本机地址）。端口默认为服务端的服务端口，可以用 `--port` 改写（例如经过端口转发时）。

**接入串要像密码一样对待**：其中包含接入令牌。请通过可信的渠道传递，在客户端上优先通过文件或标准输入传入，而不是写在命令行里。如果泄露了，执行 `sudo advanced-wg server token s1 --regenerate --yes`：已注册的客户端不受影响，旧接入串随即失效。

### 第 4 步：创建客户端（机器 B）

可以用以下任一方式传入接入信息（按推荐程度排列）：

```sh
sudo advanced-wg client create --name c1 --join 'advwg://<令牌>@vpn.example.com:7600?fp=<sha256>' --fetch --autostart
```

```sh
# 令牌放在文件中（或用 "-" 表示标准输入），服务器地址和指纹分别给出
sudo advanced-wg client create --name c1 --server vpn.example.com --api-port 7600 \
     --token-file /root/s1.token --fingerprint <sha256> --fetch --autostart
```

```sh
# 令牌放在环境变量中（sudo 需要 -E 或像这样显式赋值才能传过去）
sudo ADVANCED_WG_TOKEN='<令牌>' advanced-wg client create --name c1 --server vpn.example.com --fetch
```

`--fetch` 会立即连接服务端：客户端只发送自己的 WireGuard **公钥**（私钥不会离开机器 B），服务端完成注册后返回分配的地址、服务端公钥、端口和 MTU。服务端证书会被固定：接入串中带有 `fp=`（或给了 `--fingerprint`）时，指纹不符将拒绝连接（退出码 4）；没有指纹时，首次连接即信任并固定。不加 `--fetch` 的话，之后再执行 `advanced-wg client fetch c1`。

### 第 5 步：连接并检查

```sh
sudo advanced-wg instance start c1
sudo advanced-wg instance status c1
ping 10.66.0.1                           # 服务端的 VPN 地址
```

在机器 A 上：

```sh
sudo advanced-wg server peers s1
```

会列出已注册的客户端（NAME、IP、ENDPOINT、HANDSHAKE、RX、TX、PUBLIC KEY）。HANDSHAKE 时间较新、RX/TX 在增长，说明隧道已经通了。

之后就可以把服务端上的管理服务（SSH、RDP、数据库、控制台）改为只监听 `10.66.0.1`，不再绑定公网地址。

### 移除客户端

```sh
sudo advanced-wg server remove-peer s1 c1 --yes        # 可用客户端名称、VPN IP 或公钥
```

立即生效。在机器 B 上用 `advanced-wg instance delete c1 --yes` 删除实例。

---

## 4. 教程 B - 使用 REALITY 的 Xray 传输

当链路上的 UDP 被限速、降级或丢弃时，可以改用 Xray 传输：WireGuard 数据包被承载在受 REALITY（TLS 1.3）保护的 VLESS TCP 流中，WireGuard 自身的端到端加密仍在其内部生效。

本章使用每个服务端默认拥有的**自动 VLESS + REALITY 入站**（密钥自动生成、无需证书、零配置）。如需使用其它协议、自己的 TLS 证书或在服务端前面放置 CDN，请看[教程 D](#6-教程-d---服务端入站库)；这里介绍的客户端部分保持不变。

### 工作原理

```
直连:  客户端 WireGuard --UDP----------------------------------------------> 服务端 WireGuard :51820

Xray:  客户端 WireGuard --> 127.0.0.1:51821/udp (dokodemo-door)
                               |
                               +-- Xray --VLESS over TCP + REALITY--> [中转1] --> [中转2] --> 服务端 Xray :8443
                                                                                     |
                                                freedom (redirect 127.0.0.1:51820) --+--> 服务端 WireGuard
```

- 客户端的 WireGuard 把数据发往本地的 `dokodemo-door` 入站（`127.0.0.1:<本地端口>`，默认 51821/udp），再由客户端的 xray 送到服务端的 Xray 端口。
- 服务端 Xray 出站为 `freedom`，`redirect` **固定指向本机 WireGuard 端口**，并通过 `finalRules` 只放行发往 `127.0.0.1:<WG端口>` 的 UDP，无法被当作通用代理使用。（新版 Xray 的 `freedom` 默认阻止访问回环/私有地址，正是这条最小范围的 `finalRules` 放行规则让转发得以通过。）
- 中转跳点通过 `sockopt.dialerProxy` 串联（见[教程 C](#5-教程-c---经由节点的中转链)）。
- 客户端使用 Xray 方式且配置了中转节点时，**获取配置的请求也经由该链路发出**（临时启动一个本地 SOCKS5 -> 中转链的 xray）。

### 第 1 步：服务端的 Xray 设置

新建服务端默认启用 Xray（端口 8443/tcp，安全层 `reality`）。REALITY 借用一个真实 TLS 1.3 网站的握手，请选一个服务端能访问到的站点：

```sh
sudo advanced-wg server set s1 --reality-dest www.example.com:443 --reality-sni www.example.com
sudo advanced-wg server set s1 --xray-port 443             # 可选：改用其它端口
```

服务端需要安装 xray（见[依赖](#advanced-wg-需要什么)），并在防火墙中放行 Xray 端口。

### 第 2 步：切换客户端

```sh
sudo advanced-wg client set c1 --mode xray
# Updated client c1.
# Applied to the running instance (method: hot update).
```

也可以在创建时直接用 `client create ... --mode xray`。客户端同样需要安装 xray。

在直连和 Xray 之间切换属于热更新：只会启动或停止 xray 并修改 peer 的 endpoint，不会重建 WireGuard 接口。如果本地 UDP 端口（默认 51821）被占用，可以用 `--local-port 端口` 修改。

### MTU

只要服务端提供 Xray，其客户端就始终使用 **MTU 1280**（直连模式也一样），这样客户端在直连和 Xray 之间切换时无需重建 WireGuard 接口。（服务端自己的 `--mtu`，默认 1420，作用于服务端接口。）

### 不带加密层的 Xray

Xray 不允许向公网地址发起无加密层（security `none`）的 VLESS 连接，因此 `none` 只适用于内网或测试：

- `server create|set --xray-security none` 可以执行成功，但会输出警告。
- 如果客户端使用 Xray 模式、服务端是 `none`，而服务器地址不是内网地址，客户端会明确报错。被视为内网地址的有：私有、回环、链路本地和 CGNAT（100.64.0.0/10）IP，`localhost`，不含点的单段主机名，以及以 `.local`、`.lan`、`.internal`、`.home.arpa`、`.localdomain`、`.localhost`、`.intranet`、`.corp`、`.home` 结尾的域名。
- 同样的规则也适用于[服务端入站库](#明文连接不能用于公网地址)中使用 VLESS 或 Trojan 且安全层为 `none` 的条目（按客户端实际连接的地址检查，包括连接地址）。Shadowsocks 2022 和 VMess 自带加密，可以使用 `none`。

---

## 5. 教程 C - 经由节点的中转链

当两地之间直连线路质量差时，Xray 模式的客户端可以让 TCP 流经由你自己控制的中转节点（其它地区的跳板机、公司出口网关等）。

### 客户端的操作顺序

客户端可以从节点库中选择一个或多个中转节点组成代理链。通常的顺序是：

1. **创建 / 加入**：`client create --join URL`（TUI：`c`）。
2. **获取配置**：客户端完成鉴权，取得服务端下发的 WireGuard 与 Xray 参数（`--fetch`，或 `client fetch 名称`；TUI 保存后会立即获取，按 `f` 可重新获取）。
3. **修改代理链**：切换到 Xray 模式并选择中转节点，第一跳在前（`client set 名称 --mode xray --chain hop1,hop2`；TUI：在客户端页面按 `e`，设置「代理链」）。
4. **启动**：`instance start 名称`（TUI：`s`）。

代理链属于客户端自身，重新获取配置时会保留；获取配置只替换服务端下发的内容。客户端运行时也可以随时修改代理链（见[在线切换中转链](#在线切换中转链)）。

要去掉代理链，执行 `client set 名称 --chain ""`，或在 TUI 中按 `e` 取消所有中转节点的勾选；运行中的客户端会随即改为直连服务端，无需重启。从节点库删除节点时，也会把它从所有用到它的代理链中移除。

设置了代理链之后，**获取配置也会经过代理链**（获取时会临时启动一个 xray）。如果某个中转节点不通，即使服务端正常，获取配置也会失败，而且服务端完全收不到流量。此时的报错会列出代理链、检测第一跳，并提示 `node test` 和 `client set 名称 --chain ""`，详见[故障排查](#13-故障排查)。

### 第 1 步：添加节点

```sh
sudo advanced-wg node import --link 'vless://...'              # 单个分享链接
sudo advanced-wg node import --file links.txt                  # 每行一个链接（也接受 base64 订阅内容）
cat links.txt | sudo advanced-wg node import --file -          # 从标准输入读取
sudo advanced-wg node import --subscription https://example.com/sub   # 下载订阅
sudo advanced-wg node add --name hop2 --protocol socks --address 203.0.113.20 --port 1080
sudo advanced-wg node list
```

`node list` 的真实输出：

```
NAME  PROTOCOL  ADDRESS            NETWORK  SECURITY  ID
hop1  vless     203.0.113.10:443   tcp      reality   90e38201e51f
hop2  socks     203.0.113.20:1080  -        -         49cc8a77c584
```

支持的协议：vless、vmess、trojan、shadowsocks（`ss://`）、socks、http。`node show` 不显示凭据；`node link` 输出包含凭据的完整分享链接；`node test` 测量 TCP 连接延迟（节点不可达时退出码为 5）。订阅由执行命令的进程下载，而不是由服务下载。

### 第 2 步：设为客户端的代理链

```sh
sudo advanced-wg client set c1 --mode xray --chain hop1,hop2   # 第一跳在前；名称或 ID 均可
sudo advanced-wg client show c1                                # 「Relay chain:  hop1 -> hop2」
sudo advanced-wg client set c1 --chain ""                      # 恢复为不经中转的 Xray 连接
```

此时流量路径为 客户端 -> hop1 -> hop2 -> 服务端 Xray 端口。最后一跳必须能访问服务端的 Xray 端口。

### 在线切换中转链

对运行中的客户端修改代理链（或用 `node set` 修改节点）时，会通过 xray 的 API **在线应用**，先建后拆，不重启 xray，也不重建 WireGuard 接口：

- 先添加新出站，把路由切换过去，再删除旧出站；
- 随后引擎把客户端 WireGuard 的监听端口换成一个新的空闲端口，让 WireGuard 在新链路上建立新的 UDP 会话，服务端则通过 WireGuard 正常的漫游机制跟上。

实际效果：在使用真实 xray 26.11.9 的测试中，切换中转链期间，一条 50 毫秒间隔的 UDP 流最长中断约 51 毫秒，也就是最多丢一两个包。`instance status c1` 会显示 `Last apply: hot update`。如果在线应用失败，会用已经写好的配置文件重启 xray（`Last apply: restart`），隧道会短暂中断。详见[热更新与一致性](#热更新与一致性)。

`node set hop1 --address 203.0.113.11` 会更新所有使用 `hop1` 的运行中客户端，并为每个客户端输出一条应用结果。

---

## 6. 教程 D - 服务端入站库

默认情况下，每个启用 Xray 的服务端都会得到一个**自动 VLESS + REALITY 入站**：密钥、short ID 和用户 ID 自动生成，不需要证书，也不需要任何配置。这仍然是默认行为，现有服务端无需改动即可照常工作。

**服务端入站库**面向需要在服务端使用其它方案的运维人员，例如：

- 使用自己的 TLS 证书（VLESS 或 Trojan over TLS），而不是借用其它网站的握手；
- 在服务端前面放置 CDN 或反向代理（WebSocket、HTTPUpgrade 或 XHTTP over TLS），客户端连接 CDN 的地址，直连线路上的 QoS 就不再影响连接；
- 使用其它协议（Shadowsocks 2022、VMess）或传输方式（XHTTP、gRPC），以符合已有的网络策略或配合其它工具。

目的与自动入站相同：在 UDP 被限速或降级的线路上保持 WireGuard 可用，同时每一跳都经过加密，服务端只转发到本机的 WireGuard 端口。

### 服务端入站与中转节点相互独立

| | 中转节点 | 服务端入站 |
|---|---|---|
| 所属 | 客户端（客户端代理链中的出站跳点） | 服务端（客户端所连接的 Xray 入站） |
| 命令行 | `advanced-wg node` | `advanced-wg inbound` |
| TUI | 「中转节点」（`x`） | 「服务端入站」（`i`） |
| network.yaml | `nodes:` | `inbounds:` |

两者分开保存，**不能相互转换**：没有任何命令、菜单项或 YAML 字段能把其中一种变成另一种。中转节点的含义与[教程 C](#5-教程-c---经由节点的中转链) 相同；客户端仍可经由中转节点连接使用入站库入站的服务端。

### 复制，而不是引用

为服务端选择入站库条目时，会把条目的参数**复制**到服务端（`server set s1 --inbound cdn-ws`，或服务端表单中的「Xray 入站」字段）。服务端只把条目名称作为说明信息保存（「复制自 cdn-ws」）。

- 之后修改条目（`inbound set`）不会改变已复制它的服务端。`inbound set` 会列出这些服务端（JSON 中的 `copied_by`）；要使用新参数，请重新复制：`server set s1 --inbound cdn-ws`。
- 删除条目同样不会改变服务端，它们保留各自的副本。
- `server set s1 --inbound auto` 让服务端恢复为自动 VLESS + REALITY 入站（之前的 REALITY 密钥会保留）。
- 如果条目设置了 `port`，复制时也会设置服务端的 Xray 端口，除非同一条命令中给出了 `--xray-port`。常规的端口检查同样适用（不能与服务端口或其它服务端冲突）。

### 协议、传输方式与安全层

| 协议 | 安全层（第一个为默认） | 传输方式（第一个为默认） | 服务端需要提供 | 留空时自动生成 |
|---|---|---|---|---|
| VLESS | `reality` | `tcp`、`xhttp`、`grpc` | 无（目标默认 `www.microsoft.com:443`） | UUID、REALITY 密钥对、short ID、路径 / gRPC 服务名 |
| VLESS | `tls` | `tcp`、`ws`、`httpupgrade`、`xhttp`、`grpc` | `cert_file`、`key_file` | UUID、路径 / 服务名 |
| VLESS | `none`（仅限内网 / 测试） | `tcp`、`ws`、`httpupgrade`、`xhttp`、`grpc` | - | UUID、路径 / 服务名 |
| Trojan | `tls` | `tcp`、`ws`、`httpupgrade`、`xhttp`、`grpc` | `cert_file`、`key_file` | 密码、路径 / 服务名 |
| Trojan | `none`（仅限内网 / 测试） | `tcp`、`ws`、`httpupgrade`、`xhttp`、`grpc` | - | 密码、路径 / 服务名 |
| VMess | `none` 或 `tls` | `tcp`、`ws`、`xhttp` | `tls` 时：`cert_file`、`key_file` | UUID、路径 |
| Shadowsocks 2022 | `none`（协议自带加密） | `tcp` | `method`（默认 `2022-blake3-aes-128-gcm`；另有 `2022-blake3-aes-256-gcm`、`2022-blake3-chacha20-poly1305`） | 密钥（base64，aes-128 为 16 字节，其余 32 字节） |

所有条目的可选字段：

| 字段 | 含义 |
|---|---|
| `port` | 复制此条目的服务端将使用的 Xray TCP 端口（留空 = 沿用服务端的端口） |
| `path`、`host` | ws / httpupgrade / xhttp 的路径（留空自动生成）和 HTTP Host 头；gRPC 时 `path` 是服务名 |
| `alpn` | `tls`：`h2` 和/或 `http/1.1`（拒绝 `h3`） |
| `pin_cert` | `tls`：客户端固定证书的 SHA-256（用于自签名证书，见下文） |
| `reality_dest`、`reality_server_names`、`reality_private_key`、`reality_short_id` | `reality`：目标 `host:port`、服务器名（默认为目标 host）、x25519 私钥（公钥由它推导）、short ID |
| `sni`、`fingerprint` | 客户端发送的服务器名和 uTLS 指纹（`tls`：默认取 Host 头；`reality`：须为服务器名之一，默认第一个；指纹默认 `chrome`） |
| `connect_address`、`connect_port` | 客户端改为连接的地址和端口，代替服务端地址和 Xray 端口（CDN 域名、端口映射） |

### WireGuard 的 UDP 始终经 TCP 传输

与自动入站一样，每个入站库入站都把 WireGuard 的 UDP 承载在 TCP 流中：

- 只提供基于 TCP 的传输方式：原始 TCP、WebSocket、HTTPUpgrade、XHTTP（HTTP/1.1 或 HTTP/2）和 gRPC。不提供 mKCP 和 QUIC，ALPN 中拒绝 `h3`，因此 XHTTP 永远不会协商 HTTP/3。
- VLESS、VMess 和 Trojan 在其 TCP 流内承载 UDP。
- Shadowsocks 2022：服务端入站**只接受 TCP**（关闭 Shadowsocks 原生 UDP）。客户端使用 Xray 的 mux（XUDP）经 TCP 承载 UDP；TCP 本身不做多路复用。

所有组合都用真实 xray（26.11.9）做过端到端测试：WireGuard 的 UDP 经 VLESS + REALITY（XHTTP）、VLESS + TLS（WebSocket）、Trojan + TLS（TCP）、带独立连接地址的 VLESS + TLS（XHTTP）、Shadowsocks 2022（三种加密方式，也包括经中转链）以及 VMess（WebSocket）。

### 第 1 步：添加条目

一个使用 XHTTP 传输的 VLESS + REALITY 条目（不需要证书）：

```sh
sudo advanced-wg inbound add reality-xhttp --protocol vless --network xhttp \
     --reality-dest www.example.com:443
```

实际输出（密钥是随机的；`--lang zh` 时字段名为中文）：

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

`inbound list` 列出整个库，`inbound show 名称` 显示单个条目；凭据和 REALITY 私钥永远不会输出。

### 第 2 步：复制到服务端

```sh
sudo advanced-wg server set s1 --inbound reality-xhttp
sudo advanced-wg server show s1      # "Xray: enabled, 8443/tcp, vless + xhttp + reality, ... (copied from: reality-xhttp)"
```

服务端的 xray 会以新入站重启（入站变更不会在线应用）。固定指向本机 WireGuard 端口的 `freedom` 重定向、`finalRules` 规则和 API 部分与自动入站完全相同。

### 第 3 步：客户端必须重新获取配置

客户端**不会**察觉服务端的 Xray 参数发生了变化。每次修改服务端入站之后（复制条目、`--inbound auto`、更换 Xray 端口、新的 REALITY 密钥、启用 `pin_cert` 时更换证书），请在每个客户端上执行：

```sh
sudo advanced-wg client fetch c1     # TUI：在客户端页面按 f
```

需要这样做且服务端已有客户端时，`server set` 会输出提示（JSON 中为 `warnings`）；TUI 会在服务端页面显示该提示。客户端的代理链会保留。

**0.4 之前版本的客户端**只认识基于原始 TCP 的 VLESS。把服务端切换到其它协议或传输方式的入站库入站之前，请先升级这些客户端；使用自动入站的服务端仍可与旧客户端配合使用。

### TLS 证书

使用 `tls` 时，证书（PEM，完整证书链）和私钥是**服务端上的文件**，以路径给出（`--cert-file`、`--key-file`）。Advanced-WG 不负责申请或续期证书，请使用你常用的工具（ACME 客户端、CDN 源站证书、内部 CA）。

- 服务以自身的权限（root / SYSTEM）读取这些文件。`inbound add|set` 在文件暂时无法读取时会给出警告；文件缺失的服务端在启动 xray 时会失败并给出明确的错误（见 `instance status`、`logs`）。
- xray 在启动时读取这些文件。**续期证书后请重启实例**：`sudo advanced-wg instance restart s1`（例如放在续期工具的部署钩子中）。
- 客户端用系统信任的根证书和 SNI（默认取 Host 头）校验证书。对于**自签名**证书，请设置 `pin_cert`（`--pin-cert`）：客户端在获取配置时固定证书的 SHA-256，不再按根证书校验。启用 `pin_cert` 后，每次更换证书客户端都必须重新获取配置。不存在“跳过证书校验”的选项。

### 放在 CDN 后面

使用 TLS 之上的 `ws`、`httpupgrade` 或 `xhttp` 时，可以在服务端前面放置 CDN 或反向代理：

```
客户端 xray --TLS（CDN 证书）--> cdn.example.com:443（CDN）--TLS（源站证书）--> 服务端 Xray :443
```

1. 创建一个由 CDN 提供服务的域名（此处为 `cdn.example.com`），源站指向服务端。启用 WebSocket 支持（或 CDN 支持 XHTTP 所需的模式）。
2. 在服务端上放置该域名的证书，并让 CDN **用 TLS** 连接源站（通常称为 “full” 模式）。
3. Xray 端口使用 CDN 会转发的端口（很多 CDN 只转发固定的几个 HTTPS 端口，例如 443）。
4. 添加条目，把 CDN 域名同时作为 Host 和**连接地址**，然后复制：

```sh
sudo advanced-wg inbound add cdn-ws --protocol vless --security tls --network ws \
     --cert-file /etc/ssl/example/fullchain.pem --key-file /etc/ssl/example/privkey.pem \
     --host cdn.example.com --connect-address cdn.example.com --port 443
sudo advanced-wg server set s1 --inbound cdn-ws
```

此后客户端连接 `cdn.example.com`（端口：`--connect-port`，默认为服务端的 Xray 端口），而不是服务端地址，并以 `cdn.example.com` 作为 SNI 和 Host。注意：

- 只有 Xray 流量经过 CDN。客户端仍然直接（或经其代理链）从服务端的**服务端口**获取配置，因此 7600/tcp 必须保持可达。
- 不要在 CDN 后面使用 `pin_cert`：客户端看到的是 CDN 的证书，而不是源站证书。
- `connect_address` 不用 CDN 也可以使用，例如服务端可通过另一个名称访问，或经过端口映射（`--connect-port`）。

### Shadowsocks 2022 与 VMess

```sh
sudo advanced-wg inbound add ss2022 --protocol shadowsocks --method 2022-blake3-aes-256-gcm
sudo advanced-wg inbound add vmess-ws --protocol vmess --network ws
```

两者都自带加密，因此允许使用安全层 `none`（VMess 也可以用 `tls`）。Shadowsocks 密钥按加密方式所需的长度自动生成；在 TUI 中修改条目的加密方式时会生成新密钥。

### 明文连接不能用于公网地址

安全层为 `none` 的 VLESS 和 Trojan 以明文传输数据流。与自动入站的 `--xray-security none` 一样，保存这类条目时会给出警告，并且除非服务器地址是内网地址（局域网、回环、CGNAT、`localhost`、`.lan` 等，见[不带加密层的 Xray](#不带加密层的-xray)），客户端会拒绝使用它。凡是可以从互联网访问的场景，请使用 `reality` 或 `tls`。

### 在终端界面中

1. 在主界面打开**服务端入站**（`i`）。`n` 添加条目，`enter`/`e` 编辑，`v` 查看详情（密钥只显示开头），`d` 删除。
2. 表单只显示所选协议、安全层和传输方式相关的字段。凭据、密钥和路径留空即自动生成。保存后会显示警告（证书文件无法读取、明文）。
3. 打开一个服务端并按 `e`。开启「启用 Xray」后，**Xray 入站**字段提供「自动 REALITY（默认）」和入站库中的每个条目；已经持有副本的服务端还会提供「保留当前副本（……复制自 名称）」，并默认选中它。选择某个条目，保存时即复制；只有选择自动 REALITY 时才显示 REALITY 相关字段。
4. 如果服务端已有客户端且其参数发生了变化，服务端页面会提示每个客户端都必须重新获取配置；在每个客户端页面按 `f`。

服务端页面会显示入站（「Xray」）及其来源（「Xray 入站：复制自 ……」）；客户端页面会显示它收到的协议和传输方式。

---

## 7. 教程 E - 用 apply 和 export 做声明式配置

`advanced-wg apply -f network.yaml` 让当前配置与一个 YAML 文件保持一致；`advanced-wg export` 以同样的格式导出当前配置。带注释的完整示例见 [examples/network.yaml](../examples/network.yaml)。

### 示例文件解读

示例文件定义了：

- `settings`：xray 日志级别和语言（路径留空表示自动检测）；
- `servers`：`edge-server`，包括所有端口、网段、`autostart: true` 和 REALITY 设置；机密字段都被注释掉了，因此新建的服务端会自行生成；
- `clients`：`laptop` 用 `join` 接入串加入并设置 `fetch: true`；`office` 逐项写出字段，使用 `token_file`、`mode: xray` 和两跳的 `chain: [hop-link, hop-socks]`；
- `nodes`：`hop-link` 写成分享链接，`hop-socks` 逐项写出字段；
- `inbounds`：三个服务端入站库条目（`reality-xhttp`、放在 CDN 后面的 `cdn-ws`、`ss2022`）；`edge-server` 保持自动 REALITY 入站，被注释掉的 `inbound: cdn-ws` 演示了如何复制条目。

通常一台机器只运行服务端或只运行客户端，示例中把两者都列了出来。

### 预览、应用、重复应用

```sh
advanced-wg apply -f network.yaml --dry-run
```

在空数据目录上对示例文件执行的真实输出（`office` 的令牌改为通过 `token_env` 提供；前面还会先输出两条警告，说明 `cdn-ws` 的示例证书文件无法读取）：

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

然后去掉 `--dry-run` 正式应用。再次应用同一个文件会输出 `No changes.`（apply 是幂等的）。与其它命令一样，修改运行中实例时会等待变更应用完成（见[等待变更生效](#等待变更生效)）。

### 规则

- 服务端、客户端、节点和服务端入站**按名称匹配**（不区分大小写）。尚不存在的条目会被创建。
- 文件中**没有写的字段保持不变**（新建条目时取默认值）。同一个文件重复应用不会产生任何变化（**幂等**）。
- 所有变更在**一个事务**中完成：只要有一个条目无效，就什么都不改。应用顺序为 settings、nodes、inbounds、servers、clients，因此客户端的代理链可以引用同一文件中定义的节点，服务端也可以复制同一文件中定义的入站。
- `--dry-run` 只输出计划的变更（文本格式，或加 `--json`）。`--prune` 还会删除文件中没有的实例、节点和服务端入站（运行中的实例会先停止；服务端保留已删除入站的副本）。可以用 `--prune --dry-run` 先看看会删除什么。
- 未知字段会连同行号一起报错；每个文件只允许一个 YAML 文档。
- 客户端的 `join` 接入串会填入 `server`、`api_port`、`token` 和 `fingerprint`；显式写出的字段优先于接入串。
- 客户端令牌可以直接写（`token`），从文件读取（`token_file`，路径相对于 YAML 文件），或从环境变量读取（`token_env`），三者只能选一。`token_file` / `token_env` 由命令行在把文件发送给服务之前解析。
- 节点可以写成分享链接（`link`；条目名称会覆盖链接中的名称，旁边显式写出的字段会覆盖链接中的值），也可以逐项写字段。客户端的代理链按名称引用节点。
- 服务端的 `xray.inbound: 名称` 在每次 apply 时都会重新复制该条目；`export` 把服务端的副本以 `xray.inbound_copy` 的形式内联写出（见 [servers](#servers)）。
- `-f -` 表示从标准输入读取文件。

### 机密信息与服务端迁移

**机密信息**（令牌、私钥、TLS 证书和私钥、REALITY 私钥和 short ID、Xray UUID、服务端的 peers、节点的 UUID 和密码、服务端入站的 UUID、密码、REALITY 私钥和 short ID）只有 `export --include-secrets` 才会导出。文件中包含它们时会被应用，并由它们推导出公开值（WireGuard 公钥、证书指纹、REALITY 公钥）；不包含时保留现有值（新建的服务端会自行生成）。

借此可以**把服务端以相同身份迁移到另一台机器**：

```sh
# 旧机器
sudo advanced-wg export --include-secrets -o s1-full.yaml
# 通过安全渠道把 s1-full.yaml 复制到新机器，然后：
sudo advanced-wg apply -f s1-full.yaml --dry-run
sudo advanced-wg apply -f s1-full.yaml
sudo advanced-wg instance start s1
```

只要地址（DNS 域名）指向新机器，现有客户端凭已固定的指纹和密钥即可继续使用（导出内容也包含服务端所复制入站的凭据；`cert_file` / `key_file` 指向的证书文件需要另行复制）。这样导出的文件含有私钥，请妥善保管，用完即删。

不带 `--include-secrets` 的普通 `export` 不含机密，可以放进版本库，作为网络配置的文档。

---

## 8. 使用终端界面

```sh
advanced-wg                 # 打开 TUI（连接到服务）
advanced-wg --lang zh       # 界面语言 en | zh（TUI 中按 L 切换）
```

标题栏会显示当前模式：`[服务]`、`[嵌入 - 退出即停止所有实例]` 或 `[未连接]`。

### 启动界面

如果服务未运行，会先显示启动界面，可选择：启动已安装的服务、安装服务、嵌入模式（实例在 TUI 进程内运行，退出即全部停止）、重新连接、退出。如果服务在运行但你没有权限，界面会说明解决办法（已提升权限的终端、sudo，或 `install --group`）。

嵌入模式下，如果还有实例在运行，退出前会先请你确认。在嵌入模式下也可以从“服务”界面安装或启动服务：会先停止嵌入运行的实例，再由服务启动标记为自动启动的实例。

### 各个界面

- **主界面：** 实例列表，以及“中转节点”“服务端入站”“服务”和“设置”四个条目。
- **服务端：** 状态、端口、Xray 入站及其来源（自动 REALITY 或“复制自”某个入站库条目）、已注册客户端列表（`up/down` 选择，`x` 移除）、接入信息（`i`：令牌、指纹、接入串、需放行的端口）、重置令牌（`t`）、日志（`l`）。服务端表单（`e`）中有“Xray 入站”字段（见[教程 D](#在终端界面中)）。
- **客户端：** 状态、服务器、连接方式、代理链、已获取的配置（包括服务端 Xray 入站的协议和传输方式）；连接/断开、获取配置、切换直连/Xray（`m`）。
- **中转节点：** 客户端使用的节点库；导入链接（多行文本框，`ctrl+s` 导入）、订阅、手动添加、编辑、分享链接、测延迟。
- **服务端入站：** 服务端入站库；添加、编辑、详情（密钥只显示开头）、删除。表单只显示所选协议、安全层和传输方式相关的字段。
- **服务：** 服务是否已安装、是否在运行；安装、启动、停止、重启。
- **设置：** 语言、xray 路径、wg-quick / wireguard.exe 路径、wg 路径、Xray 日志级别。界面上还会显示检测到的数据目录、xray 路径和版本，以及 WireGuard 工具（“已找到”或错误原因）。服务模式下，这些路径由服务进程检查和使用。
- **日志查看：** 实例日志，自动跟随新内容。

### 典型流程

1. **服务端机器**：按 `n` 新建服务端 -> 保存 -> `s` 启动 -> `i` 查看接入信息（令牌、指纹、接入串、需放行的端口）。
2. **客户端机器**：按 `c` 新建客户端 -> 填写服务器地址（或粘贴接入串）、服务端口、令牌（指纹可选）-> 保存后自动获取配置。
3. **代理链（可选）**：在主界面按 `x` 进入「中转节点」添加节点，然后在客户端页面按 `e`，把「连接方式」设为「Xray 代理」，并在「代理链」中选择一个或多个节点（选择顺序即跳点顺序），保存。
4. **连接**：在客户端页面按 `s`。随时可以按 `m` 在直连和 Xray 之间切换。
5. **其它服务端入站（可选）**：在服务端机器上按 `i` 进入「服务端入站」添加条目，并在服务端表单的「Xray 入站」字段中选择它；然后在每个客户端页面按 `f` 重新获取配置。

### 快捷键

| 页面 | 按键 |
|---|---|
| 启动界面（服务未运行） | `up/down` 选择、`enter` 执行、`s` 启动已安装的服务、`i` 安装、`e` 嵌入模式、`r` 重新连接、`q` 退出 |
| 主界面 | `up/down`（或 `k/j`）选择、`enter` 打开、`n` 新建服务端、`c` 新建客户端、`s` 启停、`d` 删除、`x` 中转节点、`i` 服务端入站、`L` 切换语言、`q` 退出；「服务」和「设置」条目用 `enter` 打开 |
| 服务端 | `s` 启停、`e` 编辑、`i` 接入信息、`t` 重置令牌、`up/down` 选择客户端、`x` 移除客户端、`l` 日志、`esc` 返回 |
| 客户端 | `s` 连接/断开、`f` 获取配置、`m` 切换直连/Xray、`e` 编辑、`l` 日志、`esc` 返回 |
| 中转节点 | `a` 导入链接、`u` 订阅、`n` 手动添加、`enter`/`e` 编辑、`v` 分享链接、`t` 测延迟、`d` 删除、`esc` 返回 |
| 服务端入站 | `n` 添加、`enter`/`e` 编辑、`v` 详情、`d` 删除、`esc` 返回 |
| 服务 | `i` 安装、`s` 启动、`t` 停止、`r` 重启、`esc` 返回 |
| 日志查看 | `up/down/pgup/pgdn` 滚动、`g`/`G` 顶部/底部、`esc` 返回 |
| 表单 | `tab/up/down` 切换字段、`left/right/空格` 选择、`enter` 下一项/提交、`ctrl+s` 保存、`esc` 取消 |
| 确认框 | `y`/`enter` 确认、`n`/`esc` 取消 |

在任何界面按 `ctrl+c` 都会退出（嵌入模式下同样先确认）。界面装饰全部使用 ASCII 字符（无 emoji、无宽度歧义符号），在旧版 Windows 控制台和中文环境终端中显示一致、不会错位或乱码。

---

## 9. 日常运维

### 日志

```sh
sudo advanced-wg logs c1                 # 实例日志的最后 100 行
sudo advanced-wg logs c1 -n 500          # 更多历史
sudo advanced-wg logs c1 -f              # 持续跟踪，直到 Ctrl+C
```

实例日志包括 WireGuard 和 xray 的事件（xray 的详细程度：`settings set --xray-log-level warning|info|debug|error|none`，会自动应用到运行中的实例）。服务日志是另外的：`journalctl -u advanced-wg`（Linux）、`/var/log/advanced-wg.log`（macOS）、`%ProgramData%\advanced-wg\service.log`（Windows）。

### 状态与同步字段

```sh
sudo advanced-wg instance list           # 所有实例：NAME KIND INTERFACE STATE SYNC AUTOSTART ID
sudo advanced-wg instance status c1      # 单个实例的详细状态
```

运行中客户端的示意输出（以英文输出为例，具体数值取决于你的实例）：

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

`state.json` 描述的是**期望状态**；每一次保存的、会影响运行的修改都会让该实例的**代数（generation）**加一：

| 字段（JSON） | 含义 |
|---|---|
| `desired_generation` | 已保存配置的代数 |
| `applied_generation` | 运行中实例已应用的代数 |
| `in_sync` | 两者是否相等（文本输出：`in sync`、`in sync (with errors)`、`applying`、`error`） |
| `apply_method` | 上一次变更的应用方式：`start`、`hot`（在线应用，不重启）、`restart`、`none`（无需运行时变更） |
| `last_error` | 最近一次应用错误（如有） |

STATE 列还可能显示 `running (xray down)`（xray 意外退出，正在重启）或 `busy`（有操作正在进行）。

### 等待变更生效

修改运行中实例的命令（`server set`、`client set|fetch`、`node set`、`server remove-peer`、`apply`）会等待服务应用完成（最多 60 秒），并输出应用方式，例如 `Applied to the running instance (method: hot update).`。`--no-wait` 立即返回（`Saved; the running instance is applying it.`）。如果应用失败或 60 秒内没有完成，退出码为 1；无论哪种情况，变更本身都已保存。服务未运行时，变更保存到 `state.json`，在服务启动该实例时生效。

### 自动启动

```sh
sudo advanced-wg instance enable c1      # 随服务启动
sudo advanced-wg instance disable c1     # 不随服务启动
```

同一个标记也可以通过 `server|client create|set` 的 `--autostart[=false]`，或 `network.yaml` 中的 `autostart:` 设置。

### 服务重启与崩溃

- 服务启动时，会先关闭未运行实例遗留下来的 WireGuard 接口，再启动标记为自动启动的实例。
- xray 子进程随服务一起退出：Windows 上它们位于设置了 `KILL_ON_JOB_CLOSE` 的 Job 对象中，Linux 上设置了 `Pdeathsig` = SIGKILL。macOS 上（以及作为所有系统上的第二道保障）会用 `<数据目录>/run` 中的 PID 文件清理崩溃后残留的进程；只有在核对了可执行文件、命令行和启动时间之后，才会结束对应进程。
- xray 进程意外退出会自动重启。
- 服务本身崩溃后由服务管理器拉起：systemd 的 `Restart=on-failure`、launchd 的 `KeepAlive`、Windows 的恢复操作（5 秒 / 10 秒 / 30 秒）。

### 文件位置

| 路径（位于数据目录中） | 内容 |
|---|---|
| `state.json` | 全部配置，含私钥（权限 0600） |
| `state.lock` | 跨进程文件锁 |
| `wg/<接口名>.conf` | 生成的 WireGuard 配置（权限 0600） |
| `xray/` | 生成的 xray 配置（使用前先用 `xray run -test` 校验） |
| `run/` | PID 文件和运行锁（同一时间只有一个进程运行实例） |
| `bin/` | 可选：存放 xray 程序的位置（会被自动查找） |
| `service.log` | 仅 Windows：服务日志 |

所有配置文件都由程序生成和维护，请勿手动修改（会被覆盖）。

### 说明与限制

- 服务模式下，实例的运行与 TUI 和命令行无关，退出 TUI 不会停止任何实例；嵌入模式下，退出 TUI 即停止所有实例。
- 服务端默认不开启 IP 转发，客户端之间互访需自行开启（Linux：`net.ipv4.ip_forward=1`）。
- 仅支持 IPv4 VPN 网段。
- 服务未运行时，配置类命令会直接修改数据目录，而该目录只有 root / 管理员可写，因此请以相同权限执行这些命令。
- macOS 上 `wg-quick` 使用 `utunN` 接口，`awg0` 对应的真实接口名记录在 `/var/run/wireguard/awg0.name` 中。

---

## 10. 命令行参考

```
advanced-wg [全局参数]                          打开 TUI
advanced-wg [全局参数] <命令> [参数]            执行命令（绝不弹出交互提示）
advanced-wg help [命令]  |  advanced-wg <命令> --help
```

命令从不提问，可以放心用在脚本里。破坏性操作必须加 `--yes`。实例、节点和服务端入站既可以用**名称**也可以用 **ID** 指定；如果一个名称匹配到多项，请改用 ID（`instance list` / `node list` / `inbound list` 中可以看到）。`server|client create` 加上 `--if-not-exists` 后，脚本可以重复执行：条目已存在时会输出它并以 0 退出。

### 全局参数与环境变量

| 参数 | 环境变量 | 含义 |
|---|---|---|
| `--data 目录` | `ADVANCED_WG_HOME` | 服务未运行时使用的数据目录（默认：系统数据目录） |
| `--lang en\|zh` | `ADVANCED_WG_LANG` | 语言（默认：已保存的设置，否则英文） |
| `--socket 端点` | `ADVANCED_WG_SOCKET` | 服务的控制端点（默认值见[控制端点与权限](#控制端点与权限)） |
| | `ADVANCED_WG_TOKEN` | 供 `client create` 使用的接入令牌 |

全局参数放在命令之前；`--data` 和 `--socket` 也可以放在命令之后。

### server

```
advanced-wg server create --name 名称 [选项] [--if-not-exists] [--json]
advanced-wg server set 名称 [选项] [--no-wait] [--json]
advanced-wg server show 名称 [--json]            令牌、指纹、端口、需放行的端口、接入串模板
advanced-wg server join-url 名称 --host 地址 [--port 端口] [--json]
advanced-wg server token 名称 [--regenerate --yes] [--json]
advanced-wg server peers 名称 [--json]           已注册客户端及实时统计（需要服务）
advanced-wg server remove-peer 名称 客户端 --yes [--no-wait] [--json]
                                                 客户端 = 客户端名称、VPN IP 或公钥
```

`create` / `set` 的选项：

| 选项 | 含义 | 默认值 |
|---|---|---|
| `--name 名称` | 实例名称（`set` 时为改名） | |
| `--iface 名称` | WireGuard 接口 | 第一个空闲的 `awgN` |
| `--api-port 端口` | 配置下发服务的 TCP 端口 | 7600 |
| `--wg-port 端口` | WireGuard UDP 端口 | 51820 |
| `--subnet CIDR` | VPN 网段（服务端为 `.1`） | 10.66.0.0/24 |
| `--mtu N` | MTU | 1420 |
| `--xray` / `--no-xray` | 启用或停用 Xray 入站 | 启用 |
| `--xray-port 端口` | Xray TCP 端口 | 8443 |
| `--inbound 名称\|ID\|auto` | 把[服务端入站库](#inbound)中的条目复制到服务端，或用 `auto` 表示自动 VLESS + REALITY 入站；条目自带端口时会设置 Xray 端口，除非给出了 `--xray-port` | auto |
| `--xray-security S` | 自动入站：`reality` 或 `none`（仅限内网/测试） | reality |
| `--reality-dest 主机:端口` | 自动入站：REALITY 目标（真实的 TLS 1.3 站点） | www.microsoft.com:443 |
| `--reality-sni 名称` | 自动入站：REALITY 服务器名 | www.microsoft.com |
| `--autostart[=false]` | 随服务启动 | false |
| `--if-not-exists` | （`create`）服务端已存在时输出它并以 0 退出 | |

### client

```
advanced-wg client create --name 名称 (--join 接入串 | --server 地址 [--api-port 端口]
      (--token-file 文件|- | 环境变量 ADVANCED_WG_TOKEN) [--fingerprint SHA256])
      [--mode direct|xray] [--local-port 端口] [--chain n1,n2] [--autostart]
      [--fetch] [--if-not-exists] [--json]
advanced-wg client set 名称 [选项] [--no-wait] [--json]
advanced-wg client fetch 名称 [--no-wait] [--json]
advanced-wg client show 名称 [--json]
```

| 选项 | 含义 |
|---|---|
| `--join 接入串` | 接入串 `advwg://<令牌>@<地址>:<端口>?fp=<sha256>`；一次填好地址、端口、令牌和指纹 |
| `--server 地址` | 服务器地址 |
| `--api-port 端口` | 服务端配置下发端口（默认 7600） |
| `--token-file 文件` | 从文件读取接入令牌（`-` 表示标准输入） |
| `--token 令牌` | 在命令行中给出令牌——不推荐：本机其他用户可见 |
| `--fingerprint 指纹` | 固定服务端证书指纹（默认：首次获取时信任并固定） |
| `--mode direct\|xray` | WireGuard 直连 UDP，或经 Xray 传输（默认 direct） |
| `--local-port 端口` | Xray 隧道的本地 UDP 端口（默认 51821） |
| `--chain n1,n2` | 中转节点，名称或 ID，第一跳在前（`""` 表示清空） |
| `--iface 名称` | WireGuard 接口 |
| `--autostart[=false]` | 随服务启动 |
| `--fetch` | （`create`）创建后立即从服务端获取配置 |
| `--if-not-exists` | （`create`）客户端已存在时输出它并以 0 退出 |

**接入串与令牌来源。** `advanced-wg server join-url 名称 --host 地址` 输出 `advwg://<令牌>@<地址>:<端口>?fp=<sha256>`（未指定 `--port` 时端口为服务端的服务端口），`client create --join 接入串` 直接使用它。接入串里包含接入令牌，请像对待密码一样传递。`client create` 的令牌来源按推荐程度依次为：`--join`、`--token-file 文件`（`-` 表示标准输入）、环境变量 `ADVANCED_WG_TOKEN`；`--token` 也能用，但令牌会出现在进程列表中。

### node

```
advanced-wg node import (--link 链接 | --file 文件 | --file - | --subscription URL) [--json]
advanced-wg node add --name 名称 --protocol 协议 --address 地址 --port 端口 [字段] [--json]
advanced-wg node set 节点 [字段] [--no-wait] [--json]
advanced-wg node list [--json]
advanced-wg node show 节点 [--json]       （不显示凭据）
advanced-wg node link 节点 [--json]       分享链接（含凭据）
advanced-wg node test 节点 [--json]       TCP 连接延迟
advanced-wg node delete 节点 --yes [--json]
```

字段（与 TUI 节点表单一一对应）：`--name`、`--protocol`（vless | vmess | trojan | shadowsocks | socks | http）、`--address`、`--port`、`--uuid`、`--password`、`--username`、`--method`、`--alter-id`、`--flow`、`--network`（tcp | ws | grpc | httpupgrade | xhttp）、`--security`（none | tls | reality）、`--sni`、`--alpn`、`--fingerprint`、`--public-key`、`--short-id`、`--spider-x`、`--path`、`--host`、`--allow-insecure[=false]`。修改节点会同步更新所有正在使用它的运行中客户端。节点只用作中转跳点；服务端入站有独立的命令组（见下文），不能与节点相互转换。

### inbound

```
advanced-wg inbound add|create [名称] --protocol 协议 [字段] [--json]
advanced-wg inbound set|update 入站 [字段] [--json]
advanced-wg inbound list|ls [--json]
advanced-wg inbound show|info 入站 [--json]      （不显示凭据和 REALITY 私钥）
advanced-wg inbound delete|rm 入站 --yes [--json]
advanced-wg server create|set 名称 --inbound 入站|auto
```

服务端入站库（见[教程 D](#6-教程-d---服务端入站库)）。`入站` 可以是名称或 ID。服务端复制条目：`inbound set` 和 `inbound delete` 不会改变已复制它的服务端（`inbound set` 会列出这些服务端）。退出码：字段或组合无效为 2，条目不存在为 3，名称重复为 8。

| 字段 | 含义 |
|---|---|
| `--name 名称` | 条目名称（唯一，不区分大小写；`auto` 为保留名称） |
| `--protocol 协议` | `vless`、`vmess`、`trojan` 或 `shadowsocks` |
| `--port 端口` | 复制此条目的服务端将使用的 Xray TCP 端口（`0` 或不写：沿用服务端的 `--xray-port`） |
| `--uuid ID` | vless / vmess 用户 ID（不写则自动生成） |
| `--password 密码` | trojan 密码，或 base64 编码的 Shadowsocks 2022 密钥（不写则自动生成） |
| `--method 方式` | `2022-blake3-aes-128-gcm`、`2022-blake3-aes-256-gcm` 或 `2022-blake3-chacha20-poly1305` |
| `--network 传输` | `tcp`、`ws`、`httpupgrade`、`xhttp` 或 `grpc`（可用值取决于协议和安全层） |
| `--path 路径` | ws / httpupgrade / xhttp 的路径，或 gRPC 服务名（不写则自动生成） |
| `--host 主机` | HTTP Host 头（ws / httpupgrade / xhttp） |
| `--security 安全层` | `none`、`tls` 或 `reality` |
| `--cert-file 文件`、`--key-file 文件` | `tls`：服务端上的 PEM 证书和私钥文件 |
| `--alpn 列表` | `tls`：`h2` 和/或 `http/1.1`（拒绝 `h3`） |
| `--pin-cert[=false]` | `tls`：客户端固定证书的 SHA-256（用于自签名证书） |
| `--reality-dest 主机:端口` | `reality`：目标（默认 `www.microsoft.com:443`） |
| `--reality-server-names 列表` | `reality`：逗号分隔的服务器名（默认为目标 host） |
| `--reality-private-key 私钥` | `reality`：x25519 私钥（不写则自动生成；公钥由它推导） |
| `--reality-short-id 十六进制` | `reality`：short ID（不写则自动生成） |
| `--connect-address 主机` | 客户端改为连接的地址，代替服务端地址（例如 CDN 域名） |
| `--connect-port 端口` | 客户端连接的端口（默认为服务端的 Xray 端口） |
| `--sni 名称` | 客户端发送的服务器名（`tls`：默认取 Host 头；`reality`：须为服务器名之一） |
| `--fingerprint 指纹` | 客户端使用的 uTLS 指纹（默认 `chrome`） |

`inbound list` 的实际输出：

```
NAME           PROTOCOL     NETWORK  SECURITY  PORT  CONNECT ADDRESS  ID
cdn-ws         vless        ws       tls       443   cdn.example.com  917aa1ef88de
ss2022         shadowsocks  tcp      none      -     -                71f2240c41c3
reality-xhttp  vless        xhttp    reality   -     -                fb7867d31b9f
```

### instance、logs、settings

```
advanced-wg instance list [--json]
advanced-wg instance status [名称] [--json]               运行状态、同步状态（需要服务）
advanced-wg instance start|stop|restart 名称 [--json]     （需要服务）
advanced-wg instance enable|disable 名称 [--json]         是否随服务启动
advanced-wg instance delete 名称 --yes [--json]

advanced-wg logs 名称 [-f|--follow] [-n|--lines N]        （需要服务；默认 100 行）

advanced-wg settings show [--json]
advanced-wg settings set [--xray-path 路径] [--wg-quick-path 路径] [--wg-path 路径]
                         [--xray-log-level warning|info|debug|error|none] [--lang en|zh] [--json]
```

`settings set` 中路径为空（`""`）表示自动检测。Windows 上 `--wg-quick-path` 指的是 `wireguard.exe` 的路径。

### apply、export、install、uninstall、service、version

```
advanced-wg apply -f 文件|- [--dry-run] [--prune] [--no-wait] [--json]
advanced-wg export [-o 文件] [--include-secrets] [--json]
advanced-wg install [--data 目录] [--lang en|zh] [--group 组名] [--no-start]
                    [--import-from 目录] [--dry-run [--os linux|darwin|windows]]
advanced-wg uninstall [--purge --yes]
advanced-wg service [--group 组名] [--sddl SDDL]
advanced-wg service status [--json]
advanced-wg service start|stop|restart
advanced-wg info [--json]
advanced-wg version [--json]
```

install、uninstall 和 service 的说明见[安装选项](#安装选项)。

### 退出码

| 退出码 | 含义 |
|---|---|
| 0 | 成功 |
| 1 | 一般错误（包括变更未能成功应用） |
| 2 | 用法错误 |
| 3 | 未找到 |
| 4 | 鉴权失败 |
| 5 | 网络不通 |
| 6 | 服务未运行 |
| 7 | 权限不足 |
| 8 | 冲突（名称、端口或接口重复） |

### JSON 输出

查询类和修改类命令都支持 `--json`。下面的格式是**稳定的**：以后可能增加字段，但已有字段的名称和含义不变。时间均为 RFC 3339 格式；标注 "omitted if empty" 的字段在取零值时省略。输出中绝不包含 WireGuard 私钥、预共享密钥、TLS 私钥、REALITY 私钥或客户端接入令牌（只有 `server show` 会输出服务端自己的接入令牌，因为客户端加入时需要它）。服务端入站的凭据（UUID、密码、Shadowsocks 密钥、REALITY 私钥）同样不会输出。错误不以 JSON 输出：以 `error: <消息>` 的形式写到 stderr，并通过退出码体现。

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
             "method", "path", "host", "sni", "cert_file", "key_file", "pin_cert": bool,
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
             "fingerprint"} (fetch only), "apply": Apply (omitted if not applicable),
             "warnings": [string] (omitted if none; server set adds a note when the clients
             must fetch their config again)}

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
             "flow", "network", "security", "sni", "alpn", "fingerprint", "public_key",
             "short_id", "spider_x", "path", "host", "allow_insecure", "has_credentials": bool}
            (optional fields omitted if empty; UUID and password are never shown: use node link)
            node list = [Node]; node show / node add = Node
node import          {"added": [Node], "errors": [string]}
node set             {"node": Node, "apply": [Apply] (running clients using the node)}
node link            {"id", "name", "link"}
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
                      "running_instances": int}
version              {"version", "os", "arch"}
```

示例：在脚本中等待客户端同步完成。

```sh
until advanced-wg instance status c1 --json | jq -e '.status.in_sync' >/dev/null; do sleep 1; done
```

---

## 11. network.yaml 参考

文件最多有五个顶层键：`settings`、`servers`、`clients`、`nodes`、`inbounds`。标注“机密”的字段只有 `export --include-secrets` 才会导出。规则见[教程 E](#7-教程-e---用-apply-和-export-做声明式配置)。

### settings

| 字段 | 含义 |
|---|---|
| `xray_path` | xray 路径（空 = 自动检测） |
| `wg_quick_path` | wg-quick 路径（Windows 上为 wireguard.exe 的路径；空 = 自动检测） |
| `wg_path` | wg 路径（空 = 自动检测） |
| `xray_log_level` | `warning`、`info`、`debug`、`error` 或 `none` |
| `language` | `en` 或 `zh` |

### servers

| 字段 | 含义 |
|---|---|
| `name` | 实例名称（匹配依据） |
| `interface` | WireGuard 接口（默认：第一个空闲的 `awgN`） |
| `api_port` | 配置下发服务的 TCP 端口（HTTPS，证书指纹固定） |
| `wg_port` | WireGuard UDP 端口 |
| `subnet` | VPN 网段；服务端为 `.1` |
| `mtu` | MTU |
| `autostart` | 随服务启动 |
| `xray.enabled` | 接受经 Xray 承载的 WireGuard |
| `xray.port` | Xray TCP 端口 |
| `xray.security` | 自动入站：`reality` 或 `none`（仅限内网/测试） |
| `xray.reality_dest` | 自动入站：REALITY 目标 `主机:端口`（真实的 TLS 1.3 站点） |
| `xray.reality_sni` | 自动入站：REALITY 服务器名 |
| `xray.inbound` | 要复制到服务端的 `inbounds:` 条目名称，或 `auto` 表示自动 VLESS + REALITY 入站。每次 apply 都会重新复制该条目，因此服务端与文件中写的条目保持一致 |
| `xray.inbound_copy` | 以内联形式写出的服务端入站副本：`from`（来源条目名称，仅作说明）加上 [inbounds](#inbounds) 条目中除 `name` 和 `port` 以外的字段（端口为 `xray.port`）。没有写的字段保留当前副本的值。`export` 总是写成这种形式；`inbound` 与 `inbound_copy` 只能给出一个 |
| `token` | 机密：客户端使用的接入令牌 |
| `private_key` | 机密：WireGuard 私钥（base64） |
| `tls_cert`、`tls_key` | 机密：配置下发服务的 PEM 证书和私钥 |
| `xray_uuid` | 机密：VLESS 用户 ID |
| `reality_private_key`、`reality_short_id` | 机密：REALITY 私钥（x25519，base64url）和 short ID |
| `peers` | 机密：已注册的客户端（`[]` 表示没有） |

### clients

| 字段 | 含义 |
|---|---|
| `name` | 实例名称（匹配依据） |
| `interface` | WireGuard 接口 |
| `join` | 接入串 `advwg://...`；填入 server、api_port、token、fingerprint |
| `server` | 服务器地址 |
| `api_port` | 服务端配置下发端口 |
| `fingerprint` | 固定的证书指纹（sha256 十六进制；空 = 首次获取时信任并固定） |
| `mode` | `direct` 或 `xray` |
| `local_port` | Xray 模式下 WireGuard 发往的本地 UDP 端口 |
| `chain` | 中转节点名称，第一跳在前 |
| `autostart` | 随服务启动 |
| `fetch` | 客户端还没有配置时，从服务端获取 |
| `token` / `token_file` / `token_env` | 接入令牌：直接写出（机密）、从相对于 YAML 文件的文件读取，或从环境变量读取 |
| `private_key` | 机密：WireGuard 私钥（base64） |

### nodes

| 字段 | 含义 |
|---|---|
| `name` | 节点名称（匹配依据；覆盖链接中的名称） |
| `link` | 分享链接（`vless://`、`vmess://`、`trojan://`、`ss://`、`socks://`、`http://`） |
| `protocol` | `vless`、`vmess`、`trojan`、`shadowsocks`、`socks` 或 `http` |
| `address`、`port` | 节点地址和端口 |
| `uuid`、`password` | 机密：凭据 |
| `username`、`method`、`alter_id`、`flow` | 协议参数 |
| `network` | `tcp`、`ws`、`grpc`、`httpupgrade` 或 `xhttp` |
| `security` | `none`、`tls` 或 `reality` |
| `sni`、`alpn`、`fingerprint`、`allow_insecure` | TLS 参数 |
| `public_key`、`short_id`、`spider_x` | REALITY 参数 |
| `path`、`host` | 传输路径和 Host 头 |

### inbounds

服务端入站库（见[教程 D](#6-教程-d---服务端入站库)）。它与 `nodes:` 相互独立；条目不能用作中转节点，反之亦然。`--prune` 会删除文件中没有的条目；服务端保留各自的副本。

| 字段 | 含义 |
|---|---|
| `name` | 条目名称（匹配依据；`auto` 为保留名称） |
| `protocol` | `vless`、`vmess`、`trojan` 或 `shadowsocks` |
| `port` | 复制此条目的服务端将使用的 Xray TCP 端口（不写：沿用服务端的 `xray.port`） |
| `uuid` | 机密：vless / vmess 用户 ID（新建时不写则自动生成） |
| `password` | 机密：trojan 密码，或 Shadowsocks 2022 密钥（base64） |
| `method` | Shadowsocks 2022 加密方式 |
| `network` | `tcp`、`ws`、`httpupgrade`、`xhttp` 或 `grpc` |
| `path`、`host` | 传输路径（gRPC 时为服务名）和 HTTP Host 头 |
| `security` | `none`、`tls` 或 `reality` |
| `cert_file`、`key_file`、`alpn`、`pin_cert` | TLS：服务端上的证书和私钥文件、ALPN（`h2`、`http/1.1`）、证书固定 |
| `reality_dest`、`reality_server_names` | REALITY 目标和服务器名 |
| `reality_private_key`、`reality_short_id` | 机密：REALITY 私钥（x25519，base64url）和 short ID |
| `connect_address`、`connect_port` | 客户端改为连接的地址和端口，代替服务端的地址（CDN） |
| `sni`、`fingerprint` | 客户端发送的服务器名和 uTLS 指纹 |

允许的组合见[协议、传输方式与安全层](#协议传输方式与安全层)。同一个文件中的应用顺序为 settings、nodes、inbounds、servers、clients，因此服务端可以复制同一文件中定义的条目。

### 精简示例

```yaml
settings:
  xray_log_level: warning
  language: zh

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
      inbound: cdn-ws                   # 复制下面的入站库条目

clients:
  - name: office
    server: 203.0.113.1
    token_file: secrets/office.token    # 相对于本文件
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

## 12. 内部机制

### 热更新与一致性

`state.json` 描述的是**期望状态**。每一次保存的、会影响运行的修改都会让该实例的**代数（generation）**加一。每个实例有一个应用队列（300 毫秒防抖，只应用最新一代），负责让运行中的实例追上期望状态。

**Xray**

- xray 配置每次都会重新生成，先用 `xray run -test` 校验，再原子替换。
- 只涉及出站和路由的变更（例如更换中转链、修改节点、重新获取服务端的 Xray 参数）通过 `xray api` 命令**在线应用**，顺序为先建后拆：`ado`（添加出站）-> `adrules -append` -> `rmrules` -> `rmo`（删除旧出站）。
- 出站 tag 的格式为 `logical#hash8`。哈希也覆盖经 `dialerProxy` 引用的 tag，所以改动其中一跳时，所有经由它拨号的出站都会重建。
- 每次变更后以及每 60 秒，会把运行中的 xray 与模型做比对（`lso`、`lsi`、`lsrules`），发现偏差就修复。
- 在线应用的任何一步失败，或者变更涉及监听、日志、API 或入站设置时，会用已经写好的配置文件重启 xray。
- 没有以库的形式引入 xray-core（它是 MPL-2.0 协议），只调用它的命令行。
- 实测发现：出站被删除后，xray 仍会让已有的 UDP 会话继续走这个出站；而 WireGuard 的五元组本身不会变化。因此在线切换中转链后，引擎会把客户端 WireGuard 的监听端口换成一个新的空闲端口：新的源端口会在新链路上建立新会话，服务端则通过 WireGuard 正常的漫游机制跟上。在使用真实 xray 26.11.9 的测试中，切换中转链期间，一条 50 毫秒间隔的 UDP 流最长中断约 51 毫秒。

**WireGuard**

- peer 和 endpoint 通过 wgctrl 修改（Linux 上走 netlink，macOS 上走 wireguard-go 的 UAPI socket，Windows 上走 WireGuardNT），失败时退回到 `wg` 命令。接口的启停仍使用 `wg-quick` / WireGuard 隧道服务。
- 客户端在直连和 Xray 之间切换时，只会启动或停止 xray 并修改 peer 的 endpoint，不会重建接口（这也是这类客户端始终使用 MTU 1280 的原因）。

**状态。** `instance status`（及其 `--json`）会显示 `desired_generation`、`applied_generation`、`in_sync`、`apply_method`（`start`、`hot`、`restart` 或 `none`）和 `last_error`。修改运行中实例的命令会等待变更应用完成，除非加了 `--no-wait`。

### 进程守护

- xray 子进程随服务一起退出：Windows 上它们位于设置了 `KILL_ON_JOB_CLOSE` 的 Job 对象中，Linux 上设置了 `Pdeathsig` = SIGKILL。
- 所有系统上都会用 `<数据目录>/run` 中的 PID 文件清理崩溃后残留的进程（macOS 上这是唯一的机制）。只有在核对了可执行文件、命令行和启动时间之后，才会结束对应进程。
- 服务启动时，会先关闭未运行实例遗留下来的 WireGuard 接口，再启动标记为自动启动的实例（用 `instance enable|disable` 控制）。
- xray 进程意外退出会自动重启。

### 安全设计

- 配置下发服务使用自签名 TLS 证书 + **证书指纹固定**：客户端可填写服务端显示的指纹（接入串中已包含）；留空则首次连接时信任并固定（TOFU），之后指纹不符将拒绝连接。
- 客户端只上传 WireGuard **公钥**，私钥不离开客户端。
- 令牌常量时间比较；1 分钟内失败 5 次封禁来源 IP 5 分钟。重置令牌不影响已注册客户端。
- 每个客户端独立的预共享密钥；在服务端移除客户端立即生效。
- `state.json`（含私钥）及所有生成的配置文件权限均为 0600。系统数据目录在 Linux/macOS 上为 0700、属主 root，在 Windows 上通过 ACL 限定为仅 SYSTEM 和 Administrators 可访问。
- 本地控制 API 默认只接受 root / 管理员（Linux/macOS 上也可在安装时指定一个组），详见[控制端点与权限](#控制端点与权限)。命令行的 JSON 输出中绝不包含私钥或客户端令牌。
- 服务器地址为公网地址时，不允许使用不带加密层的 Xray（自动入站的 `none`，或使用 VLESS / Trojan 且为 `none` 的入站库入站），详见[不带加密层的 Xray](#不带加密层的-xray)。Shadowsocks 2022 和 VMess 自带加密。
- 使用 TLS 的服务端入站，其证书按客户端信任的根证书校验；自签名证书则按 SHA-256 固定（`pin_cert`）；不存在跳过校验的选项。与自动入站一样，每个入站库入站都经 TCP 承载 WireGuard 的 UDP，并且只能到达服务端本机的 WireGuard 端口。

---

## 13. 故障排查

错误信息以英文输出为例；切换为中文后会显示对应的中文提示。

| 现象 | 原因与解决办法 |
|---|---|
| `permission denied`，退出码 **7** | 控制端点只允许 root / 管理员访问。Windows：用“以管理员身份运行”打开终端。Linux/macOS：使用 `sudo`，或用 `install --group 组名` 重新安装，把自己加入该组后重新登录。服务未运行时，配置类命令同样需要这些权限才能写数据目录（也可以用 `--data 目录`）。 |
| `the Advanced-WG service is not running ...`，退出码 **6** | 运行类命令需要服务。用 `advanced-wg service status` 检查；用 `advanced-wg service start` 启动，或用 `advanced-wg install` 安装。Linux：`systemctl status advanced-wg`、`journalctl -u advanced-wg`。macOS：`launchctl print system/com.alanwine.advanced-wg`、`/var/log/advanced-wg.log`。Windows：`%ProgramData%\advanced-wg\service.log`。 |
| `WireGuard tool wireguard.exe not found; please install WireGuard ...`（或 `wg-quick` / `wg`） | 安装 WireGuard 工具（见[安装](#2-安装)），或指定路径：`settings set --wg-quick-path 路径 --wg-path 路径`。Linux 上还要检查内核模块（`modprobe wireguard`）。 |
| `xray not found: install Xray-core and put it in PATH or next to this program, or set its path in Settings` | **服务**找不到 xray。把它放在已安装程序的同目录，或执行 `settings set --xray-path <完整路径>`。只加到你自己的用户 `PATH` 是不够的。注意：使用中转链的 Xray 模式客户端，获取配置时也需要 xray。 |
| `xray path from settings does not exist: ...` | `--xray-path` 设置的路径不对；改正它，或用 `settings set --xray-path ""` 清空。 |
| `certificate fingerprint mismatch! expected ..., got ...`，退出码 **4** | 服务端证书与已固定的不一致：服务端实例被重建过，或连接被人拦截。如果服务端确实换了，请重新获取接入串并重建客户端（或设置 `--fingerprint`）。令牌错误或已被重置时也返回退出码 4；失败 5 次后来源 IP 会被封禁 5 分钟。 |
| 冲突，退出码 **8**（`an instance named "s1" already exists`、`service port 7600 (TCP) is already used by instance "s1"`、`interface name awg0 is already used by another instance`） | 换一个名称、端口或接口，脚本中可以使用 `--if-not-exists`。同时确认没有其它程序占用该端口。 |
| 退出码 **5** | 网络不通：无法访问服务端的服务端口（或节点）。检查地址、防火墙和云安全组。 |
| `经由代理链获取配置失败（本机 -> hop1 [...] -> 服务端 主机:7600）：连接服务端失败: Post "https://主机:7600/v1/register": EOF ...`，退出码 **5** | 客户端设置了代理链，获取配置也经过代理链，而链上某一跳失败了：连接根本没有到达服务端（在服务端或本机按 7600 端口抓包都看不到）。报错会说明第一跳能否建立 TCP 连接。用 `advanced-wg node test 节点` 逐个检查节点，修复或替换（`node set`），或者去掉代理链再获取：`advanced-wg client set 名称 --chain ""`（TUI：按 `e`，取消所有中转节点的勾选），然后 `client fetch 名称`。临时 xray 自己的日志（以 `[代理链 xray]` 开头，至少为 info 级别）在 `advanced-wg logs 名称` 和服务日志中。旧版本在这里只显示 `连接服务端失败: ... EOF`。 |
| 代理链删不掉：在 TUI 中取消所有节点的勾选并保存后，代理链仍然存在 | 已在 0.4.0 修复。旧版本中，连接服务的 TUI 会把空的代理链当作「未修改」发送。旧版本的绕过办法：`advanced-wg client set 名称 --chain ""`。 |
| 客户端在运行但没有握手（`server peers` 没有 HANDSHAKE，ping 不通） | 直连模式：服务端的 WireGuard UDP 端口是否已放行、链路上是否被拦截？可以试试 Xray 模式。Xray 模式：Xray TCP 端口是否已放行，两端的 xray 是否在运行（`instance status` 中的 `Xray running`），REALITY 目标站点在服务端能否访问？查看两端的 `advanced-wg logs <名称>`（可用 `settings set --xray-log-level info` 提高详细程度）。客户端是否已在服务端被移除？那就重新获取配置。 |
| `the server's Xray has no security layer (none), and Xray only allows plain VLESS to private/LAN addresses, but <host> is public ...` | 在服务端启用 REALITY：`advanced-wg server set <名称> --xray-security reality`，然后在客户端 `client fetch`；或者改用内网地址。 |
| `the change was saved, but applying it failed: ...` / `... did not apply it within 60s`，退出码 1 | 配置已保存，但运行中的实例未能应用。查看 `instance status <名称>`（`last_error`）和 `logs <名称>`；通常 `instance restart <名称>` 即可解决。 |
| `cannot start xray: TLS certificate file ... cannot be read: ...` | 服务端使用了带 TLS 的入站库入站，而证书或私钥文件缺失，或服务（root / SYSTEM）无法读取。修正路径（`inbound set 名称 --cert-file ...`，再用 `server set 名称 --inbound 名称` 重新复制）或文件权限，然后 `instance restart 名称`。 |
| 服务端的入站、Xray 端口或证书变化后，客户端连不上了 | 客户端不会察觉服务端的变化：在每个客户端上执行 `advanced-wg client fetch 名称`（TUI：`f`）。0.4 之前版本的客户端无法使用基于原始 TCP 的 VLESS 以外的入站库入站：请升级它们。 |
| `the server's Xray inbound is Trojan without a security layer (none) ...` | 为服务端选用带 TLS 的入站（`server set 名称 --inbound 入站`），然后 `client fetch`；或者改用内网地址。 |
| 放在 CDN 后面时 TLS 握手失败或连接被关闭 | 确认 CDN 用 TLS 连接源站（“full” 模式）、转发 WebSocket（或 XHTTP）、使用服务端的 Xray 端口，并且没有启用 `pin_cert`。`inbound show` 中的 Host 和连接地址应为 CDN 域名。 |
| `sudo: advanced-wg: command not found` | sudo 的 `secure_path` 不含 `/usr/local/bin`：改用 `/usr/local/bin/advanced-wg`，或安装时加 `--group`。 |
| Windows：刚安装完找不到 `advanced-wg` | 重新打开终端；PATH 的修改只对新进程生效。 |

---

## 14. 新安装的验证清单

供管理员在真实机器上测试新版本时使用。机器 A 为服务端，机器 B 为客户端；所有步骤都以管理员 / root 身份执行。

1. **依赖。** 按[安装](#2-安装)一章安装 WireGuard 和 xray；把 xray 放在服务能找到的位置（`PATH` 中，或者更好的做法：第 2 步之后放在程序同目录）。
2. **安装。** 先 `advanced-wg install --dry-run` 查看安装计划，再执行 `advanced-wg install`。
3. **服务。** `advanced-wg service status` 显示 `Running: yes` 和 `Access: ok`。`advanced-wg info`（经由服务查询）显示 xray 和 WireGuard 工具的路径，而不是「未找到」。**新开**的终端能在 `PATH` 中找到 `advanced-wg`。
   - Linux：`systemctl status advanced-wg`、`journalctl -u advanced-wg`。
   - macOS：`sudo launchctl print system/com.alanwine.advanced-wg`、`/var/log/advanced-wg.log`。
   - Windows：`Get-Service advanced-wg`、`%ProgramData%\advanced-wg\service.log`。
4. **旧数据。** 如果这台机器用过 0.3 之前的版本，install 会打印提示；用 `advanced-wg install --import-from 目录` 迁移数据。
5. **工具检测。** 打开 TUI（`advanced-wg`）> 设置，确认 xray（含版本）和 WireGuard 工具都已找到。
6. **服务端（A）。** `advanced-wg server create --name s1 --autostart`，`advanced-wg instance start s1`，按 `server show s1` 的提示放行防火墙端口，然后 `advanced-wg server join-url s1 --host <A 的公网地址>`。
7. **客户端（B）。** `advanced-wg client create --name c1 --join '<接入串>' --fetch --autostart`，`advanced-wg instance start c1`，`ping 10.66.0.1`。
8. **握手。** 在 A 上 `advanced-wg server peers s1`，能看到 `c1` 有较新的 HANDSHAKE，RX/TX 在增长。
9. **热切换到 Xray。** 在 B 上执行 `advanced-wg client set c1 --mode xray`：输出中显示 `method: hot update`，接口没有重建，`instance status c1` 显示 `Last apply: hot update`、`Xray running: yes`，ping 不中断。
10. **在线切换中转链。** 导入一个中转节点（`node import --link ...`），在 `ping 10.66.0.1`（Windows：`ping -t 10.66.0.1`）持续运行时切换代理链：`advanced-wg client set c1 --chain hop1`，稍后再 `--chain ""`。每次切换最多丢一两个 ping。
11. **服务端入站库（可选）。** 在 A 上执行 `advanced-wg inbound add test-xhttp --protocol vless --network xhttp`、`advanced-wg server set s1 --inbound test-xhttp`（如果 Xray 端口变了，记得放行）；输出会提示客户端必须重新获取配置。在 B 上执行 `advanced-wg client fetch c1`，确认 ping 恢复；之后用 `advanced-wg server set s1 --inbound auto` 并再次获取配置，恢复默认。
12. **崩溃恢复。** 强制结束服务进程，确认服务管理器会把它拉起，并恢复自动启动的实例：
    - Windows：任务管理器 > 详细信息 > `advanced-wg.exe`（用户名为 SYSTEM）> 结束任务，或用 `sc.exe queryex advanced-wg` 查到 PID 后执行 `taskkill /F /PID <pid>`。xray 随之退出（Job 对象）；约 5 秒后服务被重新启动。
    - Linux：`sudo kill -9 $(systemctl show -p MainPID --value advanced-wg)`。xray 随之退出（Pdeathsig）；systemd 在 3 秒后重启服务。
    - macOS：`sudo kill -9 <pid>`（PID 可从 `sudo launchctl print system/com.alanwine.advanced-wg` 中查到）。launchd 会重启服务；残留的 xray 进程在服务启动时根据 PID 文件清理。
    - 然后：`advanced-wg service status` 显示服务重新运行，`advanced-wg instance list` 显示 `s1` / `c1` 在运行（它们都设置了自动启动），隧道正常。
13. **卸载。** `advanced-wg uninstall`（保留数据）或 `advanced-wg uninstall --purge --yes`（删除数据目录和所有密钥）。确认服务和程序都已删除（Windows 上还有 PATH 条目）。

欢迎反馈测试结果，尤其是 Linux 和 macOS，这两个平台尚未在真实系统上验证（见[测试状态](../README.zh-CN.md#测试状态)）。
