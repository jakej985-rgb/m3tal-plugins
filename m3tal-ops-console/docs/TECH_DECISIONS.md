# M3tal Ops Console — Technology & Dependency Evaluation (Phase 0.4)

## 1. Terminal Rendering & Frontend Stack
- **Chosen:** `@xterm/xterm` + `@xterm/addon-fit` + `@xterm/addon-search` + `@xterm/addon-web-links` inside **React + TypeScript + Vite** (`base: './'`).
- **Alternatives Considered:**
  - *DumbTerm / ttyd / GoTTY:* Rejected per product requirement — Ops Console is a first-party M3tal implementation and must not fork or wrap third-party terminal servers.
  - *Custom `<canvas>`/DOM terminal emulator:* Rejected due to VT100/ANSI/xterm-256color/IME/Android touch-selection edge cases.
- **License & Maintenance:** `@xterm/xterm` is MIT-licensed, actively maintained, zero server-side coupling, and acts strictly as the client rendering/input surface. Bundled locally into `ui/dist/` with zero CDN runtime dependencies.

## 2. Go PTY & Concurrency Stack
- **Chosen:** `github.com/creack/pty` (MIT License) for Linux PTY allocation (`/dev/ptmx` + `TIOCSWINSZ` resize).
- **Alternatives Considered:** Raw `syscall`/`golang.org/x/sys/unix` PTY ioctls — `creack/pty` is minimal (~300 LOC, zero transitive deps, MIT, battle-tested in Docker/containerd).
- **Process Isolation:** `os/exec` with `SysProcAttr{Setsid: true, Setctty: true}` inside Bubblewrap (`bwrap`) + Linux namespaces + `systemd-run` transient scopes (`cgroups v2`).

## 3. WebSocket Transport
- **Chosen:** `github.com/gorilla/websocket` (BSD-2-Clause License).
- **Rationale:** Explicit `CheckOrigin` hook, `ReadLimit` enforcement, ping/pong deadlines, concurrent-safe write serialization via dedicated writer goroutine, and `Subprotocols()` negotiation for `m3tal-ops.v1` + ticket nonce without query-string credentials.

## 4. SSH Client Stack
- **Chosen:** `golang.org/x/crypto/ssh` + `golang.org/x/crypto/ssh/agent` (BSD-3-Clause License).
- **Rationale:** Official Go cryptographic library; supports Ed25519 key generation/parsing, strict `HostKeyCallback` pinning, PTY (`RequestPty`), `WindowChange`, and `Signal` without shelling out to `ssh` binaries or leaking CLI flags.

## 5. Native Sandbox Stack
- **Chosen:** Bubblewrap (`bwrap >= 0.8`) + Linux namespaces + seccomp-bpf + `cgroups v2` (`systemd-run` / direct cgroupfs when available).
- **Rationale:** Unprivileged-friendly, declarative mount isolation, zero daemon requirement, fails closed if missing. Tested on `bubblewrap 0.9.0` and `go 1.23.2`.

## 6. Test & Verification Plan
- **Unit & Race Tests:** `go test -race ./...` covering config validation, ticket/cookie auth, WebSocket framing/backpressure, session timeouts, symlink-escape containment, AES-256-GCM keystore, and mock Docker HTTP adapter.
- **Sandbox Tests:** Real `bwrap` execution tests verifying `/etc/shadow` denial, host `/var/run/docker.sock` denial, fail-closed error when `bwrap` binary is missing, and cgroup/resource limit behavior.
- **Security Regression Suite:** Auth bypass, CSWSH `Origin` rejection, cross-user session hijack, traversal/symlink escape, SSH host-key mismatch rejection, and rate-limit enforcement.
- **Compliance & Packaging:** `scripts/audit-plugin.sh m3tal-ops-console --strict`, `make test-ipc`, and `scripts/build-plugin-deb.sh m3tal-ops-console`.
