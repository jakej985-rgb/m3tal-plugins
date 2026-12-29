# Changelog

All notable changes to `m3tal-hba-monitor` (HBA Monitor) will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
- HBA-17 bounded read-only SQLite history list actions (`list_events`, `list_findings`,
  `list_alerts`, `list_drive_history`, `list_pcie_history`) on schema v3 with strict filter
  validation, UTC RFC3339 normalization, parameterized SQL, and `null`-preserving unavailable
  values; plus dedicated HBA-Attached Drives (with protocol-separated SAS/SCSI and optional
  `smart-disk` ATA SMART/NVMe correlation), Active Alerts / Recent Events overview panels,
  filterable live/persisted Events and Diagnostic Findings UI, and `ui_show_empty_phys` toggle
  with explicit collapsed-count notice.
- HBA-18 Playwright desktop (`1440×900`) and mobile (`375×812`, `390×844`) UI verification suite
  (`tests/ui_verify.js`) plus `Makefile` `test-ui` and `audit` targets.
- HBA-19 SAS2008/SAS2308/SAS3008 compatibility matrix tests and `docs/COMPATIBILITY.md`
  (including the SAS2308 validation profile; live physical hardware sign-off remains pending).
- HBA-20 deterministic multi-pass simulation and fault-injection suite (`src/simulation_test.go`,
  `src/testdata/sas2308_regression.json`).
- HBA-21 security, permissions, and read-only audit (`docs/SECURITY_AUDIT.md`) plus malicious-path
  and mutating-action regression tests (`src/security_test.go`).
- HBA-22 release qualification report (`docs/RELEASE_QUALIFICATION.md`), SQLite backup/uninstall
  guidance, troubleshooting docs, and `PluginVersion` default sync to `0.16.2`.

### Fixed
- Hidden filter inputs in the Events/Findings filter bar now respect the `[hidden]` attribute
  despite `.filter-field { display: grid; }`, and `.history-drawer > summary` wraps cleanly on
  narrow mobile viewports.
- Added `readMu` synchronization in `historyStore` so concurrent read queries cannot race with
  `Close()`.

### Added
- HBA-02 Linux hardware discovery engine: one bounded, read-only sysfs pass over PCI functions,
  SCSI/SAS hosts and SCSI-attached block devices, with PCI and SCSI relationships derived from
  sysfs links and host ids instead of device names.
- Per-source and per-attribute availability states (`ok`, `missing`, `permission_denied`,
  `malformed`, `unsupported`, `truncated`, `error`); an unavailable value is never reported as zero.
- Stable device identity from the WWID, falling back to the SCSI address; kernel names such as
  `/dev/sdb` are recorded for operators but never used as identity.
- `m3tal.collect` now returns discovered controllers and block devices as tables and telemetry
  (`discovery` snapshot, controller/device counts, pass duration, failed-source count).
- Sysfs fixture tests covering no HBA, multiple controllers and drives, malformed and missing
  attributes, permission denial, entry caps, budget exhaustion, hotplug between passes and
  deterministic ordering.
- PCI identity is read in the kernel's actual `0x`-prefixed sysfs form (`0x1000`, `0x010700`)
  and normalized to bare lowercase hex, so real controllers reach the registry instead of reading
  as malformed; fixtures now write the same form, and a live-collect test refuses malformed PCI
  identity.
- HBA-03 LSI/Broadcom controller identification: a PCI-identity adapter registry (SAS2008,
  SAS2308, SAS3008 plus LSI-branded board models) that evaluates exact subsystem matches before
  device-level families, so selection is deterministic and independent of registry order.
- Adapter evidence from the SCSI host: chip/product name, board name, SAS address, firmware
  version and host PHY count. Firmware `00.00.00.00` placeholders report as unavailable, SAS
  addresses are validated as `0x` plus 16 hex digits, firmware components accept 1–3 digits
  (`%02d` is a minimum width) up to 255, and unavailable values keep their state.
- Unknown LSI storage controllers stay discoverable as `supported: false` instead of disappearing
  from the collector; non-LSI controllers are not claimed as adapters.
