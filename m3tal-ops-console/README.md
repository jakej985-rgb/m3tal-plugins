# M3tal Ops Console (`m3tal-ops-console`)

**Remote access. System control. Operational intelligence.**

First-party, self-contained M3TAL plugin providing a secure remote terminal and operations console with a **Linux-first native sandbox** (`bwrap` + namespaces + seccomp + cgroups v2) and **optional Docker/OCI** and **SSH** backends.

## Features
- **Isolated Container Terminal (Default):** Native Bubblewrap + Linux namespace sandbox with read-only OS runtime, sanitized `/etc`, private `/tmp`, restricted `/proc`, and `cgroups v2` memory/CPU/PID limits. Fails closed if sandbox capabilities are missing.
- **Mobile-First Browser UI:** Built with React + TypeScript + `@xterm/xterm`, multi-session tabs, scrollback search, keyboard shortcuts, and an Android/touch special-key toolbar.
- **Core-Brokered Authentication:** Zero Core modifications—uses `m3tal.action` (`issue_session_ticket`) over Core's authenticated API to mint short-lived tickets exchanged via `POST /api/v1/auth/exchange`.
- **Workspace Profiles & File Operations (Opt-in):** Explicit allowlisted mounts (none by default), RO/RW enforcement, symlink-escape protection, viewer/editor, and bounded upload/download.
- **SSH Host Access (Disabled by Default):** AES-256-GCM encrypted Ed25519/imported keystore, optional `SSH_AUTH_SOCK` agent support, strict `known_hosts` pinning, per-profile allowlists, and a collapsible Terminal **SSH Helper** sidebar (hidden when `ssh_enabled` is `false`) exposing active SSH sessions and saved profiles.
- **Controlled Docker Operations (Disabled by Default):** Read-only container inventory/inspect/logs, optional isolated Docker terminal backend, and allowlisted lifecycle/exec (never exposing `/var/run/docker.sock` inside user shells).

## Build & Test
```bash
make build      # Build UI bundle (ui/dist) and Go binary (bin/m3tal-ops-console)
make test       # Run unit, integration, security, and sandbox tests
make test-ipc   # Verify JSON-RPC 2.0 stdio handshake, collect, action, and shutdown
```

## Documentation
- [Architecture & Plugin Contract](./docs/ARCHITECTURE.md)
- [Threat Model](./docs/THREAT_MODEL.md)
- [Security Policy & Access Control](./docs/SECURITY_POLICY.md)
- [Technology Decisions](./docs/TECH_DECISIONS.md)
- [WebSocket Terminal Protocol](./docs/WS_PROTOCOL.md)
- [Operations, Security & Rollback Runbook](./docs/OPERATIONS.md)
