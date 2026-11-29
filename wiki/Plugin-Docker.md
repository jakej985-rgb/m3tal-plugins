# Containers (`m3tal-docker`)

- **Status**: `available`
- **Directory**: `m3tal-docker/`
- **Process Name**: `m3tal-docker`
- **Debian Package**: `m3tal-plugin-docker-monitor`
- **Release Unit**: `docker`
- **UI Route**: `/containers` (`Fleet` tab, `docker_containers`)
- **Capabilities**: `collector`, `actions`, `ui_view`, `ui_widget`, `settings`

## Overview

Monitors Docker containers through the host Docker socket, displays fleet state and container logs, and provides container lifecycle controls and image pruning.

## Implemented Actions

- `start_container`
- `stop_container`
- `restart_container`
- `prune_images`
- `get_logs`
- `inspect_container`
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
