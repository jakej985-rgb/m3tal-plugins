# File Shares (`m3tal-samba-nfs`)

- **Status**: `available`
- **Directory**: `m3tal-samba-nfs/`
- **Process Name**: `m3tal-samba-nfs`
- **Debian Package**: `m3tal-plugin-samba-nfs`
- **Release Unit**: `samba-nfs`
- **UI Route**: `/storage` (`Shares` tab, `samba_nfs_shares`)
- **Capabilities**: `collector`, `actions`, `ui_view`, `settings`

## Overview

Graphical Samba (SMB/CIFS) and NFS network share manager with user credential management, guest permissions, active client connection monitoring, and network mounts.

> **Operational Note**: `plugin.yaml` declares `root: true` because Samba/NFS administration requires privileged access to `/etc/samba`, `/etc/exports`, service reloads, and mount operations.

## Implemented Actions

- `get_shares`
- `create_smb_share`, `delete_smb_share`
- `create_nfs_export`, `delete_nfs_export`
- `create_smb_user`, `delete_smb_user`, `set_smb_password`
- `mount_share`, `unmount_share`
- `restart_services`
- `get_settings`, `set_settings`

## Installation

```bash
sudo apt update
sudo apt install -y m3tal-plugin-samba-nfs
sudo systemctl reload-or-restart m3tal-api
```
