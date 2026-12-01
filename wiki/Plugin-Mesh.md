# Mesh Fleet (`m3tal-mesh`)

- **Status**: `available`
- **Directory**: `m3tal-mesh/`
- **Process Name**: `m3tal-mesh`
- **Debian Packages**: `m3tal-plugin-mesh`, `m3tal-plugin-mesh-cluster`
- **Release Unit**: `mesh` (`cluster: true`)
- **UI Route**: `/network` (`Mesh Fleet` tab, `mesh_fleet`)
- **Capabilities**: `collector`, `actions`, `ui_view`, `settings`

## Overview

Multi-node clustering, peer discovery, mutual TLS pairing, telemetry federation, and built-in telemetry broadcasting (`broadcaster_only_mode`). Replaces the deprecated `m3tal-mesh-node` plugin (merged into `m3tal-mesh`).

## Installation

```bash
# Reader/dashboard or broadcaster package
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