- A fourth discovery source, `sas_phy`, counts host PHYs per controller. The HBA-03 host
  count excludes expander PHYs (HBA-06 records those separately), and a denied enumeration reports
  `permission_denied` rather than zero PHYs.
- HBA-04 PCIe link and AER monitoring for identified adapters: maximum capability and negotiated
  speed/width as independent fields, derived `ok`/`limited`/`down`/`unknown` link state, observed
  link changes, and raw AER correctable/fatal/nonfatal category counts and totals.
- Per-pass AER deltas with `baseline`, `clean`, `sticky`, `rising`, `reset`, and `unavailable`
  states, including `previous_at`; counter decreases are resets, never negative deltas, and a
  restart starts from baseline. A missing/denied/malformed AER file is unavailable, not zero.
- The `hba_pcie_links` collector table and nine additive `hba_pcie_*` metrics. A limited link or
  rising AER counter is reported without changing discovery health.
- Fixture tests for the SAS2308 Gen3 x8/Gen2 x4 target, link stability/change/unavailable/down,
  AER parsing, resets, sticky/rising counters, the adapter cap/deadline and the collector contract.
- HBA-05 normalized collection data model: a versioned `hba-monitor.observations/v1` payload at
  `telemetry.observations` with Controller, PCIe link, SAS port, SAS PHY, storage device,
  protocol-specific drive health, controller event, diagnostic finding, alert and health-snapshot
  models, plus an observation summary. Plugin identity and version are not embedded; the manifest
  owns the release version and `m3tal.init` keeps its own handshake report, so the payload cannot
  carry a stale copy after a release bump.
- Measurements carry value or text, unit, source, observation timestamp, availability and error. A
  valid zero is `value: 0` with `availability: ok`; unknown, unavailable, unsupported, permission
  denied, malformed, truncated and error states are distinct and never rendered as zero.
- Stable controller/device identities from SAS address, WWID or serial, kept separate from kernel
  names, SCSI/PCI addresses and sysfs paths. Duplicate evidence is reported as ambiguous and left
  non-correlatable; conflicting observations stay separate.
- A shared `CorrelateObservations` helper groups plugin observations by the Core-owned
  `m3tal.device-identity/v1` contract without either plugin depending on the other.
- Independent collector, controller, PCIe, SAS PHY, device, SAS/SCSI, ATA SMART and NVMe health
  domains with no aggregate status. Controller and device health stay `unknown` until their probes
  exist; presence and registry support are not converted into a health verdict. ATA SMART/NVMe
  remain owned by `m3tal-smart`; SAS/SCSI health is modelled and arrives in a later HBA task. No
  REST or WebSocket API is introduced.
- Tests for JSON round trips, pinned model/identity versions, valid zero versus unavailable, path
  changes, ambiguous and conflicting identities, and the `m3tal.collect` payload contract.
- HBA-06 SAS topology and PHY monitoring: read-only `sas_phy`, `sas_port`, `sas_device`,
  `sas_expander` and `enclosure` sources joined into host/expander PHYs, ports, attached devices,
  expanders and enclosures. Every PHY, including an unattached one, is retained; attached SAS
  addresses are derived from the port endpoint.
- PHY evidence includes `phy_identifier`, parent port, SAS address, negotiated rate, link state,
  attached SAS address and raw invalid-DWORD, disparity, loss-of-sync, reset and
  link-failure counters. Missing counters are unsupported/unavailable, never zero; HBA-06 does not
  apply thresholds or turn counters into a health verdict.
- Timestamped process-local topology tracking for link, PHY, port, device, expander and enclosure
  changes and removals; a port that loses its PHYs keeps its own record instead of having its
  membership rewritten, and a failed/truncated topology source suppresses removal conclusions.
  Ports with multiple endpoints and SAS devices with multiple SCSI paths are marked ambiguous
  rather than silently choosing one path.
- Additive `SASPort`/`SASPhy`/`SASEnclosure` model fields and populated observations. Collector
  tables and UI views remain in later HBA tasks.
