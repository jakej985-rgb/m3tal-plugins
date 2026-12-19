package main

import (
	"sort"
	"sync"
	"time"
)

// Drive lifecycle change kinds. They are raw per-pass observations; HBA-09 owns
// event correlation and HBA-10 owns durable history.
const (
	driveChangeAdded        = "drive_added"
	driveChangeRemoved      = "drive_removed"
	driveChangeRediscovered = "drive_rediscovered"
	driveChangePathChanged  = "drive_path_changed"
)

// maxTrackedDrives bounds the process-local drive lifecycle table. Absent entries
// are retained so a rediscovery stays recognizable, but a pathological churn must
// not grow memory without limit.
var maxTrackedDrives = 1024

// DriveChange records one drive lifecycle transition observed by the tracker.
// SubjectKey is the same stable identity used by the normalized model, so a
// finding and its drive record refer to the same subject.
type DriveChange struct {
	Kind              string `json:"kind"`
	SubjectKey        string `json:"subject_key"`
	PCIAddress        string `json:"pci_address,omitempty"`
	LinuxPath         string `json:"linux_path,omitempty"`
	PreviousLinuxPath string `json:"previous_linux_path,omitempty"`
	FirstSeen         string `json:"first_seen,omitempty"`
	LastSeen          string `json:"last_seen,omitempty"`
	ChangedAt         string `json:"changed_at"`
	Detail            string `json:"detail,omitempty"`
}

// driveTracker compares complete passes in process memory. It never writes to
// sysfs and never rewrites raw evidence; it only annotates first/last seen and
// path history on the records it is given.
type driveTracker struct {
	mu        sync.Mutex
	pass      uint64
	entries   map[string]*driveTracked
	ambiguous map[string]bool
	// aliases maps every stable identifier ever seen for an entry back to its
	// current primary key, so a WWID/SAS/serial appearing or disappearing does
	// not turn one drive into a removal plus an addition.
	aliases map[string][]string
}

type driveTracked struct {
	firstSeen  string
	lastSeen   string
	lastPass   uint64
	present    bool
	linuxPath  string
	pciAddress string
	aliases    []string
}

func newDriveTracker() *driveTracker {
	return &driveTracker{
		entries:   map[string]*driveTracked{},
		ambiguous: map[string]bool{},
		aliases:   map[string][]string{},
	}
}

// drivePassKeys computes each device's lifecycle key and counts duplicate
// keys. Devices that are not HBA drives keep an empty key.
func drivePassKeys(devices []BlockDevice) ([]string, map[string]int) {
	keys := make([]string, len(devices))
	counts := map[string]int{}
	for index := range devices {
		if !isHBADrive(devices[index]) {
			continue
		}
		key := driveHistoryKey(devices[index])
		keys[index] = key
		if key != "" {
			counts[key]++
		}
	}
	return keys, counts
}

// markAmbiguousAliasesSeen keeps present entries reachable through an ambiguous
// alias from looking removed when a drive's identity evidence changes into the
// duplicate key. Absent entries are left alone: an ambiguous duplicate is not
// enough evidence for a rediscovery.
func markAmbiguousAliasesSeen(entries map[string]*driveTracked, seen, ambiguousAliases map[string]bool, pass uint64) {
	for entryKey, entry := range entries {
		if !entry.present || seen[entryKey] {
			continue
		}
		for _, alias := range entry.aliases {
			if ambiguousAliases[alias] {
				seen[entryKey] = true
				entry.lastPass = pass
				break
			}
		}
	}
}

