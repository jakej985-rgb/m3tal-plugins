# Plugin Catalog

This page summarizes all plugins in `m3tal-plugins`, their current status, Debian package names, and workspace routes. Machine-readable catalog metadata lives in `catalog.json` (signed by `catalog.json.sig`) at the repository root.

## Status Vocabulary

| Status | Meaning |
|---|---|
| `available` | A `plugin.yaml` exists, release automation is active, and the `.deb` is published to `m3tal-apt-key`. |
| `developing` | Implementation and `plugin.yaml` exist, but packaging, feature scope, or production readiness is still in progress. |
| `planned` | Scaffold and `plugin.yaml` exist, but full implementation is not yet complete. |

## Catalog Overview

| Folder | Title | Process | Debian Package(s) | Route | Status | Wiki Page |
|---|---|---|---|---|---|---|
| `m3tal-docker` | Containers & Compose | `m3tal-docker` | `m3tal-plugin-docker-monitor` | `/containers` | `available` | [Plugin-Docker](Plugin-Docker) |
| `m3tal-smart` | Smart Disk Telemetry | `m3tal-smart` | `m3tal-plugin-smart` | `/storage` (`Drives`) | `available` | [Plugin-Smart](Plugin-Smart) |
| `m3tal-hba-monitor` | HBA Monitor | `m3tal-hba-monitor` | `m3tal-plugin-hba-monitor` | `/storage` (`HBA`) | `developing` | [Plugin-HBA-Monitor](Plugin-HBA-Monitor) |
| `m3tal-samba-nfs` | File Shares | `m3tal-samba-nfs` | `m3tal-plugin-samba-nfs` | `/storage` (`Shares`) | `available` | [Plugin-Samba-NFS](Plugin-Samba-NFS) |
| `m3tal-mesh` | Mesh Fleet | `m3tal-mesh` | `m3tal-plugin-mesh`, `m3tal-plugin-mesh-cluster` | `/network` (`Mesh Fleet`) | `available` | [Plugin-Mesh](Plugin-Mesh) |
| `m3tal-traefik` | Traefik Gateway | `m3tal-traefik` | `m3tal-plugin-traefik` | `/network` | `planned` | [Plugin-Traefik](Plugin-Traefik) |
| `m3tal-vpn` | VPN Tunnel | `m3tal-vpn` | `m3tal-plugin-vpn` | `/network` | `planned` | [Plugin-VPN](Plugin-VPN) |
| `m3tal-bench` | System Benchmarks | `m3tal-bench` | `m3tal-plugin-bench` | `/diagnostics` (`Benchmarks`) | `available` | [Plugin-Bench](Plugin-Bench) |
| `m3tal-assistant` | Local AI Assistant | `m3tal-assistant` | `m3tal-plugin-assistant` | `/assistant` | `developing` | [Plugin-Assistant](Plugin-Assistant) |
| `m3tal-ops-console` | Ops Console | `m3tal-ops-console` | `m3tal-plugin-ops-console` | `/ops-console` | `developing` | [Plugin-Ops-Console](Plugin-Ops-Console) |

## Installation

```bash
curl -fsSL https://jakej985-rgb.github.io/m3tal-apt-key/install.sh | sudo bash
sudo apt update
sudo apt install -y m3tal-plugin-<name>
```

## Catalog Maintenance Rules

1. Keep `plugin.yaml`, `README.md`, `CHANGELOG.md`, and `catalog.json` synchronized.
2. Use canonical process names (`m3tal-<process>`).
3. Declare only capabilities the implementation actually supports.
4. Do not claim IPC methods that are not implemented.
5. Mark `available` only after the APT package is published.
6. Regenerate and sign `catalog.json` through the release pipeline.
7. Update `PLUGINS.md` and this wiki whenever status, package names, routes, or major capabilities change.
