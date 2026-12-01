# Changelog

All notable changes to `m3tal-hba-monitor` (HBA Monitor) will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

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