// observe compares one pass with the previous complete one and returns the
// lifecycle changes. A pass that could not read every drive source, or whose
// host attachment evidence is uncertain, never concludes that a drive
// disappeared.
func (t *driveTracker) observe(devices []BlockDevice, complete bool, now time.Time) []DriveChange {
	t.mu.Lock()
	defer t.mu.Unlock()

	observedAt := now.UTC().Format(time.RFC3339)
	keys, counts := drivePassKeys(devices)

	if !complete {
		for index := range devices {
			if keys[index] != "" {
				annotateDrive(&devices[index], t.entries[keys[index]], observedAt)
			}
		}
		return nil
	}

	t.pass++
	changes := []DriveChange{}
	seen := map[string]bool{}
	ambiguous := map[string]bool{}
	ambiguousAliases := map[string]bool{}
	for index := range devices {
		key := keys[index]
		if key == "" {
			continue
		}
		device := &devices[index]
		if counts[key] > 1 {
			// A duplicate stable identity is ambiguous evidence. Annotate any
			// known history but never merge the two drives' lifecycles. The key
			// still counts as seen, so an existing entry is not expired while
			// the drives are visibly present. Resolving by alias also keeps a
			// drive whose identity evidence changed into the duplicate key from
			// looking removed. A present entry advances its pass so a later
			// disappearance is still concluded instead of stalling.
			ambiguous[key] = true
			aliases := driveIdentityAliases(*device)
			entry, _ := t.resolveEntry(key, aliases)
			annotateDrive(device, entry, observedAt)
			if exact := t.entries[key]; exact != nil && exact.present {
				exact.lastPass = t.pass
			}
			for _, alias := range aliases {
				ambiguousAliases[alias] = true
			}
			seen[key] = true
			continue
		}
		aliases := driveIdentityAliases(*device)
		entry, entryKey := t.resolveEntry(key, aliases)
		if entryKey != key {
			delete(t.entries, entryKey)
			delete(t.ambiguous, entryKey)
			t.entries[key] = entry
		}
		if change, changed := t.observeDrive(device, key, entry, observedAt, t.ambiguous[key]); changed {
			changes = append(changes, change)
		}
		seen[key] = true
	}
	markAmbiguousAliasesSeen(t.entries, seen, ambiguousAliases, t.pass)
	t.ambiguous = ambiguous
	changes = append(changes, t.expireMissing(seen, observedAt)...)
	t.trim()
	t.rebuildAliases()
	sort.SliceStable(changes, func(i, j int) bool {
		if changes[i].SubjectKey != changes[j].SubjectKey {
			return changes[i].SubjectKey < changes[j].SubjectKey
		}
		return changes[i].Kind < changes[j].Kind
	})
	return changes
}

func (t *driveTracker) observeDrive(
	device *BlockDevice, key string, entry *driveTracked, observedAt string, wasAmbiguous bool,
) (DriveChange, bool) {
	if entry == nil {
		device.FirstSeen = observedAt
		device.LastSeen = observedAt
		t.entries[key] = &driveTracked{
			firstSeen:  observedAt,
			lastSeen:   observedAt,
			lastPass:   t.pass,
			present:    true,
			linuxPath:  device.KernelName,
			pciAddress: device.PCIAddress,
			aliases:    driveIdentityAliases(*device),
		}
		if t.pass > 1 && !wasAmbiguous {
			return newDriveChange(driveChangeAdded, key, *device, observedAt, "", "drive appeared after the baseline"), true
		}
		return DriveChange{}, false
	}

	device.FirstSeen = entry.firstSeen
	device.LastSeen = observedAt
	pathChanged := entry.linuxPath != "" && entry.linuxPath != device.KernelName
	rediscovered := !entry.present
	if pathChanged {
		device.PathChanged = true
		device.PreviousKernelName = entry.linuxPath
	}
	if rediscovered {
		device.Rediscovered = true
	}

	var change DriveChange
	changed := true
	switch {
	case rediscovered:
		detail := "drive reappeared after being absent"
		if pathChanged {
			detail += "; its Linux path changed while it was absent"
		}
		change = newDriveChange(
			driveChangeRediscovered, key, *device, observedAt, entry.linuxPath, detail,
		)
	case pathChanged:
		change = newDriveChange(
			driveChangePathChanged, key, *device, observedAt, entry.linuxPath,
			"drive kept its stable identity but moved to a new Linux path",
		)
	default:
		changed = false
	}

	entry.lastSeen = observedAt
	entry.lastPass = t.pass
	entry.present = true
	entry.linuxPath = device.KernelName
	entry.pciAddress = device.PCIAddress
	// Keep every identifier this tracked drive has ever evidenced. A later
	// identifier change then migrates history instead of losing the alias.
	entry.aliases = sortedUniqueStrings(append(entry.aliases, driveIdentityAliases(*device)...))
	return change, changed
}

