# M3TAL Plugins Wiki

Welcome to the official wiki for **`m3tal-plugins`** (`jakej985-rgb/m3tal-plugins`) — the monorepo of official and community plugins for **M3TAL Core**.

## Ecosystem Information Architecture (5 Pillars)

All plugins map into 5 primary M3TAL Core workspace routes:
- **Workloads & Containers** (`/containers`): [Containers & Compose (`m3tal-docker`)](Plugin-Docker) (Fleet, Compose Editor, Stack Templates)
- **Storage & File Sharing** (`/storage`): [Smart Disk Telemetry (`m3tal-smart`)](Plugin-Smart) (Drives), [HBA Monitor (`m3tal-hba-monitor`)](Plugin-HBA-Monitor) (HBAs & Links), and [File Shares (`m3tal-samba-nfs`)](Plugin-Samba-NFS) (Shares)
- **Networking & Fleet** (`/network`): [Mesh Fleet (`m3tal-mesh`)](Plugin-Mesh), [Traefik Gateway (`m3tal-traefik`)](Plugin-Traefik), [VPN Tunnel (`m3tal-vpn`)](Plugin-VPN)
- **Diagnostics & Benchmarks** (`/diagnostics`): [System Benchmarks (`m3tal-bench`)](Plugin-Bench)
- **Local AI & Copilot** (`/assistant`): [Local AI Assistant (`m3tal-assistant`)](Plugin-Assistant)
- **Operations** (`/ops-console`): [Ops Console (`m3tal-ops-console`)](Plugin-Ops-Console) (Sandboxed Terminal, Workspaces, SSH, Controlled Docker)

## Architectural Principles

- **Zero Core Footprint**: `m3tal-core` contains zero plugin-specific UI components, API endpoints, or models.
- **Standardized Plugin Folders (`m3tal-<name>`)**: Every plugin lives in its own top-level directory with `plugin.yaml`, `README.md`, `CHANGELOG.md`, `Makefile`, `src/`, `ui/dist/`, and `config/`.
- **Canonical Process Identity (`m3tal-<process>`)**: Every plugin binary runs as `bin/m3tal-<process>` so operators can identify CPU, memory, and I/O in `top`, `htop`, or Core process views.
- **Core API Key Inheritance**: Core injects `M3TAL_API_KEY`, `M3TAL_API_TOKEN`, `M3TAL_CORE_VERSION`, `M3TAL_PLUGIN_DIR`, and `M3TAL_PROCESS_NAME` into the plugin subprocess environment.
- **Debian Packaging & Central Signing**: `.deb` packages (`m3tal-plugin-<name>_<version>_amd64.deb`) are built in this repository and dispatched to `jakej985-rgb/m3tal-apt-key` for GPG signing and APT indexing.

## Quick Install

```bash
curl -fsSL https://jakej985-rgb.github.io/m3tal-apt-key/install.sh | sudo bash
sudo apt update
sudo apt install -y m3tal-plugin-docker-monitor
```

After installation, Core discovers the plugin automatically (or on `sudo systemctl reload-or-restart m3tal-api` / `SIGHUP`).

## User Manual

- [User Manual](User-Manual) — Installing, configuring, and operating plugins across the 5 workspace pillars
- [Plugin Catalog](Plugin-Catalog) — Status vocabulary, full catalog table, and maintenance rules
- [Troubleshooting](Troubleshooting) — Discovery, IPC, APT, Mesh, UI, and packaging diagnostics

## Developer & Operator Guides

- [Plugin Authoring](Plugin-Authoring) — Directory layout, `plugin.yaml` manifest, UI/settings/actions, and checklists
- [IPC Protocol](IPC-Protocol) — JSON-RPC 2.0 stdio transport and `m3tal.init` / `m3tal.collect` / `m3tal.action`
- [Releasing & APT Pipeline](Releasing-and-APT-Pipeline) — `release-units.json`, `smart-bump.py`, `.deb` packaging, and `m3tal-apt-key`
