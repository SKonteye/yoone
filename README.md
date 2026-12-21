# Yoone

Yoone sends files directly between Windows, macOS and Linux devices on the same IPv4 network. It discovers nearby devices with mDNS and streams files over QUIC. Both the terminal and the desktop interface are written in Go. Either device can send or receive, even simultaneously.

**Status** · Experimental. Use Yoone on a trusted LAN and compare device codes before sharing files. No account, relay or internet connection is needed after installation.

## Quick start

Install [Go 1.24 or later](https://go.dev/dl/) on each machine. Run these commands in a terminal on each device.

```sh
git clone https://github.com/lodjim/yoone.git
cd yoone
go run .
```

For a standalone terminal executable on macOS or Linux, run `make build` and launch `./dist/yoone`. For a window with a file picker and drag-and-drop, follow the [desktop setup](#desktop-app). Both interfaces use the same protocol.

### Windows

On Windows 10 or 11, open PowerShell in Windows Terminal. From the project root, build and run the terminal app with Go alone.

```powershell
go build -trimpath -o .\dist\yoone.exe .
.\dist\yoone.exe
```

For the **desktop app** on x64 Windows, also install a 64-bit MinGW-w64 GCC toolchain such as [w64devkit](https://github.com/skeeto/w64devkit/releases). Add its `bin` directory to your PowerShell session's `PATH` and check that `gcc --version` works. Then run these commands from the project root.

```powershell
$env:CGO_ENABLED = "1"
Push-Location desktop
go build -trimpath -ldflags="-H=windowsgui" -o ..\dist\yoone-desktop.exe .
Pop-Location
.\dist\yoone-desktop.exe
```

Allow Yoone through Windows Firewall on trusted **private** networks only. The default inbox is `%USERPROFILE%\Downloads\Yoone` and the identity is stored in `%APPDATA%\yoone\identity.key`. Keep both directories on NTFS for hard link support. In the terminal, use a command like `send 1 "C:\Users\Jane Doe\Documents\report.pdf"`. If a sender uses a filename Windows cannot save, rename the file on the sender first.

## First transfer

1. Open Yoone on both machines. Allow local network access when prompted. Allow UDP 5353 for discovery and UDP 4242 for transfers on the trusted LAN.
2. On the sender, find the receiver under **Nearby**. Match its 16-character device code with the code at the top of the receiver's window. Names alone can be copied.
3. If the receiver is device 1, type `send 1 ` followed by a path, or drag a file into the terminal after the space. Press Enter.
4. On the receiver, check the sender's code against the sender's screen. Review the filename and size. For request #1, enter `accept 1` or `decline 1` within 90 seconds.
5. Look in the Yoone folder under Downloads. The sender reports **Sent** after the receiver verifies and saves the file. To send back, reverse the roles.

Device numbers identify destinations. Transfer numbers identify requests and jobs. The two lists are independent.

| Terminal command | Action |
| --- | --- |
| `send 1 ~/Documents/report.pdf` | Offer a regular file to device 1 |
| `accept 2` or `decline 2` | Respond to request #2 |
| `cancel 3` | Stop an active transfer |
| `more` | Cycle through pages |
| `id` | Show your full public fingerprint |
| `q` | Quit |

Use a terminal at least 85 columns wide and 20 rows high. Ctrl+U clears the input. Enlarge the window to inspect long filenames.

## Desktop app

For Windows, use the [PowerShell instructions](#windows). On macOS and Linux, build the Fyne interface with Go 1.24+, Make and a C compiler. The first build downloads the Fyne dependencies. See the [Fyne setup guide](https://docs.fyne.io/started/quick/) for platform requirements.

On macOS, install Xcode Command Line Tools if needed.

```sh
xcode-select --install
```

On Ubuntu or Debian with Go installed, install the graphics build requirements.

```sh
sudo apt-get install build-essential pkg-config libgl1-mesa-dev xorg-dev libwayland-dev libxkbcommon-dev
```

From the project root on either machine, run the following.

```sh
make desktop
```

Select the device, compare the codes, and choose or drop a file. Click **Send file**. The receiver can accept or decline the request under **Transfers**. Click **Open inbox** for saved files. Click your own device code to copy your full fingerprint. For later launches use `./dist/yoone-desktop`. Run one interface per device identity at a time.

## Settings and troubleshooting

Both apps accept the same flags. For example, to use a custom name, inbox and port with a local Go build, run the following.

```sh
go run . -name "Office Mac" -inbox "$HOME/Downloads/Yoone" -port 4242
```

- Use `-port 0` to choose an available port. The default upper limit is 1 TiB per incoming file. For 10 GiB, add `-max-bytes 10737418240`.
- If discovery is empty, check that both devices are on the same subnet. Guest Wi-Fi, VPNs or client isolation may block multicast or direct UDP. Restart Yoone after moving to another network. Allow up to 12 seconds for a fresh announcement.
- On macOS, `dns-sd -B _yoone._udp local.` can show advertisements. On Linux with Avahi tools, use `avahi-browse -rt _yoone._udp`.
- If multicast is blocked but direct UDP works, get the receiver's IPv4 address, port and full 64-character fingerprint from its screen. Supply them with `-peer` on the sender. Replace the sample IP and shell variable below with the actual values.

```sh
go run . -peer "192.168.1.20:4242@${RECEIVER_FINGERPRINT}"
```

- To run two instances on one host, give them different ports, inboxes and private identity directories. Keep the same directories to reuse those test identities.

```sh
go run . -name Mac -port 4242 -config "$HOME/.yoone-test-a" -inbox "$HOME/Downloads/Yoone-A"
go run . -name Linux -port 4243 -config "$HOME/.yoone-test-b" -inbox "$HOME/Downloads/Yoone-B"
```

## How it works

- **Discovery** uses Go's DNS message and IPv4 multicast packages. Every node advertises `_yoone._udp.local.` with PTR, SRV, TXT and A records on 224.0.0.251 UDP 5353. Yoone processes complete record sets from the announcing IP, deduplicates by public-key fingerprint, and expires stale entries after 36 seconds.
- **Identity** uses a persistent Ed25519 seed in `identity.key` under the OS user config directory for Yoone. Keep this file private. The displayed code is the first 16 hexadecimal characters of SHA-256 over the public key. Each machine needs its own key. A new identity changes the code.
- **Transport** uses [golang.org/x/net/quic](https://pkg.go.dev/golang.org/x/net/quic) with TLS 1.3 and mutual certificate authentication. The client checks the full expected receiver key. The receiver derives the sender code from the authenticated key. Discovery broadcasts device names, platforms, fingerprints and ports in cleartext. Always compare the codes on both screens, especially before the first transfer. A LAN advertisement cannot establish who owns a key.
- **Protocol** uses one bidirectional QUIC stream per file. The sender offers a bounded JSON header and waits for permission before sending content. The receiver streams into a private temporary file, checks size and SHA-256, then publishes the file using an atomic hard link. Existing names get a numeric suffix. Use an inbox on a filesystem that supports hard links, such as APFS or ext4.
- **Scope** is a trusted LAN prototype. The pinned Go QUIC library is experimental. Avoid public exposure. This version supports individual regular files, up to eight active jobs, and IPv4. It has no resume, recursive folders or automatic trust. Interrupted transfers must be restarted. After an abrupt process kill, an unfinished hidden `.yoone-*.part` file may remain.

## Development and checks

The root Go module contains the terminal app and the shared engine in [internal/yoone](internal/yoone). The [desktop](desktop) module references the engine locally, so terminal builds do not pull in graphics dependencies.

| Command | What it does |
| --- | --- |
| `make check` | Run core tests with the race detector, headless UI tests, vet, formatting and module checks |
| `make test-lan` | Advertise two temporary identities and send a generated file between them over live UDP |
| `make build` | Build the terminal app |
| `make build-desktop` | Build the native desktop app without launching it |
| `make release` | Build terminal executables for Windows, macOS and Linux on ARM64 and x86-64 and generate SHA-256 checksums |

The default tests use real QUIC and TLS over in-memory datagrams. They cover DNS packets, peer expiry, user decisions, key mismatches, malformed payloads, simultaneous transfers and file writes. The opt-in LAN test requires a multicast-capable interface and permission to open UDP sockets.

To copy just the terminal app to a second computer, run `make release` on macOS or Linux, or `make SHELL=bash release` with w64devkit on Windows. Choose the matching binary from `dist/`. For Windows, use `yoone-windows-amd64.exe` on x64 or `yoone-windows-arm64.exe` on ARM64. Use `darwin-arm64` for Apple Silicon, `darwin-amd64` for Intel Macs, `linux-amd64` for x86-64 Linux or `linux-arm64` for ARM64 Linux.

## Contributing

Run `make check` before opening a pull request. For network changes, include the operating systems and how you tested discovery or transfers. Keep device keys, real file contents and private network details out of [issue reports](https://github.com/lodjim/yoone/issues).
