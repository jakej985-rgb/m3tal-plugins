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
| `m3tal-docker` | Containers & Compose | `m3tal-docker` | `m3tal-plugin-docker-monitor` | `available` | [[Plugin-Docker]] |
| `m3tal-smart` | Smart Disk Telemetry | `m3tal-smart` | `m3tal-plugin-smart` | `available` | [[Plugin-Smart]] |
| `m3tal-samba-nfs` | File Shares | `m3tal-samba-nfs` | `m3tal-plugin-samba-nfs` | `available` | [[Plugin-Samba-NFS]] |
| `m3tal-mesh` | Mesh Fleet | `m3tal-mesh` | `m3tal-plugin-mesh`, `m3tal-plugin-mesh-cluster` | `available` | [[Plugin-Mesh]] |
| `m3tal-traefik` | Traefik Gateway | `m3tal-traefik` | `m3tal-plugin-traefik` *(planned package)* | `planned` | [[Plugin-Traefik]] |
| `m3tal-vpn` | VPN Tunnel | `m3tal-vpn` | `m3tal-plugin-vpn` *(planned package)* | `planned` | [[Plugin-VPN]] |
| `m3tal-bench` | System Benchmarks | `m3tal-bench` | `m3tal-plugin-bench` | `available` | [[Plugin-Bench]] |
| `m3tal-assistant` | Local AI Assistant | `m3tal-assistant` | `m3tal-plugin-assistant` *(unpublished)* | `developing` | [[Plugin-Assistant]] |

## Consolidation Notes

Four former plugins were merged into their workspace neighbours and no longer exist as separate directories or packages:

| Former plugin | Merged into | Notes |
|---|---|---|
| `m3tal-compose` | `m3tal-docker` | Compose editor is the `Compose` tab (`compose_editor`) of `/containers`. |
| `m3tal-stacks` | `m3tal-docker` | Curated templates are the `Templates` tab (`stacks_templates`) of `/containers`. |
| `m3tal-mesh-node` | `m3tal-mesh` | Headless sender is `broadcaster_only_mode` since `m3tal-mesh` v0.6.0. |
| `m3tal-ai` | `m3tal-assistant` | Local AI/RAG prototype, tracked as the `assistant` release unit. |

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
