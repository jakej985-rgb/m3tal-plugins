# M3TAL Official Plugin Catalog (`PLUGINS.md`)

This document is the human-readable catalog for plugins in the **M3tal Plugins** monorepo. It describes what each plugin currently implements, how it is packaged, and whether it is published to the central APT repository.

Machine-readable catalog data lives in [`catalog.json`](./catalog.json), with a detached signature in [`catalog.json.sig`](./catalog.json.sig). Core uses that catalog for the Plugin Manager.

## Ecosystem Information Architecture (5 Pillars)

All plugins map cleanly into 5 primary workspace routes:
- **Workloads & Containers** (`/containers`): [`m3tal-docker`](./m3tal-docker/) (Fleet, Compose Editor, Stack Templates)
- **Storage & File Sharing** (`/storage`): [`m3tal-smart`](./m3tal-smart/) (Drives & Health),
  [`m3tal-hba-monitor`](./m3tal-hba-monitor/) (HBAs & Links) and
  [`m3tal-samba-nfs`](./m3tal-samba-nfs/) (File Shares)
- **Networking & Fleet** (`/network`): [`m3tal-mesh`](./m3tal-mesh/), [`m3tal-traefik`](./m3tal-traefik/), [`m3tal-vpn`](./m3tal-vpn/)
- **Diagnostics & Benchmarks** (`/diagnostics`): [`m3tal-bench`](./m3tal-bench/)
- **Local AI & Copilot** (`/assistant`): [`m3tal-assistant`](./m3tal-assistant/)

---

## Catalog Overview

| Folder | Title | Process | Debian package(s) | Status | Current version |
|---|---|---|---:|---|---:|
| [`m3tal-docker`](./m3tal-docker/) | Containers & Compose | `m3tal-docker` | `m3tal-plugin-docker-monitor` | available | 0.9.0 |
| [`m3tal-smart`](./m3tal-smart/) | Smart Disk Telemetry | `m3tal-smart` | `m3tal-plugin-smart` | available | 0.1.0 |
| [`m3tal-hba-monitor`](./m3tal-hba-monitor/) | HBA Monitor | `m3tal-hba-monitor` | `m3tal-plugin-hba-monitor` | developing | 0.5.0 |
| [`m3tal-samba-nfs`](./m3tal-samba-nfs/) | File Shares | `m3tal-samba-nfs` | `m3tal-plugin-samba-nfs` | available | 0.2.1 |
| [`m3tal-mesh`](./m3tal-mesh/) | Mesh Fleet | `m3tal-mesh` | `m3tal-plugin-mesh`, `m3tal-plugin-mesh-cluster` | available | 0.6.0 |
| [`m3tal-traefik`](./m3tal-traefik/) | Traefik Gateway | `m3tal-traefik` | `m3tal-plugin-traefik` | planned | 0.1.0 |
| [`m3tal-vpn`](./m3tal-vpn/) | VPN Tunnel | `m3tal-vpn` | `m3tal-plugin-vpn` | planned | 0.1.0 |
| [`m3tal-bench`](./m3tal-bench/) | System Benchmarks | `m3tal-bench` | `m3tal-plugin-bench` | available | 0.1.0 |
| [`m3tal-assistant`](./m3tal-assistant/) | Local AI Assistant | `m3tal-assistant` | `m3tal-plugin-assistant` | developing | 0.1.0 |
| [`m3tal-ops-console`](./m3tal-ops-console/) | Ops Console | `m3tal-ops-console` | `m3tal-plugin-ops-console` | developing | 0.1.0 |

---

## Plugin Details

### Containers & Compose — `m3tal-docker`
- **Package**: `m3tal-plugin-docker-monitor`
- **Route**: `/containers`
- **Capabilities**: `collector`, `actions`, `ui_view`, `ui_widget`, `settings`
- **Tabs**: Fleet (`docker_containers`), Compose (`compose_editor`), Templates (`stacks_templates`)
- **What it does**: Unified container fleet supervision, Compose visual editing, syntax validation, stack lifecycle (up/down/restart), and curated 1-click templates (Home Assistant, Plex, Nextcloud, Ollama, Prometheus/Grafana, Traefik, Uptime Kuma).

### Smart Disk Telemetry — `m3tal-smart`
- **Package**: `m3tal-plugin-smart`
- **Route**: `/storage` (`Drives` tab)
- **Capabilities**: `collector`, `actions`, `ui_view`, `ui_widget`, `settings`
- **What it does**: Drive health telemetry, NVMe wear life, S.M.A.R.T. self-tests, and temperature history.

