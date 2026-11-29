# M3TAL Plugins Wiki

Welcome to the official wiki for **`m3tal-plugins`** (`jakej985-rgb/m3tal-plugins`) — the monorepo of official and community plugins for **M3TAL Core**.

## Ecosystem Boundary

M3TAL Core acts strictly as the host dashboard, telemetry monitor, settings/API-key manager, and plugin supervisor. All workload-specific logic (containers, Compose, mesh federation, file shares, AI assistance, proxies, VPNs, disk health, and benchmarks) lives in self-contained plugins under `m3tal-<name>/`.

### Architectural Principles

- **Zero Core Footprint**: `M3tal-core` contains zero plugin-specific UI components, API endpoints, or models.
- **Standardized Plugin Folders (`m3tal-<name>`)**: Every plugin lives in its own top-level directory with `plugin.yaml`, `README.md`, `CHANGELOG.md`, `Makefile`, `src/`, `ui/dist/`, and `config/`.
- **Canonical Process Identity (`m3tal-<process>`)**: Every plugin binary runs as `bin/m3tal-<process>` so operators can identify CPU, memory, and I/O in `top`, `htop`, or Core process views.
- **Core API Key Inheritance**: Core injects `M3TAL_API_KEY`, `M3TAL_API_TOKEN`, `M3TAL_CORE_VERSION`, `M3TAL_PLUGIN_DIR`, and `M3TAL_PROCESS_NAME` into the plugin subprocess environment.
- **Debian Packaging & Central Signing**: `.deb` packages (`m3tal-plugin-<name>_<version>_amd64.deb`) are built in this repository and dispatched to `jakej985-rgb/m3tal-apt-key` for GPG signing and APT indexing.

## Quick Install

Add the M3TAL APT repository and install any available plugin:

```bash
curl -fsSL https://jakej985-rgb.github.io/m3tal-apt-key/install.sh | sudo bash
sudo apt update
sudo apt install -y m3tal-plugin-docker-monitor
```

After installation, Core discovers the plugin automatically (or on `sudo systemctl reload-or-restart m3tal-api` / `SIGHUP`).

## Wiki Guides

- [[Plugin-Catalog]] — Status vocabulary, full catalog table, and maintenance rules
- [[Plugin-Authoring]] — Directory layout, `plugin.yaml` manifest, UI/settings/actions, and checklists
- [[IPC-Protocol]] — JSON-RPC 2.0 stdio transport and `m3tal.init` / `m3tal.collect` / `m3tal.action`
- [[Releasing-and-APT-Pipeline]] — `release-units.json`, `smart-bump.py`, `.deb` packaging, and `m3tal-apt-key`
- [[Troubleshooting]] — Discovery, IPC, APT, Mesh, UI, and packaging diagnostics
