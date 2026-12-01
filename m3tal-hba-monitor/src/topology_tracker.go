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

func (t *topologyTracker) observe(topology *TopologyEvidence, now time.Time) {
	if topology == nil || !topology.Complete {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	t.pass++
	seen := map[string]bool{}
	for index := range topology.PHYs {
		phy := &topology.PHYs[index]
		key := "phy:" + phy.ControllerPCI + ":" + phy.Name
		signature := phyTopologySignature(*phy)
		label := phyTopologyLabel(*phy)
		t.observeOne(topology, key, "phy_changed", signature, label, now, func() {
			phy.Changed = true
			phy.PreviousLinkState = t.previousLabel(key)
			phy.ChangedAt = now.UTC().Format(time.RFC3339)
		})
		seen[key] = true
	}
	for index := range topology.Ports {
		port := &topology.Ports[index]
		key := "port:" + port.ControllerPCI + ":" + port.Name
		signature := portTopologySignature(*port)
		label := portTopologyLabel(*port)
		t.observeOne(topology, key, "port_changed", signature, label, now, func() {
			port.Changed = true
			port.PreviousState = t.previousLabel(key)
			port.ChangedAt = now.UTC().Format(time.RFC3339)
		})
		seen[key] = true
	}
	for index := range topology.Devices {
		device := &topology.Devices[index]
		key := "device:" + device.ControllerPCI + ":" + device.Name
		t.observeOne(topology, key, "device_changed", deviceTopologySignature(*device), deviceTopologyLabel(*device), now, func() {
			device.Changed = true
			device.ChangedAt = now.UTC().Format(time.RFC3339)
		})
		seen[key] = true
	}
	for index := range topology.Expanders {
		expander := &topology.Expanders[index]
		key := "expander:" + expander.ControllerPCI + ":" + expander.Name
		t.observeOne(topology, key, "expander_changed", expanderTopologySignature(*expander), expanderTopologyLabel(*expander), now, func() {
			expander.Changed = true
			expander.ChangedAt = now.UTC().Format(time.RFC3339)
		})
		seen[key] = true
	}
	for index := range topology.Enclosures {
		enclosure := &topology.Enclosures[index]
		key := "enclosure:" + enclosure.ControllerPCI + ":" + enclosure.Name
		t.observeOne(topology, key, "enclosure_changed", enclosureTopologySignature(*enclosure), enclosureTopologyLabel(*enclosure), now, func() {
			enclosure.Changed = true
			enclosure.ChangedAt = now.UTC().Format(time.RFC3339)
		})
		seen[key] = true
	}

	for key, entry := range t.entries {
		if seen[key] || entry.lastSeen == t.pass {
			continue
		}
		if entry.lastSeen == t.pass-1 {
			kind := "topology_removed"
			switch {
			case strings.HasPrefix(key, "phy:"):
				kind = "phy_removed"
			case strings.HasPrefix(key, "port:"):
				kind = "port_removed"
			case strings.HasPrefix(key, "device:"):
				kind = "device_removed"
			case strings.HasPrefix(key, "expander:"):
				kind = "expander_removed"
			case strings.HasPrefix(key, "enclosure:"):
				kind = "enclosure_removed"
			}
			topology.Changes = append(topology.Changes, TopologyChange{
				Kind:       kind,
				SubjectKey: key,
				Previous:   entry.label,
				ChangedAt:  now.UTC().Format(time.RFC3339),
				Detail:     "topology entry was present in the previous complete pass",
			})
			delete(t.entries, key)
			continue
		}
		// A source can remain incomplete for several passes. Do not keep
		// unbounded stale entries after the first missed complete pass.
		if entry.lastSeen+2 < t.pass {
			delete(t.entries, key)
		}
	}
}

func (t *topologyTracker) observeOne(
	topology *TopologyEvidence,
	key, changeKind, signature, label string,
	now time.Time,
	markChanged func(),
) {
	entry := t.entries[key]
	if entry == nil {
		// The first complete pass is the baseline. A later complete pass that
		// first sees an entry is a real hot-add: report it as a change with its
		// new-record timestamp, not as a silent baseline update.
		if t.pass > 1 {
			markChanged()
			topology.Changes = append(topology.Changes, TopologyChange{
				Kind:       changeKind,
				SubjectKey: key,
				ChangedAt:  now.UTC().Format(time.RFC3339),
				Detail:     "topology entry appeared after the baseline",
			})
		}
		t.entries[key] = &topologyTracked{lastSeen: t.pass, signature: signature, label: label}
		return
	}
	if entry.signature != signature {
		markChanged()
		topology.Changes = append(topology.Changes, TopologyChange{
			Kind:       changeKind,
			SubjectKey: key,
			Previous:   entry.label,
			ChangedAt:  now.UTC().Format(time.RFC3339),
		})
	}
	entry.lastSeen = t.pass
	entry.signature = signature
	entry.label = label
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
