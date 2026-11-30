# Releasing & APT Pipeline

This runbook describes how plugins in `m3tal-plugins` are versioned, built, packaged as `.deb`, published to GitHub Releases, and ingested into `m3tal-apt-key`.

## Release Topology (`release-units.json`)

Release automation runs via `.github/workflows/release-plugins.yml`, driven by **release units** declared in `release-units.json`. A unit is the set of plugin directories that must be versioned, built, and published together:

- `docker` → `m3tal-docker`
- `mesh` → `m3tal-mesh` (`"cluster": true` also builds `m3tal-plugin-mesh-cluster`)
- `smart` → `m3tal-smart`
- `samba-nfs` → `m3tal-samba-nfs`
- `bench` → `m3tal-bench`
- `traefik` → `m3tal-traefik`
- `vpn` → `m3tal-vpn`
- `assistant` → `m3tal-assistant`

> A plugin is only `available` once its Debian package is indexed in `m3tal-apt-key`.

## Versioning & Local Commands

- Versions live in each `plugin.yaml` under `metadata.version` (semantic version without a `v` prefix).
- `scripts/smart-bump.py` infers patch/minor/major bumps from commit messages and touched files.
- Manual releases can trigger `workflow_dispatch` with `unit` (`all` or a specific unit) and `force_bump` (`auto`, `patch`, `minor`, `major`).

```bash
make bump-check
make bump PLUGIN=m3tal-docker
make build PLUGIN=m3tal-docker
make test PLUGIN=m3tal-docker
make audit PLUGIN=m3tal-docker
make package PLUGIN=m3tal-docker
```

## Build & Package (`scripts/build-plugin-deb.sh`)

1. Reads `plugin.yaml` for version and package name.
2. Builds the plugin via its `Makefile` when present.
3. Stages `plugin.yaml`, `bin/`, `ui/dist`, `config/`, docs, and changelog under `/usr/lib/m3tal/plugins/<dir>`.
4. Generates a Debian package named from `metadata.package_name` or `m3tal-plugin-<suffix>`.

Units with `"cluster": true` additionally run `scripts/build-cluster-deb.sh` to build `m3tal-plugin-mesh-cluster`.

## Publish Pipeline

1. A push to `main` touches a plugin directory (or `workflow_dispatch` is triggered).
2. `scripts/release-units.py` bumps touched members of the unit and aligns all members to the highest version.
3. Release commits are pushed back to `main` tagged `[skip ci]`.
4. `.deb` artifacts are built and attached to the rolling GitHub Release tag `plugins-latest`.
5. The workflow dispatches `publish-deb` to `jakej985-rgb/m3tal-apt-key` with `package_id`, `version`, `deb_url`, and `allow_replace`.
6. `m3tal-apt-key` validates, GPG-signs, indexes, commits, and deploys the APT repository.

## Adding Release Automation to a New Plugin

Add the plugin directory to a release unit in `release-units.json`. No workflow edit is required — `scripts/release-units.py --verify` enforces that every directory containing a `plugin.yaml` belongs to a unit.

## Verification & Rollback

- Verify `plugin.yaml` version matches `CHANGELOG.md`, built `.deb` version, and live `m3tal-apt-key` index.
- Confirm Core discovers the plugin after `sudo systemctl reload-or-restart m3tal-api` and `/api/v2/plugins/<name>/collect` returns data.
- For rollback, prefer releasing a higher patch version; if a package must be withdrawn, coordinate with `m3tal-apt-key` retention policy rather than manually editing the deployed Pages repository.
