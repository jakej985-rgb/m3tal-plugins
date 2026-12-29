# Release Qualification Report (`m3tal-hba-monitor`)

Date: 2026-12-29 (HBA-22 / issue `#125`).

## Scope & Read-Only Contract

`m3tal-hba-monitor` is a **read-only**, unprivileged (`root: false`) Linux storage-controller and
SAS/SATA fabric telemetry plugin. It ships **no mock hardware data** in production defaults and
exposes **no unsupported mutation operations** (no firmware flashing, RAID configuration,
partitioning, formatting, mounting, or SMART self-tests).

## Package & Identity Consistency

| Field | Value |
|---|---|
| Plugin ID (`metadata.name`) | `hba-monitor` |
| Process name (`spec.process_name`) | `m3tal-hba-monitor` |
| Debian package (`metadata.package_name`) | `m3tal-plugin-hba-monitor` |
| Release unit (`release-units.json`) | `hba-monitor` → `m3tal-hba-monitor` |
| Manifest version (`plugin.yaml`) | `0.16.2` |
| Binary default `PluginVersion` (`src/main.go`) | `0.16.2` (overridden by `-ldflags` in `Makefile`) |
| Debian dependency (`spec.requirements.debian_packages`) | `smartmontools` (plus `m3tal (>= 0.3.0)`) |
| UI route / category / tab | `/storage` / `storage` / `hba_monitor` (`HBA`) |
| Widget | `hba-overview` (`2x1` card) |
| SQLite schema | v3 (`history.db`, never auto-deleted on uninstall) |

## SQLite Persistence, Backup & Uninstall Policy

- **Location**: `$M3TAL_HBA_DATA_DIR/history.db`, else
  `$XDG_DATA_HOME/m3tal/plugins/hba-monitor/history.db`, else
  `~/.local/share/m3tal/plugins/hba-monitor/history.db` (directory `0700`, file `0600`).
- **Retention**: configurable via `retention_days` (default `30`, range `1–3650`). Expired rows are
  pruned in bounded batches (`500` passes per cleanup cycle); the database file itself is never
  removed automatically.
- **Backup**: copy `history.db` (along with `-wal`/`-shm` if present, or while the daemon is
  stopped, or via `sqlite3 history.db ".backup backup.db"`).
- **Upgrade & restart**: migrations run transactionally on startup; process restarts preserve all
  persisted passes, events, findings, and alerts while resetting in-memory per-pass delta baselines.
- **Uninstall (`postrm`)**: `scripts/build-plugin-deb.sh` reloads/restarts `m3tal-api` on
  `remove`/`purge` and does **not** delete user config (`~/.config/m3tal/plugins/hba-monitor/`) or
  SQLite history (`~/.local/share/m3tal/plugins/hba-monitor/`). Operators remove those manually if
  desired.

## Verification Checklist

- [x] `go test -race -count=1 ./...` (unit, compatibility matrix, simulation/fault-injection,
  history query, and security regression tests)
- [x] `make -C m3tal-hba-monitor build` and `make -C m3tal-hba-monitor test-ipc`
- [x] `go vet ./...` clean; `staticcheck ./...` clean except pre-existing `U1000 measurementDelta`
- [x] Playwright desktop (`1440×900`) and mobile (`375×812`, `390×844`) UI suite
  (`tests/ui_verify.js`) — healthy, degraded, `smart-disk` present/absent, empty, partial
  permissions, stale, HTTP 500, pagination, filters, keyboard navigation, zero overflow
- [x] `./scripts/audit-plugin.sh m3tal-hba-monitor --strict` (all 6 gates)
- [x] `./scripts/release-units.py --verify`
- [x] `make package PLUGIN=m3tal-hba-monitor` + `./scripts/verify-deb-dependencies.py`
- [x] `dpkg-deb -f` / `dpkg-deb -c` inspection (payload layout, alias symlink `hba-monitor`,
  `755`/`644` permissions, no `src/testdata/` or mock fixtures leaked, `postrm` preserves DB)
- [ ] **External gate — Live physical hardware**: SAS2008/SAS2308/SAS3008 validation checklist in
  [`COMPATIBILITY.md`](./COMPATIBILITY.md) (no LSI/SAS HBA attached on build host)
- [ ] **External gate — Clean-VM `dpkg`/`apt` lifecycle**: full `sudo apt install` / upgrade /
  systemd restart / uninstall cycle (local check limited to temp-dir `dpkg-deb -x` inspection)
- [ ] **External gate — Signed catalog & APT index**: `catalog.json` / `catalog.json.sig` are
  updated externally by the automated `m3tal-core` release pipeline after `m3tal-apt-key`
  publishes `m3tal-plugin-hba-monitor` (never edited unsigned in this repository)
