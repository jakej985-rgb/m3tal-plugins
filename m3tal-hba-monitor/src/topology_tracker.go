package main

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// topologyTracker keeps only process-local comparison state. Raw records and
// counters are never overwritten by comparison annotations.
type topologyTracker struct {
	mu      sync.Mutex
	pass    uint64
	entries map[string]*topologyTracked
}

type topologyTracked struct {
	lastSeen  uint64
	signature string
	label     string
}

func newTopologyTracker() *topologyTracker {
	return &topologyTracker{entries: map[string]*topologyTracked{}}
}

type topologyRecord struct {
	key         string
	changeKind  string
	signature   string
	label       string
	markChanged func()
}

func (t *topologyTracker) observe(topology *TopologyEvidence, now time.Time) {
	if topology == nil || !topology.Complete {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	t.pass++
	seen := t.observeCurrent(topology, now)
	t.expireMissing(topology, seen, now)
}

func (t *topologyTracker) observeCurrent(topology *TopologyEvidence, now time.Time) map[string]bool {
	seen := map[string]bool{}
	for _, record := range t.currentRecords(topology, now) {
		t.observeOne(topology, record, now)
		seen[record.key] = true
	}
	return seen
}

func (t *topologyTracker) currentRecords(topology *TopologyEvidence, now time.Time) []topologyRecord {
	records := t.phyRecords(topology, now)
	records = append(records, t.portRecords(topology, now)...)
	records = append(records, t.deviceRecords(topology, now)...)
	records = append(records, t.expanderRecords(topology, now)...)
	records = append(records, t.enclosureRecords(topology, now)...)
	return records
}

func (t *topologyTracker) phyRecords(topology *TopologyEvidence, now time.Time) []topologyRecord {
	phys := make([]topologyRecord, 0, len(topology.PHYs))
	for index := range topology.PHYs {
		phy := &topology.PHYs[index]
		key := "phy:" + phy.ControllerPCI + ":" + phy.Name
		record := topologyRecord{
			key:        key,
			changeKind: "phy_changed",
			signature:  phyTopologySignature(*phy),
			label:      phyTopologyLabel(*phy),
		}
		record.markChanged = func() {
			phy.Changed = true
			phy.PreviousLinkState = t.previousLabel(key)
			phy.ChangedAt = now.UTC().Format(time.RFC3339)
		}
		phys = append(phys, record)
	}
	return phys
}

func (t *topologyTracker) portRecords(topology *TopologyEvidence, now time.Time) []topologyRecord {
	ports := make([]topologyRecord, 0, len(topology.Ports))
	for index := range topology.Ports {
		port := &topology.Ports[index]
		key := "port:" + port.ControllerPCI + ":" + port.Name
		record := topologyRecord{
			key:        key,
			changeKind: "port_changed",
			signature:  portTopologySignature(*port),
			label:      portTopologyLabel(*port),
		}
		record.markChanged = func() {
			port.Changed = true
			port.PreviousState = t.previousLabel(key)
			port.ChangedAt = now.UTC().Format(time.RFC3339)
		}
		ports = append(ports, record)
	}
	return ports
}

func (t *topologyTracker) deviceRecords(topology *TopologyEvidence, now time.Time) []topologyRecord {
	devices := make([]topologyRecord, 0, len(topology.Devices))
	for index := range topology.Devices {
		device := &topology.Devices[index]
		record := topologyRecord{
			key:        "device:" + device.ControllerPCI + ":" + device.Name,
			changeKind: "device_changed",
			signature:  deviceTopologySignature(*device),
			label:      deviceTopologyLabel(*device),
		}
		record.markChanged = func() {
			device.Changed = true
			device.ChangedAt = now.UTC().Format(time.RFC3339)
		}
		devices = append(devices, record)
	}
	return devices
}

func (t *topologyTracker) expanderRecords(topology *TopologyEvidence, now time.Time) []topologyRecord {
	expanders := make([]topologyRecord, 0, len(topology.Expanders))
	for index := range topology.Expanders {
		expander := &topology.Expanders[index]
		record := topologyRecord{
			key:        "expander:" + expander.ControllerPCI + ":" + expander.Name,
			changeKind: "expander_changed",
			signature:  expanderTopologySignature(*expander),
			label:      expanderTopologyLabel(*expander),
		}
		record.markChanged = func() {
			expander.Changed = true
			expander.ChangedAt = now.UTC().Format(time.RFC3339)
		}
		expanders = append(expanders, record)
	}
	return expanders
}

func (t *topologyTracker) enclosureRecords(topology *TopologyEvidence, now time.Time) []topologyRecord {
	enclosureList := make([]topologyRecord, 0, len(topology.Enclosures))
	for index := range topology.Enclosures {
		enclosure := &topology.Enclosures[index]
		record := topologyRecord{
			key:        "enclosure:" + enclosure.ControllerPCI + ":" + enclosure.Name,
			changeKind: "enclosure_changed",
			signature:  enclosureTopologySignature(*enclosure),
			label:      enclosureTopologyLabel(*enclosure),
		}
		record.markChanged = func() {
			enclosure.Changed = true
			enclosure.ChangedAt = now.UTC().Format(time.RFC3339)
		}
		enclosureList = append(enclosureList, record)
	}
	return enclosureList
}

func (t *topologyTracker) expireMissing(
	topology *TopologyEvidence,
	seen map[string]bool,
	now time.Time,
) {
	for key, entry := range t.entries {
		if seen[key] || entry.lastSeen == t.pass {
			continue
		}
		if entry.lastSeen == t.pass-1 {
			t.removeExpired(topology, key, entry, now)
			continue
		}
		// A source can remain incomplete for several passes. Do not keep
		// unbounded stale entries after the first missed complete pass.
		if entry.lastSeen+2 < t.pass {
			delete(t.entries, key)
		}
	}
}

func (t *topologyTracker) removeExpired(
	topology *TopologyEvidence,
	key string,
	entry *topologyTracked,
	now time.Time,
) {
	t.appendChange(
		topology,
		removalKind(key),
		key,
		entry.label,
		"topology entry was present in the previous complete pass",
		now,
	)
	delete(t.entries, key)
}

func removalKind(key string) string {
	switch {
	case strings.HasPrefix(key, "phy:"):
		return "phy_removed"
	case strings.HasPrefix(key, "port:"):
		return "port_removed"
	case strings.HasPrefix(key, "device:"):
		return "device_removed"
	case strings.HasPrefix(key, "expander:"):
		return "expander_removed"
	case strings.HasPrefix(key, "enclosure:"):
		return "enclosure_removed"
	default:
		return "topology_removed"
	}
}

func (t *topologyTracker) observeOne(
	topology *TopologyEvidence,
	record topologyRecord,
	now time.Time,
) {
	entry := t.entries[record.key]
	if entry == nil {
		// The first complete pass is the baseline. A later complete pass that
		// first sees an entry is a real hot-add: report it as a change with its
		// new-record timestamp, not as a silent baseline update.
		if t.pass > 1 {
			record.markChanged()
			t.appendChange(
				topology, record.changeKind, record.key, "",
				"topology entry appeared after the baseline", now,
			)
		}
		t.entries[record.key] = &topologyTracked{
			lastSeen: t.pass, signature: record.signature, label: record.label,
		}
		return
	}
	if entry.signature != record.signature {
		record.markChanged()
		t.appendChange(topology, record.changeKind, record.key, entry.label, "", now)
	}
	entry.lastSeen = t.pass
	entry.signature = record.signature
	entry.label = record.label
}

func (t *topologyTracker) appendChange(
	topology *TopologyEvidence,
	kind, key, previous, detail string,
	now time.Time,
) {
	topology.Changes = append(topology.Changes, TopologyChange{
		Kind:       kind,
		SubjectKey: key,
		Previous:   previous,
		ChangedAt:  now.UTC().Format(time.RFC3339),
		Detail:     detail,
	})
}

func (t *topologyTracker) previousLabel(key string) string {
	if entry := t.entries[key]; entry != nil {
		return entry.label
	}
	return ""
}

func phyTopologySignature(phy SASPHYEvidence) string {
	return strings.Join([]string{
		phy.PortName,
		phy.EndpointName,
		phy.SASAddress.State + ":" + phy.SASAddress.Value,
		phy.EndpointSASAddress.State + ":" + phy.EndpointSASAddress.Value,
		phy.NegotiatedRate.State + ":" + phy.NegotiatedRate.Value,
		phy.Enable.State + ":" + phy.Enable.Value,
	}, "|")
}

func phyTopologyLabel(phy SASPHYEvidence) string {
	port := phy.PortName
	if port == "" {
		port = "unassigned"
	}
	rate := phy.NegotiatedRate.Value
	if rate == "" {
		rate = "unavailable"
	}
	attached := phy.EndpointSASAddress.Value
	if attached == "" {
		attached = "none"
	}
	return fmt.Sprintf("port=%s rate=%s attached=%s", port, rate, attached)
}

func portTopologySignature(port SASPortEvidence) string {
	phys := append([]string{}, port.PHYNames...)
	sort.Strings(phys)
	return strings.Join([]string{
		port.ParentPortName,
		port.EndpointName,
		port.EndpointSASAddress.State + ":" + port.EndpointSASAddress.Value,
		port.NumPHYs.State + ":" + port.NumPHYs.Value,
		strings.Join(phys, ","),
	}, "|")
}

func portTopologyLabel(port SASPortEvidence) string {
	endpoint := port.EndpointName
	if endpoint == "" {
		endpoint = "unattached"
	}
	return fmt.Sprintf("endpoint=%s phys=%d", endpoint, len(port.PHYNames))
}

func deviceTopologySignature(device SASDeviceEvidence) string {
	return strings.Join([]string{
		device.SASAddress.State + ":" + device.SASAddress.Value,
		device.SCSIAddress,
		strings.Join(device.SCSIAddresses, ","),
	}, "|")
}

func deviceTopologyLabel(device SASDeviceEvidence) string {
	address := device.SASAddress.Value
	if address == "" {
		address = "unavailable"
	}
	scsi := device.SCSIAddress
	if scsi == "" {
		scsi = "unassigned"
	}
	return fmt.Sprintf("sas=%s scsi=%s", address, scsi)
}

func expanderTopologySignature(expander SASExpanderEvidence) string {
	phys := append([]string{}, expander.PHYNames...)
	ports := append([]string{}, expander.PortNames...)
	sort.Strings(phys)
	sort.Strings(ports)
	return strings.Join([]string{
		expander.SASAddress.State + ":" + expander.SASAddress.Value,
		strings.Join(phys, ","),
		strings.Join(ports, ","),
	}, "|")
}

func expanderTopologyLabel(expander SASExpanderEvidence) string {
	address := expander.SASAddress.Value
	if address == "" {
		address = "unavailable"
	}
	return fmt.Sprintf("sas=%s phys=%d ports=%d", address, len(expander.PHYNames), len(expander.PortNames))
}

func enclosureTopologySignature(enclosure EnclosureEvidence) string {
	return enclosure.SlotCount.State + ":" + enclosure.SlotCount.Value
}

func enclosureTopologyLabel(enclosure EnclosureEvidence) string {
	return fmt.Sprintf("enclosure=%s slots=%s", enclosure.Name, enclosure.SlotCount.Value)
}
