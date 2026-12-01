# M3TAL HBA Monitor Plugin (`m3tal-hba-monitor`)

[![Status: Scaffold](https://img.shields.io/badge/Status-Scaffold-orange.svg)](https://m3tal.io)
[![Process Identity: m3tal-hba-monitor](https://img.shields.io/badge/Process-m3tal--hba--monitor-brightgreen.svg)](https://m3tal.io)
[![Package: m3tal-plugin-hba-monitor](https://img.shields.io/badge/Package-m3tal--plugin--hba--monitor-blue.svg)](https://m3tal.io)

The **M3TAL HBA Monitor Plugin** (`m3tal-hba-monitor`) owns Linux storage-controller and fabric
health: PCIe HBAs, SAS/SATA PHY links, expanders, and the drives attached to them. It is the
counterpart to `m3tal-smart`, which owns SATA/ATA SMART and NVMe telemetry; neither plugin
requires the other at runtime.

---

## 1. Architectural Overview & Identity

- **Plugin ID**: `hba-monitor`
- **Canonical Process Identity**: `m3tal-hba-monitor`
- **Package Name**: `m3tal-plugin-hba-monitor`
- **Dashboard UI Route**: `/storage` (`HBA` tab)
- **Capabilities**: `collector`, `settings`, `ui_view`, `ui_widget`
- **Privileges**: none required (`root: false`); read-only sysfs, kernel log, and `smartctl` access.

---

## 2. Task Status (HBA-01)

This directory is the HBA-01 scaffold:

- Declarative manifest (`plugin.yaml`, `m3tal.io/v1alpha1`) with identity, capabilities, settings, widget, and UI tab.
- JSON-RPC 2.0 newline-delimited stdio daemon: `m3tal.init`, `m3tal.collect`,
  `m3tal.action` (`get_settings`, `set_settings`), `m3tal.shutdown`.
- Validated, persisted settings for sampling, retention, SMART/event collection, and UI preferences.
- Build, test, and IPC smoke-test targets in `Makefile`.

Controller, PHY, and drive discovery is not implemented yet; the collector reports sampling
configuration only until HBA-02 lands. Future tasks add PCIe/SAS topology, SMART passthrough for
SAS/SCSI drives, event correlation, SQLite history, and the Ops Console view.

---

## 3. IPC Methods

| Method | Description |
|---|---|
| `m3tal.init` | Handshake reporting identity, version, and capabilities; applies Core's startup configuration. |
| `m3tal.collect` | Returns `status`, `metrics`, `tables`, `telemetry`, and a message. |
| `m3tal.action` | Dispatches `get_settings` and `set_settings`. |
| `m3tal.shutdown` | Stops the sampler, releases resources, and ends the stdio loop. |

---

## 4. Settings

| Key | Type | Default | Meaning |
|---|---|---|---|
| `sample_interval` | duration | `30s` | Topology sampling cadence |
| `retention_days` | integer (1–3650) | `30` | Days of history retained |
| `collect_smart` | boolean | `true` | Collect SMART attributes for attached drives |
| `smart_interval` | duration | `5m` | SMART refresh cadence (not shorter than `sample_interval`) |
| `collect_events` | boolean | `true` | Read kernel and `mpt3sas` events |
| `event_interval` | duration | `10s` | Event polling cadence |
| `ui_refresh_seconds` | integer (5–3600) | `30` | Dashboard refresh cadence |
| `ui_show_empty_phys` | boolean | `false` | Show lanes without an attached drive |

Settings persist to `~/.config/m3tal/plugins/hba-monitor/config.json`. Environment overrides
exist for `M3TAL_HBA_SAMPLE_INTERVAL`, `M3TAL_HBA_RETENTION_DAYS`, `M3TAL_HBA_COLLECT_SMART`,
and `M3TAL_HBA_COLLECT_EVENTS`.

---

## 5. Development

```bash
make build      # compile bin/m3tal-hba-monitor
make test       # run unit tests
make test-ipc   # JSON-RPC handshake, collect, and shutdown smoke test
```

---

## 6. Debian Installation (When Released)

```bash
sudo apt update
sudo apt install -y m3tal-plugin-hba-monitor
```
