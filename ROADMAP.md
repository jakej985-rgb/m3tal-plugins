# M3TAL Plugins Roadmap (`ROADMAP.md`)

Canonical status board for official plugins in `m3tal-plugins`. Machine-readable metadata lives in [`catalog.json`](./catalog.json) (signed externally by `catalog.json.sig`); detailed profiles live in [`PLUGINS.md`](./PLUGINS.md).

## Current Status Summary

### Available (Live Implementations)

| Plugin | Version | Route | Notes |
| --- | --- | --- | --- |
| [`m3tal-docker`](./m3tal-docker/) | `0.10.4` | `/containers` | Fleet, Compose Editor, and 1-click Stack Templates (supersedes `compose` and `stack-orchestrator`). |
| [`m3tal-smart`](./m3tal-smart/) | `0.3.0` | `/storage` (`Drives`) | Real read-only NVMe & SATA/ATA SMART telemetry and live UI (landed in PR #157). |
| [`m3tal-samba-nfs`](./m3tal-samba-nfs/) | `0.2.1` | `/storage` (`Shares`) | Live Samba/NFS configuration, user management, sessions, and mounts (`root: true`). |
| [`m3tal-mesh`](./m3tal-mesh/) | `0.8.2` | `/network` (`Mesh Fleet`) | Fleet federation, mTLS pairing, and broadcaster mode (replaces deprecated `m3tal-mesh-node`). |

### Developing (Substantial Implementation, Active Work)

| Plugin | Version | Route | Tracking / Next Milestones |
| --- | --- | --- | --- |
| [`m3tal-hba-monitor`](./m3tal-hba-monitor/) | `0.16.2` | `/storage` (`HBA`) | Epic #84 — Phases 1–4 and CI/fixture Phase 5 complete; awaiting live physical HBA validation, clean-VM `apt` lifecycle check, and signed catalog publish. |
| [`m3tal-ops-console`](./m3tal-ops-console/) | `0.1.5` | `/ops-console` | Parent epic #27 (Phases 0–8 closed; `bubblewrap` deb dep and version sync complete). |
| [`m3tal-assistant`](./m3tal-assistant/) | `0.2.2` | `/assistant` | Local documentation RAG engine, Ollama/local model integration, and Core mutation planner. |

### Planned / Scaffold-Only (Not Yet Implemented)

| Plugin | Version | Route | Current State |
| --- | --- | --- | --- |
| [`m3tal-bench`](./m3tal-bench/) | `0.2.2` | `/diagnostics` | IPC & settings scaffold only (225-line template); needs real CPU/disk/GPU benchmark runner and live UI. |
| [`m3tal-traefik`](./m3tal-traefik/) | `0.2.2` | `/network` | IPC & settings scaffold only (225-line template); needs Traefik v3 API, router/TLS management, and live UI. |
| [`m3tal-vpn`](./m3tal-vpn/) | `0.2.2` | `/network` | IPC & settings scaffold only (225-line template); needs Gluetun/WireGuard control API, leak checks, and live UI. |

## Legacy / Consolidated Entries (No Separate Directory)

- `compose` → merged into [`m3tal-docker`](./m3tal-docker/)
- `stack-orchestrator` (`m3tal-stacks`) → bundled as Stack Templates inside [`m3tal-docker`](./m3tal-docker/)
- `mesh-node` → deprecated and merged into [`m3tal-mesh`](./m3tal-mesh/) (`broadcaster_only_mode`)
- `ai-engine` → superseded by [`m3tal-assistant`](./m3tal-assistant/)

## Known Tracking Gaps

- **`catalog.json` / `catalog.json.sig`**: signed externally by the automated `m3tal-core` release pipeline (`github-actions[bot]`). Update legacy entries and statuses through that signing workflow rather than editing `catalog.json` unsigned.
- **Unstarted plugin epics**: file dedicated epics before beginning `m3tal-bench`, `m3tal-traefik`, and `m3tal-vpn` implementations.
