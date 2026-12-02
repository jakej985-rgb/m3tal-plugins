# M3tal Ops Console — Threat Model

## 1. Protected Assets
1. **Host Operating System & Root Privileges:** Host `/`, `/etc/shadow`, systemd units, kernel interfaces, and host credentials.
2. **M3tal Core & Plugin Secrets:** `M3TAL_API_KEY`, `M3TAL_API_TOKEN`, session signing keys, and AES-256-GCM keystore master key.
3. **SSH Private Keys & Passphrases:** Managed Ed25519 / imported private keys and `known_hosts` trust anchors.
4. **Docker Daemon Authority:** `/var/run/docker.sock` (equivalent to root on the host if exposed directly).
5. **User Workspaces & Data Integrity:** Host directories selectively exposed via Workspace Profiles.
6. **Terminal Confidentiality:** Live terminal keystrokes, output streams, passwords typed in shells, and environment variables.

## 2. Threat Actors
- **TA1 (Unauthenticated LAN/Remote Attacker):** Attempts direct access to `:7685`, WebSocket hijacking, CSRF, or Cross-Site WebSocket Hijacking (CSWSH).
- **TA2 (Authenticated Low-Privilege / Compromised Browser Session):** Attempts to access another user's session, escalate from sandboxed shell to host root, or abuse compute resources (fork bomb / memory exhaustion).
- **TA3 (Malicious Workspace File / Symlink):** Attempts directory traversal (`../../etc/passwd`) or symlink escape out of a workspace root, or writes to read-only workspaces.
- **TA4 (MITM / Compromised SSH Target):** Presents a spoofed or changed SSH host key or attempts SSH agent-forwarding abuse.
- **TA5 (Resource Exhaustion / DoS):** Floods WebSocket frames, spawns unbounded PTYs, or sends multi-gigabyte uploads.

## 3. Attack Surface & Mitigations

| Attack Vector | Risk | Mitigation |
|---|---|---|
| **WebSocket CSRF / CSWSH** | High | Strict `Origin` validation (same-origin + explicit `allowed_origins` only); no wildcard `*`; single-use ticket exchange + `SameSite=Strict` cookie or `Sec-WebSocket-Protocol` nonce. |
| **Credential Leakage in URLs/Logs** | High | Tickets never passed in query strings; `POST /api/v1/auth/exchange` accepts body token; audit/error logs redact tokens, keys, and exclude terminal I/O. |
| **Sandbox Escape to Host `/`** | Critical | `bwrap` builds clean empty root with RO `/usr`/`/bin`/`/lib*`, sanitized `/etc`, private `/tmp`, isolated PID/mount/IPC/user namespaces, `NO_NEW_PRIVS`, seccomp-bpf, no `/sys`, no host `/var/run/docker.sock`. Fail closed if `bwrap` unavailable. |
| **Resource Exhaustion (Fork Bomb / OOM)** | High | `cgroups v2` / `systemd-run` memory (`512 MB`), CPU (`100%` / 1 core), `TasksMax=128`; server-enforced max concurrent sessions (`3`), idle timeout (`30m`), absolute timeout (`2h`), bounded PTY ring buffer. |
| **Path Traversal & Symlink Escape** | High | Workspace mounts disabled by default; canonical root resolution + component-by-component `O_NOFOLLOW` traversal (`workspace.ResolveSecurePath`) rejecting `..`, NUL bytes, and escaping symlinks; RO mode enforced at both API and `bwrap --ro-bind`. |
| **Unauthorized SSH / Host-Key Spoofing** | High | SSH disabled by default; explicit destination allowlist; private keys encrypted at rest (`AES-256-GCM`, `0600`) and never returned by API; strict `known_hosts` pinning rejecting mismatches; agent forwarding disabled by default. |
| **Docker Socket Privilege Escalation** | Critical | Docker disabled by default; raw socket never mounted inside user shells; adapter exposes only read-only inventory/inspect/logs unless lifecycle/exec are explicitly enabled & allowlisted with confirmation. |
| **Orphaned Processes / Zombie PTYs** | Medium | Process-group tracking (`Setpgid`), `Pdeathsig: SIGKILL`, explicit teardown on WebSocket close/timeout/SIGINT/SIGTERM, startup stale-state reconciliation. |

## 4. Explicit Non-Claims & Kernel Boundary
Native Linux sandboxing (`bwrap` + namespaces + seccomp + cgroups v2) shares the host Linux kernel and is therefore **not** equivalent to a hardware VM boundary. Supported kernels must enable unprivileged user namespaces (or configured AppArmor/bwrap profile) and cgroups v2 delegation. When an environment lacks required kernel features, Ops Console refuses to start native sessions rather than falling back to an unisolated host shell.
