# M3TAL Plugins User Manual

This manual is for end users installing, configuring, and operating plugins from **`m3tal-plugins`** inside **M3TAL Core**.

---

## 1. Installing Plugins

### Option A: Using APT (Recommended)

1. Ensure the M3TAL APT repository is configured:
   ```bash
   curl -fsSL https://jakej985-rgb.github.io/m3tal-apt-key/install.sh | sudo bash
   sudo apt update
   ```
2. Install any available plugin package (see [Plugin Catalog](Plugin-Catalog)):
   ```bash
   sudo apt install -y m3tal-plugin-docker-monitor
   sudo apt install -y m3tal-plugin-smart
   sudo apt install -y m3tal-plugin-samba-nfs
   sudo apt install -y m3tal-plugin-mesh
   ```
3. Debian packages automatically signal `m3tal-api` via `SIGHUP` to discover the newly installed plugin. If needed, reload manually:
   ```bash
   sudo systemctl reload-or-restart m3tal-api
   ```

### Option B: Using the M3TAL Core Web GUI

1. Open **Plugins → Catalog & Roadmap** in the Core Web GUI (`http://localhost:5050/gui/`).
2. Click **Refresh / Poll APT Keyring** to fetch the latest candidate versions.
3. Install or download the desired plugin `.deb` package, then manage its lifecycle under **Managed Plugin Subprocesses**.

---

## 2. Workspace Navigation (6 Pillars)

Installed plugins mount their tabs into 6 primary workspace routes in M3TAL Core:

| Workspace Route | Tabs & Plugins | What You Can Do |
|---|---|---|
| **`/containers`** | **Fleet**, **Compose**, **Templates** (`m3tal-docker`) | Start/stop/restart containers, inspect logs, prune images, edit Compose YAML, deploy 1-click stack templates |
| **`/storage`** | **Drives** (`m3tal-smart`), **HBA** (`m3tal-hba-monitor`), **Shares** (`m3tal-samba-nfs`) | Monitor NVMe/SATA SMART health, inspect PCIe/SAS HBA topology & links, manage Samba/NFS shares & mounts |
| **`/network`** | **Mesh Fleet** (`m3tal-mesh`) | Pair and monitor multi-node M3TAL clusters, or enable `broadcaster_only_mode` on secondary nodes |
| **`/diagnostics`** | **Benchmarks** (`m3tal-bench`, planned) | Planned CPU, GPU, and disk I/O throughput benchmarks (currently scaffold-only) |
| **`/assistant`** | **Assistant** (`m3tal-assistant`) | Query local documentation RAG and review proposed Core actions |
| **`/ops-console`** | **Ops Console** (`m3tal-ops-console`) | Sandboxed remote terminal, allowlisted workspaces, SSH profiles, and controlled Docker operations |

---

## 3. Configuring Plugin Settings

1. In M3TAL Core, open **Settings**.
2. Select the plugin's section in the sidebar (under its category such as **Containers**, **Storage**, **Network**, or **Diagnostics**).
3. Update settings (e.g., Docker socket path, Compose search folder, SMART polling interval, Samba `smb.conf` path, or Mesh pairing token) and save.

---

## 4. Managing Plugin Lifecycle

- **Auto-Discovery & Start**: Core automatically discovers plugins in `/usr/lib/m3tal/plugins` (and `/etc/m3tal/plugins`, `/var/lib/m3tal/plugins`, `~/.config/m3tal/plugins`) and starts them unless explicitly stopped or `M3TAL_PLUGINS_AUTOSTART=0` is set.
- **Stopping / Starting**: Use **Plugins → Managed Plugin Subprocesses** in the GUI. Explicitly stopped plugins stay stopped across discovery cycles.
- **Privileged Plugins**: Plugins such as `m3tal-samba-nfs` declare `root: true` because managing `/etc/samba/smb.conf`, `/etc/exports`, and system mounts requires root privileges.

---

## 5. Mesh Fleet Quick Setup

- **Primary / Dashboard Node**: Install `m3tal-plugin-mesh-cluster` (or `m3tal-plugin-mesh`) and open `/network` → **Mesh Fleet** to discover and pair nodes.
- **Secondary / Headless Node**: Install `m3tal-plugin-mesh` and enable `broadcaster_only_mode` in Settings so the node broadcasts telemetry on TCP `9321` (and mDNS) without running a full fleet reader.

For diagnostics and common error fixes, see [Troubleshooting](Troubleshooting).
