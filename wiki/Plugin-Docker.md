# Containers & Compose (`m3tal-docker`)

- **Status**: `available`
- **Directory**: `m3tal-docker/`
- **Process Name**: `m3tal-docker`
- **Debian Package**: `m3tal-plugin-docker-monitor`
- **Release Unit**: `docker`
- **UI Route**: `/containers` — tabs: `Fleet` (`docker_containers`), `Compose` (`compose_editor`), `Templates` (`stacks_templates`)
- **Capabilities**: `collector`, `actions`, `ui_view`, `ui_widget`, `settings`

## Overview

Monitors Docker containers through the host Docker socket, displays fleet state and container logs, and provides container lifecycle controls and image pruning. The same plugin also hosts the Compose visual editor (formerly the standalone `m3tal-compose` plugin) and the curated 1-click template database (formerly `m3tal-stacks`).

## Implemented Actions

Fleet:

- `start_container`
- `stop_container`
- `restart_container`
- `prune_images`
- `get_logs`
- `inspect_container`

Compose:

- `list_stacks`, `discover_stacks`
- `save_stack`
- `validate_yaml`
- `get_stack_logs`
- `compose_up`
- `compose_down`
- `compose_restart`

Templates:

- `list_templates`
- `get_template`
- `launch_template`

Settings:

- `set_settings`

## Installation

```bash
sudo apt update
sudo apt install -y m3tal-plugin-docker-monitor
sudo systemctl reload-or-restart m3tal-api
```

## Development Commands

```bash
make build PLUGIN=m3tal-docker
make test PLUGIN=m3tal-docker
make audit PLUGIN=m3tal-docker
make package PLUGIN=m3tal-docker
```