### HBA Monitor — `m3tal-hba-monitor`
- **Package**: `m3tal-plugin-hba-monitor`
- **Route**: `/storage` (`HBA` tab)
- **Capabilities**: `collector`, `settings`, `ui_view`, `ui_widget`
- **What it does**: Linux storage-controller and fabric health: PCIe HBAs, SAS/SATA PHY links,
  expanders, enclosures, and SAS/SCSI drives attached through the controller. SATA/ATA SMART and NVMe
  telemetry stay with `m3tal-smart`; the plugins are independently installable and have no
  runtime dependency on each other.
- **Status**: HBA-01 scaffold, HBA-02 discovery, HBA-03 controller identification, HBA-04
  PCIe link/AER monitoring, HBA-05 collection data model, and HBA-06 SAS topology and enclosure
  discovery. Identity, lifecycle, configuration, a bounded read-only sysfs discovery pass (PCI
  functions, SCSI/SAS hosts, host PHYs, expanders, enclosures with host-free identity, and
  SCSI-attached block devices), an LSI/Broadcom adapter registry (SAS2008, SAS2308, SAS3008; unknown
  controllers reported as unsupported), per-adapter link/AER evidence with per-pass deltas, and a
  versioned UI-independent observation payload with stable identities and separate health domains are
  implemented; SMART passthrough, event correlation, and history storage follow in epic #84.

### File Shares — `m3tal-samba-nfs`
- **Package**: `m3tal-plugin-samba-nfs`
- **Route**: `/storage` (`Shares` tab)
- **Capabilities**: `collector`, `actions`, `ui_view`, `settings`
- **What it does**: Graphical Samba (SMB/CIFS) and NFS share manager, user credentials, active client connection monitoring, and network mounts.
- **Implemented actions**: `get_shares`, `create_smb_share`, `delete_smb_share`, `create_nfs_export`, `delete_nfs_export`, `create_smb_user`, `delete_smb_user`, `set_smb_password`, `mount_share`, `unmount_share`, `restart_services`, `get_settings`, `set_settings`
- **Status**: `available` via the `samba-nfs` release unit (`m3tal-plugin-samba-nfs`).
- **Operational note**: the manifest declares `root: true` because Samba/NFS administration requires privileged access to `/etc/samba`, `/etc/exports`, service reloads, and mount operations.

### Mesh Fleet — `m3tal-mesh`
- **Packages**: `m3tal-plugin-mesh`, `m3tal-plugin-mesh-cluster`
- **Route**: `/network` (`Mesh Fleet` tab)
- **Capabilities**: `collector`, `actions`, `ui_view`, `settings`
- **What it does**: Multi-node clustering, peer discovery, mutual TLS pairing, telemetry federation, and built-in telemetry broadcasting (`broadcaster_only_mode`). Replaces deprecated `m3tal-mesh-node` (merged in v0.6.0).

### System Benchmarks — `m3tal-bench`
- **Package**: `m3tal-plugin-bench`
- **Route**: `/diagnostics` (`Benchmarks` tab)
- **Capabilities**: `collector`, `actions`, `ui_view`, `settings`
- **What it does**: Multi-core CPU computational stress testing, GPU matrix compute, and sequential/4K random disk I/O throughput.

### Local AI Assistant — `m3tal-assistant`
- **Package**: `m3tal-plugin-assistant`
- **Route**: `/assistant`
- **Capabilities**: `collector`, `actions`, `ui_view`, `settings`
- **What it does**: Local documentation RAG engine, Ollama/local model integration, and safe Core mutation planner.

### Ops Console — `m3tal-ops-console`
- **Package**: `m3tal-plugin-ops-console`
- **Route**: `/ops-console`
- **Capabilities**: `collector`, `actions`, `ui_view`, `settings`
- **Implemented actions**: `issue_session_ticket`, `health_check`, `revoke_session`, `get_settings`, `set_settings`
- **What it does**: First-party remote terminal & operations console with a Linux-first Bubblewrap/namespace/seccomp sandbox by default, optional allowlisted workspaces, AES-256-GCM SSH profiles/keys, and a controlled read-only-first Docker troubleshooting adapter. Wired into `release-plugins.yml` as the `ops-console` release unit.
