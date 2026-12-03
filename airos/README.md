# lyrebird for air/OS (Haiku)

This branch (`airos`) carries the port of lyrebird, the Tor Project's
pluggable-transport client, to air/OS, a fork of Haiku. It is based on the
upstream release tag `0.10.1` and cross-compiles from Linux for
`haiku/amd64` and `haiku/arm64` with a Go toolchain that has Haiku support,
without cgo. All four transports are built in: `obfs4`, `meek_lite`,
`webtunnel` and `snowflake`.

Summit's Tor windows start tor, and tor runs lyrebird for bridges:

```
ClientTransportPlugin obfs4,meek_lite,webtunnel,snowflake exec /path/to/lyrebird
```

## Building

```sh
GOROOT=/path/to/go-haiku GOARCH=amd64 airos/build.sh /path/to/output/lyrebird
```

`airos/build.sh OUTPUT [PACKAGE]`:

1. runs `go mod vendor` (`vendor/` is not committed and is ignored by git),
2. copies the files under `airos/shims/` into `vendor/`,
3. applies `airos/patches/*.patch` to `vendor/`,
4. builds PACKAGE (default `./cmd/lyrebird`) with `CGO_ENABLED=0
   GOOS=haiku -mod=vendor -trimpath -ldflags "-s -w -X
   main.lyrebirdVersion=<version>"`.

It is re-runnable (`vendor/` is recreated each time) and stops at the first
error.

Environment:

| Variable | Meaning |
| --- | --- |
| `GOROOT` | Go toolchain with Haiku support. If unset, `go` from `PATH` is used. |
| `GOARCH` | `amd64` (default) or `arm64`. |
| `GOPATH`, `GOCACHE`, `GOMODCACHE`, `GOPROXY`, `GOFLAGS` | Passed through to `go`. |
| `LYREBIRD_VERSION` | Version to embed (`lyrebird -version`). Default: the last upstream release tag plus `-airos`, e.g. `0.10.1-airos`. |
| `LYREBIRD_BUILD_TAGS` | Go build tags. Default: none. |
| `AIROS_SKIP_VENDOR=1` | Reuse the existing patched `vendor/` (to build a second architecture quickly). |

Only `go mod vendor` needs the network, to download modules into
`GOMODCACHE`. With a populated module cache the script works with
`GOPROXY=off`.

## What the fork changes

lyrebird itself is unchanged. Everything is in third-party modules.

### Third-party modules (`airos/shims`, `airos/patches`)

`airos/shims/<import path>/` holds Haiku-only files that are added to the
vendored module of that import path. `airos/patches/` holds edits to
existing vendored files (build constraints).
`airos/shims/go.mod` only keeps the shims out of lyrebird's own package list
(`./...`). It is not copied.

| Module | Change | Why |
| --- | --- | --- |
| `golang.org/x/sys/unix` | `haiku.go`, `haiku.s` (shim): a minimal x/sys/unix for Haiku on top of the toolchain's `syscall` package, taken from the air/OS rclone port. Added for lyrebird: `SO_REUSEPORT` and `IoctlPtr` / `IoctlPtrSize`. The latter is a four-argument `ioctl` bound to libroot, because Haiku's network ioctls check the argument size and `syscall.Ioctl` leaves it undefined. | x/sys/unix has no Haiku port. `github.com/pion/transport/v4/reuseport` (`unix` build tag) sets `SO_REUSEADDR`/`SO_REUSEPORT` with `unix.SetsockoptInt`. |
| `github.com/wlynxg/anet` | `interface_haiku.go` (shim) and `anet.patch` (keeps the generic `interface.go` off Haiku). Real interface and address enumeration through the ioctls Haiku's own `getifaddrs` and `BNetworkInterface` use: `SIOCGIFCONF`, `SIOCGIFINDEX`, `SIOCGIFFLAGS`, `SIOCGIFMTU`, `SIOCGIFADDR` on `AF_LINK`, and `B_SOCKET_COUNT_ALIASES`/`B_SOCKET_GET_ALIAS` for every IPv4 and IPv6 address. | The toolchain builds package `net`'s interface code from `interface_stub.go` on Haiku, so `net.Interfaces()` is empty. pion (`transport/v4/stdnet`) enumerates interfaces through anet. Without this, snowflake's WebRTC peer has no host candidates. |

