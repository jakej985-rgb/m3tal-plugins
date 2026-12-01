# Containers & Compose (`m3tal-docker`)

- **Status**: `available`
- **Directory**: `m3tal-docker/`
- **Process Name**: `m3tal-docker`
- **Debian Package**: `m3tal-plugin-docker-monitor`
- **Release Unit**: `docker`
- **UI Route**: `/containers`
- **Tabs**: Fleet (`docker_containers`), Compose (`compose_editor`), Templates (`stacks_templates`)
- **Capabilities**: `collector`, `actions`, `ui_view`, `ui_widget`, `settings`

## Overview

Unified container fleet supervision, visual and YAML Compose editing, syntax validation, stack lifecycle controls (`up`/`down`/`restart`), and curated 1-click templates (Home Assistant, Plex, Nextcloud, Ollama, Prometheus/Grafana, Traefik, Uptime Kuma). Consolidates the former `m3tal-compose` and `m3tal-stacks` plugins.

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
