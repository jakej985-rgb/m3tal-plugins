# M3tal Ops Console — Security Policy & Access Control Design

## 1. Default-Deny Capability Model

All high-risk subsystems start **disabled** until explicitly configured and granted:

| Capability | Default State | Required Config / Grant |
|---|---|---|
| `terminal.native` | **Enabled** (for authorized Core users) | Requires valid `bwrap` + namespace probe; fails closed if missing |
| `terminal.docker` | **Disabled** | `docker.enabled: true` + `docker.terminal_enabled: true` + `terminal.docker` grant |
| `workspace.read` | **Disabled** (0 profiles configured) | Explicit `workspaces[]` entry with `enabled: true` |
| `workspace.write` | **Disabled** | Profile `mode: "rw"` AND `workspace.write` capability |
| `ssh.connect` | **Disabled** | `ssh.enabled: true` + allowlisted profile + pinned host key |
| `ssh.keys.manage` | **Disabled** | `ssh.enabled: true` + `ssh.keys.manage` capability |
| `docker.read` | **Disabled** | `docker.enabled: true` + `docker.read` capability |
| `docker.lifecycle` | **Disabled** | `docker.enabled: true` + `docker.lifecycle_enabled: true` + target allowlist + UI confirm |
| `docker.exec` | **Disabled** | `docker.enabled: true` + `docker.exec_enabled: true` + target allowlist + non-root policy |

## 2. Permission Matrix by Role

| Operation | `viewer` (Read-Only) | `operator` | `admin` |
|---|---|---|---|
| Health & Adapter Status | Allow | Allow | Allow |
| Native Sandbox Terminal | Deny | Allow | Allow |
| Workspace Read / Download | Deny | Allow (RO profiles) | Allow (Configured profiles) |
| Workspace Edit / Upload | Deny | Deny | Allow (RW profiles only) |
| SSH Connect (Allowlisted) | Deny | Allow (Permitted profiles) | Allow |
| SSH Key Generation / Revocation | Deny | Deny | Allow |
| Docker Inventory / Logs | Deny | Allow (if enabled) | Allow (if enabled) |
| Docker Start/Stop/Restart / Exec | Deny | Deny | Allow (if enabled & allowlisted) |

## 3. Authentication & Session Lifecycle

1. **Ticket Issuance (Core-Brokered):**
   - Core authenticates browser (`m3tal_session` / `X-API-Token`, requiring `plugins:write`) and invokes `m3tal.action` (`action_id: "issue_session_ticket"`).
   - Ops Console generates a 256-bit random ticket ID signed/bound to `{subject, role, capabilities, issued_at, expires_at (60s)}`, stored in an in-memory single-use map.
2. **Ticket Exchange:**
   - Client submits `POST /api/v1/auth/exchange` with `{"ticket": "..."}`.
   - Server consumes the single-use ticket, creates a short-lived Ops Console session token (TTL = configured `session_max_duration`, default `2h`), sets an `HttpOnly; SameSite=Strict` cookie (`m3tal_ops_session`), and returns a single-use WebSocket handshake nonce.
3. **WebSocket Authorization:**
   - WebSocket upgrade checks `Origin` against same-origin + configured `allowed_origins`.
   - Client presents the `m3tal_ops_session` cookie or `Sec-WebSocket-Protocol: m3tal-ops.v1, m3tal-ticket.<nonce>` (single-use nonce consumed immediately on upgrade).
   - Session attachment verifies `session.OwnerSubject == principal.Subject`. Cross-user attach is rejected (`403 Forbidden`) and audited.
4. **Revocation & Expiry:**
   - Revoking a principal/session immediately closes all associated WebSocket connections and terminates underlying PTY/sandbox/SSH/exec process groups.
5. **Rate Limiting:**
   - Token-bucket per-IP rate limiting on `/api/v1/auth/exchange` (10 req/min burst 5), session creation (6/min), and WebSocket connections.

## 4. Audit Event Schema

Structured JSON lines emitted to the dedicated audit logger (stderr/audit file with `0600` permissions):

```json
{
  "timestamp": "2026-12-01T10:30:00Z",
  "event_id": "evt_01J...",
  "category": "session|auth|workspace|ssh|docker|config",
  "action": "session.create",
  "actor": "admin",
  "source_ip": "127.0.0.1",
  "target": "sess_abc123",
  "outcome": "allow|deny|error",
  "reason": "",
  "metadata": {
    "backend": "native",
    "workspace_profile": "none"
  }
}
```

### Strict Audit Redaction Rules
- **NEVER** record terminal `stdin` or `stdout` contents.
- **NEVER** record passwords, API tokens, HMAC tickets, cookies, SSH private keys, or passphrases.
- **NEVER** record raw file contents on workspace read/write/upload/download (log only profile ID, relative path, byte count, and outcome).