Nothing is stubbed out of lyrebird's own code paths.

### Check programs

- `airos/icecheck`: checks what snowflake needs from the system. That is
  interface enumeration (anet and pion's stdnet), a STUN binding over UDP,
  ICE gathering with the snowflake client's settings (host and srflx
  candidates), and a WebRTC data channel (ICE, DTLS, SCTP) between two local
  peers.
  `airos/build.sh /tmp/icecheck ./airos/icecheck`, then
  `icecheck [-stun host:port]`.
- `airos/ptcheck`: checks a transport end to end without tor. It starts
  lyrebird in managed client mode as tor does and connects through the
  transport's SOCKS5 listener to a bridge given as a torrc `Bridge` line.
  Then it does the TLS handshake that starts Tor's link protocol with the
  bridge.
  `ptcheck -lyrebird ./lyrebird -state DIR -bridge '<bridge line>'`.

Both are built like lyrebird.

## Status on Haiku

Tested on an x86_64 air/OS machine (hrev60207+2966) with the amd64 build:

- `lyrebird -version` prints `lyrebird 0.10.1-airos`.
- Managed mode prints `CMETHOD` for all four transports and
  `CMETHODS DONE`.
- `icecheck` passes all checks (interfaces with MTU, flags, MAC and
  addresses, STUN mapping, host and srflx candidates, data channel).
- `ptcheck` passes, with a TLS 1.3 handshake with the bridge, for:
  - `snowflake`, with Tor Browser's default bridge line: broker rendezvous
    through domain fronting, then a data channel to a real proxy,
  - `meek_lite`, with Tor Browser's default bridge,
  - `obfs4`, with two of Tor Browser's default bridges (`iat-mode=0` and
    `1`).
- `webtunnel`: there is no public bridge line. Pointed at an ordinary HTTPS
  server, it resolves the name, connects, does the uTLS handshake, sends
  the upgrade request and fails as expected on the non-101 reply
  (`unrecognized reply`). A real webtunnel bridge has not been tried.

The arm64 build is cross-compiled and not yet run on hardware.

## Known limitations

| Feature | Behaviour |
| --- | --- |
| mDNS (`.local`) ICE candidates | `golang.org/x/net/ipv4` and `ipv6` have no Haiku port, so their multicast and control-message calls return "not implemented". pion's mDNS server then fails to join its group, logs an error and runs with mDNS disabled. The snowflake client disables mDNS anyway unless the bridge line has `keep-local-addresses`. With `keep-local-addresses`, proxies' `.local` host candidates are not resolved. Their srflx candidates are used, as by default. |
| DSCP / traffic class on kcp sockets | Not set (same `x/net` stubs). Snowflake runs kcp over the WebRTC data channel, not over UDP sockets, so this does not apply. |
| `net.Interfaces()` in the standard library | Still empty on Haiku. Only code that goes through anet (pion) sees the interfaces. pion's mDNS gets its interface list from pion. |
| Hardware AES/SHA on arm64 | The toolchain does not detect arm64 CPU features on Haiku (`internal/cpu` and `x/sys/cpu` use their "other OS" paths), so crypto uses the generic Go code there. This is correct but slower. |

## Compatibility with stock Haiku

The binaries import 84 symbols from `libroot.so` and `libnetwork.so`.
All of them are exported by stock Haiku R1/beta6 (x86_64, hrev59866) and by
the arm64 nightly hrev60523. That includes the four-argument `ioctl` added
here. Neither the Go runtime nor x/sys/cpu reads arm64 ID registers from user
space on Haiku, so lyrebird does not hit the stock arm64 kernel's panic on
undefined instructions.
