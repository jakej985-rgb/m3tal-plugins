# m3tal-hba-monitor Documentation

`m3tal-hba-monitor` monitors Linux storage controllers and the SAS/SATA fabric: HBAs, PCIe links,
PHYs, expanders, and attached drives.

## Scope

- Owned here: PCIe/SAS topology, controller and PHY health, SAS/SATA link errors, and SAS/SCSI
  drive health through the controller.
- Owned by [`smart-disk`](../../m3tal-smart/) (process `m3tal-smart`): SATA/ATA SMART and NVMe
  telemetry. The two plugins are independently installable and do not depend on each other at
  runtime.
- Read-only by default: no arbitrary shell commands, no writes to controller firmware or drive
  configuration.

## Status

HBA-01 scaffold, HBA-02 discovery, HBA-03 controller identification, HBA-04 PCIe link/AER
monitoring, HBA-05 collection data model, HBA-06 SAS topology/PHY monitoring, HBA-07 drive
discovery/stable identity mapping, HBA-08 native SAS/SCSI drive health, HBA-09 kernel and
controller events, HBA-10 SQLite history, HBA-11 counter trends, HBA-12 diagnostic correlation
and HBA-13 alerts. The daemon implements identity, lifecycle, configuration, a bounded read-only
sysfs discovery pass (PCI functions, SCSI/SAS hosts, PHYs, ports, end devices, expanders,
enclosures and SCSI-attached block devices), an LSI/Broadcom adapter registry (SAS2008, SAS2308,
SAS3008 plus LSI-branded board models; unknown controllers reported as unsupported), per-adapter
PCIe capability/negotiation and AER evidence, full SAS topology and raw PHY counter evidence,
HBA-attached drive identity/attachment/protocol/lifecycle evidence, read-only SAS/SCSI health
evidence through fixed `smartctl` calls, bounded kernel events, durable history, counter trends,
versioned diagnostics, deduplicated alerts, the HBA-14–16 Ops Console views (with Active Alerts
and Recent Events overview panels, persisted PCIe history drawers, and `ui_show_empty_phys`
toggle), the HBA-17 HBA-attached drives view (with optional `smart-disk` correlation) and
filterable read-only history list queries (`list_events`, `list_findings`, `list_alerts`,
`list_drive_history`, `list_pcie_history`), and HBA-18 Playwright verification. Phase 5
compatibility (`COMPATIBILITY.md`), simulation tests, security audit (`SECURITY_AUDIT.md`), and
packaging/release qualification (`RELEASE_QUALIFICATION.md`) are complete for CI/fixture scope;
live physical HBA hardware validation, clean-VM `dpkg`/`apt` lifecycle testing, and signed
`catalog.json` publishing remain external gates.

## Discovery

