# Smart Disk Telemetry (`m3tal-smart`)

- **Status**: `available`
- **Directory**: `m3tal-smart/`
- **Process Name**: `m3tal-smart`
- **Debian Package**: `m3tal-plugin-smart`
- **Release Unit**: `smart`
- **UI Route**: `/storage` (`Drives` tab, `smart_disks`), widget `smart-disk-health`
- **Capabilities**: `collector`, `actions`, `ui_view`, `ui_widget`, `settings`
- **Required host binaries**: `smartctl`, `nvme`

## Overview

SATA/ATA SMART and NVMe health telemetry for M3TAL Core: temperature, media errors, endurance/wear indicators, short self-tests, and health history.

## Protocol Ownership

This plugin owns SATA/ATA SMART and NVMe drive health only. It does **not** own SAS/SCSI drive health, remains independently installable, and may optionally correlate with HBA Monitor.

## Settings

- `scan_interval` — SMART polling cadence (default `60s`).
- `enable_selftest` — permit automated background short self-tests (default `false`).

## Development Commands

```bash
make build PLUGIN=m3tal-smart
make test PLUGIN=m3tal-smart
make audit PLUGIN=m3tal-smart
make package PLUGIN=m3tal-smart
```
