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

## 2. Task Status (HBA-01 through HBA-06)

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

SAS/SCSI drive health, event collection, SQLite history, and the Ops Console views follow in epic
#84. HBA-06 collects raw link evidence only; it does not turn counters into threshold verdicts or
perform drive mutations or SMART self-tests.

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
  identifier, SAS address, programmable and negotiated link rates, enable state, and raw error
  counters. Host PHYs are counted per controller for HBA-03; HBA-06 uses the full topology.
- **`sas_port`** — `/sys/class/sas_port`: ports, their PHY count and members, and attached
  endpoints.
- **`sas_device`** — `/sys/class/sas_device`: SAS/SATA end devices with SAS address, PHY,
  target-port protocols and their own SCSI address.
- **`sas_expander`** — `/sys/class/sas_expander`: expander devices that provide downstream ports.
- **`enclosure`** — `/sys/class/enclosure`: enclosure components and their slots, when the kernel
  exposes an enclosure.
- **`block`** — `/sys/class/block`: every block device reached through a SCSI host, with its WWID,
  vendor, model, revision, serial, and major:minor.

Source and attribute states are distinct on purpose: `ok`, `missing` (the kernel does not expose
it), `permission_denied`, `malformed`, `unsupported`, `truncated`, and `error`. An unavailable value
is never reported as `0` or as an empty string; the collector renders it as
`unavailable (<state>)`.

**Identity.** The discovery snapshot records a display identity from a device's WWID, falling back
to its SCSI address (`host:channel:target:lun`). The normalized observation model uses the WWID,
then the serial, as stable identity; kernel names, SCSI addresses and sysfs paths are transient
there (see [Collection data model](#collection-data-model-hba-05)). A kernel name (`/dev/sdb`) is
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
nested `device/target`), which supplies the attached SAS address and target-port protocols. A
direct `attached_sas_address` attribute is accepted as fallback evidence for kernels or fixtures
that expose it. The port's own direct SAS address is likewise accepted when no endpoint link
exists. A port with more than one endpoint is marked `partial` and no endpoint is chosen, so
multipath or a transient duplicate is not silently collapsed. Expanders and enclosures are
recorded alongside the ports; an expander PHY is valid topology but is not counted in a
controller's host PHY total.

Every PHY found in `sas_phy` is kept, including one with no port, no endpoint and no negotiated
rate. The normalized PHY record carries its parent port, `phy_identifier`, SAS address, minimum
and maximum programmable rate, negotiated rate, link state, attached SAS address, the five raw
counters, `changed`, the previous link state and `changed_at`. Link state is `active` when a
negotiated rate is readable, `disabled` when `enable` is `0` or the rate is reported disabled, and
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
SAS address makes the identity ambiguous; records are not silently merged. A SAS end device
with several SCSI paths retains every path and sets `scsi_address_ambiguous` instead of choosing
one; a port with several endpoints is likewise marked ambiguous/partial. On each pass the daemon
compares link signatures in process memory: a changed negotiated rate, link state, attached
address, parent port or enable state makes the PHY `changed` and records the previous state and
timestamp; a changed SCSI path or target protocol makes the raw device and expander evidence
`changed`, and an enclosure change is carried into the normalized enclosure record. A new or
changed record is timestamped on that record and in the raw change list; a disappeared port, PHY,
device, expander or enclosure becomes a timestamped topology finding. A port
that loses its PHYs keeps its own record rather than having its old membership rewritten, and a
removal is reported separately. This history is per-process: a daemon restart begins a new
baseline.

**Collector surface.** The `hba_sas_ports` table has one row per port with controller, port name,
kind, SAS address, PHY and device counts, state and change flag. The `hba_sas_phys` table has one
row per PHY with port, PHY ID, negotiated rate, link state, attached SAS address and the five
counters; by default rows for PHYs without an attached device are hidden, controlled by
`ui_show_empty_phys`. The `hba_enclosures` table lists each enclosure's controller, SAS address,
slot count and state. The model always contains every PHY, including those hidden by the setting,
and every enclosure's slot names. The additive metrics are:

- `hba_sas_ports_total`, `hba_sas_phys_total`, `hba_sas_phys_active_total`,
  `hba_sas_phys_disabled_total`, `hba_sas_phys_unavailable_total`,
  `hba_sas_phys_changes_total`, `hba_sas_expanders_total`, `hba_sas_enclosures_total`

A missing PHY rate makes that PHY `unavailable`; it is not counted as active or disabled. Raw
counter values never change the discovery status, the `healthy` flag, or any drive-health verdict.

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
`ControllerEvent`, `DiagnosticFinding`, `Alert`, `HealthSnapshot` and `ObservationSummary`. SAS
ports, PHYs and enclosures are populated by HBA-06 from discovery. Event and alert records stay
empty until their collection tasks land, and the SAS/SCSI drive-health probe remains a later task;
those additions stay additive to the same model version.

**Measurements.** Every value carries `source`, `observed_at`, `availability` and, when applicable,
`unit` and `error`. Availability distinguishes `ok`, `unknown`, `unavailable`, `unsupported`,
`permission_denied`, `malformed`, `truncated` and `error`. A valid zero is a numeric `value: 0` with
`availability: ok`; unavailable evidence omits `value` entirely and is never rendered as zero.
Textual evidence uses `text` with the same provenance.

**Stable identity.** `identity.stable_id` is a controller SAS address or a device WWID, with a
device serial as the fallback. Kernel names (`/dev/sdb`), SCSI addresses, PCI addresses and sysfs
paths live only in `identity.transient`; they are operator evidence and never identity. When no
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
SAS/SCSI health is `unknown` until its collector lands, and ATA SMART/NVMe are `unsupported` here
because `m3tal-smart` owns those probes. The existing `healthy` flag and `hba_pcie_*` metrics keep
their HBA-02/HBA-04 meaning; HBA-06 adds only raw topology observations.

Model changes are additive and versioned: fields are not repurposed, and a breaking change bumps
`ModelVersion` or `IdentityContractVersion`. Tests pin both versions and cover JSON round trips,
valid zero versus unavailable, path changes, ambiguous and conflicting identities, and the
collection response contract.

---

## 4. IPC Methods

| Method | Description |
|---|---|
| `m3tal.init` | Handshake reporting identity, version, and capabilities; applies Core's startup configuration. |
| `m3tal.collect` | Runs discovery; returns status, metrics, UI tables, telemetry with observations, and a message. |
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
