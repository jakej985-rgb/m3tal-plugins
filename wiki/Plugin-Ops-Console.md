# Ops Console (`m3tal-ops-console`)

- **Status**: `developing`
- **Directory**: `m3tal-ops-console/`
- **Process Name**: `m3tal-ops-console`
- **Debian Package**: `m3tal-plugin-ops-console`
- **Release Unit**: `ops-console`
- **UI Route**: `/ops-console` (`Operations` tab, `ops_console`)
- **Capabilities**: `collector`, `actions`, `ui_view`, `settings`
- **Host Requirements**: `bwrap` from `bubblewrap` >= 0.8 with unprivileged user namespaces (`root: false`); optional `docker` for the Docker adapter

## Overview

Secure remote terminal and operations console. Sessions run in a Linux-first native sandbox (Bubblewrap, user/PID/mount/IPC/network namespaces, seccomp-BPF, `NO_NEW_PRIVS`) and fail closed when the sandbox is not available. When cgroup v2 delegation is active, sessions also get cgroup v2 memory, CPU, and PID limits; otherwise the plugin falls back to best-effort `ulimit` memory/PID limits with no CPU quota. Docker/OCI and SSH backends are optional, default-deny subsystems.

The browser UI is React + TypeScript + `@xterm/xterm`: multi-session tabs, scrollback search, keyboard shortcuts, and an Android/touch special-key toolbar.

## Authentication Flow

The plugin needs no Core code changes. The UI asks Core for a ticket over Core's authenticated action endpoint:

1. `POST /api/v2/plugins/ops-console/action` with `issue_session_ticket` mints a single-use, 60-second HMAC ticket.
2. The UI exchanges the ticket at `POST /api/v1/auth/exchange` for an `HttpOnly` `m3tal_ops_session` cookie and a single-use `ws_nonce`.
3. The terminal WebSocket (`/api/v1/ws/terminal`) accepts `Sec-WebSocket-Protocol: m3tal-ops.v1, m3tal-ticket.<ws_nonce>` or the same-origin cookie. Credentials are never placed in the URL.

## Installation

```bash
sudo apt update
sudo apt install -y bubblewrap m3tal-plugin-ops-console
sudo systemctl reload-or-restart m3tal-api
```

The package installs `plugin.yaml` and the binary at `/usr/lib/m3tal/plugins/m3tal-ops-console/bin/m3tal-ops-console`. Core discovers the plugin on start or on `SIGHUP`. The plugin is exposed in the sidebar to the `admin` and `operator` roles.

## Settings

Settings are declared in `plugin.yaml` (`spec.settings`) and stored in `config.json` at `~/.config/m3tal/ops-console/config.json` (or the path given by `M3TAL_OPS_CONFIG`), with `0600` file permissions in a `0700` directory.

### Listener & Auth

| Key | Type | Default | Description |
|---|---|---|---|
| `listen_addr` | text | `127.0.0.1:7685` | Bind host:port for the HTTP/WebSocket server. |
| `base_path` | text | `/` | URL path prefix when fronted by a reverse proxy. |
| `allowed_origins` | text (comma-separated) | empty | Extra WebSocket origins. Same-origin is always allowed. |

`tls_cert_file` and `tls_key_file` also exist in the config schema to serve HTTPS. The ticket `api_base` uses `https` when a TLS certificate is set.

### Sandbox & Limits

| Key | Type | Default | Description |
|---|---|---|---|
| `default_backend` | select (`native`, `docker`) | `native` | Primary execution backend. |
| `network_policy` | select (`none`, `restricted`, `allowed`) | `none` | Network isolation inside native sessions. |
| `memory_limit_mb` | number | `512` | Memory limit per session (schema range 64–16384). |
| `cpu_quota_percent` | number | `100` | CPU quota per session (`100` = 1 core; range 10–1600). Enforced only when cgroup v2 delegation is active; the fallback has no CPU quota. |
| `max_pids` | number | `128` | Maximum processes in a session (range 16–4096). |
| `max_concurrent_sessions` | number | `3` | Maximum active sessions per principal (range 1–32). |
| `idle_timeout_minutes` | number | `30` | Terminate idle sessions (range 1–1440). |
| `max_duration_minutes` | number | `120` | Absolute session lifetime (range 5–1440). |

