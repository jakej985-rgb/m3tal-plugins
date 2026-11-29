# Mesh Node (`m3tal-mesh-node`)

- **Status**: `available`
- **Directory**: `m3tal-mesh-node/`
- **Process Name**: `m3tal-mesh-node`
- **Debian Package**: `m3tal-plugin-mesh-node`
- **Release Unit**: `mesh` (versions in lockstep with `m3tal-mesh`)
- **UI Route**: `/mesh-node`
- **Capabilities**: `collector`, `actions`, `ui_view`, `settings`

## Overview

Headless telemetry broadcaster and node metrics daemon for servers, NAS devices, and secondary machines. Gathers local CPU, RAM, storage, and GPU metrics, advertises over mDNS, and serves authenticated telemetry on TCP port `9321` by default.

## Implemented Actions

- `get_telemetry`
- `beacon_ping`
- `set_settings`
- `get_settings`

## Installation

```bash
sudo apt update
sudo apt install -y m3tal-plugin-mesh-node
sudo systemctl reload-or-restart m3tal-api
```

## Troubleshooting Notes

- Confirm TCP port `9321` (or configured port) is reachable between the node and `m3tal-mesh`.
- Confirm pairing token/password matches on sender and reader.
- Confirm mDNS is allowed on the LAN if using automatic discovery.
