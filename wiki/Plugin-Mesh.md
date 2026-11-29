# Mesh Fleet (`m3tal-mesh`)

- **Status**: `available`
- **Directory**: `m3tal-mesh/`
- **Process Name**: `m3tal-mesh`
- **Debian Packages**: `m3tal-plugin-mesh` (reader/dashboard), `m3tal-plugin-mesh-cluster` (full peer bundle)
- **Release Unit**: `mesh` (`cluster: true`)
- **UI Route**: `/mesh`
- **Capabilities**: `collector`, `actions`, `ui_view`, `settings`

## Overview

Federates telemetry across M3TAL nodes on the local network or personal cloud, discovers peers, pairs authenticated nodes (using Core API keys or optional pairing tokens), and renders fleet health.

## Implemented Actions

- `pair_node`
- `test_node`
- `update_node`
- `forget_node`
- `ping_node`
- `scan_network`
- `set_settings`
- `get_fleet`
- `get_peers`
- `get_settings`

## Installation

```bash
# Reader/dashboard package
sudo apt install -y m3tal-plugin-mesh

# Full peer bundle (recommended for a primary node)
sudo apt install -y m3tal-plugin-mesh-cluster
```

## Development Commands

```bash
make build PLUGIN=m3tal-mesh
make test PLUGIN=m3tal-mesh
make audit PLUGIN=m3tal-mesh
```