`default_shell` (default `/bin/sh`) is also part of the config schema.

### Optional Subsystems (Default Deny)

| Key | Type | Default | Description |
|---|---|---|---|
| `ssh_enabled` | boolean | `false` | Allow SSH sessions to configured, pinned host profiles. |
| `ssh_agent_enabled` | boolean | `false` | Allow `SSH_AUTH_SOCK` agent profiles. Agent forwarding stays disabled (`ssh_agent_forwarding` = `false`). |
| `docker_enabled` | boolean | `false` | Enable the controlled Docker adapter (read-only inventory and logs first). |
| `docker_terminal_enabled` | boolean | `false` | Allow isolated Docker containers as the terminal backend. |
| `docker_lifecycle_enabled` | boolean | `false` | Allow confirmed start/stop/restart on allowlisted containers. |
| `docker_exec_enabled` | boolean | `false` | Allow constrained exec into allowlisted containers. |
| `docker_host` | text | `unix:///var/run/docker.sock` | Docker Engine endpoint. The socket is never exposed inside user shells. |
| `docker_allowed_containers` | text (comma-separated) | empty | Containers permitted for lifecycle or exec. |

`workspaces` (default `[]`) holds allowlisted host directories with `id`, `name`, `root_path`, `mode` (`ro`/`rw`) and `enabled`. `docker_default_image` (default `alpine:3.20`) sets the image for Docker terminal sessions.

The keystore master key comes from `M3TAL_OPS_KEY_SECRET` (32 bytes / 64 hex characters) or from a generated `keystore.key` file in the state directory.

## Commands

The installed binary is at `/usr/lib/m3tal/plugins/m3tal-ops-console/bin/m3tal-ops-console` and is not on `PATH`.

```bash
# Validate the configuration file and exit
/usr/lib/m3tal/plugins/m3tal-ops-console/bin/m3tal-ops-console --validate-config

# Probe sandbox, namespaces, cgroups v2, Docker, and SSH readiness
/usr/lib/m3tal/plugins/m3tal-ops-console/bin/m3tal-ops-console --health-check

# JSON-RPC stdio loop only (no HTTP listener) — used by the IPC test
/usr/lib/m3tal/plugins/m3tal-ops-console/bin/m3tal-ops-console --stdio-only

# Standalone HTTP/WebSocket listener without the stdio loop
/usr/lib/m3tal/plugins/m3tal-ops-console/bin/m3tal-ops-console --http-only

# Print the version
/usr/lib/m3tal/plugins/m3tal-ops-console/bin/m3tal-ops-console --version
```

`--config <path>` selects a different `config.json`.

## IPC Methods

Transport is newline-delimited JSON-RPC 2.0 on stdio.

| Method | Purpose |
|---|---|
| `m3tal.init` | Applies config overrides from Core, creates the keystore and known-hosts stores, and returns plugin name, version, capabilities, the `ops_console` tab, and the action list. |
| `m3tal.collect` | Returns status, metrics `ops_console_active_sessions`, `ops_console_workspaces`, `ops_console_ssh_profiles`, and the `ops_console_backends` table (backend, enabled, available, details). |
| `m3tal.action` | Dispatches the actions below. |
| `m3tal.shutdown` | Shuts down all sessions and returns `{"status":"ok"}`. |

### Actions (`m3tal.action`)

