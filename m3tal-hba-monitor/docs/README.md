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

HBA-01 scaffold, the HBA-02 discovery engine, HBA-03 controller identification and HBA-04 PCIe
link/AER monitoring. The daemon implements identity, lifecycle, configuration, a bounded read-only
sysfs discovery pass (PCI functions, SCSI/SAS hosts, host PHYs and SCSI-attached block devices), an
LSI/Broadcom adapter registry (SAS2008, SAS2308, SAS3008 plus LSI-branded board models; unknown
controllers reported as unsupported), per-adapter PCIe capability/negotiation and AER evidence,
and a collector that reports all of it. SAS PHY counters, SMART passthrough, event correlation and
history storage arrive in later tasks of epic #84.

## Discovery

Sources, states, identity rules and bounds are documented in the
[plugin README](../README.md#3-discovery-hba-02-through-hba-04). In short:

- `pci`, `scsi_host`, `sas_phy` and `block` are read independently; one may fail without cancelling
  the others.
- `ok`, `missing`, `permission_denied`, `malformed`, `unsupported`, `truncated` and `error` are
  distinct states, and unavailable values are never rendered as zero.
- Devices are identified by WWID, falling back to the SCSI address; `/dev/sdX` names are
  informational only.
- Controllers are identified from PCI vendor/device/subsystem IDs. Subsystem IDs only refine a
  device match, never replace it; unknown LSI controllers are reported as unsupported instead of
  being dropped, and non-LSI controllers are left in the PCI snapshot untouched.
- PCIe link state compares the adapter's negotiated speed/width with its own maximum capability;
  `limited` is an observation, not a fault. Raw AER category/total counters are retained, with
  per-pass `baseline`, `clean`, `sticky`, `rising`, `reset`, and `unavailable` annotations.
- A pass is capped at 2 s and 2048 records per source, each attribute read stops at 4 KiB, and PCIe
  enrichment is capped at seven reads for each of at most 64 adapters.
- No sysfs writes, no ioctls, no shell commands, and no elevated privileges. PCIe/AER evidence is
  read from world-readable `0444` attributes; root-port AER totals are not read in this phase.

**Permissions.** The plugin runs unprivileged. Most discovery attributes are world-readable; when a
distribution restricts them, the affected source reports `permission_denied` and the rest of the
pass still succeeds.

## Packaging

The plugin has a `plugin.yaml` and joins the `hba-monitor` release unit in `release-units.json`, so
the standard release workflow can build `m3tal-plugin-hba-monitor`.
