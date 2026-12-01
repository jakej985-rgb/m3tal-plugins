# Changelog

All notable changes to `m3tal-hba-monitor` (HBA Monitor) will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.1.0] - 2026-12-01

### Added
- HBA-01 plugin scaffold: `m3tal.io/v1alpha1` manifest for `hba-monitor` / `m3tal-hba-monitor` /
  `m3tal-plugin-hba-monitor`.
- Standard M3TAL JSON-RPC 2.0 stdio daemon mode (`m3tal.init`, `m3tal.collect`, `m3tal.action`,
  `m3tal.shutdown`) with a stoppable sampler.
- Validated and persisted settings for sampling, retention, SMART/event collection, and UI
  preferences.
- Configuration schema, storage UI entry, overview widget, and plugin maintainer agent.
