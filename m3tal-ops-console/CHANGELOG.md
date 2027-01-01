# Changelog

All notable changes to **M3tal Ops Console** (`m3tal-plugin-ops-console`) are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
- Collapsible **SSH Helper** sidebar inside the Terminal view (`ui/src/components/SSHHelperSidebar.tsx`)
  exposing Ops Console's active SSH sessions and saved SSH profiles with one-click connect,
  switch, disconnect, and Manage SSH controls. Hidden completely when `ssh_enabled` is `false`;
  renders as a docked right panel on desktop and a slide-over drawer with backdrop on mobile.

### Fixed
- Declared `spec.requirements.debian_packages: [bubblewrap]` in `plugin.yaml` so the Debian
  package depends on `bubblewrap` automatically.
- Synced default `internal/health.Version` to `0.1.5` to match `plugin.yaml`.
- Updated `docs/OPERATIONS.md` package version example (`0.1.5`) and clarified that
  `packaging/deb/apparmor.profile` and `packaging/deb/m3tal-ops-console.service` are optional
  source-repo templates not auto-installed by `scripts/build-plugin-deb.sh`.

## [0.1.0] - 2026-12-01

### Added
- Phase 0 architecture, threat model, security policy, and dependency evaluation documents.
- Phase 1 plugin scaffold, JSON-RPC 2.0 stdio lifecycle (`m3tal-ops-console`), versioned config loader, and HTTP server foundation.
- Phase 2 native Linux execution backend (Bubblewrap, namespaces, seccomp, cgroups v2/systemd), PTY engine, authenticated WebSocket protocol, and session lifecycle/resource controls.
- Phase 3 Vite + React + TypeScript + `@xterm/xterm` desktop and Android mobile-first Ops Console UI.
- Phase 4 explicit workspace profiles, symlink-safe path containment, file viewer/editor, and bounded file transfer.
- Phase 5 AES-256-GCM SSH keystore, strict `known_hosts` pinning, optional `SSH_AUTH_SOCK` support, and SSH terminal backend (disabled by default).
- Phase 6 controlled Docker Engine adapter, container troubleshooting/logs UI, optional Docker terminal backend, allowlisted lifecycle, and constrained container exec (disabled by default).
- Phase 7 Core-brokered ticket authentication, origin enforcement, rate limiting, structured audit logging (zero terminal I/O), security/sandbox regression test suite, and systemd/AppArmor/container hardening.
- Phase 8 health/diagnostics endpoint, operations documentation, Debian `.deb` packaging, and catalog registration.


## [0.1.1] - 2026-12-09

### 🚀 Changes & Improvements
- **chore(ops-console): clean up test body close, nesting, loop defer, and markdown whitespace** (`2ffea0c`)
- **fix(ops-console): resolve remaining medium request-taint and unsafe findings** (`a66a6c9`)
- **chore(ci): build ops-console ui/dist during CI and release packaging** (`4794564`)
- **fix(ops-console): remediate m3tal-review security and structural findings** (`74f53bb`)
- **chore(ops-console): keep prebuilt ui/dist in CI deb builds** (`91d5225`)

---

## [0.2.0] - 2027-01-01

### 🚀 Changes & Improvements
- **feat(ops-console): add collapsible SSH Helper sidebar hidden when SSH is disabled** (`0e81d83`)

---

## [0.1.5] - 2026-12-27

### 🚀 Changes & Improvements
- **fix(versions): align hardcoded binary versions with plugin.yaml via -ldflags** (`fa4db64`)

---

## [0.1.4] - 2026-12-26

### 🚀 Changes & Improvements
- **fix(ops-console): sanitize download path and workspace id separately in handleWorkspaceDownload** (`ae55333`)

---

## [0.1.3] - 2026-12-20

### 🚀 Changes & Improvements
- **fix(ops-console): handle ignored errors from os.Chmod, Remove/RemoveAll, WriteFile, and Decode** (`e2b24c1`)

---

## [0.1.2] - 2026-12-20

### 🚀 Changes & Improvements
- Automated version bump to 0.1.2 for touched plugin assets.

---

