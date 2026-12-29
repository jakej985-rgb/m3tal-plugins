# Hardware & Driver Compatibility Matrix (`m3tal-hba-monitor`)

This document records the controller compatibility matrix, driver and sysfs variations,
the SAS2308 validation profile, and current qualification boundaries for `m3tal-hba-monitor`.

## Qualification Status Summary

> [!IMPORTANT]
> **Fixture-qualified; live physical hardware sign-off pending.**
> Automated CI and this host (`lspci -nn`) have no attached LSI/Broadcom SAS/RAID HBA. All matrix
> entries below are qualified against deterministic sysfs fixtures and unit/simulation tests; live
> read-only validation on physical SAS2008/SAS2308/SAS3008 hardware remains an explicit follow-up
> gate.

## Supported Controller Matrix

All family and model identification lives in [`src/adapters.go`](../src/adapters.go). PCI
vendor/device/subsystem IDs are authoritative; OEM firmware strings (`version_product`,
`board_name`) corroborate only and never override PCI identity.

| Family | Vendor:Device | Subsystem | Model | Registry Status | Driver(s) |
|---|---|---|---|---|---|
| SAS2008 | `1000:0072` | `1000:3020` | `9211-8i` | Supported | `mpt2sas` (legacy), `mpt3sas` |
| SAS2008 | `1000:0072` | Any OEM / absent | `unknown` (family match) | Supported | `mpt2sas`, `mpt3sas` |
| SAS2308 | `1000:0086` | `1000:3020` | `9207-8i` | Supported | `mpt2sas`, `mpt3sas` |
| SAS2308 | `1000:0086` | Any OEM / absent | `unknown` (family match) | Supported | `mpt2sas`, `mpt3sas` |
| SAS2308 | `1000:0087` | Any / absent | `unknown` (family match) | Supported | `mpt2sas`, `mpt3sas` |
| SAS3008 | `1000:0097` | `1000:30e0` | `9300-8i` | Supported | `mpt3sas` |
| SAS3008 | `1000:0097` | Any OEM / absent | `unknown` (family match) | Supported | `mpt3sas` |
| Other LSI (`0100`/`0104`/`0107`) | `1000:*` | Any | `unknown` | Discoverable (`supported: false`) | Any / unbound |
| Non-LSI storage controllers | Non-`1000` | Any | — | Not claimed (stays in raw `pci` snapshot) | — |

**Shared subsystem disambiguation**: `1000:3020` ships on both the SAS2008 `9211-8i` and the
SAS2308 `9207-8i`. The resolver always requires the PCI `device` ID alongside the subsystem pair.

**OEM rebadges** (e.g., Dell PERC H200/H310 `1028:1f1c`, IBM M1015 `1014:03b2`, Supermicro
`15d9:0691` / `15d9:0808`) resolve cleanly at the family level (`model: unknown`, `supported: true`)
without guessing OEM marketing names from mutable firmware strings.

## Driver & Sysfs Variations

| Aspect | `mpt2sas` (older kernels) | `mpt3sas` (modern Linux) | Missing / Restricted Behavior |
|---|---|---|---|
| Host identity (`scsi_host`) | `version_product`, `board_name`, `host_sas_address`, `version_fw` | Same; unified driver for SAS2 & SAS3 | `00.00.00.00` firmware placeholder reported as `unavailable (missing)`; unbound controller still identifies via PCI |
| Firmware source | `version_fw` only (4 decimal parts `0..255`, 1–3 digits each) | Same | Malformed strings report `malformed`; never guessed from `board_name` or model |
| PCIe link attributes | `max_link_speed/width`, `current_link_speed/width` | Same | Missing/denied/malformed reports `unknown` link state, never `0` |
| PCIe AER files | `aer_dev_correctable`, `aer_dev_fatal`, `aer_dev_nonfatal` | Same (requires kernel `CONFIG_PCIEAER`) | Absent/denied files report `unavailable`; endpoint `0` is valid only when file is readable |
| SAS PHY counters | `invalid_dword_count`, `running_disparity_error_count`, `loss_of_dword_sync_count`, `phy_reset_problem_count`, `link_failure_count` | Same | Missing counters stay `unsupported`/`unavailable`, never `0` |
| Topology classes | `sas_phy`, `sas_port`, `sas_device` | Plus optional `sas_expander`, `enclosure` | Missing optional classes do not degrade the pass; denied/truncated `sas_phy` marks topology incomplete |
| Kernel events | `journalctl --kernel` | Same | Missing/denied journal reports `event_source.state`, does not stop discovery or imply silence |

## SAS2308 Validation Profile

Target baseline profile covered by unit, discovery, topology, simulation, and UI fixtures:

- **Adapter**: LSI SAS2308 (`1000:0086`, subsystem `1000:3020`, `9207-8i`), PCI class `010700`,
  driver `mpt3sas`, firmware `20.00.07.00` (IT mode), 8 host PHYs (`phy-0:0` through `phy-0:7`).
- **PCIe link**: Maximum capability `Gen3 x8` (`8.0 GT/s`, width `8`), negotiated `Gen2 x4`
  (`5.0 GT/s`, width `4`) → classified as `limited` (observation, not a fault).
- **AER**: Correctable, fatal, and non-fatal tracked separately; uncorrectable emitted only when
  both fatal and non-fatal are readable on the same observation window; sticky vs rising kept
  distinct.
- **Attached drives**: Mixed SAS (`smartctl --device=scsi` owned by `m3tal-hba-monitor`) and SATA
  behind HBA/expander (ATA SMART owned by optional `smart-disk`, keyed by serial before
  expander-assigned SAS address).
- **Unpopulated PHYs**: Retained in observations; `ui_show_empty_phys` controls default expansion
  with an explicit count notice and one-click toggle so unpopulated lanes are never silently lost.

## Known Limitations & Unsupported Controllers

- **IR/MegaRAID (`megaraid_sas`)**: Controllers like `1000:005b` appear as `supported: false`;
  virtual-disk / RAID-management telemetry and mutations are out of scope.
- **SAS3.5 / SAS4 HBAs** (e.g., SAS3408 `1000:00ac`, SAS38xx): Remain discoverable as
  `supported: false` until verified hardware IDs and fixtures are added.
- **Root-port AER**: Only endpoint AER files on the HBA PCI function are read; upstream root-port
  AER counters are not read.
- **Retrain counter**: Linux sysfs exposes no PCIe retrain counter; a link that retrains back to the
  same speed/width between two passes is not observable.
- **Live physical hardware checklist** (to execute when a SAS2008/2308/3008 host is available):
  1. Run `m3tal-hba-monitor` unprivileged and inspect `m3tal.collect` JSON for `discovery.adapters`,
     `pcie_links`, `sas_phys`, and `storage_devices`.
  2. Verify `version_fw` format matches `normalizeFirmware` and no real PCI/SAS values report
     `malformed`.
  3. Compare `aer_dev_*` and `sas_phy` counters against `lspci -vv` and `/sys/class/sas_phy/*`.
  4. Verify `smartctl --json --all --device=scsi /dev/sdX` permission behavior (unprivileged vs
     `disk` group).
  5. Confirm SATA-behind-HBA drives stay classified `sata` with `health_ownership.ata_smart: smart-disk`.
