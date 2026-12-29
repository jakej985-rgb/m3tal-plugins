# Security, Permissions & Read-Only Behavior Audit (`m3tal-hba-monitor`)

Audit date: 2026-12-29 (HBA-21 / issue `#124`).

## Executive Summary

**Result: PASS (with documented accepted Core-integration items and one minor unused-code note).**
`m3tal-hba-monitor` runs unprivileged (`root: false`), invokes only literal, read-only system
binaries with structured argument arrays and strict bounds, exposes zero mutating actions, uses
parameterized SQLite queries exclusively, and renders its Ops Console UI via pure DOM construction
with zero HTML string sinks or external network requests.

## 1. Least Privilege & Permission Matrix

- `plugin.yaml` declares `spec.requirements.root: false`.
- No setuid helper, polkit rule, sudo call, or privilege escalation path exists anywhere in the
  plugin. Permission failures degrade to explicit `permission_denied` states rather than zero or
  healthy verdicts.

| Data Source | Path / Command | Typical Unprivileged Access | Behavior on Denial |
|---|---|---|---|
| PCI / SCSI / SAS sysfs | `/sys/bus/pci/devices`, `/sys/class/{scsi_host,sas_phy,sas_port,sas_device,sas_expander,enclosure,block}` | World-readable (`0444`) | Attribute/source marked `permission_denied`; pass continues |
| SAS/SCSI drive health | `/usr/sbin/smartctl --json --all --device=scsi /dev/sdX` | Requires read on `/dev/sdX` (often `root:disk`) | Drive health marked `permission_denied` (`failure: device_access_denied`); discovery continues |
| Kernel journal events | `/usr/bin/journalctl` or `/bin/journalctl --kernel --no-pager --output=json --lines=… --since=@…` | Requires `systemd-journal` / `adm` group | `event_source.state: permission_denied`; UI warns empty list ≠ quiet hardware |
| Plugin settings | `~/.config/m3tal/plugins/hba-monitor/config.json` | User-owned dir `0700`, file `0600` | Validation/persist error returned cleanly; state unchanged |
| History SQLite DB | `$M3TAL_HBA_DATA_DIR/history.db` (or XDG data dir) | User-owned dir `0700`, file `0600` | `history.available: false`, error reported; collection continues |

## 2. Subprocess Execution Audit

Static scan of all non-test Go files in `m3tal-hba-monitor/src/`:

| Location | Executable | Arguments | Shell? | Bounds |
|---|---|---|---|---|
| `events.go:154` | Literal `"/usr/bin/journalctl"` | Fixed `--kernel --no-pager --output=json --lines=N --since=@TS` | No | Timeout + line cap |
| `events.go:156` | Literal `"/bin/journalctl"` | Same | No | Timeout + line cap |
| `sas_health.go:210` | Literal `"/usr/sbin/smartctl"` | `["--json", "--all", "--device=scsi", path]` | No | 2 s/drive, 8 s/pass, 4 workers, 64 drives, 256 KiB stdout, 4 KiB stderr, 200 ms `WaitDelay` |

- Zero `sh -c` / `bash` / `PATH`-resolved executable lookups.
- Zero user-controlled executable paths or flags.

## 3. Input, Path & SQL Validation

- **Sysfs containment** (`src/sysfs.go`): resolves symlinks via `filepath.EvalSymlinks` and
  constrains reads strictly inside the configured sysfs root, capping each attribute read at 4 KiB
  and each pass at 2 s / 2048 entries per source.
- **`smartctl` device path** (`src/sas_health.go`): `scsiDiskPathPattern` (`^/dev/sd[a-z]+$`)
  rejects partitions (`sda1`), traversal (`../etc/passwd`), flags (`--test=short`), metacharacters
  (`sda;id`), NVMe paths, and uppercase names before execution. Verified by
  `TestSecuritySmartctlRejectsMaliciousDevicePaths`.
- **Settings** (`src/settings.go`): strict JSON decode (rejecting malformed envelopes with `-32602`),
  positive duration bounds, integer range checks, atomic temp-file write (`0600`).
- **History queries** (`src/history_query.go`): allowlisted filter keys per action, strict token
  regex (`^[a-zA-Z0-9_:./=\-+]+$`, max 192 chars), RFC3339 timestamp normalization to UTC,
  `limit` clamped `1..200`, `offset` bounded `0..100000`, 100% parameterized SQL (`?` placeholders),
  exact `json_each` evidence tag matching for `phy` filters (no fuzzy substring guessing). Verified
  by `TestHistoryQueryValidationAndSQLSafety`.

## 4. Read-Only & Zero-Mutation Guarantee

Complete grep of `os.WriteFile`, `os.Create`, `os.Remove`, `os.Mkdir`, `os.Chmod`, `syscall.`,
`unsafe.`, `net/http`, and `exec.Command` across non-test Go code:

- Writes/mkdir/chmod occur **only** in `settings.go` (`config.json` `0600` inside `0700` dir) and
  `history.go` (`history.db` `0600` inside `0700` dir).
- `syscall.Syscall6(SYS_PRCTL, 15, ...)` in `main.go:57` sets process name (`m3tal-hba-monitor`)
  only; `signal.Notify` handles `SIGINT`/`SIGTERM`.
- **No** sysfs writes, **no** direct ioctls, **no** `net/http` server, **no** firmware flashing,
  **no** RAID management, **no** partitioning/formatting/mounting, **no** SMART self-test flags
  (`-t`, `--test`, `--smart=`, `--offlineauto`, `--saveauto`, `--set=`).
- `handleAction` rejects unknown/mutating action names (`flash_firmware`, `raid_rebuild`,
  `create_partition`, `format_disk`, `mount_share`, `run_selftest`, etc.) with `success: false`.
  Verified by `TestSecurityRejectsMutatingActions` and `TestSecuritySmartctlArgsAreReadOnly`.

## 5. UI Security & Sensitive Identifier Handling

- Static audit of `ui/dist/index.html` confirmed **zero** occurrences of `innerHTML`, `outerHTML`,
  `document.write`, `eval(`, `new Function`, inline `on*=` handlers, or external HTTP(S) URLs (only
  the SVG namespace string `http://www.w3.org/2000/svg`).
- Playwright confirmed **zero** external network requests outside the same origin.
- **Secrets**: `M3TAL_API_KEY` is never read, logged, or persisted by the Go daemon. In the UI,
  `apiToken()` stores the Core session token in `localStorage` (`m3tal_token`) and forwards it only
  to same-origin `/api/v2/plugins/*` endpoints — accepted standard M3TAL Core plugin UI pattern.
- **Hardware identifiers**: Controller SAS addresses, drive WWIDs, serial numbers, PCI addresses,
  and kernel journal lines are visible to `admin` and `viewer` roles declared in `plugin.yaml` as
  required operator diagnostic evidence.

## 6. Static Analysis & Dependency Review

- `go vet ./...`: **0 findings**.
- `staticcheck ./...`: **0 security/correctness findings**; 1 pre-existing informational unused
  function (`diagnostics.go:290:6: func measurementDelta is unused (U1000)` — non-blocking, left
  unchanged to keep the audit diff minimal).
- `./scripts/audit-plugin.sh m3tal-hba-monitor --strict`: **PASSED** (all 6 gates).
- **Direct dependency**: `modernc.org/sqlite v1.62.0` (pure Go, `CGO_ENABLED=0`; zero CGo attack
  surface). Note: `govulncheck` was not installed in this environment.
