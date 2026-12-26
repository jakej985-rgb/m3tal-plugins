# System Benchmarks (`m3tal-bench`)

- **Status**: `planned`
- **Directory**: `m3tal-bench/`
- **Process Name**: `m3tal-bench`
- **Debian Package**: `m3tal-plugin-bench`
- **Release Unit**: `bench`
- **UI Route**: `/diagnostics` (`Benchmarks` tab, `system_bench`)
- **Capabilities**: `collector`, `actions`, `ui_view`, `settings`

## Overview

Multi-core CPU computational stress testing, GPU matrix compute, and sequential/4K random disk I/O throughput benchmarking for M3TAL Core.

> `m3tal-bench` has a `plugin.yaml` scaffold and release unit, and is currently `planned` pending full implementation. See [Plugin Authoring](Plugin-Authoring) and [Releasing & APT Pipeline](Releasing-and-APT-Pipeline).

## Installation

```bash
sudo apt update
sudo apt install -y m3tal-plugin-bench
sudo systemctl reload-or-restart m3tal-api
```

## Development Commands

```bash
make build PLUGIN=m3tal-bench
make test PLUGIN=m3tal-bench
make audit PLUGIN=m3tal-bench
make package PLUGIN=m3tal-bench
```