- Fixture coverage for an eight-PHY SAS2308, empty/active/disabled PHYs, expander and enclosure
  topology, missing/malformed attributes, link-rate transitions, device moves, duplicate and
  incomplete SAS addresses, permission denial and partial topology.
- HBA-07 drive discovery and stable identity mapping: SAS/SATA devices reached through a monitored
  controller, with vendor, model, serial, WWN, SAS address, capacity, firmware, protocol, Linux
  path, SCSI address, controller/port links and first/last seen.
- HBA-versus-non-HBA attachment from controller topology: a drive is attributed only when it is a
  direct-access SCSI disk (type `0`, or the `sd` driver when type is unavailable) and its SCSI host
  sits on a PCI function the adapter registry claims. Motherboard SATA, NVMe, USB and virtio paths
  remain raw `non_hba` block evidence; optical and tape devices remain raw `non_disk` evidence, and
  an unreadable or unresolved host PCI link, or a PCI identity that cannot rule out a monitored
  controller, yields raw `unknown` attachment plus `attachment_uncertain` on the pass, and the pass
  status becomes `degraded`. A block-class
  partition is not a drive and is skipped without marking the pass uncertain. None reaches the
  normalized drive model, drive table, drive counts or drive lifecycle.
- Drive identity prefers the WWID. SATA then prefers the drive serial over the expander-assigned
  SAS address, which can change on a port move; SAS and unknown protocols prefer a joined SAS
  address, then the serial. WWNs are
  canonicalized to one lowercase body across `0x`, `naa.`, `eui.`, `t10.` and `ata-` spellings;
  non-hex `naa.`/`eui.` bodies are malformed. Placeholder and all-zero identifiers are missing
  evidence; a drive without any identifier stays unresolved, non-correlatable and keyed only by a
  plugin-local transient reference. `/dev/sdX` renumbering keeps one stable drive, records the path
  change and never duplicates the drive.
- Conservative protocol evidence: an `ATA` SCSI vendor is SATA, a valid SAS endpoint is SAS, and
  anything else stays unknown. A model string is never used to guess a protocol.
- Process-local drive lifecycle tracking: `drive_added`, `drive_removed`, `drive_rediscovered` and
  `drive_path_changed`, with previous/current Linux paths and first/last-seen timestamps. A failed
  or truncated `pci`, `scsi_host`, `sas_device` or `block` source, or an uncertain host PCI
  attachment, suppresses removal conclusions but still advances last-seen evidence. Duplicate
  stable identities suppress add/remove reports while the duplicate is present, and a later
  disappearance of the identity is still reported. WWID/SAS/serial aliases migrate lifecycle
  history when identity
  evidence appears or disappears; transient local paths are never aliases. The table is bounded,
  and a daemon restart starts a new baseline.
- Explicit per-drive health ownership: SAS/SCSI for `m3tal-hba-monitor`; ATA SMART for
  `smart-disk` on SATA, unresolved for an unknown protocol, not applicable to SAS; NVMe not
  applicable. HBA-07 collects no drive health and neither imports, invokes nor requires
  `m3tal-smart`, so an HBA-attached SATA drive is still discovered and placed in topology when it
  is absent. Existing v1 `DriveHealth` source/reason tokens stay `m3tal-smart`; only the new
  `health_ownership` field uses the `smart-disk` plugin name.
- Additive drive model fields (`attachment`, `protocol`, `linux_path`, `scsi_address`, `wwn`,
  `sas_address`, `capacity`, `firmware`, `port_keys`, `first_seen`, `last_seen`, `path_changed`,
  `previous_linux_path`, `rediscovered`, `health_ownership`) and drive-domain shift findings.
- Fixture coverage for SAS and SATA drives, canonical WWID forms, `/dev/sdX` renumbering, same
  model with different serials, missing and placeholder identifiers, hotplug/add/removal/
  rediscovery, duplicate stable identities and an identity changing into a duplicate key,
  incomplete sources, motherboard-vs-HBA and optical-vs-disk paths, SAS-address identity, SATA
  serial identity across SAS-address changes, missing hosts, unreadable block links and PCI
  identity, realistic class-symlink trees with partitions and AHCI hosts, port association and
  bounded lifecycle state.
