# HBA Monitor (`m3tal-hba-monitor`)

- **Status**: `developing`
- **Directory**: `m3tal-hba-monitor/`
- **Process Name**: `m3tal-hba-monitor`
- **Debian Package**: `m3tal-plugin-hba-monitor`
- **Release Unit**: `hba-monitor`
- **UI Route**: `/storage` (`HBA` tab, `hba_monitor`)
- **Widget**: `hba-overview` (`HBA Health`)
- **Capabilities**: `collector`, `settings`, `ui_view`, `ui_widget`
- **Host Requirements**: `smartctl` from `smartmontools` (`root: false`)

## Overview

Linux storage-controller and fabric health monitoring: PCIe HBAs, SAS/SATA PHY links, expanders, enclosures, and SAS/SCSI drives attached through the controller.

## Current Capabilities (HBA-01 – HBA-06)

- **Bounded Read-Only Sysfs Discovery**: PCI functions, SCSI/SAS hosts, host PHYs, and SCSI-attached block devices.
- **Controller Identification**: LSI/Broadcom adapter registry (`SAS2008`, `SAS2308`, `SAS3008`; unknown controllers reported cleanly as unsupported).
- **PCIe Link & AER Monitoring**: Per-adapter link width/speed and AER evidence with per-pass deltas.
- **Collection Data Model**: Versioned, UI-independent observation payload with stable identities and separate health domains.
- **SAS Topology & Enclosures (HBA-06)**: Bounded SAS expander and enclosure discovery with host-free enclosure identity and conservative topology source states.

## Development Commands

```bash
make build PLUGIN=m3tal-hba-monitor
make test PLUGIN=m3tal-hba-monitor
make audit PLUGIN=m3tal-hba-monitor
```
