# Compose Editor (`m3tal-compose`)

- **Status**: `available`
- **Directory**: `m3tal-compose/`
- **Process Name**: `m3tal-compose`
- **Debian Package**: `m3tal-plugin-compose`
- **Release Unit**: `compose`
- **UI Route**: `/containers` (`Compose` tab, `compose_editor`)
- **Capabilities**: `collector`, `actions`, `ui_view`, `settings`

## Overview

Discovers Docker Compose projects, provides a visual and YAML editor with syntax validation, manages `.env` and project settings, and executes stack lifecycle commands (`up`, `down`, `restart`).

## Implemented Actions

- `set_settings`
- `compose_up`
- `compose_down`
- `compose_restart`
- `save_stack`
- `validate_yaml`
- `get_logs`

## Installation

```bash
sudo apt update
sudo apt install -y m3tal-plugin-compose
sudo systemctl reload-or-restart m3tal-api
```

## Development Commands

```bash
make build PLUGIN=m3tal-compose
make test PLUGIN=m3tal-compose
make audit PLUGIN=m3tal-compose
make package PLUGIN=m3tal-compose
```