- HBA-08 native SAS/SCSI drive health: a read-only `smartctl` probe for SAS-protocol drives behind
  a monitored HBA, with SMART status, temperature, uncorrected media errors and grown defects. A
  failed SMART status, smartctl's failing-disk bit or non-zero uncorrected media errors degrades
  only the drive's SAS/SCSI domain; grown defects are reported without a threshold, and media
  errors never become a cable or controller verdict.
- The probe uses `/usr/sbin/smartctl` and structured arguments, no shell, no self-tests and no
  writes. A missing tool, permission denial, timeout, unsupported log page, malformed JSON,
  truncated output, failed command, partial error-counter log and serial mismatch are separate
  availability states and never stop discovery or topology. A failed command with partially parsed
  evidence keeps its measurements but is not reported as usable. An optional `failure` code keeps
  timeout, cancellation, command failure, identity mismatch, budget exhaustion, probe limits, a
  missing execute bit and device access denial distinct.
- Probe bounds: 2 s per drive, 256 KiB output, 64 drives, four concurrent processes and 8 s per
  pass. `collect_smart` disables the probe and `smart_interval` caches usable or unsupported
  results in process memory; failures retry on the next pass.
- SATA ATA SMART and NVMe remain owned by `smart-disk`; SATA and unresolved-protocol drives are not
  probed and keep an explicit uncollected SAS/SCSI domain.
- Fixture coverage for healthy, degraded (SMART failure, media errors, smartctl exit status),
  missing pages, permission denial, missing tool, timeout, malformed output, truncated output,
  command failure with partial evidence, partial media counters, serial mismatch, invalid device
  paths, SATA exclusion, caching/retry, probe limits and collector table/metrics wiring.

### Changed
- The Debian package now depends on `smartmontools`, and the manifest no longer lists the unused
  `lspci` binary.
- PCIe enrichment adds at most seven reads per identified adapter under the existing pass budget;
  `plugin.yaml` and settings are unchanged.
- Discovery now reads eight sources in order (`pci`, `scsi_host`, `sas_phy`, `sas_port`,
  `sas_device`, `sas_expander`, `enclosure`, `block`). The `hba_controllers` host PHY count keeps
  its HBA-03 meaning and excludes expander PHYs; full PHY topology is reported separately.
- The SAS PHY health domain now reports observed topology with `unknown` health: raw counters are
  evidence, not a verdict. HBA-08 now supplies SAS/SCSI drive-health evidence for SAS drives.
- `hba_controllers` rows are adapter-centric (PCI address, family, model, status, hosts, driver,
  firmware, SAS address, PHYs, drives) instead of host-centric.
- `hba_controllers_total` now counts adapters; `hba_scsi_hosts_total` carries the previous
  SCSI-host count, and `hba_adapters_unknown_total` counts unidentified controllers.
- `hba_devices_total` now counts HBA-attached drives only. New additive metrics
  `hba_drive_protocol_sas_total`, `hba_drive_protocol_sata_total`,
  `hba_drive_protocol_unknown_total`, `hba_non_hba_block_devices_total`,
  `hba_non_disk_block_devices_total` and `hba_unknown_attachment_block_devices_total` make the
  split explicit; the `hba_devices` table is now titled
  `HBA-Attached Drives` and includes the stable identity and basis, Linux path, protocol, WWN, SAS
  address, capacity, SCSI address, controller and first/last seen.
- The raw `block_devices` snapshot still carries every SCSI-attached block device and adds its
  attachment class/basis, size, protocol/basis, SAS address and lifecycle annotations; `plugin.yaml`
  is unchanged.
- The `hba_devices` collector table now includes `SAS Health`, `SAS Temp`, `Media Errors` and
  `Grown Defects`; eight additive `hba_sas_scsi_health_*` metrics count records by drive status and
  evidence availability, including permission-denied and error counts.
- `collect_smart` now controls SAS/SCSI health probing for SAS drives, and `smart_interval`
  controls the per-process probe cache.

## [0.1.0] - 2026-12-01

