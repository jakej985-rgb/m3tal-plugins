# System Benchmarks (`m3tal-bench`)

- **Status**: `available`
- **Directory**: `m3tal-bench/`
- **Process Name**: `m3tal-bench`
- **Debian Package**: `m3tal-plugin-bench`
- **Release Unit**: `bench`
- **UI Route**: `/diagnostics` (`Benchmarks` tab, `system_bench`)
- **Capabilities**: `collector`, `actions`, `ui_view`, `settings`
- **Required host binaries**: `sysbench`, `fio`

## Overview

One-click benchmarking for multi-core CPU compute, GPU matrix compute, and sequential/4K random disk I/O throughput for M3TAL Core. CPU thread count and the disk benchmark target are configurable through plugin settings.
