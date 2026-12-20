#!/usr/bin/env python3
"""Verify that every built plugin .deb declares its manifest dependencies.

`build-plugin-deb.sh` copies plugin.yaml into each package and translates
`spec.requirements.debian_packages` into the control Depends field. This check
reads the manifest from every built .deb, then fails if a declared package is
missing from Depends. Packages without a plugin manifest, such as the mesh
cluster metapackage, have no plugin requirements to verify.

Usage:
  ./scripts/verify-deb-dependencies.py [directory]

The directory defaults to `dist/packages`.
"""

import glob
import os
import subprocess
import sys
import tempfile

import yaml


def fail(message):
    print(f"Error: {message}", file=sys.stderr)
    sys.exit(1)


def control_field(deb, field):
    return subprocess.check_output(["dpkg-deb", "-f", deb, field], text=True).strip()


def dependency_names(depends):
    names = set()
    for clause in depends.split(","):
        for alternative in clause.split("|"):
            fields = alternative.strip().split()
            if fields:
                names.add(fields[0])
    return names


def packaged_manifest(deb):
    with tempfile.TemporaryDirectory() as stage:
        subprocess.run(
            ["dpkg-deb", "-x", deb, stage],
            check=True,
            stdout=subprocess.DEVNULL,
        )
        paths = {
            os.path.realpath(path)
            for path in glob.glob(
                os.path.join(stage, "usr/lib/m3tal/plugins", "*", "plugin.yaml")
            )
        }
        if not paths:
            return None
        if len(paths) > 1:
            fail(f"{deb} contains {len(paths)} plugin manifests")
        with open(next(iter(paths)), encoding="utf-8") as f:
            return yaml.safe_load(f) or {}


def main():
    directory = sys.argv[1] if len(sys.argv) > 1 else "dist/packages"
    debs = sorted(glob.glob(os.path.join(directory, "*.deb")))
    if not debs:
        fail(f"no .deb files found in {directory}")

    failed = False
    for deb in debs:
        manifest = packaged_manifest(deb)
        if manifest is None:
            print(f"{os.path.basename(deb)}: not a plugin package; skipped.")
            continue

        requirements = (manifest.get("spec") or {}).get("requirements") or {}
        packages = requirements.get("debian_packages") or []
        if not isinstance(packages, list):
            print(
                f"Error: {deb}: spec.requirements.debian_packages must be a list",
                file=sys.stderr,
            )
            failed = True
            continue

        expected = []
        for package in packages:
            name = str(package).strip()
            if name not in expected:
                expected.append(name)

        label = control_field(deb, "Package")
        depends = control_field(deb, "Depends")
        missing = [name for name in expected if name not in dependency_names(depends)]
        print(f"{label}: Depends: {depends or '(none)'}")
        if missing:
            print(
                f"Error: {label} does not depend on: {', '.join(missing)}",
                file=sys.stderr,
            )
            failed = True
        elif not expected:
            print(f"{label}: no debian_packages declared.")
        else:
            print(f"{label}: all declared packages are present.")

    if failed:
        sys.exit(1)


if __name__ == "__main__":
    main()
