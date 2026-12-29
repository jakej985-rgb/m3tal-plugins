# M3TAL HBA Monitor Plugin (`m3tal-hba-monitor`)

[![Status: Monitoring](https://img.shields.io/badge/Status-Monitoring-orange.svg)](https://m3tal.io)
[![Process Identity: m3tal-hba-monitor](https://img.shields.io/badge/Process-m3tal--hba--monitor-brightgreen.svg)](https://m3tal.io)
[![Package: m3tal-plugin-hba-monitor](https://img.shields.io/badge/Package-m3tal--plugin--hba--monitor-blue.svg)](https://m3tal.io)

The **M3TAL HBA Monitor Plugin** (`m3tal-hba-monitor`) owns Linux storage-controller and fabric
health: PCIe HBAs, SAS/SATA PHY links, expanders, and the drives attached to them. It is the
counterpart to `smart-disk` (`m3tal-smart`), which owns SATA/ATA SMART and NVMe telemetry; neither plugin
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

## 2. Task Status (HBA-01 through HBA-22)

- **HBA-01** — declarative manifest (`plugin.yaml`, `m3tal.io/v1alpha1`) with identity,
  capabilities, settings, widget, and UI tab; JSON-RPC 2.0 newline-delimited stdio daemon
  (`m3tal.init`, `m3tal.collect`, `m3tal.action`, `m3tal.shutdown`); validated, persisted settings;
  build, test, and IPC smoke-test targets in `Makefile`.
- **HBA-02** — Linux hardware discovery engine: PCI functions, SCSI/SAS hosts and the block devices
  behind them, with their relationships, per-value availability states, and a bounded read-only
  pass (see [Discovery](#3-discovery-hba-02-through-hba-04)).
- **HBA-03** — LSI/Broadcom controller identification: an adapter registry that maps PCI identity
  onto SAS2008/SAS2308/SAS3008 families and board models, capturing driver, firmware, SAS address
  and host PHY count. Unknown LSI controllers stay visible as unsupported (see
  [Controller identification](#controller-identification-hba-03)).
- **HBA-04** — PCIe link and AER monitoring: per-adapter maximum capability versus negotiated
  link speed/width, observed link changes, raw AER correctable/fatal/nonfatal counters, per-pass
  deltas, and sticky/rising/reset/clean states (see
  [PCIe link and AER monitoring](#pcie-link-and-aer-monitoring-hba-04)).
- **HBA-05** — versioned collection data model: normalized Controller, PCIe link, SAS port, SAS
  PHY, storage device, protocol-specific drive health, event, finding and alert models; stable
  device identities separated from transient Linux paths; independent health domains; and a
  UI-independent payload mapped into `m3tal.collect` (see
  [Collection data model](#collection-data-model-hba-05)).
- **HBA-06** — SAS topology and PHY monitoring: host and expander PHYs, ports, endpoints,
  expanders and enclosures joined into one topology; PHY identity, negotiated rate, link state,
  attached SAS address, and raw invalid-DWORD, disparity, loss-of-sync, reset and link-failure
  counters; timestamped link/port changes and topology-removal findings; explicit unavailable
  states for counters the kernel does not expose (see
  [SAS topology and PHY monitoring](#sas-topology-and-phy-monitoring-hba-06)).
- **HBA-07** — drive discovery and stable identity mapping: SAS/SATA devices reached through a
  monitored controller, with model/vendor, serial, WWN/SAS address, capacity, firmware, protocol,
  Linux path, SCSI address and first/last seen; HBA-versus-non-HBA attachment from controller
  topology; process-local disappearance, rediscovery and path-change tracking; explicit SAS/SCSI
  versus ATA SMART/NVMe health ownership (see
  [Drive discovery](#drive-discovery-and-stable-identity-mapping-hba-07)).
- **HBA-08** — native SAS/SCSI drive health: read-only `smartctl` probes for SAS drives reached
  through a monitored controller, with drive status, temperature, uncorrected media errors and
  grown defects; bounded per-drive timeout, total budget, concurrency cap and output cap;
  `smart_interval` caching; distinct missing-tool, permission, timeout, unsupported, malformed,
  command-failure and identity-mismatch states; SATA ATA SMART and NVMe remain with `smart-disk`
  (see
  [Native SAS/SCSI drive health](#native-sasscsi-drive-health-hba-08)).
- **HBA-09** — kernel, SCSI, driver and controller events: a bounded, kernel-only journal read
  with a fixed executable path, normalized event types and severities, duplicate suppression,
  evidence-based hardware association, and a non-fatal source report (see
  [Kernel and controller events](#kernel-and-controller-events-hba-09)).
- **HBA-10** — SQLite history: a versioned, transactional store under the persistent plugin data
  directory for passes, controllers, links, PHYs, drives, events, findings, alerts and collection
  health, with indexes, configurable retention and a bounded asynchronous writer (see
  [SQLite history](#sqlite-history-hba-10)).
- **HBA-11** — shared counter trends: baseline, delta, rate, reset, wrap, unknown and unavailable
  states for PCIe AER, SAS PHY and drive counters, with actual elapsed time, sample count and
  window coverage (see [Counter trends](#counter-trends-hba-11)).
- **HBA-12** — evidence-based diagnostics: seven versioned rules that correlate events, PHY and
  AER counters, resets, link changes and drive evidence; findings carry confidence, alternatives,
  recommended checks and a time window, and weak evidence stays inconclusive (see
  [Diagnostic correlation](#diagnostic-correlation-hba-12)).
- **HBA-13** — alerts: severity mapping, deduplication, cooldown, recovery and history for
  controller, link, PHY, drive and discovery evidence. Alerts are returned in `m3tal.collect`;
  no Core push or streaming capability is assumed (see [Alerts](#alerts-hba-13)).
- **HBA-14** — Ops Console dashboard: a static, self-contained view that polls `m3tal.collect`
  on `ui_refresh_seconds`, shows the last real collection time and age, marks stale data, and
  presents the collector state, observation summary, eight independent health domains and
  per-source discovery states. No charts and no new API (see
  [Ops Console dashboard](#ops-console-dashboard-hba-14)).
- **HBA-15** — live controller and PCIe view plus session-only charts: one card per identified
  adapter with PCI identity, registry support, driver, firmware, SAS address, PHYs, SCSI hosts,
  negotiated versus capable PCIe link, any observed link change, and correctable, fatal and
  non-fatal AER totals with deltas and trends. Two charts draw AER totals and the negotiated link
  from the collect responses this page received; the samples stay in page memory (see
  [Ops Console dashboard](#ops-console-dashboard-hba-14)).
- **HBA-16** — SAS topology view: controllers, host and expander ports, expanders, enclosures and
  attached devices from discovered evidence, with per-PHY rate, link state, SAS address,
  counter total versus delta and last transition. Unresolved links and unattached PHYs stay
  visible; `ui_show_empty_phys` controls default expansion with an explicit count notice and
  toggle; incomplete evidence or a narrow screen uses a compact list fallback (see
  [Ops Console dashboard](#ops-console-dashboard-hba-14)).
- **HBA-17** — drive health, active alerts, recent events, diagnostic findings, and bounded
  read-only SQLite history list queries (`list_events`, `list_findings`, `list_alerts`,
  `list_drive_history`, `list_pcie_history`) on schema v3. Protocol-separated SAS/SCSI health and
  optional read-only `smart-disk` correlation stay distinct and keyed by stable ID.
- **HBA-18** — responsive Ops Console integration and automated Playwright verification
  (`tests/ui_verify.js`) across desktop (`1440×900`) and mobile (`375×812`, `390×844`) viewports,
  covering healthy, degraded, empty, partial-permission, stale, and HTTP error states.
- **HBA-19** — SAS2008/SAS2308/SAS3008 compatibility matrix and SAS2308 validation profile
  ([`docs/COMPATIBILITY.md`](./docs/COMPATIBILITY.md)); fixture-qualified, with live physical
  hardware validation noted as an external gate.
- **HBA-20** — deterministic simulation and fault-injection suite (`src/simulation_test.go`,
  `src/testdata/sas2308_regression.json`) requiring no physical HBA.
- **HBA-21** — security, permissions, and read-only behavior audit
  ([`docs/SECURITY_AUDIT.md`](./docs/SECURITY_AUDIT.md)) plus malicious-path and mutating-action
  regression tests (`src/security_test.go`).
- **HBA-22** — documentation, `Makefile` targets (`test-ui`, `audit`), package qualification, and
  SQLite retention/backup/uninstall policy ([`docs/RELEASE_QUALIFICATION.md`](./docs/RELEASE_QUALIFICATION.md)).

HBA-06 collects raw link evidence only and HBA-07 maps drive identity, attachment and lifecycle
only: neither turns counters into threshold verdicts. HBA-08 grades only the drive's own SAS/SCSI
health. HBA-12 correlates evidence but never turns one counter into a definitive cable, controller
or drive verdict. No task performs drive mutations, firmware/RAID edits, mounts, or SMART
self-tests, or requires `m3tal-smart` at runtime.

---

## 3. Discovery (HBA-02 through HBA-04)

`m3tal.collect` runs one bounded, read-only pass over sysfs. Eight sources are read in order, and
each reports its own state:

- **`pci`** — `/sys/bus/pci/devices`: every PCI function with vendor, device and subsystem IDs,
  class, revision, and bound driver.
- **`scsi_host`** — `/sys/class/scsi_host`: every SCSI/SAS host with its driver (`proc_name`),
  controller id (`unique_id`), chip and board names, SAS address, firmware version, and linked PCI
  address.
- **`sas_phy`** — `/sys/class/sas_phy`: every PHY, host or expander, with its parent port, PHY
  identifier, local SAS address, negotiated link rate, enable state, and raw error counters. Host
  PHYs are counted per controller for HBA-03; HBA-06 uses the full topology.
- **`sas_port`** — `/sys/class/sas_port`: ports, their PHY count and members, and attached
  endpoints.
- **`sas_device`** — `/sys/class/sas_device`: SAS/SATA end devices with SAS address and their SCSI
  address(es).
- **`sas_expander`** — `/sys/class/sas_expander`: expander devices that provide downstream ports.
- **`enclosure`** — `/sys/class/enclosure`: enclosure component count, when the kernel exposes an
  enclosure.
- **`block`** — `/sys/class/block`: every block device reached through a SCSI host, with its WWID,
  vendor, model, revision, serial, capacity (`size`, in 512-byte sectors), and major:minor. The
  pass also records whether the SCSI host sits on a monitored HBA, but only HBA drives reach the
  normalized drive observations.

Source and attribute states are distinct on purpose: `ok`, `missing` (the kernel does not expose
it), `permission_denied`, `malformed`, `unsupported`, `truncated`, and `error`. An unavailable value
is never reported as `0` or as an empty string; the collector renders it as
`unavailable (<state>)`.

**Identity.** The discovery snapshot records a display identity from a device's WWID, then a
joined SAS address, falling back to its SCSI address (`host:channel:target:lun`). The normalized
observation model uses the WWID; for SATA it uses the serial before the expander-assigned SAS
address, while SAS and unknown protocols use the SAS address before the serial. The Linux path
(`/dev/sdb`), kernel name, SCSI address, PCI address and sysfs path transient. A device without any
stable identifier stays visible as unresolved, keyed only by a plugin-local transient reference
(see [Collection data model](#collection-data-model-hba-05)). A kernel name (`/dev/sdb`) is
recorded for operators but is never an identity, because it moves across boots and hotplug events.
PCI and SCSI relationships come from sysfs links and host ids, never from device names.

### Controller identification (HBA-03)

Every LSI/Broadcom PCI function in a storage class (`0100`, `0104`, `0107`) becomes an adapter
entry. Family and model come from PCI identity by specificity: an exact vendor/device/subsystem match first, then the device-level family
entry. Subsystem IDs are never trusted on their own, because one LSI subsystem ships on more than
one board (`1000:3020` is both the 9211-8i and the 9207-8i).

| Vendor:Device | Subsystem | Family | Model |
|---|---|---|---|
| `1000:0072` | `1000:3020` | SAS2008 | 9211-8i |
| `1000:0086` | `1000:3020` | SAS2308 | 9207-8i |
| `1000:0087` | — | SAS2308 | unknown |
| `1000:0097` | `1000:30e0` | SAS3008 | 9300-8i |

A controller whose device ID is not in the registry is still reported, with `family: unknown` and
`supported: false`; it is never dropped. Other vendors are not claimed as adapters at all — they
stay in the PCI snapshot. Driver, firmware and product/board strings are independent evidence: an
unbound controller still identifies, and a missing firmware version does not blank the driver.
`version_product` and `board_name` are firmware-programmed and OEM-editable, so they only
corroborate — PCI identity always wins, and a disagreement is recorded as a diagnostic. Firmware
placeholders (`00.00.00.00`) are reported as unavailable rather than version zero, and SAS
addresses are validated as `0x` plus 16 hex digits. PCI identity attributes are read in the
kernel's `0x`-prefixed sysfs form (`0x1000`) and stored as bare lowercase hex, so identification
sees the same values the kernel prints. A PHY count is only reported when the SAS
class enumerates it; a denied or absent `sas_phy` class is `unavailable (missing)` or
`unavailable (permission_denied)`, never `0`. When only some of an adapter's hosts enumerate
PHYs, the known subtotal is reported and a diagnostic says the count is partial.

An unidentified controller does not degrade the pass: it is a `supported: false` row, not a source
failure.

### PCIe link and AER monitoring (HBA-04)

Every identified adapter is enriched with four PCIe link attributes and, when the kernel exposes
them, three AER statistics files. The reads stay inside the same pass: there is no new source,
directory scan, helper or privilege.

**Link state.** `max_link_speed` and `max_link_width` are the adapter's own capability;
`current_link_speed` and `current_link_width` are the instantaneous negotiated link. They are four
independent fields, never collapsed into one. The derived link state is:

- `ok` — current speed and width equal the adapter's own capability.
- `limited` — negotiated speed or width is below the adapter's own capability. A Gen3 x8 adapter
  trained at Gen2 x4 is `limited`, not a fault: the port above can be the real ceiling, and link
  power management can change `current_*` while idle. This state does not affect collector health.
- `down` — the current width is `0`, meaning the link is not trained.
- `unknown` — evidence is missing, denied or malformed, or current values exceed the reported
  capability.

Link changes between passes record `changed`, the previous negotiated value and `changed_at`.
Sysfs exposes no retrain counter, so a retrain that returns to the same speed and width between
two passes is not observable.

**AER.** `aer_dev_correctable`, `aer_dev_fatal` and `aer_dev_nonfatal` provide raw category counts
and a cumulative `TOTAL_ERR_*` line. The total is authoritative; it can differ from the sum of the
categories because one error message can report several conditions. Fatal and nonfatal are kept
separate and combined into an `uncorrectable` aggregate only when both totals were readable; the
aggregate delta is emitted only when both classes also cover the same observation window, because
one class can miss a pass while the other keeps advancing. A mismatched window keeps the raw
totals and reports the aggregate delta as unavailable.

A present file with zeros is `ok` with count `0`; a missing, denied or malformed file is
unavailable and is never turned into zero. Endpoint AER counters can legitimately be zero while
the link partner or root port sees errors; root-port totals are not read here.

Per class, the first pass is `baseline`. A later non-decreasing total produces a per-pass `delta`,
with `previous_at` recording the prior observation time. A decrease is `reset` (no negative
delta), an unreadable class is `unavailable`, a non-zero total with zero delta is `sticky`, a
positive delta is `rising`, and an all-zero total is `clean`. These states live in process memory:
a daemon restart starts again at baseline, and the delta is per collection pass, not a rate.

**Collector surface.** The `hba_pcie_links` table has one row per adapter with PCI address, adapter,
capability, negotiated link, link state, change state, correctable total/delta and uncorrectable
total/delta. Deltas carry their trend, for example `4 (rising)` or `0 (sticky)`. The additive
metrics are:

- `hba_pcie_link_limited_total`, `hba_pcie_link_down_total`,
  `hba_pcie_link_unavailable_total`, `hba_pcie_link_changes_total`
- `hba_pcie_aer_unavailable_total`, `hba_pcie_aer_correctable_total`,
  `hba_pcie_aer_correctable_delta`, `hba_pcie_aer_uncorrectable_total`,
  `hba_pcie_aer_uncorrectable_delta`

AER sums include only readable totals and numeric deltas; adapters with all three AER classes
unavailable remain visible in the unavailable count, and partial unavailability stays visible in
the table instead of being summed as zero. A limited link or rising AER counter does not change
the discovery status or `healthy` flag.

**Bounds.** One pass is capped at 2 s and 2048 records per source, and every attribute read stops
at 4 KiB. PCIe adds at most seven reads per identified adapter and is capped at 64 adapters per
pass; adapters skipped by the cap or the deadline report `truncated` PCIe fields rather than zero.
The SAS topology classes share the same deadline and per-source cap; a truncated topology source
keeps the records observed so far and marks the topology incomplete, so missing entries are not
misreported as removed.

A source that fails (permissions, absent class, malformed data) is recorded and the rest of the
pass still returns; a pass with no supported HBA returns a valid empty result. The topology
sources are optional: a missing `sas_port`, `sas_device`, `sas_expander` or `enclosure` class
leaves the rest of the topology valid, while a failed or truncated `sas_phy` source is reported
as incomplete and suppresses change/removal conclusions for that pass.

`discovery.status` is `ok` when every source was read, `degraded` when some source failed but data
came back, and `unavailable` when nothing usable was read. An absent subsystem (for example no
`scsi_host` class on a host without a controller) is `missing`, which is normal and does not
degrade the pass.

### SAS topology and PHY monitoring (HBA-06)

HBA-06 reads the SAS classes in the same discovery pass; it adds no helper, ioctl, shell command,
write or privilege. A PHY is joined to its port through `sas_phy/<name>/device/port` or the direct
`port` link used by newer kernels, and an attached endpoint is the port's `end_device` (or a
nested `device/target`), which supplies the attached SAS address. A port with more than one
endpoint is marked `partial` and no endpoint is chosen, so multipath or a transient duplicate is
not silently collapsed. Expanders and enclosures are recorded alongside the ports; an expander PHY
is valid topology but is not counted in a controller's host PHY total.

Every PHY found in `sas_phy` is kept, including one with no port, no endpoint and no negotiated
rate. The normalized PHY record carries its parent port, `phy_identifier`, SAS address, negotiated
rate, link state, attached SAS address, the five raw counters, `changed`, the previous link state
and `changed_at`. Link state is `active` when a negotiated rate is readable, `disabled` when
`enable` is `0` or the rate is reported disabled, and
`unknown` when the rate is missing, denied, malformed or reported unknown. A PHY with no port at
all remains visible as an unattached PHY.

Counters are raw cumulative values: `invalid_dword_count`, `running_disparity_error_count`,
`loss_of_dword_sync_count`, `phy_reset_problem_count` and `link_failure_count`. A counter the
kernel does not expose is `unavailable`/`unsupported`, never `0`; a present zero is a valid
observation. HBA-06 does not set thresholds, dereference counters, or change PHY health from
`unknown`; it reports the evidence, count and availability so a later task can decide. The
link-level change is separate from the health verdict.

**Topology identity and changes.** Ports and PHYs use a stable key built from their SAS address
plus parent/PHY evidence, with the transient kernel name kept separate. A duplicate or incomplete
SAS address makes the identity ambiguous; records are not silently merged. A shared address on
multiple PHYs, including a wide port, remains separate and is marked ambiguous; the port key still
links each PHY to its port. A SAS end device
with several SCSI paths retains every path and sets `scsi_address_ambiguous` instead of choosing
one; a port with several endpoints is likewise marked ambiguous/partial. On each pass the daemon
compares link signatures in process memory: a changed negotiated rate, link state, attached
address, parent port or enable state makes the PHY `changed` and records the previous state and
timestamp; a changed SCSI path makes the raw device evidence `changed`, and an enclosure change
is carried into the normalized enclosure record. A new or
changed record is timestamped on that record and in the raw change list; a disappeared port, PHY,
device, expander or enclosure becomes a timestamped topology finding. A port
that loses its PHYs keeps its own record rather than having its old membership rewritten, and a
removal is reported separately. This history is per-process: a daemon restart begins a new
baseline.

The normalized model always contains every PHY, including one with no port or endpoint. Joined
values whose evidence may come from a port endpoint, end device or expander report the source
`sysfs:topology`; local PHY and port attributes report their own class path. A missing PHY rate
makes that PHY `unavailable`; raw counter values never change the discovery status, the `healthy`
flag, or any drive-health verdict.

### Drive discovery and stable identity mapping (HBA-07)

HBA-07 completes the drive side of the snapshot. It adds no source, ioctl, shell command, write or
privilege: every value comes from the same bounded sysfs pass as HBA-02 through HBA-06.

**HBA versus non-HBA.** A block device is an HBA drive only when its SCSI host is linked to a PCI
function the adapter registry claims as a storage controller. That is topology evidence, not a
name or model match. A motherboard SATA (`ahci`), NVMe, USB or virtio path stays in the raw
`block_devices` snapshot with `attachment: non_hba` and an `attachment_basis` naming the missing
link, but it is excluded from `storage_devices`, the drive table, the drive counts and the drive
lifecycle. An optical or tape SCSI block device (`sr0`, `st0`) is `attachment: non_disk` and is
excluded the same way: a readable SCSI type must be `0` (direct-access disk), with the `sd` kernel
name used only when the type attribute is unavailable. A block-class partition (`sda1`) is not an
independent drive: it has no SCSI device link of its own and is skipped without making the pass
uncertain. If a host's PCI link cannot be read, points at a PCI function missing from the PCI
snapshot, or carries PCI identity attributes (vendor/class) that cannot prove it is not a monitored
controller, its devices are `attachment: unknown`, the
pass sets `attachment_uncertain` and its status becomes `degraded`; they are never misattributed to
a motherboard path and the lifecycle does not conclude removals from that pass. An LSI storage
controller whose model is not in the registry is still an HBA path, so its drives stay visible
while the controller itself remains `supported: false`.

**Stable identity.** A drive's `identity.stable_id` comes from its WWID (`device:wwid:…`). A SATA
drive next prefers its serial (`device:serial:…`) because an expander-assigned SAS address can
change when it moves ports; SAS and unknown protocols next prefer a SAS address joined from the
same pass's `sas_device` evidence (`device:sas:…`), then the serial. Model and vendor are never
identity. A WWN
is canonicalized to one lowercase body, so the `0x…`, `naa.…` and `eui.…` forms of the same
identifier cannot become different stable IDs when the kernel exposes a different attribute; a
non-hex `naa.`/`eui.` body is malformed. An all-zero or placeholder WWID/serial is missing
evidence, not an identifier. Only one usable SAS
address may claim a SCSI path; disagreement leaves the association unresolved instead of choosing
a path. A drive without any stable identifier is `unresolved`, non-correlatable and keyed
`hba:device:local:scsi:…`; a renumbering cannot be followed for such a drive, which is the safe
outcome. Because the stable ID is independent of the kernel name, `/dev/sdb` becoming `/dev/sdz`
updates the transient path and records a path change but never creates a second drive.

**Protocol.** Protocol follows explicit evidence only: libata's SCSI vendor `ATA` means `sata`, a
valid SAS endpoint address means `sas`, and anything else is `unknown`. A drive model string is
never used to guess. This keeps a SATA disk behind a SAS expander (which has a SAS address but an
ATA vendor) classified as SATA, and its serial keeps the identity stable across expander ports.

**Captured fields.** Each normalized drive carries its identity, controller key, reverse port
keys, vendor, model, serial, WWN, SAS address, capacity (from the kernel sector count), firmware
(from the SCSI revision), protocol and protocol basis, Linux path, SCSI address, first/last seen,
path history and health ownership. The raw snapshot also records the SCSI device type, and each
drive table row shows the model stable ID (or an explicit `ambiguous` local key when two drives
share one) alongside the raw path evidence. Unavailable attributes keep their state; capacity is
never invented as zero bytes.

**Lifecycle.** A process-local tracker compares complete passes. A drive that disappears from a
complete pass is `drive_removed`; a previously known drive that returns is `drive_rediscovered`
and keeps its original first-seen timestamp; a new drive after the baseline is `drive_added`; and
a stable identity moving to a new `/dev/sdX` is `drive_path_changed`. These changes are reported in
`discovery.drive_changes` and as device-domain findings, with the previous and current paths and
timestamps. A pass whose `pci`, `scsi_host`, `sas_device` or `block` source failed or was
truncated, or whose host PCI attachment is uncertain, never concludes that a drive disappeared; it
still advances last-seen evidence without advancing the complete-pass sequence. Two drives sharing
one stable identity are ambiguous: their lifecycles are not merged, and add/remove reports for
that key are suppressed while the duplicate is present. Once the identity is unique again —
including when no drive carries it — lifecycle conclusions resume, so a later disappearance is
still reported. The tracker keeps WWID/SAS/serial
aliases, so one of those identifiers appearing or disappearing migrates the lifecycle to the new
primary key instead of reporting a removal plus an addition; local paths are deliberately not
aliases, so a replacement drive is never merged by its transient path. The table is bounded and
process-local: a daemon restart starts a new baseline, and durable history is HBA-10's task.

**Health ownership.** Every drive record names the owner of each protocol domain:
`health_ownership.sas_scsi` is `m3tal-hba-monitor`; `health_ownership.ata_smart` is `smart-disk`
(the `m3tal-smart` process) for a SATA device, `unknown` for an unresolved protocol, and
`not_applicable` for a SAS device; `nvme` is `not_applicable` because NVMe is not HBA-attached in
this model. An unresolved protocol is not evidence of SATA, so neither plugin is assigned. HBA-08
collects SAS/SCSI health for SAS drives; SATA ATA SMART/NVMe stay `unsupported`, and an unresolved
protocol's ATA SMART ownership and status stay `unknown`. A SATA drive keeps an uncollected
SAS/SCSI domain with a reason naming `smart-disk`, because its ATA SMART health belongs to that
plugin. `m3tal-smart` is not called, imported or required, so an HBA-attached SATA drive is
discovered and placed in the SAS topology even when that plugin is absent. The existing HBA-05
`DriveHealth` source and reason fields keep the process identity `m3tal-smart` for v1
compatibility; the new `health_ownership` field uses the plugin name `smart-disk`.

**Collector and metrics.** The `hba_devices` table (titled `HBA-Attached Drives`) lists only HBA
drives, and `hba_devices_total` now counts them. The additive metrics
`hba_drive_protocol_sas_total`, `hba_drive_protocol_sata_total`,
`hba_drive_protocol_unknown_total`, `hba_non_hba_block_devices_total`,
`hba_non_disk_block_devices_total` and `hba_unknown_attachment_block_devices_total` make the
separation explicit; `hba_non_hba_block_devices_total` counts SCSI block devices on a non-HBA
path, `hba_non_disk_block_devices_total` counts optical, tape or other non-disk SCSI block
devices, and `hba_unknown_attachment_block_devices_total` counts devices whose host attachment
could not be proven. The `hba_devices` table also carries `SAS Health`, `SAS Temp`, `Media Errors`
and `Grown Defects` for each drive. The SAS/SCSI health metrics are
`hba_sas_scsi_health_drives_total`, `hba_sas_scsi_health_ok_total`,
`hba_sas_scsi_health_degraded_total`, `hba_sas_scsi_health_unknown_total`,
`hba_sas_scsi_health_unavailable_total`, `hba_sas_scsi_health_unsupported_total`,
`hba_sas_scsi_health_permission_denied_total` and `hba_sas_scsi_health_error_total`.

### Native SAS/SCSI drive health (HBA-08)

HBA-08 adds the drive-health probe for SAS devices. It runs only for a drive whose protocol is
proven `sas`; SATA and unresolved protocols are never probed. The plugin invokes
`/usr/sbin/smartctl` with structured arguments (`--json --all --device=scsi /dev/sdX`). It does
not use a shell, does not start a self-test, and does not write to the drive.

**Package dependency.** The Debian package depends on `smartmontools`, which provides
`/usr/sbin/smartctl` on Debian, Ubuntu and Linux Mint. For a manual build or non-package install,
run `sudo apt install smartmontools`. If the tool is absent, SAS/SCSI health reports `unavailable`
and the rest of collection continues.

**Evidence.** The probe reads the SCSI informational-exceptions, temperature, error-counter and
grown-defect pages. `smart_status.passed` and smartctl's failing-disk bit form the drive verdict. A
failed SMART status, a failing-disk bit or a non-zero reported `total_uncorrected_errors` count
makes the drive's SAS/SCSI status `degraded`; a partial counter log is marked unsupported instead
of being reported as a complete zero.
Grown defects and temperature are reported but do not downgrade health on their own. Corrected
errors are not a failure indicator. Media errors stay in the drive domain: they are never reported
as a cable, PHY or controller fault.

**States.** A missing `smartctl`, a denied device open, a timeout, an unsupported log page,
malformed JSON, a truncated output, a failed command, a partial error-counter log and a serial
mismatch are separate availability states. A failed command with partially parsed evidence keeps
the measurements but is not reported as usable. The optional `failure` code keeps timeout,
cancellation, command failure, identity mismatch, budget exhaustion, probe limits, a missing
execute bit and device access denial distinguishable. None stops discovery, topology, PCIe or
drive collection. The stable drive identity is unchanged; a serial mismatch drops the health
result instead of attaching it to the wrong drive.

**Bounds and caching.** One probe stops after 2 s, output stops at 256 KiB, at most 64 drives are
probed in one pass, at most four probes run at once, and the whole probe phase stops after 8 s.
Results that are usable or unsupported are kept for `smart_interval` (5 min by default) in process
memory; permission, timeout, command-failure, truncated and malformed results are retried on the
next pass. `collect_smart: false` disables probing and clears the cache. A daemon restart starts a
new baseline.

**Permissions.** The plugin stays unprivileged. `smartctl` needs read access to the whole SCSI
disk. Many distributions restrict `/dev/sdX` to root and the `disk` group. If the plugin user
cannot open the device, the drive health is `permission_denied`, not zero and not healthy. No
privileged helper is added in this task.

### Kernel and controller events (HBA-09)

HBA-09 reads the kernel journal through a fixed `/usr/bin/journalctl` or `/bin/journalctl` path
with a bounded argument array. It requests kernel records only, caps the output and never accepts
a command or path from the UI. A missing, denied or unreadable journal is reported as an event
source state and does not stop discovery, topology or drive collection.

Events keep the source timestamp, normalized type, severity, message and the evidence that ties
them to a controller, PHY, host or device. Association uses only PCI address, controller SAS
address, host/PHY host id, device SAS address or kernel name; ambiguous evidence leaves the
association empty. Duplicate records are suppressed by a stable dedupe key without discarding
distinct events. Unknown formats stay visible as unclassified evidence. Event types cover
controller reset and recovery, driver faults, SCSI timeouts, device removal and reappearance, PHY
transitions, PCIe AER and firmware faults.

### SQLite history (HBA-10)

The history store lives under `$M3TAL_HBA_DATA_DIR`, else
`$XDG_DATA_HOME/m3tal/plugins/hba-monitor/history.db`, else
`~/.local/share/m3tal/plugins/hba-monitor/history.db`. It survives a daemon restart and a package
upgrade. Migrations are versioned, transactional and applied in order; schema version 3 adds
counter samples and the alert evidence fields. The database is never deleted automatically.

Each pass records controller identity, PCIe links, SAS PHYs, drives, events, findings, alerts and
collection health. Writes use a bounded queue and a background writer, so collection cannot block
on disk. Retention is configurable and removes old rows in batches. An open, migration or write
failure is reported in collector telemetry and metrics while monitoring continues.

### Counter trends (HBA-11)

The shared counter engine interprets cumulative PCIe AER, SAS PHY and drive counters. The first
sample is a baseline. A later increase produces a delta and a rate over the actual elapsed time;
a decrease becomes a reset, a wrap or unknown according to the source semantics. A missing sample
stays unavailable and never becomes zero. Every trend carries its sample count, window start and
end, coverage and a gap flag. Resets and wraps are retained in history with their raw values.

### Diagnostic correlation (HBA-12)

The diagnostic engine applies seven versioned rules: repeated PHY errors with a disconnect,
reset before a disconnect, reset followed by rediscovery, PCIe change around instability, CRC
growth without controller errors, media errors without link evidence, and multiple devices
disappearing behind one controller. Findings include evidence, confidence, alternative
explanations, recommended checks and the observation window. A single counter can produce only a
low-confidence warning; a limited link with no change or error stays inconclusive. The rule
version is stored with every finding.

### Alerts (HBA-13)

Alerts map validated findings and events onto the documented severities: critical for a missing
controller or repeated uncorrectable AER, high for an unexpected disconnect or repeated resets,
warning for PHY/AER growth or a link change, notice for topology or drive changes, and info for
discovery or recovery. Each alert carries its evidence, rule version, first/last seen time and
occurrence count.

An active alert is updated in place, so repeated observations do not create duplicates. A
resolved alert enters a configurable cooldown before it can be raised again. Recovery resolves the
matching alert. Alerts are returned in `m3tal.collect` and stored in SQLite; there is no Core push
or streaming notification capability. A delivery failure is reported in the alert summary and
does not stop monitoring.

### Ops Console dashboard (HBA-14)

The `/storage` HBA tab is a static, self-contained page: no build step, no framework and no
private Core API. It reads the existing `GET /api/v2/plugins/hba-monitor/collect` response and
refreshes every `ui_refresh_seconds` (30 s by default). The Refresh button resets the timer, and
returning to a hidden tab collects immediately when the last attempt is older than the refresh
interval.

The dashboard shows:

- **Collection state** — the collector domain status and the pass message.
- **Last collection and age** — from the additive `hba_last_collect_timestamp` metric, which is
  written after a pass completes. `0` means no pass has completed since the daemon started and is
  shown as "No completed collection", never as a 1970 timestamp. `hba_last_sample_timestamp` is
  kept as a deprecated alias with the same real value.
- **Stale state** — data is marked stale when the last collection is older than the larger of
  twice the refresh interval, twice the sample interval, or 20 s. A failed request keeps the last
  successful data visible and shows a connection error; it does not replace values with zero.
- **Observed records** — the normalized observation summary counts (controllers, PCIe links, SAS
  ports, PHYs, enclosures, HBA drives, events, findings and alerts). A missing payload shows a
  dash.
- **Health domains** — collector, controller, PCIe, SAS PHY, device, SAS/SCSI, ATA SMART and NVMe
  as eight separate cards with their own status, availability, summary and timestamp. Unsupported
  ATA SMART/NVMe cards say that `smart-disk` owns that evidence; they are not styled as failures.
- **Controllers and PCIe links** — one card per identified adapter with its PCI address, family,
  registry support, driver, firmware, SAS address, PHY count and SCSI hosts. Each card compares the
  negotiated link with adapter capability, shows the link state and any observed change, and lists
  the correctable, fatal and non-fatal AER totals with their deltas and trends. A field the kernel
  did not provide shows its state instead of a value.
- **Session charts** — AER error totals by class and the negotiated link width or speed, one line
  per adapter, built from the collect responses this page received. A class that was not reported
  stays a gap, never zero. The charts start empty on reload and keep no history.
- **SAS topology** — controllers, host and expander ports, expanders, enclosures and attached
  devices from discovered evidence. Each port shows its state, endpoint association and any
  unresolved notes. Each PHY expands to show rate, link state, SAS address, index, identifier,
  attached SAS address and endpoint, last seen, and a counter table with the cumulative total next
  to the per-pass delta and its state. The PHY summary line shows rate, state and address, positive
  deltas, and the last transition. The page keeps the last transition it saw for each PHY while it
  stays open; a reload starts that memory again. Unattached PHYs and unresolved links stay visible
  instead of being dropped. Recent topology transitions come from the tracker and start at a new
  baseline after a daemon restart. The section uses a compact port table plus device and PHY
  details when topology evidence is incomplete or the viewport is narrow; a Topology / Compact
  list control switches the view.
- **Collection sources** — one row per sysfs source with its state, entry count, duration and
  detail, plus an attachment-uncertain notice. The kernel event source shows its state, event and
  unclassified counts, and poll time. When the journal is missing, denied or disabled, the page
  says that the Events count is not evidence that controllers were quiet.

The page does not poll while its tab is hidden; returning to the tab collects when the refresh
interval has passed. A request is aborted after 20 s so a hung call cannot leave the view stuck.

Phase 4 keeps these decisions: schema v4 is not used, background sampling is deferred, the first
charts are built from the collect responses for the life of the page session, and any history read
stays a narrow list query rather than a chart or bulk export API. The live controller and PCIe view
and the session-only charts ship with HBA-15, and the SAS topology view ships with HBA-16; the drive
view and the narrow history list queries arrive with HBA-17 and HBA-18 without new storage or
transport.

### Collection data model (HBA-05)

`m3tal.collect` carries a normalized payload at `telemetry.observations`, versioned
`hba-monitor.observations/v1`. It is built from the discovery snapshot, never from a table, header
or row, so the model is not coupled to any UI structure. The payload also names the Core-owned
device identity contract it is keyed by (`m3tal.device-identity/v1`); this plugin emits observations
in that shape and does not redefine it. Plugin identity and version are not duplicated in the
payload: the release version lives in `plugin.yaml`, and `m3tal.init` remains the handshake's own
runtime report. The observation contract therefore cannot carry a stale copy. No REST or WebSocket
API is added — the existing JSON-RPC `m3tal.collect` response is the only transport.

The models are `Controller`, `PCIeLinkState`, `SASPort`, `SASPhy`, `SASEnclosure`,
`StorageDevice`, `DriveHealth` (with separate `sas_scsi`, `ata_smart` and `nvme` sections),
`HealthOwnership`, `ControllerEvent`, `DiagnosticFinding`, `Alert`, `HealthSnapshot` and
`ObservationSummary`. SAS ports, PHYs and enclosures are populated by HBA-06, storage devices
with their protocol, capacity, controller/port links and lifecycle annotations by HBA-07, and
SAS/SCSI drive health for SAS drives by HBA-08, events by HBA-09, counter trends by HBA-11,
diagnostics by HBA-12 and alerts by HBA-13. Those additions stay additive to the same model
version.

**Measurements.** Every value carries `source`, `observed_at`, `availability` and, when applicable,
`unit` and `error`. Availability distinguishes `ok`, `unknown`, `unavailable`, `unsupported`,
`permission_denied`, `malformed`, `truncated` and `error`. A valid zero is a numeric `value: 0` with
`availability: ok`; unavailable evidence omits `value` entirely and is never rendered as zero.
Textual evidence uses `text` with the same provenance.

**Stable identity.** `identity.stable_id` is a controller SAS address or a device WWID, with a
joined SAS address and then a device serial as the fallbacks. Kernel names (`/dev/sdb`), Linux
paths (`/dev/sdb`), SCSI addresses, PCI addresses and sysfs paths live only in
`identity.transient`; they are operator evidence and never identity. When no
stable evidence exists, `stable_id` is empty, `status` is `unresolved` and `correlatable` is false.
A duplicate SAS address, WWID or serial is reported as `ambiguous` and left non-correlatable rather
than merged. `key` is an in-payload reference only: it equals the stable ID when resolved and is
explicitly plugin-local (`hba:controller:local:...`, `hba:device:local:...`) otherwise.

**Correlation.** `CorrelateObservations` groups observations from any plugins by the shared stable
ID alone. Matching vendor/model/serial become one `resolved` result; conflicting attributes become
separate `conflicted` results naming the disagreement; unresolved and ambiguous observations stay
separate. Neither plugin imports or calls the other, so `m3tal-hba-monitor` and `m3tal-smart` can
correlate a drive without a runtime dependency.

**Health domains.** `HealthSnapshot` reports collector, controller, PCIe, SAS PHY, device, SAS/SCSI,
ATA SMART and NVMe health separately and deliberately has no aggregate status. A limited PCIe link
does not become a drive fault, and a missing ATA SMART reading does not change controller health.
The collector, PCIe and SAS PHY domains have real evidence in this phase. PCIe availability is
`ok` only when every sampled link has usable state; any unknown link makes the domain availability
`unknown`, while a down link still makes the status `degraded`. SAS PHY health remains `unknown`
because HBA-06 deliberately does not turn raw counters into a verdict; its availability is `ok`
when every observed PHY has a usable link state, and its summary records active, disabled and
unknown counts.
Controller and device health stay `unknown` (with their record counts in the summary) until those
probes are collected; presence, identity and registry support are not turned into a health verdict.
The SAS/SCSI domain grades SAS drives from their own probe evidence: `ok`, `degraded`, or `unknown`
with the specific availability; it is `unsupported` or `unavailable` only when every SAS drive
reports that state. SATA and unresolved drives are excluded from that grade, and ATA
SMART/NVMe are `unsupported` here because `m3tal-smart` owns those probes. Each `StorageDevice`
also states that ownership explicitly in `health_ownership`, and device health stays `unknown` with
an HBA-drive count in its summary. The existing `healthy` flag and `hba_pcie_*` metrics keep their
HBA-02/HBA-04 meaning; HBA-06 adds raw topology observations, HBA-07 adds drive discovery and
lifecycle observations, and HBA-08 adds per-drive SAS/SCSI health.

Model changes are additive and versioned: fields are not repurposed, and a breaking change bumps
`ModelVersion` or `IdentityContractVersion`. Tests pin both versions and cover JSON round trips,
valid zero versus unavailable, path changes, ambiguous and conflicting identities, and the
collection response contract.

---

## 4. IPC Methods

| Method | Description |
|---|---|
| `m3tal.init` | Handshake reporting identity, version, and capabilities; applies Core's startup configuration. |
| `m3tal.collect` | Runs discovery; returns status, metrics, UI tables, telemetry with observations, diagnostics and alerts, and a message. |
| `m3tal.action` | Dispatches `get_settings`, `set_settings`, and bounded read-only history list queries (`list_events`, `list_findings`, `list_alerts`, `list_drive_history`, `list_pcie_history`). |
| `m3tal.shutdown` | Releases resources and ends the stdio loop. |

---

## 5. Settings

| Key | Type | Default | Meaning |
|---|---|---|---|
| `sample_interval` | duration | `30s` | Topology sampling cadence |
| `retention_days` | integer (1–3650) | `30` | Days of history retained |
| `collect_smart` | boolean | `true` | Collect SAS/SCSI health for SAS drives through `smartctl` |
| `smart_interval` | duration | `5m` | SAS/SCSI health cache interval (not shorter than `sample_interval`) |
| `collect_events` | boolean | `true` | Read kernel and `mpt3sas` events |
| `event_interval` | duration | `10s` | Event polling cadence |
| `alerts_enabled` | boolean | `true` | Produce alerts from validated evidence |
| `alert_cooldown` | duration (0s–24h) | `15m` | Time before a resolved alert can be raised again |
| `ui_refresh_seconds` | integer (5–3600) | `30` | Dashboard refresh cadence |
| `ui_show_empty_phys` | boolean | `false` | Show lanes without an attached drive |

Settings persist to `~/.config/m3tal/plugins/hba-monitor/config.json`. Environment overrides
exist for `M3TAL_HBA_SAMPLE_INTERVAL`, `M3TAL_HBA_RETENTION_DAYS`, `M3TAL_HBA_COLLECT_SMART`,
`M3TAL_HBA_COLLECT_EVENTS`, `M3TAL_HBA_ALERTS_ENABLED` and `M3TAL_HBA_ALERT_COOLDOWN`.

---

## 6. Development

```bash
make build      # compile bin/m3tal-hba-monitor
make test       # run unit, matrix, simulation, and security tests
make test-ipc   # JSON-RPC handshake, collect, and shutdown smoke test
make test-ui    # Playwright desktop/mobile UI verification (no physical HBA required)
make audit      # run 6-gate plugin standardization audit (--strict)
```

---

## 7. Troubleshooting, Backup & Uninstall Policy

- **No HBA shown**: verify an LSI/Broadcom PCI controller (`1000:*`, class `0100`/`0104`/`0107`)
  exists; see [`docs/COMPATIBILITY.md`](./docs/COMPATIBILITY.md). Non-LSI storage controllers stay
  out of scope.
- **`permission_denied` on SAS/SCSI health**: `smartctl` needs read access to `/dev/sdX`. The
  plugin stays unprivileged (`root: false`) and continues discovery without escalating.
- **Empty Events list**: check `event_source.state`. If `journalctl` is `missing`,
  `permission_denied`, or disabled, an empty list does **not** mean controllers were quiet.
- **SATA drive shows `unknown` health**: SATA ATA SMART belongs to optional `smart-disk`.
  Missing `smart-disk` never hides HBA topology and never marks SATA healthy.
- **SQLite backup & retention**: `history.db` lives under `$M3TAL_HBA_DATA_DIR`,
  `$XDG_DATA_HOME/m3tal/plugins/hba-monitor/`, or `~/.local/share/m3tal/plugins/hba-monitor/`
  (dir `0700`, file `0600`). Copy with the daemon stopped or via
  `sqlite3 history.db ".backup backup.db"`. Uninstalling the `.deb` does **not** delete user
  config or `history.db`.

See also:
- [`docs/COMPATIBILITY.md`](./docs/COMPATIBILITY.md) — controller/driver matrix & SAS2308 profile
- [`docs/SECURITY_AUDIT.md`](./docs/SECURITY_AUDIT.md) — permissions, subprocess & read-only audit
- [`docs/RELEASE_QUALIFICATION.md`](./docs/RELEASE_QUALIFICATION.md) — packaging & external gates

---

## 8. Debian Installation (When Released)

```bash
sudo apt update
sudo apt install -y m3tal-plugin-hba-monitor
```

The package installs `smartmontools` as a dependency.