Sources, states, identity rules and bounds are documented in the
[plugin README](../README.md#3-discovery-hba-02-through-hba-04). In short:

- `pci`, `scsi_host`, `sas_phy`, `sas_port`, `sas_device`, `sas_expander`, `enclosure` and `block`
  are read independently; one may fail without cancelling the others.
- `ok`, `missing`, `permission_denied`, `malformed`, `unsupported`, `truncated` and `error` are
  distinct states, and unavailable values are never rendered as zero.
- The discovery snapshot uses a WWID display identity, then a joined SAS address, with a
  SCSI-address fallback. The normalized observation model uses WWID; SATA then prefers its serial
  over the expander-assigned SAS address, while SAS/unknown protocols prefer SAS address then
  serial. Linux/kernel/SCSI/PCI paths stay transient.
- HBA drives are exactly the direct-access disk block devices whose SCSI host links to a storage
  controller the adapter registry claims. The SCSI type attribute must be `0`, with the `sd` kernel
  name used only when the type is unavailable. Motherboard SATA, NVMe, USB and virtio paths stay raw
  `non_hba` evidence; optical and tape block devices stay raw `non_disk` evidence. Block-class
  partitions (`sda1`) are not independent drives and are skipped without marking the pass
    uncertain. A host whose PCI link is unreadable or missing from the PCI snapshot, or whose PCI
  identity cannot rule out a monitored controller, yields raw `unknown` attachment, marks the pass
  `attachment_uncertain` and degrades its status. None of these is ever attributed to an HBA
  or counted as an HBA
  drive. Protocol follows explicit evidence only (`ATA` vendor = SATA, valid SAS endpoint = SAS,
  otherwise unknown), and a renumbered `/dev/sdX` keeps one stable drive key while recording the
  path change. A SATA drive's serial, not its expander-assigned SAS address, is its stable key.
- Drive lifecycle is process-local: complete passes add, remove, rediscover and path-change drives
  with first/last-seen timestamps. A failed or truncated `pci`, `scsi_host`, `sas_device` or
  `block` source, or an uncertain host PCI attachment, suppresses disappearance conclusions but
  still advances last-seen evidence. Two
  drives sharing one stable identity are ambiguous and their add/remove reports are suppressed
  while the duplicate is present; once the key is unique again, including when no drive carries
  it, a later disappearance is still reported. WWID/SAS/serial aliases migrate a lifecycle to the
  new primary key when
  identity evidence appears or disappears, while transient local paths are never aliases. Missing
  identifiers stay unresolved and non-correlatable instead of becoming a fake stable identity.
- SAS/SCSI drive health is collected only for SAS-protocol drives. `/usr/sbin/smartctl` is
  invoked with structured arguments and no shell. The probe reports SMART status, temperature,
  uncorrected media errors and grown defects; a failed SMART status, smartctl's failing-disk bit or
  non-zero uncorrected media errors makes the drive's SAS/SCSI status `degraded`. A missing tool,
  permission denial, timeout,
  unsupported log page, malformed output, truncated output, failed command, partial error-counter
  log or serial mismatch is a distinct availability state and never stops discovery. A failed
  command with partially parsed evidence keeps its measurements but is not reported as usable.
  An optional `failure` code keeps timeout, cancellation, command failure, identity mismatch,
  budget exhaustion, probe limits, a missing execute bit and device access denial distinct.
  Probes are bounded to 2 s per drive, 64 drives, four concurrent processes and 8 s per pass;
  `collect_smart` disables them and `smart_interval` caches usable or unsupported results. SATA
  ATA SMART and NVMe remain owned by `smart-disk`.
- WWNs are canonicalized to one lowercase body, so `0x…`, `naa.…` and `eui.…` spellings of the
  same identifier do not create different stable IDs; non-hex `naa.`/`eui.` bodies are malformed.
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
- Kernel events come from a fixed `/usr/bin/journalctl` or `/bin/journalctl` with a bounded
  kernel-only read. A missing or denied journal is non-fatal, duplicates are suppressed, and
  hardware association needs PCI, SAS, host or kernel-name evidence.
- History is stored in SQLite under the persistent plugin data directory. Migrations are
  versioned and transactional, retention is configurable, and a bounded background writer keeps
  collection from blocking on disk. The database is never deleted automatically.
- Counter trends share one engine: baseline, delta, rate, reset, wrap, unknown and unavailable.
  Rates use actual elapsed time, missing samples never become zero, and every trend carries its
  sample count and coverage.
- Diagnostics are versioned rules with evidence, confidence, alternatives, recommended checks and
  a time window. One counter cannot produce a high-confidence fault; weak evidence stays
  inconclusive.
- Alerts map validated evidence onto critical, high, warning, notice and info. Active alerts
  deduplicate, resolved alerts cool down, recovery resolves the match, and history is persisted.
  Alerts are returned in `m3tal.collect`; no Core push or streaming capability is assumed.
- No sysfs writes, no direct ioctls from the plugin, no shell commands, and no elevated
  privileges. PCIe/AER and SAS evidence is read from world-readable attributes; root-port AER
  totals are not read in this phase. The SAS/SCSI probe delegates read-only SG_IO to `smartctl`.

**Permissions.** The plugin runs unprivileged. Most discovery attributes are world-readable; when a
distribution restricts them, the affected source reports `permission_denied` and the rest of the
pass still succeeds. The Debian package depends on `smartmontools`; manual installs must install it
too. `smartctl` needs read access to the whole SCSI disk. If the plugin user cannot
open `/dev/sdX`, SAS/SCSI health reports `permission_denied`; no privileged helper is added.

## Data model

The versioned collection payload is documented in the
[plugin README](../README.md#collection-data-model-hba-05). In short:

- `telemetry.observations` carries `hba-monitor.observations/v1` and names the Core-owned
  `m3tal.device-identity/v1` contract it is keyed by. The manifest owns the release version and
  `m3tal.init` keeps its own handshake report; the payload does not embed a copy that can go stale.
- Controller, PCIe link, SAS port, SAS PHY, SAS enclosure, storage device, protocol-specific drive
  health, health ownership, event, finding, alert and health-snapshot models are normalized; the
  payload is built from discovery, never from UI tables. HBA-06 populates ports, PHYs and
  enclosures from the SAS sysfs classes, HBA-07 populates storage devices with their identity,
  attachment, protocol, capacity, controller/port links and lifecycle annotations, HBA-08
  populates SAS/SCSI health for SAS drives, HBA-09 adds events, HBA-11 adds counter trends,
  HBA-12 adds diagnostics and HBA-13 adds alerts.
- Measurements carry source, timestamp and availability. A valid zero is `value: 0` with
  `availability: ok`; unavailable evidence is never zero.
- Stable IDs are SAS addresses, WWIDs or serials. Linux/kernel names, SCSI/PCI addresses and sysfs
  paths are transient references only, and ambiguous or conflicting identities stay separate.
- Each storage device names its protocol health ownership: SAS/SCSI belongs to `m3tal-hba-monitor`;
  ATA SMART belongs to `smart-disk` (the `m3tal-smart` process) for SATA and is unresolved for an
  unknown protocol; it is not applicable to SAS, and NVMe is not applicable. SAS/SCSI health is
  collected for SAS drives, and `m3tal-smart` is neither required nor invoked. Existing v1
  `DriveHealth` source/reason fields keep the `m3tal-smart` process token; only `health_ownership`
  uses `smart-disk`.
- Health domains are independent and have no aggregate status: collector, controller, PCIe, SAS
  PHY, device, SAS/SCSI, ATA SMART and NVMe. Controller and device health stay `unknown` until their
  probes exist, PCIe availability is unknown if any sampled link lacks usable state, and SAS/SCSI
  grades only SAS drives from their own probe evidence (`ok`, `degraded`, or `unknown` with the
  specific availability; `unsupported` or `unavailable` only when every SAS drive reports that
  state). SAS PHY health stays `unknown` because raw counters do not produce a verdict; its
  availability is unknown if any observed PHY lacks a usable link state. ATA SMART and NVMe
  telemetry belong to `smart-disk` (the `m3tal-smart` process).
- No REST or WebSocket API is added; the existing JSON-RPC `m3tal.collect` response is the only
  transport.

## Dashboard

The `/storage` HBA tab is a static, self-contained page. It polls the existing
`GET /api/v2/plugins/hba-monitor/collect` endpoint every `ui_refresh_seconds` while the tab is
visible; it adds no API and no background sampling. It shows collection state, the last real
collection time and age, a stale state, the observation summary, eight independent health
domains, one card per controller with its PCIe link and AER evidence, the eight sysfs sources and
the kernel event source. A missing payload, a missing event source or an unsupported domain is
shown as such, never as zero.

The controller cards show the negotiated PCIe link against adapter capability, any observed link
change, and the correctable, fatal and non-fatal AER totals with deltas and trends. Two session
charts draw AER totals and the negotiated link width or speed, one line per adapter, from the
collect responses this page received. Samples live in page memory only, so the charts start empty
on reload; a counter that was not reported is a gap, never zero.

The SAS topology section shows controllers, host and expander ports, expanders, enclosures and
attached devices from discovered evidence. It marks unresolved relationships, keeps unattached
PHYs visible, shows each PHY's rate, link state, SAS address, counter total versus delta and last
transition, lists recent topology transitions, and falls back to a compact list with port, device
and PHY details when evidence is incomplete or the screen is narrow. The last PHY transition is
kept in page memory for the life of the page session.

The drive view, Active Alerts / Recent Events overview panels, filterable events/findings views,
and narrow schema-v3 history list queries ship with HBA-14–18. Schema v4 and background sampling
are not used.

## Qualification Docs

- [COMPATIBILITY.md](./COMPATIBILITY.md) — SAS2008/SAS2308/SAS3008 matrix and SAS2308 profile
- [SECURITY_AUDIT.md](./SECURITY_AUDIT.md) — least-privilege, subprocess, and read-only audit
- [RELEASE_QUALIFICATION.md](./RELEASE_QUALIFICATION.md) — packaging, SQLite backup/uninstall, and external gates

## Packaging

The plugin has a `plugin.yaml` and joins the `hba-monitor` release unit in `release-units.json`, so
the standard release workflow can build `m3tal-plugin-hba-monitor`.
