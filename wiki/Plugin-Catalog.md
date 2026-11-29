# Plugin Catalog

This page summarizes all plugins in `m3tal-plugins`, their current status, Debian package names, and maintenance rules. Machine-readable catalog metadata lives in `catalog.json` (signed by `catalog.json.sig`) at the repository root.

## Status Vocabulary

| Status | Meaning |
|---|---|
| `available` | A `plugin.yaml` exists, release automation or a published package exists, and the `.deb` is indexed in `m3tal-apt-key`. |
| `developing` | Implementation exists, but packaging, release automation, or production readiness is incomplete. |
| `planned` | Product direction or scaffold documentation exists, but there is no installable implementation yet. |

## Catalog Overview

| Folder | Title | Process | Debian Package(s) | Status | Wiki Page |
|---|---|---|---|---|---|
| `m3tal-docker` | Containers | `m3tal-docker` | `m3tal-plugin-docker-monitor` | `available` | [[Plugin-Docker]] |
| `m3tal-compose` | Compose Editor | `m3tal-compose` | `m3tal-plugin-compose` | `available` | [[Plugin-Compose]] |
| `m3tal-mesh` | Mesh Fleet | `m3tal-mesh` | `m3tal-plugin-mesh`, `m3tal-plugin-mesh-cluster` | `available` | [[Plugin-Mesh]] |
| `m3tal-mesh-node` | Mesh Node | `m3tal-mesh-node` | `m3tal-plugin-mesh-node` | `available` | [[Plugin-Mesh-Node]] |
| `m3tal-samba-nfs` | File Shares | `m3tal-samba-nfs` | `m3tal-plugin-samba-nfs` *(planned package)* | `developing` | [[Plugin-Samba-NFS]] |
| `m3tal-ai` | Local AI Assistant | `m3tal-ai` *(prototype)* | none yet | `developing` | [[Plugin-AI]] |
| `m3tal-stacks` | Compose Template DB | `m3tal-stacks` | `m3tal-plugin-stacks` *(planned)* | `planned` | [[Plugin-Stacks]] |
| `m3tal-smart` | Smart Disk Telemetry | `m3tal-smart` | `m3tal-plugin-smart` *(planned)* | `planned` | [[Plugin-Smart]] |
| `m3tal-traefik` | Traefik Gateway | `m3tal-traefik` | `m3tal-plugin-traefik` *(planned)* | `planned` | [[Plugin-Traefik]] |
| `m3tal-vpn` | VPN Tunnel | `m3tal-vpn` | `m3tal-plugin-vpn` *(planned)* | `planned` | [[Plugin-VPN]] |
| `m3tal-bench` | System Benchmarks | `m3tal-bench` | `m3tal-plugin-bench` *(planned)* | `planned` | [[Plugin-Bench]] |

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
