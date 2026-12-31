# M3tal Ops Console — Operations, Security & Rollback Runbook

## 1. Installation
### Prerequisites
- Linux host with `bubblewrap` (`bwrap >= 0.8`) and unprivileged user namespaces enabled.
- Optional: `systemd` user/system cgroup v2 delegation (`systemd-run`), `docker` (only if enabling optional Docker features).

### Debian Package Install
```bash
sudo apt-get update
sudo apt-get install -y ./m3tal-plugin-ops-console_0.1.5_amd64.deb
```
`bubblewrap` is declared in `spec.requirements.debian_packages` and installed automatically as a
package dependency (`Depends: m3tal (>= 0.3.0), bubblewrap`). Core discovers
`/usr/lib/m3tal/plugins/m3tal-ops-console/plugin.yaml` automatically or on `SIGHUP`.

## 2. Configuration & Defaults
Configuration lives at `~/.config/m3tal/ops-console/config.json` (or `M3TAL_OPS_CONFIG`) with `0600` file permissions inside a `0700` directory.

| Setting | Default | Description |
|---|---|---|
| `listen_addr` | `127.0.0.1:7685` | Localhost-first HTTP/WS listener. For LAN/mobile access, configure TLS + LAN IP or front with a reverse proxy. |
| `allowed_origins` | `[]` | Explicit extra WebSocket/CORS origins (e.g. `https://m3tal.lan`). Never `*`. |
| `default_backend` | `native` | `native` (Bubblewrap) or `docker` (if enabled). Fails closed if `bwrap` unavailable. |
| `network_policy` | `none` | `none`, `restricted`, or `allowed`. |
| `memory_limit_mb` | `512` | Memory bound per session. |
| `cpu_quota_percent` | `100` | CPU quota (100 = 1 core). |
| `max_pids` | `128` | Max processes per session. |
| `max_concurrent_sessions` | `3` | Max active sessions per user. |
| `idle_timeout_minutes` | `30` | Idle expiry timeout. |
| `max_duration_minutes` | `120` | Absolute session lifetime. |
| `workspaces` | `[]` | Explicit allowlisted host directories (`id`, `name`, `root_path`, `mode: ro|rw`, `enabled`). |
| `ssh_enabled` | `false` | Enable SSH Host Access. |
| `docker_enabled` | `false` | Enable controlled Docker adapter (read-only inventory/logs first). |
| `docker_exec_enabled` | `false` | Enable constrained exec into `docker_allowed_containers`. |

## 3. Android & Mobile Setup
1. Expose Core (`:5050`) and Ops Console (`:7685`, or via a shared TLS reverse proxy path `/ops-console/` using `base_path: "/ops-console"`).
2. Add the browser origin (e.g., `https://m3tal.lan`) to `allowed_origins` if using a separate port.
3. On Android, Ops Console automatically displays the touch **Special-Key Toolbar** (`ESC`, `TAB`, sticky `CTRL`/`ALT`, arrows, `^C`, `^D`, `PASTE`) and resizes dynamically with `window.visualViewport` when the soft keyboard opens.

## 4. Security & Secrets
- **No terminal I/O logging:** Audit events (`<state_dir>/audit.jsonl`, `0600`) record session lifecycle, auth, workspace file ops, SSH, and Docker actions while strictly excluding terminal input/output and redacting secrets.
- **Keystore master secret:** Set `M3TAL_OPS_KEY_SECRET` (64 hex chars / 32 bytes) or let Ops Console generate a `0600` sealed key at `<state_dir>/keystore.key`.

## 5. Diagnostics & Troubleshooting
```bash
# Validate configuration
/usr/lib/m3tal/plugins/m3tal-ops-console/bin/m3tal-ops-console --validate-config

# Probe sandbox, namespaces, cgroups v2, Docker, and SSH readiness
/usr/lib/m3tal/plugins/m3tal-ops-console/bin/m3tal-ops-console --health-check
```
- **Native backend fails to start:** Verify `bwrap --unshare-user --unshare-pid --ro-bind / / /bin/true` succeeds. On Ubuntu 24.04+ with AppArmor userns restrictions, install the optional template from `m3tal-ops-console/packaging/deb/apparmor.profile` in the source repository (and `m3tal-ops-console/packaging/deb/m3tal-ops-console.service` if running standalone; `scripts/build-plugin-deb.sh` does not auto-install those templates into `/etc/apparmor.d/` or `/lib/systemd/system/`).

## 6. Upgrade, Rollback & Uninstall
### Upgrade
```bash
sudo dpkg -i m3tal-plugin-ops-console_<new_version>_amd64.deb
```
Core stops the running subprocess cleanly (`SIGINT`), extracts the new binary/UI, and restarts on discovery.

### Rollback
```bash
sudo dpkg -i m3tal-plugin-ops-console_<prev_version>_amd64.deb
```
Config schema v1 migrates forward safely from v0 and preserves `<state_dir>/ssh_keys.enc.json` and `known_hosts.json`.

### Uninstall
```bash
sudo dpkg -r m3tal-plugin-ops-console
# Optional purge of state/keystore/audit logs:
rm -rf ~/.config/m3tal/ops-console /var/lib/m3tal-ops-console
```
