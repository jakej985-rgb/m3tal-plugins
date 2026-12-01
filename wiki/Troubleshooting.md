# Troubleshooting

Use this guide when a plugin is missing, fails to start, collects no data, or cannot be installed from APT.

## Quick Checks

```bash
systemctl status m3tal-api --no-pager
journalctl -u m3tal-api -n 200 --no-pager
curl -fsS http://127.0.0.1:5050/api/v2/version
curl -fsS http://127.0.0.1:5050/api/v2/plugins
```

If API authentication is enabled:

```bash
curl -fsS -H "X-API-Token: $M3TAL_API_TOKEN" http://127.0.0.1:5050/api/v2/plugins
```

## Plugin Not Discovered

Ensure the plugin directory contains `plugin.yaml` under one of Core's scanned paths:

- `/usr/lib/m3tal/plugins/<plugin>/`
- `/usr/local/lib/m3tal/plugins/<plugin>/`
- `~/.local/lib/m3tal/plugins/<plugin>/`
- `~/.config/m3tal/plugins/<plugin>/`

Reload Core after installing a `.deb`:

```bash
sudo systemctl reload-or-restart m3tal-api
curl -fsS http://127.0.0.1:5050/api/v2/plugins | python3 -m json.tool
```

## Plugin Installed but Stopped / Error

1. Confirm `spec.command` exists inside the plugin directory and is executable.
2. Check `journalctl -u m3tal-api` for manifest or startup errors.
3. Confirm required host binaries exist (`docker`, `smbd`, `testparm`, `lspci`, `smartctl`, etc.).
4. Confirm `spec.process_name` is canonical (`m3tal-<name>`).
5. For root-requiring plugins, verify package/service permissions.

## IPC Failures (`m3tal.init`, `m3tal.collect`, `m3tal.action`)

- **`m3tal.init`**: Read newline-delimited JSON-RPC from `stdin`, write one JSON object per line to `stdout`, send all logs to `stderr`, and return `name`, `version`, and `capabilities`.
- **`m3tal.collect`**: Confirm `collector` is in `plugin.yaml`, check stderr for host dependency errors (e.g. Docker socket access), and test directly:
  ```bash
  curl -fsS http://127.0.0.1:5050/api/v2/plugins/<name>/collect | python3 -m json.tool
  ```
- **`m3tal.action`**: Confirm the action is declared in `m3tal.init` or static manifest data, and that the request uses `action_id` (not `action`).

## APT Package Not Found

```bash
apt-cache policy m3tal-plugin-<name>
apt-cache madison m3tal-plugin-<name>
```

1. Run `sudo apt update` and confirm the APT source points to `https://jakej985-rgb.github.io/m3tal-apt-key`.
2. Check [Plugin Catalog](Plugin-Catalog) to verify the plugin is `available` (not `developing` or `planned`).

## Mesh Node Not Appearing

- Confirm `m3tal-plugin-mesh` (with `broadcaster_only_mode` on sender nodes) or `m3tal-plugin-mesh-cluster` is installed and running.
- Confirm TCP port `9321` (or configured port) is reachable and pairing token/password matches.
- Confirm mDNS is allowed on the LAN if using automatic discovery.

## Plugin UI Missing & Packaging Issues

- Confirm `spec.ui.entry` points to a file inside `ui/dist` and `/api/v2/plugins/tabs` lists the route.
- For packaging issues, run `make bump-check`, `make build PLUGIN=<name>`, `make test PLUGIN=<name>`, and `make audit PLUGIN=<name>`.
