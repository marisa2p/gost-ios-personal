# GOST v3.0.0-rc7 for iOS

An iOS port of [`go-gost/gost` `v3.0.0-rc7`](https://github.com/go-gost/gost/releases/tag/v3.0.0-rc7) (`45f1cc2efced4fa1c4903bc5e7f496493c98fc8a`), combining:

- **`gostcore/`**: A `gomobile`-bindable Go wrapper around the exact `v3.0.0-rc7` dependencies (`github.com/go-gost/core v0.0.0-20230131100536-f3482d7cd848`, `github.com/go-gost/x v0.0.0-20230320102835-661953e09f24`).
- **`ios/`**: A SwiftUI iOS app (`GostApp`) and `NEPacketTunnelProvider` Network Extension (`GostPacketTunnel`), configured via XcodeGen (`ios/project.yml`).
- **`.github/workflows/build-ios.yml`**: macOS CI workflow to compile `Gostcore.xcframework`, generate the Xcode project, and package an unsigned `.ipa`.

## Architecture & Modes

| Mode | Entitlement Needed | How It Works |
| --- | --- | --- |
| **Local Proxy** | None (works with free Personal Team signing) | Runs `GostcoreEngine` directly inside `GostApp`, exposing local HTTP/SOCKS5/forwarder ports on `127.0.0.1` (or LAN). |
| **VPN System Proxy** | `packet-tunnel-provider` (paid Apple Developer account) | Starts `NEPacketTunnelProvider` with `NEProxySettings` routing system HTTP/HTTPS traffic through your local `gost` listener and upstream chain (`relay+tls`, `socks5+ws`, `ss`, `http2`, `grpc`, `quic`, `kcp`, etc.) without `tun2socks` memory overhead. |
| **VPN GOST TUN** | `packet-tunnel-provider` (paid Apple Developer account) | Bridges raw IPv4/IPv6 packets directly between Apple's `NEPacketTunnelFlow` and `gostcore`'s custom `tun` listener/handler using `gost v3.0.0-rc7`'s L3 UDP TUN wire protocol (`GOST` magic header + 16-byte passphrase + IPv6-mapped IP keepalive). |

## Key iOS Porting Adaptations

1. **Go 1.20 toolchain pin**: Upstream `v3.0.0-rc7` pins `github.com/quic-go/quic-go v0.32.0`, which refuses to compile on Go 1.21+. Builds use `GOTOOLCHAIN=go1.20.14`, and `build_xcframework.sh` pins a Go 1.20-compatible `golang.org/x/mobile` revision (`v0.0.0-20231127183840-76ac6878050a`) and auto-enables `-Wl,-ld_classic` on Xcode 15+.
2. **Custom `tun` listener & handler (`gostcore/ios_tun.go`)**: Upstream Darwin `x/listener/tun` uses `songgao/water` and shells out to `ifconfig`/`route`, which iOS sandboxing forbids (and `x/internal/util/tun` cannot be imported across Go modules). `gostcore` unregisters and replaces `"tun"` with a `PacketWriter` / `InjectPacket` bridge speaking the exact `v3.0.0-rc7` UDP wire protocol.
3. **No `os.Exit` / `log.Fatal`**: Errors from config parsing, validation, and service startup return Go `error` values cleanly to Swift; `iosLogger.Fatal` logs without killing the host app or Network Extension.
4. **Clean start/stop registry lifecycle**: All dynamically registered authers, admissions, bypasses, resolvers, hosts, ingresses, recorders, limiters, hops, chains, and services are tracked and unregistered on `Stop()` or startup failure so tunnels can be restarted without duplicate-name errors.
5. **Race-free global bridges**: `x/metrics` and `core/logger` globals are installed once via `atomic.Pointer` forwarding bridges so closing/restarting sessions causes zero data races.
6. **Memory budget**: `PacketTunnelProvider` calls `engine.setMemoryLimitMB(36)` (adjustable 24–44 MiB in Settings) to stay within iOS's ~50 MiB Network Extension Jetsam ceiling, and `Stop()` calls `runtime.GC()` + `debug.FreeOSMemory()`.
7. **Unsupported upstream Linux/raw features**: `tap`, `redirect` (TCP/UDP TPROXY/REDIRECT) are omitted and rejected by `ValidateYAML`. System-wide non-HTTP TCP/UDP capture into non-`tun` SOCKS5/HTTP upstreams would require adding a userspace TCP/IP stack (such as `tun2socks` / gVisor), which is intentionally omitted to preserve `v3.0.0-rc7` parity and stay comfortably under the 50 MiB extension limit.

## Installing on Your Own iPhone 13 mini

Because iOS requires every `.ipa` to be signed for your device (and compiled on macOS/Xcode), pick the build that matches your Apple account:

### Option A: Personal Build (Free Apple ID — recommended for self-use)

- Project spec: `ios/project-personal.yml`
- CI artifact: **`GostIOS-Personal-unsigned.ipa`**
- Contains **no** `GostPacketTunnel` extension, **no** `packet-tunnel-provider` entitlement, and **no** App Group entitlement — so it signs cleanly with a free Apple ID.
- Runs `gost v3.0.0-rc7` **Local Proxy** mode (HTTP/SOCKS5/Relay/SS/TLS/WS/gRPC/QUIC/KCP chaining and port forwarding on `127.0.0.1` or LAN).
- Install onto your iPhone 13 mini using **Sideloadly**, **AltStore**, **SideStore**, or **Xcode** (Signing & Capabilities → select your Personal Team). Free Apple ID signatures expire after 7 days unless refreshed by AltStore/SideStore/Sideloadly.
- To route Wi-Fi HTTP/HTTPS traffic through it while the app is open: **Settings → Wi-Fi → (i) → Configure Proxy → Manual → `127.0.0.1` port `8080`**.

### Option B: Full VPN Build (Paid \$99/yr Apple Developer Account)

- Project spec: `ios/project.yml`
- CI artifact: **`GostIOS-VPN-unsigned.ipa`**
- Includes `GostPacketTunnel` (`NEPacketTunnelProvider`) for **VPN System Proxy** (`NEProxySettings`) and **VPN GOST TUN** (`NEPacketTunnelFlow` L3 UDP tunnel), staying active in the background.

## Building & Testing

### 1. Run Go tests (Linux or macOS)

```bash
cd gostcore
make vet
make test
```

### 2. Build `Gostcore.xcframework` & Xcode project (macOS with Xcode)

Building an `.xcframework`, `.app`, or `.ipa` requires macOS with Xcode installed:

```bash
brew install xcodegen
cd gostcore
./build_xcframework.sh ../ios/Frameworks/Gostcore.xcframework
cd ../ios
# Personal (free Apple ID / no VPN entitlements):
xcodegen generate --spec project-personal.yml && open GostIOSPersonal.xcodeproj
# Or Full (paid Apple Developer account with Network Extension):
xcodegen generate --spec project.yml && open GostIOS.xcodeproj
```

In Xcode, select your **Development Team** under Signing & Capabilities. For the Full VPN build, update `com.gost.ios` / `group.com.gost.ios` if your team uses different identifiers (keep `GostConstants.swift`, both `.entitlements` files, and `project.yml` in sync).

### 3. Build `.ipa` in the cloud (no Mac required)

Push this directory to a (private) GitHub repository to run `.github/workflows/build-ios.yml` on `macos-14`. It executes `go test -race`, compiles `Gostcore.xcframework`, and uploads both:

- `GostIOS-Personal-unsigned.ipa` (for free Apple ID sideloading via Sideloadly / AltStore / SideStore)
- `GostIOS-VPN-unsigned.ipa` (for paid Apple Developer accounts)
- `Gostcore.xcframework`

## Project Layout

```text
gost-ios/
├── .github/workflows/build-ios.yml
├── gostcore/
│   ├── go.mod / go.sum
│   ├── register.go          # iOS-compatible v3.0.0-rc7 protocol registrations
│   ├── cmd_parser.go        # -L / -F CLI parser ported from cmd/gost/cmd.go
│   ├── ios_logger.go        # Non-exiting logger + ring buffer + callback bridge
│   ├── ios_metrics.go       # Atomic in-memory stats + Go runtime memory metrics
│   ├── ios_tun.go           # NEPacketTunnelFlow-backed tun listener/handler
│   ├── engine.go            # gomobile-exported Engine API & lifecycle
│   ├── engine_test.go       # Unit & integration tests
│   ├── build_xcframework.sh # macOS gomobile bind script (Go 1.20 + Xcode 15+)
│   └── Makefile
└── ios/
    ├── project.yml          # XcodeGen spec (GostApp + GostPacketTunnel)
    ├── Shared/              # Constants, Profile, IPC, ProfileStore
    ├── GostApp/             # SwiftUI app + VPNManager + LocalGostRunner
    └── GostPacketTunnel/    # NEPacketTunnelProvider extension
```
