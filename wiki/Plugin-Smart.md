# Smart Disk Telemetry (`m3tal-smart`)

- **Status**: `available`
- **Directory**: `m3tal-smart/`
- **Process Name**: `m3tal-smart`
- **Debian Package**: `m3tal-plugin-smart`
- **Release Unit**: `smart`
- **UI Route**: `/storage` (`Drives` tab, `smart_disks`)
- **Capabilities**: `collector`, `actions`, `ui_view`, `ui_widget`, `settings`

## Overview

Drive health telemetry, NVMe wear life, S.M.A.R.T. self-tests, and temperature history for M3TAL Core.

> SATA/ATA SMART and NVMe telemetry live in `m3tal-smart`; storage-controller and SAS/PCIe HBA fabric health live in [HBA Monitor (`m3tal-hba-monitor`)](Plugin-HBA-Monitor). Both plugins are independently installable.

## Installation

```bash
sudo apt update
sudo apt install -y m3tal-plugin-smart
sudo systemctl reload-or-restart m3tal-api
```

## Development Commands

```bash
make build PLUGIN=m3tal-smart
make test PLUGIN=m3tal-smart
make audit PLUGIN=m3tal-smart
make package PLUGIN=m3tal-smart
```
