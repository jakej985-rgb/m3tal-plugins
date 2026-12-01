# M3TAL HBA Monitor Plugin (`m3tal-hba-monitor`)

[![Status: Discovery](https://img.shields.io/badge/Status-Discovery-orange.svg)](https://m3tal.io)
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

## 2. Task Status (HBA-01, HBA-02)

- **HBA-01** — declarative manifest (`plugin.yaml`, `m3tal.io/v1alpha1`) with identity,
  capabilities, settings, widget, and UI tab; JSON-RPC 2.0 newline-delimited stdio daemon
  (`m3tal.init`, `m3tal.collect`, `m3tal.action`, `m3tal.shutdown`); validated, persisted settings;
  build, test, and IPC smoke-test targets in `Makefile`.
- **HBA-02** — Linux hardware discovery engine: PCI functions, SCSI/SAS hosts and the block devices
  behind them, with their relationships, per-value availability states, and a bounded read-only
  pass (see [Discovery](#3-discovery-hba-02)).

Controller family identification (HBA-03), PCIe link/AER monitoring (HBA-04), the collection data
model (HBA-05), SAS topology and PHY counters (HBA-06), SAS/SCSI drive health, events, SQLite
history, and the Ops Console views follow in epic #84.

---

## 3. Discovery (HBA-02)

`m3tal.collect` runs one bounded, read-only pass over sysfs. Three sources are read in order, and
each reports its own state:

- **`pci`** — `/sys/bus/pci/devices`: every PCI function with vendor, device and subsystem IDs,
  class, revision, and bound driver.
- **`scsi_host`** — `/sys/class/scsi_host`: every SCSI/SAS host with its driver (`proc_name`),
  controller id (`unique_id`), and linked PCI address.
- **`block`** — `/sys/class/block`: every block device reached through a SCSI host, with its WWID,
  vendor, model, revision, serial, and major:minor.

Source and attribute states are distinct on purpose: `ok`, `missing` (the kernel does not expose
it), `permission_denied`, `malformed`, `unsupported`, `truncated`, and `error`. An unavailable value
is never reported as `0` or as an empty string; the collector renders it as
`unavailable (<state>)`.

**Identity.** A device is identified by its WWID when the kernel exposes one and by its SCSI
address (`host:channel:target:lun`) otherwise. The kernel name (`/dev/sdb`) is recorded for
operators but is never an identity, because it moves across boots and hotplug events. PCI and SCSI
relationships come from sysfs links and host ids, never from device names.

**Bounds.** One pass is capped at 2 s and 2048 records per source, and every attribute read stops
at 4 KiB. A source that fails (permissions, absent class, malformed data) is recorded and the rest
of the pass still returns; a pass with no supported HBA returns a valid empty result.

`discovery.status` is `ok` when every source was read, `degraded` when some source failed but data
came back, and `unavailable` when nothing usable was read. An absent subsystem (for example no
`scsi_host` class on a host without a controller) is `missing`, which is normal and does not
degrade the pass.

---

## 4. IPC Methods

| Method | Description |
|---|---|
| `m3tal.init` | Handshake reporting identity, version, and capabilities; applies Core's startup configuration. |
| `m3tal.collect` | Runs one discovery pass; returns `status`, `metrics`, `tables`, `telemetry`, and a message. |
| `m3tal.action` | Dispatches `get_settings` and `set_settings`. |
| `m3tal.shutdown` | Stops the sampler, releases resources, and ends the stdio loop. |

---

## 5. Settings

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

## 6. Development

```bash
make build      # compile bin/m3tal-hba-monitor
make test       # run unit tests
make test-ipc   # JSON-RPC handshake, collect, and shutdown smoke test
```

---

## 7. Debian Installation (When Released)

```bash
sudo apt update
sudo apt install -y m3tal-plugin-hba-monitor
```
