# m3tal-hba-monitor Documentation

`m3tal-hba-monitor` monitors Linux storage controllers and the SAS/SATA fabric: HBAs, PCIe links,
PHYs, expanders, and attached drives.

## Scope

- Owned here: PCIe/SAS topology, controller and PHY health, SAS/SATA link errors, and SAS/SCSI
  drive health through the controller.
- Owned by [`m3tal-smart`](../../m3tal-smart/): SATA/ATA SMART and NVMe telemetry. The two plugins
  are independently installable and do not depend on each other at runtime.
- Read-only by default: no arbitrary shell commands, no writes to controller firmware or drive
  configuration.

## Status

HBA-01 scaffold. The daemon implements identity, lifecycle, configuration, and a configuration-only
collector. Topology discovery, SMART passthrough, event correlation, and history storage arrive in
later tasks of epic #84.

## Packaging

The plugin has a `plugin.yaml` and joins the `hba-monitor` release unit in `release-units.json`, so
the standard release workflow can build `m3tal-plugin-hba-monitor`.