| Action | Parameters | Result |
|---|---|---|
| `issue_session_ticket` | `subject` (default `core-admin`), `role` (`admin`, `operator`, `viewer`) | `ticket`, `expires_at`, `api_base`. Ticket lifetime is 60 seconds. Writes an `auth` audit event. |
| `health_check` | none | Full health report. |
| `revoke_session` | `target` or `subject` | Revokes all sessions and tickets for the subject. Requires confirmation in the UI. |
| `get_settings` | none | Sanitized current settings (no secrets). |
| `set_settings` | setting keys | Validates, saves to `config.json`, and audits the change. Requires confirmation in the UI. |

## HTTP API

Routes are served on the plugin listener under `/api/v1/`:

- Health and auth: `GET /health`, `GET /version`, `POST /auth/exchange`, `POST /auth/logout`, `POST /auth/ws-nonce`, `GET /auth/me`.
- Terminal: `GET /ws/terminal` (WebSocket), `GET /sessions`, `POST /sessions`, `POST /sessions/{id}/resize`, `POST /sessions/{id}/rename`, `DELETE /sessions/{id}`.
- Workspaces: `GET /workspaces`, `GET|PUT /workspaces/{id}/file`, `GET /workspaces/{id}/download`, `POST /workspaces/{id}/upload`, `GET /workspaces/{id}/list`. Reads need `workspace.read`; writes need `workspace.write`.
- SSH: `/ssh/profiles`, `/ssh/keys` (generate, import, rotate, revoke), `/ssh/known-hosts`.
- Docker: `GET /docker/containers`, `GET /docker/containers/{id}`, `GET /docker/containers/{id}/logs`, `POST /docker/containers/{id}/{action}`.
- Audit: `GET /audit`.

The terminal WebSocket protocol is `m3tal-ops.v1`: binary frame `0x01` carries PTY bytes, text frames carry JSON control messages (`resize`, `signal`, `heartbeat`, `pong`, `status`, `error`, `close`). Input frames are capped at 64 KiB, dimensions must be 1–1000, scrollback is a bounded 256 KiB circular buffer, and ping/pong runs every 25 seconds with a 60-second read deadline.

## Troubleshooting

- **Native backend fails to start:** The plugin fails closed and does not fall back to an unsandboxed shell. Check the sandbox with `bwrap --unshare-user --unshare-pid --ro-bind / / /bin/true`, then run `/usr/lib/m3tal/plugins/m3tal-ops-console/bin/m3tal-ops-console --health-check`.
- **Ubuntu 24.04+ AppArmor blocks user namespaces:** Install the profile from `packaging/deb/apparmor.profile`, or confirm the `bwrap` AppArmor profile is active.
- **UI cannot open the terminal:** Check `allowed_origins` and `base_path` against the browser origin and proxy prefix. Same-origin works without extra entries.
- **SSH profiles are ignored:** Set `ssh_enabled: true`, and set `ssh_agent_enabled` only if you use `SSH_AUTH_SOCK`. Host keys must be approved in `known_hosts`.
- **Docker views are empty or disabled:** Set `docker_enabled: true` and verify `docker_host`. Container actions need `docker_lifecycle_enabled` or `docker_exec_enabled` plus an entry in `docker_allowed_containers`.
- **Sessions end early:** `idle_timeout_minutes` and `max_duration_minutes` bound session life; `max_concurrent_sessions` limits each principal.
- **Audit trail:** Events are appended to `audit.jsonl` (`0600`) in the state directory. Terminal input and output are never logged and secrets are redacted.

## Development Commands

```bash
make build PLUGIN=m3tal-ops-console
make test PLUGIN=m3tal-ops-console
make audit PLUGIN=m3tal-ops-console
make package PLUGIN=m3tal-ops-console
```

Inside `m3tal-ops-console/`, `make build` builds the UI bundle and the Go binary, `make test` runs unit, integration, security and sandbox tests, `make test-security` runs only the security and sandbox suites, and `make test-ipc` checks the stdio handshake, collect, action and shutdown calls.