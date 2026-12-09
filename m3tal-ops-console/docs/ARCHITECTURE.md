# M3tal Ops Console — Architecture & Plugin Contract

- **Plugin ID:** `ops-console` (`m3tal-ops-console`)
- **Package:** `m3tal-plugin-ops-console`
- **Process Name:** `m3tal-ops-console`
- **API Version:** `m3tal.io/v1alpha1`

---

## 1. Architectural Overview (Linux-First, Docker-Optional)

M3tal Ops Console is a first-party, self-contained M3tal plugin providing a secure browser-based remote terminal and operations surface. It does **not** use or fork DumbTerm or any third-party terminal server.

```text
+-----------------------------------------------------------------------+
| Browser / Android Mobile (Core iframe at /plugins/ops-console/)       |
|  - xterm.js renderer & input layer (React + TypeScript + Vite)        |
|  - Core auth cookie -> POST /api/v2/plugins/ops-console/action        |
|  - Direct HTTP + WebSocket to Ops Console listener                    |
+-------------------------------+-------------------+-------------------+
                                |                   |
             Core JSON-RPC      |                   | HTTP/WS (Ticket -> Cookie / Sec-WebSocket-Protocol)
             (m3tal.action)     v                   v
+-------------------------------+---+   +-----------+-------------------+
| M3tal Core (:5050)                |   | m3tal-ops-console (Go Daemon) |
|  - Plugin discovery & lifecycle   |   |  - internal/core (stdio RPC)  |
|  - Auth & ScopePluginsWrite gate  |   |  - internal/api (REST v1)     |
|  - Static UI mount /plugins/...   |   |  - internal/websocket (WS)    |
|  - Environment token injection    |   |  - internal/security (Auth)   |
+-----------------------------------+   |  - internal/terminal (PTY/Mgr)|
                                        |  - internal/execution (Router)|
                                        |  - internal/workspace (Files) |
                                        |  - internal/ssh (SSH/Keys)    |
                                        +-------+---------------+-------+
                                                |               |
                         Default (Primary)      |               | Optional (Disabled by Default)
                         +----------------------+               +----------------------+
                         v                                                             v
        +----------------+------------------+                         +----------------+------------------+
        | NativeLinuxBackend                |                         | DockerBackend / Adapter           |
        |  - Bubblewrap (bwrap)             |                         |  - Controlled Unix socket HTTP    |
        |  - PID/Mount/User/IPC/Net NS      |                         |  - NO raw socket in shell         |
        |  - Seccomp-BPF + NO_NEW_PRIVS     |                         |  - CapDrop=ALL, non-root, RO root |
        |  - cgroups v2 / systemd-run limits|                         |  - Inventory / Logs / Exec        |
        +-----------------------------------+                         +-----------------------------------+
```

### Key Design Principles
1. **Zero Core Footprint:** All backend, UI, config schema, and packaging live inside `m3tal-ops-console/`. `M3tal-core` requires zero code modifications.
2. **Localhost-First Independent HTTP/WS Listener:** Ops Console binds to `127.0.0.1:7685` by default. Administrators may configure a LAN bind address, TLS certificate/key, allowed origins, or reverse-proxy path prefix for mobile/LAN access.
3. **Core-Brokered Authentication Tickets:** The UI requests a short-lived, single-use HMAC ticket through Core's authenticated `POST /api/v2/plugins/ops-console/action` (`issue_session_ticket`) endpoint, then exchanges that ticket via `POST /api/v1/auth/exchange` for an `HttpOnly` session cookie or single-use WebSocket handshake nonce (`Sec-WebSocket-Protocol`). Permanent credentials are never placed in WebSocket URLs.
4. **Native Linux Sandbox Primary, Docker Optional:** Default `Container Terminal` sessions run inside Bubblewrap (`bwrap`) with minimal read-only OS binaries (`/usr`, `/bin`, `/lib`, `/lib64`), sanitized `/etc`, private `/tmp`, restricted `/proc`, no `/sys`, no host `/` visibility, and `cgroups v2` / `systemd-run` limits. If `bwrap` or required namespace capabilities are unavailable, the backend **fails closed** and never silently degrades to an unisolated host shell.
5. **Host Administration Separation:** Host administration is a separate, explicitly authorized future capability—never an automatic fallback when a sandbox dependency is missing.

