# Changelog

## [0.9.0] - 2026-11-23

### Added
- Merged `m3tal-compose` and `m3tal-stacks` into unified `m3tal-docker` powerhouse plugin.
- Docker Compose visual editor, syntax validator, and stack lifecycle controls (`compose_up`, `compose_down`, `compose_restart`, `save_stack`, `validate_yaml`).
- Curated Stack Templates database (`home-assistant`, `plex`, `nextcloud`, `ollama-webui`, `monitoring`, `traefik`, `uptime-kuma`).
- Multi-tab UI navigation switching between Fleet, Compose Editor, and Templates Catalog.
- Aggregated telemetry for both container fleet and compose projects.

All notable changes to the **Containers** (`docker-monitor`) plugin for M3TAL Core will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

---

## [0.10.5] - 2026-12-27

### 🚀 Changes & Improvements
- **fix(versions): align hardcoded binary versions with plugin.yaml via -ldflags** (`fa4db64`)

---

## [0.10.4] - 2026-12-26

### 🚀 Changes & Improvements
- **fix(docker): remove production mockContainers fallback when docker ps fails** (`3b02009`)

---

## [0.10.3] - 2026-12-01

### 🚀 Changes & Improvements
- **fix(plugins): harden settings loading and action decoding across daemons (#129)** (`8bfbcaf`)

---

## [0.10.2] - 2026-12-01

### 🚀 Changes & Improvements
- **fix(docker): create the first stack under a symlinked compose parent** (`c1ee29c`)

---

## [0.10.1] - 2026-11-30

### 🚀 Changes & Improvements
- **fix(pr-81): refuse symlinked stack directories before writing Compose files** (`fd839b0`)
- **fix(pr-81): keep the init contract and protect editor edits on template launch** (`5a7f5a7`)
- **fix(pr-81): make Compose/Templates usable, enforce settings and secure templates** (`74f9f86`)
- **fix(docker-ui): prevent canceled template launch from deploying wrong stack and refresh clean activeStack** (`e29766f`)
- **fix(pr-81): resolve all 15 review blockers across workflow, docker, smart/bench/assistant UI, samba-nfs, and schemas** (`5f316ef`)

---

## [0.10.0] - 2026-11-29

### 🚀 Changes & Improvements
- **feat: consolidate plugins and standardize manifests/agents** (`e3f31c6`)

---

## [0.8.4] - 2026-11-23

### 🚀 Changes & Improvements
- **ci(release): replace per-plugin workflows with one deduped release matrix** (`a4441b4`)

---

## [0.8.3] - 2026-11-10

### 🚀 Changes & Improvements
- **Merge branch 'main' into sentinel/fix-docker-argument-injection-17977707349015993176** (`1f9ad36`)
- **Resolve CHANGELOG conflict: include main's 0.8.x entries** (`6dcf354`)
- **Remove 128-char cap from container target validation and add changelog entry** (`26506a3`)
- **Resolve conflicts: align with main's validateContainerTarget** (`b6f74bc`)
- **Merge branch 'main' into sentinel/fix-docker-argument-injection-17977707349015993176** (`e24f5b0`)
- **🛡️ Sentinel: [HIGH] Fix CLI argument injection in m3tal-docker** (`fd8d5cb`)

---

## [Unreleased]

### 🔒 Security
- **fix(security): validate container targets to prevent CLI argument injection**: `StartContainer`, `StopContainer`, `RestartContainer`, `GetLogs`, and `InspectContainer` now reject targets that do not match Docker's container name/ID syntax (`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`) before invoking the `docker` CLI, blocking flag injection via leading `-` and shell/path metacharacters. No artificial length cap, so long legal names remain addressable.

---

## [0.8.2] - 2026-11-06

### 🚀 Changes & Improvements
- **docs: plugin ecosystem manual, per-plugin docs, and release workflows** (`71f9401`)

---

## [0.8.1] - 2026-11-05

### 🚀 Changes & Improvements
- **🛡️ Sentinel: [HIGH] Validate container target inputs to prevent CLI flag injection (#17)** (`022e1a0`)

---

## [0.8.0] - 2026-11-05

### 🚀 Changes & Improvements
- **feat(mesh): authenticate via Core API Key Manager keys + settings categories** (`5d21d5a`)

---

## [0.7.0] - 2026-11-05

### 🚀 Changes & Improvements
- **feat(ux): improve accessibility and focus in containers UI (#12)** (`a9fdf85`)

---

## [0.6.2] - 2026-11-05

### 🚀 Changes & Improvements
- **⚡ perf(m3tal-docker): optimize container stats matching to O(1) hash lookup (#10)** (`f3c1bfb`)

---

## [0.6.1] - 2026-11-05

### 🚀 Changes & Improvements
- **docs updated and no cgo and goamd64 v1 for older cpu support** (`13cc89e`)

---

## [0.6.0] - 2026-10-26

### 🚀 Changes & Improvements
- **feat(settings): register settings capability and fields for docker-monitor v0.4.3** (`3212283`)

---

## [0.5.1] - 2026-10-26

### 🚀 Changes & Improvements
- **feat(settings): add settings capability and dynamic configuration section**:
  - Registered `settings` in `spec.capabilities` in `plugin.yaml` and `m3tal.init` handshake response.
  - Declared `docker_config` section ("Docker Host Engine") with settings fields:
    - `docker_host` (string): Docker daemon socket or endpoint URL (default: `unix:///var/run/docker.sock`).
    - `log_tail` (integer): Default log lines retrieved when querying container logs (default: 100).
    - `show_all` (boolean): Toggle stopped/exited containers in fleet listings (default: true).
    - `poll_interval` (string): Cadence for background metrics collection (default: `2s`).
  - Added `set_settings` action handler in `m3tal.action` to apply dynamic settings changes received from Core Settings API without requiring daemon restart.

---

## [0.5.0] - 2026-10-26

### 🚀 Changes & Improvements
- **feat(m3tal-docker): add expandable container details drawer for deep telemetry and inspection** (`47c81c1`)

---

## [0.4.2] - 2026-10-26

### 🚀 Changes & Improvements
- **feat(fleet): add expandable container details drawer for deep telemetry and inspection**:
  - Implemented row expansion toggle (`▶` / `▼`) and `Details` action button on the Container Fleet table.
  - Added new `inspect_container` action to the JSON-RPC stdio backend executing `docker inspect <target>` with full mock fallback.
  - Rendered a structured, dark-themed details drawer displaying:
    - **Overview**: Full 64-character container ID with 1-click copy, Created timestamp, Uptime, PID, Health status badge, and Restart policy.
    - **Networking & Connectivity**: Primary network mode, container internal IP, Gateway, MAC address, and exposed/published port bindings.
    - **Configuration & Lifecycle**: Full image tag/SHA, entrypoint, command, working directory, and Docker Compose project/service metadata.
    - **Storage & Mounts**: Physical/bind mount paths, volume sources, target destinations, and read/write permissions.
    - **Environment Variables**: Searchable, scrollable list of environment variables with sensitive key value masking (`••••••••`) and reveal toggle.
    - **Drawer Controls**: 1-click copy for raw inspect JSON, quick link to live log console, and container restart trigger.
  - Maintained expand state across periodic 8-second fleet telemetry polling.

---

## [0.4.1] - 2026-10-26

### 🚀 Changes & Improvements
- **fix(m3tal-docker): align ui_widget capability and widgets schema in handshake** (`d09ca8e`)

---

## [0.4.0] - 2026-10-26

### 🚀 Changes & Improvements
- **feat(docker): add ui_widget capability and modular widgets schema** (`f6a121d`)

---

## [0.3.1] - 2026-10-26

### 🚀 Changes & Improvements
- Automated version bump to 0.3.1 for touched plugin assets.

---

## [0.3.0] - 2026-10-24

### 🚀 Changes & Improvements
- **feat(tabs): align Fleet and Compose sub-tabs under Containers category** (`0a90ec7`)

---

## [0.2.3] - 2026-10-24

### 🚀 Changes & Improvements
- **feat(tabs): update tab title to Fleet under Containers category**: Declared subtab title as `Fleet` to cleanly pair with `Compose` under the unified `Containers` category view in M3TAL Core.

---

## [0.2.2] - 2026-10-24

### 🚀 Changes & Improvements
- **docs(plugins): add canonical binary and direct execution guidelines** (`e71a841`)

---

## [0.2.1] - 2026-10-24

### 🚀 Changes & Improvements
- **docs(maintainer): document canonical binary naming & direct execution**: Updated plugin maintainer guidelines to mandate compiling `bin/m3tal-docker` for direct execution by M3TAL Core without runtime symlinks.
- **chore(version): bump version to 0.2.1**: Synchronized `plugin.yaml`, `CHANGELOG.md`, and backend `PluginVersion` constant.

---

## [0.2.0] - 2026-10-24

### 🚀 Changes & Improvements
- **feat(plugins): standardize folder layout to m3tal-<name>, add documentation and dynamic UI support** (`470553f`)

---

## [0.1.2] - 2026-10-24

### 🚀 Changes & Improvements
- **refactor(layout): standardize directory structure to `m3tal-docker`**: Migrated repository directory layout to canonical `m3tal-<name>` naming scheme.
- **feat(ui): dynamic standalone micro-frontend**: Enhanced `ui/dist/index.html` to live-poll M3TAL Core API (`/api/v2/plugins/docker-monitor/collect`), render real-time container metrics cards and status table, trigger lifecycle actions (`start`, `stop`, `restart`), and view logs.
- **build(go): update Go module path**: Updated module definition in `src/go.mod` to `github.com/jakej985-rgb/m3tal-plugins/m3tal-docker`.
- **refactor(docker-monitor): purge legacy tui_widget and m3tal.render handler** (`be7e866`)

---

## [0.1.1] - 2026-10-24

### 🚀 Changes & Improvements
- **docs(plugins): require and package CHANGELOG.md for all plugins (added to docker-monitor)** (`361edac`)
- **refactor(plugins): purge legacy `tui_widget` capability and `m3tal.render` handler**: Align with the zero-TUI / minimal-CLI platform architecture; all presentation is now exclusively handled by dynamic Web GUI micro-frontends (`ui_view`).

---

## [0.1.0] - 2026-10-24

### Overview & Highlights
Initial release of the standardized standalone Docker management plugin for the M3TAL Core platform (`jakej985-rgb/m3tal-core`), fully extracted and decoupled to fulfill the **Zero Core Footprint** architectural mandate.

### 🚀 Capabilities & Features
- **JSON-RPC 2.0 IPC Protocol**:
  - Implemented standard stdio event loop handling `m3tal.init`, `m3tal.collect`, `m3tal.render`, `m3tal.action`, and `m3tal.shutdown`.
- **High-Usage Attribution & Canonical Process Identity**:
  - Bootstraps with Linux `prctl(PR_SET_NAME, "m3tal-docker")` so system monitors (`top`, `htop`, `m3tal-sysmon`) attribute CPU, memory, and disk I/O usage directly to `m3tal-docker`.
- **Telemetry Collection (`m3tal.collect`)**:
  - Emits real-time metrics for total, running, and stopped containers.
  - Generates structured table payloads (`docker_ps`) with ID, Name, Image, Status, Ports, State, CPU%, and Memory usage.
- **Action Dispatcher (`m3tal.action`)**:
  - Supports container lifecycle controls: `start_container`, `stop_container`, `restart_container`.
  - Image maintenance: `prune_images` reclaiming space from dangling images.
  - Streaming log retrieval: `get_logs` fetching tail logs with configurable lines.
- **Terminal & TUI Rendering (`m3tal.render`)**:
  - Formatted plain text dashboard table for CLI and TUI integration.
- **Dynamic Micro-Frontend Web UI (`ui/dist/index.html`)**:
  - Dark-mode interface matching M3TAL Core design system (`#0d1117`, `#161b22`, emerald accents).
  - Live metric summary cards for running, stopped, and total containers.
  - Interactive container fleet table with real-time status badges, port mappings, and action triggers.
  - Sliding terminal console drawer for real-time log inspection.
- **Fail-Safe Operation**:
  - Automatically activates simulated mock telemetry if the Docker socket is unreachable, preventing supervisor crashes.

### 📦 Debian Packaging & Distribution
- Automated `.deb` packaging via `scripts/build-plugin-deb.sh` producing `m3tal-plugin-docker-monitor_0.1.0_amd64.deb`.
- Target deployment directory: `/usr/lib/m3tal/plugins/docker-monitor/` and `/etc/m3tal/plugins/docker-monitor/`.

### 🤖 Custodian Agent
- Embedded dedicated maintainer agent at `.agents/agents/plugin-maintainer/agent.md` for continuous maintenance, audit compliance, and feature iteration.
