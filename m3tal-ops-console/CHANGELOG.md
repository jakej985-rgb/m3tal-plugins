# Changelog

All notable changes to **M3tal Ops Console** (`m3tal-plugin-ops-console`) are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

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