// expireMissing reports drives that were present in the previous complete pass
// and are absent now. Entries stay behind for rediscovery.
func (t *driveTracker) expireMissing(seen map[string]bool, observedAt string) []DriveChange {
	keys := []string{}
	for key, entry := range t.entries {
		if seen[key] || !entry.present || entry.lastPass+1 != t.pass {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)

	changes := make([]DriveChange, 0, len(keys))
	for _, key := range keys {
		entry := t.entries[key]
		entry.present = false
		changes = append(changes, DriveChange{
			Kind:              driveChangeRemoved,
			SubjectKey:        key,
			PCIAddress:        entry.pciAddress,
			PreviousLinuxPath: linuxPathOf(entry.linuxPath),
			FirstSeen:         entry.firstSeen,
			LastSeen:          entry.lastSeen,
			ChangedAt:         observedAt,
			Detail:            "drive was present in the previous complete pass",
		})
	}
	return changes
}

// annotateDrive copies known history onto a record without creating or advancing
// lifecycle state. It is used for incomplete passes and for ambiguous duplicates.
func annotateDrive(device *BlockDevice, entry *driveTracked, observedAt string) {
	if entry == nil {
		device.FirstSeen = observedAt
		device.LastSeen = observedAt
		return
	}
	// An incomplete pass is still an observation: it advances the last-seen
	// evidence without advancing lastPass or concluding presence.
	entry.lastSeen = observedAt
	device.FirstSeen = entry.firstSeen
	device.LastSeen = observedAt
	if entry.linuxPath != "" && entry.linuxPath != device.KernelName {
		device.PathChanged = true
		device.PreviousKernelName = entry.linuxPath
	}
	device.Rediscovered = !entry.present
}

// trim bounds the lifecycle table by dropping the oldest absent entries first. A
// currently present drive is never dropped to make room.
func (t *driveTracker) trim() {
	if len(t.entries) <= maxTrackedDrives {
		return
	}
	absent := make([]string, 0, len(t.entries))
	for key, entry := range t.entries {
		if !entry.present {
			absent = append(absent, key)
		}
	}
	sort.Slice(absent, func(i, j int) bool {
		return t.entries[absent[i]].lastSeen < t.entries[absent[j]].lastSeen
	})
	for _, key := range absent {
		if len(t.entries) <= maxTrackedDrives {
			return
		}
		delete(t.entries, key)
	}
}

// resolveEntry finds an existing lifecycle by primary key first and then by any
// stable alias. A single unambiguous alias match migrates the history to the new
// primary key; multiple matches stay unresolved rather than merging drives.
func (t *driveTracker) resolveEntry(key string, aliases []string) (*driveTracked, string) {
	if entry := t.entries[key]; entry != nil {
		return entry, key
	}
	candidates := map[string]bool{}
	for _, alias := range aliases {
		for _, candidate := range t.aliases[alias] {
			if t.entries[candidate] != nil {
				candidates[candidate] = true
			}
		}
	}
	if len(candidates) != 1 {
		return nil, key
	}
	for candidate := range candidates {
		return t.entries[candidate], candidate
	}
	return nil, key
}

// rebuildAliases refreshes the alias index after lifecycle state changes. It is
// intentionally rebuilt rather than mutated in place, so a trimmed or migrated
// entry cannot leave a stale alias behind.
func (t *driveTracker) rebuildAliases() {
	t.aliases = map[string][]string{}
	for key, entry := range t.entries {
		for _, alias := range entry.aliases {
			t.aliases[alias] = append(t.aliases[alias], key)
		}
	}
}

// driveIdentityAliases lists only stable identifiers. Kernel names, Linux paths
// and SCSI addresses are deliberately excluded: matching a replacement drive by
// its transient local path would be worse than reporting a removal and add.
func driveIdentityAliases(device BlockDevice) []string {
	aliases := []string{}
	if device.WWID.Available() && device.WWID.Value != "" {
		aliases = append(aliases, deviceStableID("wwid", device.WWID.Value))
	}
	if device.SASAddress.Available() && device.SASAddress.Value != "" {
		aliases = append(aliases, deviceStableID("sas", device.SASAddress.Value))
	}
	if device.Serial.Available() && device.Serial.Value != "" {
		aliases = append(aliases, deviceStableID("serial", device.Serial.Value))
	}
	return sortedUniqueStrings(aliases)
}

// driveHistoryKey is the stable identity when one exists. Without one, only the
// transient SCSI path (or kernel name) can distinguish the record, and that key
// deliberately does not survive a renumbering.
func driveHistoryKey(device BlockDevice) string {
	identity := deviceIdentity(device, "")
	if identity.Correlatable && identity.StableID != "" {
		return identity.StableID
	}
	return localDriveKey(device)
}

// localDriveKey distinguishes records that have no stable identity. It is
// deliberately transient and is never used to correlate across renumbering.
func localDriveKey(device BlockDevice) string {
	if device.SCSIAddress != "" {
		return "hba:device:local:scsi:" + device.SCSIAddress
	}
	if device.KernelName != "" {
		return "hba:device:local:kernel:" + device.KernelName
	}
	return ""
}

func newDriveChange(
	kind, key string,
	device BlockDevice,
	observedAt, previousKernel, detail string,
) DriveChange {
	change := DriveChange{
		Kind:       kind,
		SubjectKey: key,
		PCIAddress: device.PCIAddress,
		LinuxPath:  linuxPathOf(device.KernelName),
		FirstSeen:  device.FirstSeen,
		LastSeen:   device.LastSeen,
		ChangedAt:  observedAt,
		Detail:     detail,
	}
	if previousKernel != "" {
		change.PreviousLinuxPath = linuxPathOf(previousKernel)
	}
	return change
}

// linuxPathOf is the operator-facing device path. It is evidence, never identity.
func linuxPathOf(kernelName string) string {
	if kernelName == "" {
		return ""
	}
	return "/dev/" + kernelName
}
