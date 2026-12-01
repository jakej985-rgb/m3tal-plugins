package main

import (
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

// SAS transport class locations. Like the other discovery paths, these are
// relative to the sysfs mount so the real tree and fixture snapshots behave the
// same way.
const (
	sasPortsDir      = "class/sas_port"
	sasDevicesDir    = "class/sas_device"
	sasExpandersDir  = "class/sas_expander"
	sasEnclosuresDir = "class/enclosure"

	sasKindHost     = "host"
	sasKindExpander = "expander"
	sasKindUnknown  = "unknown"

	sasLinkActive   = "active"
	sasLinkDisabled = "disabled"
	sasLinkUnknown  = "unknown"

	sasPortActive  = "active"
	sasPortEmpty   = "empty"
	sasPortUnknown = "unknown"
	sasPortPartial = "partial"
)

// SASPHYEvidence is the raw sysfs evidence for one PHY. It is intentionally
// broader than the normalized SASPhy model: attachments and counters stay
// separate so an unavailable value never becomes a zero.
type SASPHYEvidence struct {
	Name                     string `json:"name"`
	ControllerPCI            string `json:"pci_address,omitempty"`
	HostName                 string `json:"host,omitempty"`
	HostID                   int    `json:"host_id"`
	Kind                     string `json:"kind"`
	Target                   string `json:"expander_target,omitempty"`
	Index                    int    `json:"index"`
	PortName                 string `json:"port_name,omitempty"`
	EndpointName             string `json:"endpoint_name,omitempty"`
	EndpointSASAddress       Field  `json:"endpoint_sas_address,omitempty"`
	EndpointSASAddressSource string `json:"endpoint_sas_address_source,omitempty"`
	AttachedSASAddress       Field  `json:"attached_sas_address,omitempty"`
	SASAddress               Field  `json:"sas_address"`
	PHYIdentifier            Field  `json:"phy_identifier"`
	NegotiatedRate           Field  `json:"negotiated_linkrate"`
	MinimumRate              Field  `json:"minimum_linkrate"`
	MaximumRate              Field  `json:"maximum_linkrate"`
	Enable                   Field  `json:"enable"`
	DeviceType               Field  `json:"device_type"`
	InvalidDWORD             Field  `json:"invalid_dword_count"`
	DisparityErrors          Field  `json:"running_disparity_error_count"`
	LossOfSync               Field  `json:"loss_of_dword_sync_count"`
	ResetProblems            Field  `json:"phy_reset_problem_count"`
	LinkFailures             Field  `json:"link_failure_count"`
	Changed                  bool   `json:"changed,omitempty"`
	PreviousLinkState        string `json:"previous_link_state,omitempty"`
	ChangedAt                string `json:"changed_at,omitempty"`
}

// SASPortEvidence is one port found through the SAS transport class or through
// a PHY's port link. The port's SAS address is the remote endpoint address when
// that evidence exists; SAS does not expose a separate local port address.
type SASPortEvidence struct {
	Name                     string   `json:"name"`
	ControllerPCI            string   `json:"pci_address,omitempty"`
	HostName                 string   `json:"host,omitempty"`
	HostID                   int      `json:"host_id"`
	Kind                     string   `json:"kind,omitempty"`
	Target                   string   `json:"expander_target,omitempty"`
	NumPHYs                  Field    `json:"num_phys"`
	SASAddress               Field    `json:"sas_address"`
	EndpointSASAddress       Field    `json:"endpoint_sas_address"`
	EndpointSASAddressSource string   `json:"endpoint_sas_address_source,omitempty"`
	SASAddressSource         string   `json:"sas_address_source,omitempty"`
	EndpointAmbiguous        bool     `json:"endpoint_ambiguous,omitempty"`
	EndpointCandidates       []string `json:"endpoint_candidates,omitempty"`
	PHYNames                 []string `json:"phy_names,omitempty"`
	EndpointName             string   `json:"endpoint_name,omitempty"`
	EndpointSCSIAddress      string   `json:"endpoint_scsi_address,omitempty"`
	EndpointProtocols        Field    `json:"endpoint_protocols"`
	ParentPortName           string   `json:"parent_port_name,omitempty"`
	Changed                  bool     `json:"changed,omitempty"`
	PreviousState            string   `json:"previous_state,omitempty"`
	ChangedAt                string   `json:"changed_at,omitempty"`
}

// SASDeviceEvidence is one end device reported by the SAS transport class. The
// normalized storage-device mapping is completed by drive discovery; this raw
// record supplies SAS identity and protocol evidence to topology.
type SASDeviceEvidence struct {
	Name                 string   `json:"name"`
	ControllerPCI        string   `json:"pci_address,omitempty"`
	HostName             string   `json:"host,omitempty"`
	HostID               int      `json:"host_id"`
	Target               string   `json:"target,omitempty"`
	SASAddress           Field    `json:"sas_address"`
	DeviceType           Field    `json:"device_type"`
	TargetProtocols      Field    `json:"target_port_protocols"`
	SCSIAddress          string   `json:"scsi_address,omitempty"`
	SCSIAddresses        []string `json:"scsi_addresses,omitempty"`
	SCSIAddressAmbiguous bool     `json:"scsi_address_ambiguous,omitempty"`
	Changed              bool     `json:"changed,omitempty"`
	ChangedAt            string   `json:"changed_at,omitempty"`
}

// SASExpanderEvidence is one expander reported by the SAS transport class.
// Expander PHYs and ports are represented through the same normalized port and
// PHY records as host PHYs, with Kind set to expander.
type SASExpanderEvidence struct {
	Name          string   `json:"name"`
	ControllerPCI string   `json:"pci_address,omitempty"`
	HostName      string   `json:"host,omitempty"`
	HostID        int      `json:"host_id"`
	Target        string   `json:"target,omitempty"`
	SASAddress    Field    `json:"sas_address"`
	DeviceType    Field    `json:"device_type"`
	PHYNames      []string `json:"phy_names,omitempty"`
	PortNames     []string `json:"port_names,omitempty"`
	Changed       bool     `json:"changed,omitempty"`
	ChangedAt     string   `json:"changed_at,omitempty"`
}

// EnclosureEvidence is best-effort enclosure metadata. Slot-to-drive mapping is
// completed by drive discovery; an enclosure without readable attributes still
// remains useful evidence instead of disappearing.
type EnclosureEvidence struct {
	Name          string   `json:"name"`
	ControllerPCI string   `json:"pci_address,omitempty"`
	SASAddress    Field    `json:"sas_address"`
	LogicalID     Field    `json:"id"`
	SlotCount     Field    `json:"slot_count"`
	SlotNames     []string `json:"slot_names,omitempty"`
	Changed       bool     `json:"changed,omitempty"`
	ChangedAt     string   `json:"changed_at,omitempty"`
}

// TopologyChange records a topology transition observed by the process-local
// tracker. Raw records carry normal observations; changes explain what moved or
// disappeared between passes and timestamp it.
type TopologyChange struct {
	Kind       string `json:"kind"`
	SubjectKey string `json:"subject_key"`
	Previous   string `json:"previous,omitempty"`
	ChangedAt  string `json:"changed_at"`
	Detail     string `json:"detail,omitempty"`
}

// TopologyEvidence is one pass's raw SAS topology. Complete is false when a
// source was unreadable or truncated, so a temporary read failure cannot look
// like a set of removed PHYs.
type TopologyEvidence struct {
	PHYs       []SASPHYEvidence      `json:"phys"`
	Ports      []SASPortEvidence     `json:"ports"`
	Devices    []SASDeviceEvidence   `json:"sas_devices"`
	Expanders  []SASExpanderEvidence `json:"expanders"`
	Enclosures []EnclosureEvidence   `json:"enclosures"`
	Changes    []TopologyChange      `json:"changes,omitempty"`
	Complete   bool                  `json:"complete"`
}

func emptyTopologyEvidence() TopologyEvidence {
	return TopologyEvidence{
		PHYs:       []SASPHYEvidence{},
		Ports:      []SASPortEvidence{},
		Devices:    []SASDeviceEvidence{},
		Expanders:  []SASExpanderEvidence{},
		Enclosures: []EnclosureEvidence{},
	}
}

// sasPHYRef is the parsed position of a PHY name. Host PHYs are
// phy-<host>:<phy>; expander PHYs are phy-<host>:<target>:<phy>.
type sasPHYRef struct {
	HostID int
	Target string
	Index  int
	Kind   string
}

func parseSASPHYName(name string) (sasPHYRef, bool) {
	parts, ok := parseSASName(name, "phy-")
	if !ok || (len(parts) != 2 && len(parts) != 3) {
		return sasPHYRef{}, false
	}
	ref := sasPHYRef{HostID: parts[0], Index: parts[len(parts)-1], Kind: sasKindHost}
	if len(parts) == 3 {
		ref.Target = strconv.Itoa(parts[1])
		ref.Kind = sasKindExpander
	}
	return ref, true
}

func parseSASName(name, prefix string) ([]int, bool) {
	body, found := strings.CutPrefix(name, prefix)
	if !found || body == "" {
		return nil, false
	}
	raw := strings.Split(body, ":")
	parts := make([]int, 0, len(raw))
	for _, value := range raw {
		number, err := strconv.Atoi(value)
		if err != nil || number < 0 {
			return nil, false
		}
		parts = append(parts, number)
	}
	return parts, true
}

func sasHostName(id int) string {
	return "host" + strconv.Itoa(id)
}

func (p *discoveryPass) controllerPCIForHost(hostName string) string {
	return p.hostPCI[hostName]
}

// visitPHY records every host and expander PHY. Host PHYs still contribute to
// the adapter PHY count; expander PHYs contribute only topology.
func (p *discoveryPass) visitPHY(name string) bool {
	ref, ok := parseSASPHYName(name)
	if !ok {
		if strings.HasPrefix(name, "phy-") {
			p.note("sas_phy: skipping %q: unparseable PHY name", name)
		} else {
			p.note("sas_phy: skipping %q: not a PHY device", name)
		}
		return false
	}
	base := sasPhysDir + "/" + name
	hostName := sasHostName(ref.HostID)
	evidence := SASPHYEvidence{
		Name:               name,
		ControllerPCI:      p.controllerPCIForHost(hostName),
		HostName:           hostName,
		HostID:             ref.HostID,
		Kind:               ref.Kind,
		Target:             ref.Target,
		Index:              ref.Index,
		SASAddress:         normalizeSASAddress(readField(p.reader, base+"/sas_address", nil)),
		AttachedSASAddress: normalizeSASAddress(readField(p.reader, base+"/attached_sas_address", nil)),
		PHYIdentifier:      readIntegerField(p.reader, base+"/phy_identifier"),
		NegotiatedRate:     readField(p.reader, base+"/negotiated_linkrate", nil),
		MinimumRate:        readField(p.reader, base+"/minimum_linkrate", nil),
		MaximumRate:        readField(p.reader, base+"/maximum_linkrate", nil),
		Enable:             readField(p.reader, base+"/enable", nil),
		DeviceType:         readField(p.reader, base+"/device_type", nil),
		InvalidDWORD:       readIntegerField(p.reader, base+"/invalid_dword_count"),
		DisparityErrors:    readIntegerField(p.reader, base+"/running_disparity_error_count"),
		LossOfSync:         readIntegerField(p.reader, base+"/loss_of_dword_sync_count"),
		ResetProblems:      readIntegerField(p.reader, base+"/phy_reset_problem_count"),
		LinkFailures:       readIntegerField(p.reader, base+"/link_failure_count"),
	}
	if port, err := p.reader.Resolve(base + "/device/port"); err == nil {
		evidence.PortName = path.Base(port)
	} else if port, err := p.reader.Resolve(base + "/port"); err == nil {
		// Some kernel versions publish the port link directly on the PHY
		// device rather than below its legacy device link.
		evidence.PortName = path.Base(port)
	}
	p.topology.PHYs = append(p.topology.PHYs, evidence)
	if ref.Kind == sasKindHost {
		p.phys[ref.HostID]++
	}
	return true
}

func (p *discoveryPass) visitSASPort(name string) bool {
	parts, ok := parseSASName(name, "port-")
	if !ok {
		p.note("sas_port: skipping %q: not a port name", name)
		return false
	}
	hostName := sasHostName(parts[0])
	base := sasPortsDir + "/" + name
	evidence := SASPortEvidence{
		Name:          name,
		ControllerPCI: p.controllerPCIForHost(hostName),
		HostName:      hostName,
		HostID:        parts[0],
		NumPHYs:       readIntegerField(p.reader, base+"/num_phys"),
	}
	if len(parts) == 3 {
		evidence.Target = strconv.Itoa(parts[1])
		evidence.Kind = sasKindExpander
	}
	if direct := normalizeSASAddress(readField(p.reader, base+"/sas_address", nil)); direct.Available() {
		evidence.SASAddress = direct
		evidence.SASAddressSource = sysfsSourcePath(base + "/sas_address")
	}
	if names, err := p.reader.ReadDirNames(base); err == nil {
		for _, member := range names {
			if strings.HasPrefix(member, "phy-") {
				evidence.PHYNames = appendUnique(evidence.PHYNames, member)
			}
		}
	}
	endpointCandidates, err := endpointNames(p.reader, base)
	endpointBase := base
	if err != nil || len(endpointCandidates) == 0 {
		if fallback, fallbackErr := endpointNames(p.reader, base+"/device"); fallbackErr == nil {
			endpointCandidates = fallback
			endpointBase = base + "/device"
		}
	}
	endpoint := ""
	if len(endpointCandidates) == 1 {
		endpoint = endpointCandidates[0]
	}
	if len(endpointCandidates) > 1 {
		evidence.EndpointAmbiguous = true
		evidence.EndpointCandidates = endpointCandidates
		p.note("sas_port/%s: %d endpoints found; attachment left ambiguous", name, len(endpointCandidates))
	} else if endpoint != "" {
		evidence.EndpointName = endpoint
		if endpointAddress := normalizeSASAddress(readField(p.reader, endpointBase+"/"+endpoint+"/sas_address", nil)); endpointAddress.Available() {
			evidence.EndpointSASAddress = endpointAddress
			evidence.EndpointSASAddressSource = sysfsSourcePath(endpointBase + "/" + endpoint + "/sas_address")
			evidence.SASAddress = endpointAddress
			evidence.SASAddressSource = evidence.EndpointSASAddressSource
		}
		evidence.EndpointProtocols = readField(p.reader, endpointBase+"/"+endpoint+"/target_port_protocols", nil)
	}
	p.topology.Ports = append(p.topology.Ports, evidence)
	return true
}

func (p *discoveryPass) visitSASDevice(name string) bool {
	// A few kernel/driver combinations expose an expander through sas_device
	// rather than the dedicated sas_expander class. Accept that layout without
	// duplicating an expander already seen in the dedicated class.
	if strings.HasPrefix(name, "expander-") {
		return p.visitSASExpanderAt(name, sasDevicesDir+"/"+name)
	}
	parts, ok := parseSASName(name, "end_device-")
	if !ok {
		p.note("sas_device: skipping %q: not an end device or expander name", name)
		return false
	}
	hostName := sasHostName(parts[0])
	base := sasDevicesDir + "/" + name
	evidence := SASDeviceEvidence{
		Name:            name,
		ControllerPCI:   p.controllerPCIForHost(hostName),
		HostName:        hostName,
		HostID:          parts[0],
		SASAddress:      normalizeSASAddress(readField(p.reader, base+"/sas_address", nil)),
		DeviceType:      readField(p.reader, base+"/device_type", nil),
		TargetProtocols: readField(p.reader, base+"/target_port_protocols", nil),
		SCSIAddresses:   scsiAddressesOfSASDevice(p.reader, base),
	}
	evidence.SCSIAddressAmbiguous = len(evidence.SCSIAddresses) > 1
	if len(evidence.SCSIAddresses) > 0 {
		evidence.SCSIAddress = evidence.SCSIAddresses[0]
	}
	if len(parts) > 1 {
		evidence.Target = strconv.Itoa(parts[1])
	}
	p.topology.Devices = append(p.topology.Devices, evidence)
	return true
}

func (p *discoveryPass) visitSASExpander(name string) bool {
	return p.visitSASExpanderAt(name, sasExpandersDir+"/"+name)
}

func (p *discoveryPass) visitSASExpanderAt(name, base string) bool {
	parts, ok := parseSASName(name, "expander-")
	if !ok {
		p.note("sas_expander: skipping %q: not an expander name", name)
		return false
	}
	for _, existing := range p.topology.Expanders {
		if existing.Name == name {
			return true
		}
	}
	hostName := sasHostName(parts[0])
	evidence := SASExpanderEvidence{
		Name:          name,
		ControllerPCI: p.controllerPCIForHost(hostName),
		HostName:      hostName,
		HostID:        parts[0],
		SASAddress:    normalizeSASAddress(readField(p.reader, base+"/sas_address", nil)),
		DeviceType:    readField(p.reader, base+"/device_type", nil),
	}
	if len(parts) > 1 {
		evidence.Target = strconv.Itoa(parts[1])
	}
	p.topology.Expanders = append(p.topology.Expanders, evidence)
	return true
}

func (p *discoveryPass) appendEnclosureSlots(evidence *EnclosureEvidence, name string, slots []string) {
	for _, slot := range slots {
		if time.Now().After(p.deadline) || len(evidence.SlotNames) >= maxEntriesPerSource {
			p.topologyTruncated = true
			p.note("enclosure/%s: slot names stopped at the discovery bound", name)
			return
		}
		evidence.SlotNames = appendUnique(evidence.SlotNames, slot)
	}
}

func (p *discoveryPass) visitEnclosure(name string) bool {
	parts, ok := parseSASName(name, "")
	controllerPCI := ""
	if ok && len(parts) > 0 {
		controllerPCI = p.controllerPCIForHost(sasHostName(parts[0]))
	}
	base := sasEnclosuresDir + "/" + name
	evidence := EnclosureEvidence{
		Name:          name,
		ControllerPCI: controllerPCI,
		SASAddress:    normalizeSASAddress(readField(p.reader, base+"/sas_address", nil)),
		LogicalID:     readField(p.reader, base+"/id", nil),
	}
	// The kernel's enclosure class publishes a numeric `components` file;
	// older fixtures and some drivers expose a components directory instead.
	if count := readIntegerField(p.reader, base+"/components"); count.Available() {
		evidence.SlotCount = count
		// A fixture or alternate driver may retain the legacy components
		// directory alongside the numeric attribute; use its names too.
		if slots, err := p.reader.ReadDirNames(base + "/components"); err == nil {
			p.appendEnclosureSlots(&evidence, name, slots)
		}
	} else if slots, err := p.reader.ReadDirNames(base + "/components"); err == nil {
		evidence.SlotCount = Field{Value: strconv.Itoa(len(slots)), State: stateOK}
		p.appendEnclosureSlots(&evidence, name, slots)
	} else {
		evidence.SlotCount = Field{State: stateForError(err)}
	}
	// Components are child devices of the enclosure and carry names such as
	// "Slot 04". List them without depending on the count file so a count-only
	// enclosure still has useful slot evidence.
	if names, err := p.reader.ReadDirNames(base); err == nil {
		for _, slot := range names {
			if isEnclosureAttribute(slot) {
				continue
			}
			if time.Now().After(p.deadline) || len(evidence.SlotNames) >= maxEntriesPerSource {
				p.topologyTruncated = true
				p.note("enclosure/%s: slot detail stopped at the discovery bound", name)
				break
			}
			if _, err := p.reader.ReadDirNames(base + "/" + slot); err == nil {
				evidence.SlotNames = appendUnique(evidence.SlotNames, slot)
			}
		}
	}
	sort.Strings(evidence.SlotNames)
	p.topology.Enclosures = append(p.topology.Enclosures, evidence)
	return true
}

// buildTopology joins PHYs, ports, end devices and expanders after all raw
// sources have been scanned. It deliberately tolerates missing pieces: a PHY
// with no port or endpoint is still a valid topology observation.
func (p *discoveryPass) buildTopology() {
	portIndex := map[string]int{}
	deviceByName := map[string]SASDeviceEvidence{}
	expanderByName := map[string]SASExpanderEvidence{}
	for _, device := range p.topology.Devices {
		deviceByName[device.Name] = device
	}
	for _, expander := range p.topology.Expanders {
		expanderByName[expander.Name] = expander
	}
	for index := range p.topology.Ports {
		portIndex[p.topology.Ports[index].Name] = index
	}

	ensurePort := func(name string, phy SASPHYEvidence) int {
		if index, ok := portIndex[name]; ok {
			return index
		}
		p.topology.Ports = append(p.topology.Ports, SASPortEvidence{
			Name:          name,
			ControllerPCI: phy.ControllerPCI,
			HostName:      phy.HostName,
			HostID:        phy.HostID,
			Kind:          phy.Kind,
		})
		index := len(p.topology.Ports) - 1
		portIndex[name] = index
		return index
	}

	for index := range p.topology.PHYs {
		if time.Now().After(p.deadline) {
			p.topologyTruncated = true
			p.note("topology: PHY port join stopped at the discovery bound")
			break
		}
		phy := &p.topology.PHYs[index]
		if phy.PortName == "" {
			continue
		}
		portIdx := ensurePort(phy.PortName, *phy)
		port := &p.topology.Ports[portIdx]
		if port.Kind == "" || port.Kind == sasKindHost {
			if phy.Kind == sasKindExpander {
				port.Kind = sasKindExpander
			} else if port.Kind == "" {
				port.Kind = sasKindHost
			}
		}
		port.PHYNames = appendUnique(port.PHYNames, phy.Name)
	}

	for index := range p.topology.Ports {
		if time.Now().After(p.deadline) {
			p.topologyTruncated = true
			p.note("topology: port endpoint join stopped at the discovery bound")
			break
		}
		port := &p.topology.Ports[index]
		if port.EndpointName != "" && !port.EndpointAmbiguous {
			if device, ok := deviceByName[port.EndpointName]; ok {
				port.EndpointSCSIAddress = device.SCSIAddress
				if !port.EndpointSASAddress.Available() && device.SASAddress.Available() {
					port.EndpointSASAddress = device.SASAddress
					port.EndpointSASAddressSource = sysfsSourcePath(sasDevicesDir + "/" + port.EndpointName + "/sas_address")
				}
				if !port.SASAddress.Available() && device.SASAddress.Available() {
					port.SASAddress = device.SASAddress
					port.SASAddressSource = sysfsSourcePath(sasDevicesDir + "/" + port.EndpointName + "/sas_address")
				}
			}
			if expander, ok := expanderByName[port.EndpointName]; ok {
				if !port.EndpointSASAddress.Available() && expander.SASAddress.Available() {
					port.EndpointSASAddress = expander.SASAddress
					port.EndpointSASAddressSource = sysfsSourcePath(sasExpandersDir + "/" + port.EndpointName + "/sas_address")
				}
				if !port.SASAddress.Available() && expander.SASAddress.Available() {
					port.SASAddress = expander.SASAddress
					port.SASAddressSource = sysfsSourcePath(sasExpandersDir + "/" + port.EndpointName + "/sas_address")
				}
			}
		}
		if port.Kind == "" {
			port.Kind = sasKindHost
		}
		sort.Strings(port.PHYNames)
	}

	// An expander port's parent is the host port that reaches the expander.
	// This is derived from the endpoint link; it is never inferred from names.
	for index := range p.topology.Ports {
		port := &p.topology.Ports[index]
		if port.Kind != sasKindExpander {
			continue
		}
		for upstreamIndex := range p.topology.Ports {
			if time.Now().After(p.deadline) {
				p.topologyTruncated = true
				p.note("topology: parent-port join stopped at the discovery bound")
				break
			}
			upstream := &p.topology.Ports[upstreamIndex]
			if upstream.Kind != sasKindHost || upstream.EndpointName == "" {
				continue
			}
			expander, ok := expanderByName[upstream.EndpointName]
			if !ok || expander.HostID != port.HostID || expander.Target != port.Target {
				continue
			}
			port.ParentPortName = upstream.Name
			break
		}
	}

	for index := range p.topology.PHYs {
		if time.Now().After(p.deadline) {
			p.topologyTruncated = true
			p.note("topology: PHY endpoint join stopped at the discovery bound")
			break
		}
		phy := &p.topology.PHYs[index]
		if portIdx, ok := portIndex[phy.PortName]; ok {
			port := p.topology.Ports[portIdx]
			if port.EndpointName != "" && !port.EndpointAmbiguous {
				phy.EndpointName = port.EndpointName
				phy.EndpointSASAddress = port.EndpointSASAddress
				phy.EndpointSASAddressSource = port.EndpointSASAddressSource
			}
		}
	}

	// Fill expander membership from the raw PHY/port records. A normalized
	// expander is represented by its SAS address and its ports/PHYs; if the
	// class did not expose those links, the expander remains a partial record.
	for index := range p.topology.Expanders {
		if time.Now().After(p.deadline) {
			p.topologyTruncated = true
			p.note("topology: expander membership join stopped at the discovery bound")
			break
		}
		expander := &p.topology.Expanders[index]
		for _, phy := range p.topology.PHYs {
			if phy.Kind == sasKindExpander && phy.HostID == expander.HostID && phy.Target == expander.Target {
				expander.PHYNames = appendUnique(expander.PHYNames, phy.Name)
			}
		}
		for _, port := range p.topology.Ports {
			if port.Kind == sasKindExpander && port.HostID == expander.HostID && port.Target == expander.Target {
				expander.PortNames = appendUnique(expander.PortNames, port.Name)
			}
		}
		sort.Strings(expander.PHYNames)
		sort.Strings(expander.PortNames)
		if time.Now().After(p.deadline) {
			p.topologyTruncated = true
			p.note("topology: expander membership join stopped at the discovery bound")
			break
		}
	}

	// Enclosure controller association is evidence-based: only a matching SAS
	// address from an end device, expander or port is used.
	pciBySAS := map[string]string{}
	for _, device := range p.topology.Devices {
		if device.SASAddress.Available() && device.ControllerPCI != "" {
			pciBySAS[strings.ToLower(device.SASAddress.Value)] = device.ControllerPCI
		}
	}
	for _, expander := range p.topology.Expanders {
		if expander.SASAddress.Available() && expander.ControllerPCI != "" {
			pciBySAS[strings.ToLower(expander.SASAddress.Value)] = expander.ControllerPCI
		}
	}
	for _, port := range p.topology.Ports {
		if port.SASAddress.Available() && port.ControllerPCI != "" {
			pciBySAS[strings.ToLower(port.SASAddress.Value)] = port.ControllerPCI
		}
	}
	for index := range p.topology.Enclosures {
		enclosure := &p.topology.Enclosures[index]
		if enclosure.SASAddress.Available() {
			if pci := pciBySAS[strings.ToLower(enclosure.SASAddress.Value)]; pci != "" {
				enclosure.ControllerPCI = pci
			}
		}
	}

	sort.Slice(p.topology.PHYs, func(i, j int) bool { return p.topology.PHYs[i].Name < p.topology.PHYs[j].Name })
	sort.Slice(p.topology.Ports, func(i, j int) bool { return p.topology.Ports[i].Name < p.topology.Ports[j].Name })
	sort.Slice(p.topology.Devices, func(i, j int) bool { return p.topology.Devices[i].Name < p.topology.Devices[j].Name })
	sort.Slice(p.topology.Expanders, func(i, j int) bool { return p.topology.Expanders[i].Name < p.topology.Expanders[j].Name })
	sort.Slice(p.topology.Enclosures, func(i, j int) bool { return p.topology.Enclosures[i].Name < p.topology.Enclosures[j].Name })
}

// isEnclosureAttribute reports names that belong to the enclosure device
// itself rather than to one of its component slots.
func isEnclosureAttribute(name string) bool {
	switch name {
	case "components", "id", "power", "subsystem", "uevent", "device":
		return true
	default:
		return false
	}
}

func sysfsSourcePath(relative string) string {
	if strings.HasPrefix(relative, "/sys/") {
		return "sysfs:" + relative
	}
	return "sysfs:/sys/" + strings.TrimPrefix(relative, "/")
}

func appendUnique(values []string, value string) []string {
	if value == "" {
		return values
	}
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

// endpointNames lists the remote endpoints attached to one port. The caller
// treats more than one as ambiguous instead of silently choosing a path.
func endpointNames(reader sysfsReader, base string) ([]string, error) {
	names, err := reader.ReadDirNames(base)
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	endpoints := []string{}
	for _, name := range names {
		if strings.HasPrefix(name, "end_device-") || strings.HasPrefix(name, "expander-") {
			endpoints = append(endpoints, name)
		}
	}
	return endpoints, nil
}

func scsiAddressOfSASDevice(reader sysfsReader, base string) string {
	addresses := scsiAddressesOfSASDevice(reader, base)
	if len(addresses) == 0 {
		return ""
	}
	return addresses[0]
}

func scsiAddressesOfSASDevice(reader sysfsReader, base string) []string {
	// The kernel exposes target children under the SAS device itself. Some
	// drivers and fixtures keep them below the device's rphy link instead, so
	// accept both locations without changing the identity rules. All valid
	// paths are retained; a consumer must not silently pick one of a multipath
	// device's addresses.
	addresses := []string{}
	for _, dir := range []string{base + "/device", base} {
		entries, err := reader.ReadDirNames(dir)
		if err != nil {
			continue
		}
		sort.Strings(entries)
		for _, target := range entries {
			if !strings.HasPrefix(target, "target") {
				continue
			}
			children, err := reader.ReadDirNames(dir + "/" + target)
			if err != nil {
				continue
			}
			sort.Strings(children)
			for _, child := range children {
				parts := strings.Split(child, ":")
				if len(parts) != 4 {
					continue
				}
				valid := true
				for _, part := range parts {
					if part == "" {
						valid = false
						break
					}
					if _, err := strconv.Atoi(part); err != nil {
						valid = false
						break
					}
				}
				if valid {
					addresses = appendUnique(addresses, child)
				}
			}
		}
	}
	return addresses
}

// readIntegerField reads a decimal counter without accepting a malformed value
// as zero. Counters are cumulative and may legitimately start at zero.
func readIntegerField(reader sysfsReader, name string) Field {
	field := readField(reader, name, nil)
	if !field.Available() {
		return field
	}
	value, err := strconv.ParseUint(strings.TrimSpace(field.Value), 10, 64)
	if err != nil {
		return Field{State: stateMalformed}
	}
	return Field{Value: strconv.FormatUint(value, 10), State: stateOK}
}

// topologySourceUsable reports whether source reports are complete enough to
// compare topology with the previous pass. A missing class is a normal empty
// subsystem; a denied, errored or truncated source is not evidence of removal.
func topologySourceUsable(sources []SourceReport) bool {
	for _, source := range sources {
		switch source.Name {
		case "sas_phy", "sas_port", "sas_device", "sas_expander", "enclosure":
			switch source.State {
			case stateOK, stateMissing:
			case stateTruncated, statePermissionDenied, stateError, stateMalformed, stateUnsupported:
				return false
			default:
				return false
			}
		}
	}
	return true
}
