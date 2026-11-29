# Plugin Authoring Guide

This guide explains how to build a plugin that works with **M3TAL Core**. For the wire protocol, see [[IPC-Protocol]]. For release packaging, see [[Releasing-and-APT-Pipeline]].

## What a Plugin Is

A plugin is an external process managed by Core. It owns workload-specific behavior and communicates with Core through JSON-RPC 2.0 over stdio. Core remains responsible only for the dashboard, host telemetry, settings/API keys, plugin discovery, lifecycle, and UI mounting.

Do not put Docker, Compose, mesh, VPN, proxy, storage, AI, or benchmark logic into Core — put it in a plugin.

## Minimum Viable Plugin Layout

```text
m3tal-example/
├── plugin.yaml
├── README.md
├── CHANGELOG.md
├── Makefile
├── config/
│   └── config.schema.json
├── src/
│   ├── go.mod
│   └── main.go
├── ui/
│   └── dist/
│       └── index.html
└── .agents/
    └── agents/
        └── plugin-maintainer/
            └── agent.md
```

For Go plugins, build the binary to `bin/m3tal-<name>` and set `spec.command: "./bin/m3tal-<name>"` in `plugin.yaml`.

## Manifest Requirements (`plugin.yaml`)

Use `apiVersion: m3tal.io/v1alpha1` and `kind: Plugin`:

- `metadata.name` — stable plugin ID used by Core and the catalog
- `metadata.version` — semantic version without a `v` prefix
- `metadata.title` and `metadata.description` — shown in Core/catalog UI
- `spec.command` — executable path relative to the plugin directory
- `spec.process_name` — canonical process name, normally `m3tal-<name>`
- `spec.capabilities` — only capabilities actually implemented
- `spec.ui` — required for dashboard views/widgets
- `spec.settings` — required for configurable plugins
- `spec.rpc` — declare `jsonrpc-2.0` and `stdio`

### Supported Core Capabilities

- `collector`
- `ui_view`
- `ui_widget`
- `actions`
- `settings`
- `exporter`

Do not declare unsupported capability names unless Core support is added first.

## Process Naming

Set the process name to the canonical `m3tal-<name>` value (e.g., via `prctl(PR_SET_NAME)` in Go) so `top`, `htop`, `systemd-cgls`, and Core process views display the canonical name.

## UI, Settings, and Actions Guidance

- **UI**: Core mounts plugin UI under `/plugins/<metadata.name>/` and registers `spec.ui.route` as the dashboard route. Keep UI bundles static under `ui/dist` and avoid depending on Core internals beyond documented APIs. Keep UI routes unique.
- **Settings**: Declare settings in `plugin.yaml` and persist plugin-specific values under Core's plugin config directory.
- **Actions**: Every action must be declared in `m3tal.init` or static manifest data before the GUI/API exposes it. Destructive or host-changing actions should set `confirm: true` where supported and validate all arguments server-side.

## Testing & Security Checklists

### Before Release
1. `plugin.yaml` parses and uses `m3tal.io/v1alpha1`.
2. Binary builds with the documented Go/Node versions.
3. `m3tal.init` returns `name`, `version`, `capabilities`, `tabs`, `actions`, and `settings`.
4. `m3tal.collect` returns valid `status`, `metrics`, and `tables`.
5. Every documented action returns `ActionResult`.
6. UI loads from `/plugins/<name>/` and route registration appears in `/api/v2/plugins/tabs`.
7. `make audit PLUGIN=<name>` passes repository checks.
8. Debian package installs, starts, collects, and stops cleanly.

### Security
- Do not run as root unless required; document the reason if `root: true` is needed.
- Validate all action arguments.
- Never expose secrets in metrics, tables, logs, or UI.
- Treat `M3TAL_API_KEY` as sensitive.
- Require confirmation and produce clear errors for host-mutating actions.