### Added
- HBA-01 plugin scaffold: `m3tal.io/v1alpha1` manifest for `hba-monitor` / `m3tal-hba-monitor` /
  `m3tal-plugin-hba-monitor`.
- Standard M3TAL JSON-RPC 2.0 stdio daemon mode (`m3tal.init`, `m3tal.collect`, `m3tal.action`,
  `m3tal.shutdown`) with a stoppable sampler.
- Validated and persisted settings for sampling, retention, SMART/event collection, and UI
  preferences.
- Configuration schema, storage UI entry, overview widget, and plugin maintainer agent.


## [0.2.0] - 2026-12-01

### 🚀 Changes & Improvements
- **feat(hba-monitor): HBA-02 Linux hardware discovery engine (#131)** (`9c53d40`)

---

## [0.17.0] - 2026-12-29

### 🚀 Changes & Improvements
- **docs(hba-monitor): complete release qualification docs, Makefile targets, and version sync** (`f7851be`)
- **test(hba-monitor): qualify controller matrix, simulation fixtures, and security audit** (`22fda59`)
- **feat(hba-monitor): complete Phase 4 UI, history queries, and Playwright verification** (`c3a503b`)

---

## [0.16.2] - 2026-12-27

### 🚀 Changes & Improvements
- **fix(versions): compare hba-monitor init test to PluginVersion and sync assistant** (`af73e93`)
- **fix(versions): align hardcoded binary versions with plugin.yaml via -ldflags** (`fa4db64`)

---

## [0.16.1] - 2026-12-19

### 🚀 Changes & Improvements
- **refactor(hba-monitor): build dashboard DOM without HTML string sinks** (`f272ba9`)
- **fix(hba-monitor): avoid dynamic innerHTML assignments in dashboard** (`cb90d1f`)

---

## [0.16.0] - 2026-12-18

### Added
- HBA-16 SAS topology view: controllers, host and expander ports, expanders, enclosures and
  attached devices from discovered evidence in a nested view. Each port shows its state, endpoint
  association and unresolved notes, and each PHY shows its rate, link state, SAS address,
  attached address, per-counter cumulative total versus delta, and last transition. The last PHY
  transition stays in page memory while the page is open. Unattached PHYs, unresolved links and
  raw SAS end devices stay visible; removal and change evidence is listed from the topology
  tracker.
- Compact list view and safe fallback: the section switches to a compact port table plus device
  and PHY details when topology evidence is incomplete or the viewport is narrow, with a Topology /
  Compact list toggle. Expansion uses native details/summary elements for keyboard access.
  Open detail cards and keyboard focus stay in place across refreshes, and narrow-screen PHY
  counter rows stack so delta values stay visible without horizontal scrolling.

### Changed
- Plugin version is now `0.16.0`; the handshake version matches the manifest.

## [0.15.0] - 2026-12-14

### Added
- HBA-15 live controller and PCIe view: one card per identified adapter with its PCI address,
  family, registry support, driver, firmware, SAS address, PHY count and SCSI hosts. Each card
  compares the negotiated PCIe link with adapter capability, shows the link state and any observed
  change, and lists the correctable, fatal and non-fatal AER totals with their deltas and trends.
  A field the kernel did not provide keeps its state and is never shown as zero.
- Session-only charts on the dashboard: AER error totals by class and the negotiated PCIe link
  width or speed, one line per adapter. A chart sample is kept only in page memory for each
  successful collection this page received; nothing is stored or fetched. The charts start empty
  on reload, and a counter the kernel did not report stays a gap instead of becoming zero.

### Changed
- Plugin version is now `0.15.0`; the handshake version matches the manifest.

## [0.14.0] - 2026-12-11

### Added
- HBA-14 Ops Console dashboard: a static, self-contained `/storage` HBA tab that polls the
  existing `m3tal.collect` response on `ui_refresh_seconds`. It shows the collector state, the
  real last-collection time and age, a stale state, the observation summary, eight independent
  health domains and per-source discovery states. A failed request keeps the last good data
  visible, and missing or unsupported evidence is never rendered as zero. No charts, no new API
  and no background sampling.
- Additive `hba_last_collect_timestamp` metric with the completion time of the last collection
  pass. `0` means no pass has completed since the daemon started.

### Changed
- The daemon records a real collection completion time and no longer runs a timer-only sampler.
  New consumers use `hba_last_collect_timestamp`. The old `hba_last_sample_timestamp` name now
  reports the same real completion time and stays as a deprecated alias, so the previous value
  (a timer tick, not a collection) is no longer reported.
- Plugin version is now `0.14.0`; the handshake version matches the manifest.

## [0.13.0] - 2026-12-09

### Added
- HBA-09 kernel, SCSI, driver and controller event collection through a bounded, kernel-only
  journal read with a fixed executable path, normalized types and severities, duplicate
  suppression, evidence-based hardware association and a non-fatal source report.
- HBA-10 SQLite history with versioned transactional migrations, indexes, configurable retention
  and a bounded asynchronous writer. The store covers passes, controllers, PCIe links, SAS PHYs,
  drives, events, findings, alerts and collection health, and survives restart and package upgrade.
- HBA-11 shared counter trends for PCIe AER, SAS PHY and drive counters: baseline, delta, rate,
  reset, wrap, unknown and unavailable states, actual elapsed time, sample count and window
  coverage. Missing samples never become zero, and resets are retained in history.
- HBA-12 seven versioned diagnostic rules with evidence, confidence, alternatives, recommended
  checks and an observation window. A single counter cannot produce a high-confidence fault, and
  weak or conflicting evidence stays inconclusive.
- HBA-13 alerts with critical, high, warning, notice and info severities, deduplication, cooldown,
  recovery, evidence and SQLite history. Alerts are returned in `m3tal.collect`; no Core push or
  streaming capability is assumed, and a delivery failure does not stop monitoring.
- Settings `alerts_enabled` and `alert_cooldown`, including validation, persistence and environment
  overrides.

### Changed
- Plugin version is now `0.13.0`; the handshake version matches the manifest.
- The collector adds diagnostic, alert and alert-rule tables, plus finding, alert and delivery
  metrics. The normalized observation payload adds counter trends, diagnostics and alert reports.

## [0.8.0] - 2026-12-09

### 🚀 Changes & Improvements
- **feat(hba-monitor): add HBA-08 SAS/SCSI drive health (#142)** (`c1cf8c0`)
- **fix(hba-monitor): use a literal smartctl executable path** (`00528e1`)
- **feat(hba-monitor): add HBA-08 SAS/SCSI drive health** (`0a30104`)

---

## [0.7.0] - 2026-12-09

### 🚀 Changes & Improvements
- **refactor(hba-monitor): simplify drive pass and alias handling** (`fa69ffc`)
- **fix(hba-monitor): correct HBA-07 discovery on real sysfs** (`0567b64`)
- **feat(hba-monitor): add HBA-07 drive discovery and stable identity (#96)** (`c54b564`)

---

## [0.6.0] - 2026-12-01

### 🚀 Changes & Improvements
- **fix(hba-monitor): keep enclosure identity host-free (#95)** (`57a367e`)
- **fix(hba-monitor): preserve bounded topology behavior (#95)** (`ee36003`)
- **fix(hba-monitor): keep topology source states conservative (#95)** (`6e98c6d`)
- **refactor(hba-monitor): clear m3tal-review slop findings (#95)** (`d9053ac`)
- **refactor(hba-monitor): simplify HBA-06 SAS topology (#95)** (`be5a573`)
- **feat(hba-monitor): HBA-06 SAS topology and PHY monitoring (#95)** (`1cc24dd`)

---

## [0.5.0] - 2026-12-01

### 🚀 Changes & Improvements
- **feat(hba-monitor): HBA-05 collection data model (#134)** (`6e09b53`)

---

## [0.4.0] - 2026-12-01

### 🚀 Changes & Improvements
- **feat(hba-monitor): HBA-04 PCIe link and AER monitoring (#133)** (`351a9dc`)

---

## [0.3.0] - 2026-12-01

### 🚀 Changes & Improvements
- **feat(hba-monitor): HBA-03 LSI/Broadcom controller identification (#132)** (`8f88fd2`)

---

