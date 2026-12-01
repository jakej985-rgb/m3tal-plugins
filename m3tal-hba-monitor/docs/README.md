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

HBA-01 scaffold, HBA-02 discovery, HBA-03 controller identification, HBA-04 PCIe link/AER
monitoring, HBA-05 collection data model and HBA-06 SAS topology/PHY monitoring. The daemon
implements identity, lifecycle, configuration, a bounded read-only sysfs discovery pass (PCI
functions, SCSI/SAS hosts, PHYs, ports, end devices, expanders, enclosures and SCSI-attached block
devices), an LSI/Broadcom adapter registry (SAS2008, SAS2308, SAS3008 plus LSI-branded board
models; unknown controllers reported as unsupported), per-adapter PCIe capability/negotiation and
AER evidence, full SAS topology and raw PHY counter evidence, and a collector that reports all of
it. SMART passthrough, event correlation, drive health and history storage arrive in later tasks of
epic #84.

## Discovery

Sources, states, identity rules and bounds are documented in the
[plugin README](../README.md#3-discovery-hba-02-through-hba-04). In short:

- `pci`, `scsi_host`, `sas_phy`, `sas_port`, `sas_device`, `sas_expander`, `enclosure` and `block`
  are read independently; one may fail without cancelling the others.
- `ok`, `missing`, `permission_denied`, `malformed`, `unsupported`, `truncated` and `error` are
  distinct states, and unavailable values are never rendered as zero.
- The discovery snapshot uses a WWID display identity with a SCSI-address fallback. The normalized
  observation model uses WWID, then serial, and keeps kernel/SCSI/PCI paths transient.
- Controllers are identified from PCI vendor/device/subsystem IDs. Subsystem IDs only refine a
  device match, never replace it; unknown LSI controllers are reported as unsupported instead of
  being dropped, and non-LSI controllers are left in the PCI snapshot untouched.
- PCIe link state compares the adapter's negotiated speed/width with its own maximum capability;
  `limited` is an observation, not a fault. Raw AER category/total counters are retained, with
  per-pass `baseline`, `clean`, `sticky`, `rising`, `reset`, and `unavailable` annotations.
- SAS topology joins PHYs to ports and attached endpoints, and records host and expander PHYs,
  endpoints, expanders and enclosures. Every PHY, including an unattached one, is kept; PHY
  counters, negotiated rate, link state and attached SAS address are evidence, not a verdict.
  Timestamped link/port changes and removals are process-local and restart at a new baseline.
- A pass is capped at 2 s and 2048 records per source, each attribute read stops at 4 KiB, and PCIe
  enrichment is capped at seven reads for each of at most 64 adapters. A truncated or failed
  topology source marks the topology incomplete so missing entries are not reported as removals.
- No sysfs writes, no ioctls, no shell commands, and no elevated privileges. PCIe/AER and SAS
  evidence is read from world-readable attributes; root-port AER totals are not read in this phase.

**Permissions.** The plugin runs unprivileged. Most discovery attributes are world-readable; when a
distribution restricts them, the affected source reports `permission_denied` and the rest of the
pass still succeeds.

## Data model

The versioned collection payload is documented in the
[plugin README](../README.md#collection-data-model-hba-05). In short:

- `telemetry.observations` carries `hba-monitor.observations/v1` and names the Core-owned
  `m3tal.device-identity/v1` contract it is keyed by. The manifest owns the release version and
  `m3tal.init` keeps its own handshake report; the payload does not embed a copy that can go stale.
- Controller, PCIe link, SAS port, SAS PHY, SAS enclosure, storage device, protocol-specific drive
  health, event, finding, alert and health-snapshot models are normalized; the payload is built
  from discovery, never from UI tables. HBA-06 populates ports, PHYs and enclosures from the SAS
  sysfs classes.
- Measurements carry source, timestamp and availability. A valid zero is `value: 0` with
  `availability: ok`; unavailable evidence is never zero.
- Stable IDs are SAS addresses, WWIDs or serials. Kernel names, SCSI/PCI addresses and sysfs paths
  are transient references only, and ambiguous or conflicting identities stay separate.
- Health domains are independent and have no aggregate status: collector, controller, PCIe, SAS
  PHY, device, SAS/SCSI, ATA SMART and NVMe. Controller and device health stay `unknown` until their
  probes exist, PCIe availability is unknown if any sampled link lacks usable state, and SAS/SCSI is
  also unknown in this phase. SAS PHY health stays `unknown` because raw counters do not produce a
  verdict; its availability is unknown if any observed PHY lacks a usable link state. ATA SMART and
  NVMe telemetry remain owned by `m3tal-smart`.
- No REST or WebSocket API is added; the existing JSON-RPC `m3tal.collect` response is the only
  transport.

## Packaging

The plugin has a `plugin.yaml` and joins the `hba-monitor` release unit in `release-units.json`, so
the standard release workflow can build `m3tal-plugin-hba-monitor`.
