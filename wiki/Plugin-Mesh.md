# Mesh Fleet (`m3tal-mesh`)

- **Status**: `available`
- **Directory**: `m3tal-mesh/`
- **Process Name**: `m3tal-mesh`
- **Debian Packages**: `m3tal-plugin-mesh` (reader/dashboard), `m3tal-plugin-mesh-cluster` (full peer bundle)
- **Release Unit**: `mesh` (`cluster: true`)
- **UI Route**: `/network` (`Mesh Fleet` tab)
- **Capabilities**: `collector`, `actions`, `ui_view`, `settings`

## Overview

Federates telemetry across M3TAL nodes on the local network or personal cloud, discovers peers, pairs authenticated nodes (using Core API keys or optional pairing tokens), and renders fleet health.

## Broadcaster Mode

`m3tal-mesh` replaces the deprecated `m3tal-mesh-node` plugin (merged in v0.6.0). Setting `broadcaster_only_mode` turns the plugin into the headless sender previously provided by `m3tal-mesh-node`: it broadcasts CPU, GPU, and disk metrics without polling peers, and exposes the telemetry endpoint consumed by mesh peers.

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
- `get_telemetry`
- `beacon_ping`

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
