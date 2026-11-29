# m3tal-mesh Documentation

`m3tal-mesh` is the unified fleet federation dashboard and telemetry broadcaster plugin for M3tal Core (replacing the deprecated `m3tal-mesh-node` package, which was merged into `m3tal-mesh` in v0.6.0).

## Identity

- Plugin name: `mesh`
- Process: `m3tal-mesh`
- Packages: `m3tal-plugin-mesh`, `m3tal-plugin-mesh-cluster`
- Route: `/mesh`
- Status: available

## Capabilities

`collector`, `actions`, `ui_view`, `settings`

## Actions

`pair_node`, `test_node`, `update_node`, `forget_node`, `ping_node`, `scan_network`, `set_settings`, `get_fleet`, `get_peers`, `get_settings`

## Settings

Pairing token/password policy, default node port `9321`, and LAN mDNS discovery.

## Build and release

```bash
make build PLUGIN=m3tal-mesh
make test PLUGIN=m3tal-mesh
make audit PLUGIN=m3tal-mesh
make package PLUGIN=m3tal-mesh
```

The `mesh` release unit in `.github/workflows/release-plugins.yml` builds `m3tal-mesh` and the `m3tal-plugin-mesh-cluster` metapackage (`m3tal-mesh-node` is deprecated and merged into `m3tal-mesh`).

See the plugin [`README.md`](../README.md), [`plugin.yaml`](../plugin.yaml), and repository [`docs/IPC_PROTOCOL.md`](../../docs/IPC_PROTOCOL.md).
