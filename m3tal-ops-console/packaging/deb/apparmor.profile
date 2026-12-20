#include <tunables/global>

profile m3tal-ops-console /usr/lib/m3tal/plugins/m3tal-ops-console/bin/m3tal-ops-console flags=(attach_disconnected) {
  #include <abstractions/base>
  #include <abstractions/nameservice>

  # Runs unprivileged under systemd NoNewPrivileges=yes and empty CapabilityBoundingSet;
  # bwrap uses unprivileged user namespaces via its own profile transition (rPx).
  /usr/lib/m3tal/plugins/m3tal-ops-console/** r,
  /usr/lib/m3tal/plugins/m3tal-ops-console/bin/m3tal-ops-console rix,
  /etc/m3tal/plugins/m3tal-ops-console/** r,
  /var/lib/m3tal-ops-console/** rwk,
  /tmp/** rwk,
  /dev/ptmx rw,
  /dev/pts/* rw,

  /usr/bin/bwrap rPx,
  /usr/bin/systemd-run rix,

  deny /etc/shadow r,
  deny /etc/gshadow r,
  deny /root/** rw,
}