---

## 2. Trust Boundaries

| Boundary | Crossing | Controls Enforced |
|---|---|---|
| **TB1: Browser ↔ M3tal Core** | HTTPS/HTTP + `m3tal_session` cookie / `X-API-Token` | Core `Authenticate` + `ScopePluginsWrite` before `m3tal.action` reaches Ops Console |
| **TB2: Browser ↔ Ops Console HTTP/WS** | HTTP REST (`/api/v1/*`) & WebSocket (`/api/v1/ws/terminal`) | Ticket exchange (`POST /api/v1/auth/exchange`), Origin allowlist check, session ownership, rate limiting |
| **TB3: Core Supervisor ↔ Ops Console** | `stdin`/`stdout` JSON-RPC 2.0 + env (`M3TAL_API_KEY`) | Strict JSON-RPC schema validation; `M3TAL_API_KEY` never logged or returned to UI |
| **TB4: Ops Console ↔ Sandbox PTY** | `bwrap` + namespaces + seccomp + PTY master/slave | Minimal RO mounts, non-root UID, `NO_NEW_PRIVS`, resource caps, explicit `/workspace` mounts only |
| **TB5: Ops Console ↔ Host Filesystem** | Workspace File API (`/api/v1/workspaces/*`) | Default 0 mounts; explicit allowlisted profiles; `EvalSymlinks` + `O_NOFOLLOW` containment; RO enforcement |
| **TB6: Ops Console ↔ Remote SSH** | `golang.org/x/crypto/ssh` over TCP | Disabled by default; profile allowlist; AES-256-GCM keystore; strict `known_hosts` pinning |
| **TB7: Ops Console ↔ Docker Engine** | Controlled Docker Unix socket HTTP client | Disabled by default; read-only first; allowlisted lifecycle/exec with confirmation; socket never mounted into shells |

---

## 3. Plugin Contract & Capability Interface

### Manifest (`plugin.yaml`)
- `apiVersion: m3tal.io/v1alpha1`, `kind: Plugin`
- `metadata.name: ops-console`, `spec.process_name: m3tal-ops-console`, `spec.command: ./bin/m3tal-ops-console`
- `spec.capabilities`: `["collector", "actions", "ui_view", "settings"]`
- `spec.ui`: `entry: ui/dist/index.html`, `route: /ops-console`, `category: operations`, `category_title: Operations`, `tab_id: ops_console`, `sidebar: true`
- `spec.rpc`: `protocol: jsonrpc-2.0`, `transport: stdio`

### JSON-RPC 2.0 Methods
| Method | Purpose |
|---|---|
| `m3tal.init` | Validates runtime config, probes sandbox/Docker/SSH capabilities, returns plugin tabs, actions, and settings sections |
| `m3tal.collect` | Returns health status (`ok`/`degraded`/`error`), active session counts, backend readiness metrics, and active sessions summary table (never terminal I/O or secrets) |
| `m3tal.action` | Supports `issue_session_ticket`, `health_check`, `revoke_session`, `get_settings`, `set_settings` |
| `m3tal.shutdown` | Deterministically terminates active PTYs/sessions, stops HTTP/WS server, flushes audit sink, and exits cleanly |

### Backend Execution Interface (`internal/execution`)
```go
type ExecutionBackend interface {
    Name() string
    Probe(ctx context.Context) BackendStatus
    CreateSession(ctx context.Context, cfg SessionConfig) (*ExecutionHandle, error)
    StartSession(ctx context.Context, handle *ExecutionHandle) (PTYStream, error)
    ResizeSession(ctx context.Context, handle *ExecutionHandle, cols, rows uint16) error
    SignalSession(ctx context.Context, handle *ExecutionHandle, sig syscall.Signal) error
    StopSession(ctx context.Context, handle *ExecutionHandle) error
}
```
All backends (`native`, `docker`, `ssh`) implement the identical contract so `SessionManager`, `websocket`, and the UI remain backend-agnostic.
