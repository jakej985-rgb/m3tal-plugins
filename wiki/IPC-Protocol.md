# IPC Protocol

This page documents the plugin contract implemented by **M3TAL Core**. Authoritative Go types live in `M3tal-core/pkg/plugins/protocol.go`; manifests are validated against `m3tal.io/v1alpha1`.

## Transport & Environment

- **Transport**: Newline-delimited JSON-RPC 2.0 over the plugin process's `stdin` and `stdout`.
- Core launches the plugin as a child process, writes one JSON object per line to `stdin`, and reads one JSON object per line from `stdout`.
- **Logging**: Plugin logs must go to `stderr`; `stdout` is strictly reserved for protocol messages.
- **Injected Environment Variables**:
  - `M3TAL_API_KEY`
  - `M3TAL_API_TOKEN`
  - `M3TAL_CORE_VERSION`
  - `M3TAL_PLUGIN_DIR`
  - `M3TAL_PROCESS_NAME`

## Manifest Discovery Paths

Core discovers `plugin.yaml` manifests under these search paths (`NewManager` in `M3tal-core/pkg/plugins/host.go`):

1. `./plugins` (working directory of `m3tal-api`)
2. `~/.config/m3tal/plugins`
3. `/var/lib/m3tal/plugins`
4. `/usr/lib/m3tal/plugins`
5. `/etc/m3tal/plugins`

## Core → Plugin Methods

### `m3tal.init`

Sent once after process startup.

**Params**:
```json
{
  "core_version": "0.24.6",
  "config": {}
}
```

**Result**:
```json
{
  "name": "example",
  "version": "0.1.0",
  "capabilities": ["collector", "actions"],
  "tabs": [],
  "actions": [],
  "widgets": [],
  "settings": []
}
```

`tabs`, `actions`, `widgets`, and `settings` may be declared statically in `plugin.yaml` or returned dynamically during `m3tal.init`.

---

### `m3tal.collect`

Sent on demand for plugins with the `collector` capability when the GUI or an API client calls `GET /api/v2/plugins/{name}/collect`.

**Params**:
```json
{ "timestamp": 1760000000 }
```

**Result**:
```json
{
  "status": "ok",
  "metrics": [
    {
      "name": "example_temperature",
      "value": 42.5,
      "unit": "C",
      "category": "hardware",
      "status": "ok"
    }
  ],
  "tables": [
    {
      "id": "example_items",
      "title": "Items",
      "headers": ["Name", "State"],
      "rows": [["alpha", "running"]]
    }
  ],
  "message": ""
}
```

`status` should be `ok`, `degraded`, or `error`.

---

### `m3tal.action`

Sent when a user or API client executes a declared action.

**Params**:
```json
{
  "action_id": "restart_service",
  "target": "optional-target",
  "args": {
    "force": true
  }
}
```

**Result**:
```json
{
  "success": true,
  "message": "Service restarted",
  "error": "",
  "data": {},
  "payload": {}
}
```

`payload` preserves plugin-specific fields for the GUI/API.
