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
	Name               string `json:"name"`
	ControllerPCI      string `json:"pci_address,omitempty"`
	HostName           string `json:"host,omitempty"`
	HostID             int    `json:"host_id"`
	Kind               string `json:"kind"`
	Target             string `json:"expander_target,omitempty"`
	Index              int    `json:"index"`
	PortName           string `json:"port_name,omitempty"`
	EndpointName       string `json:"endpoint_name,omitempty"`
	EndpointSASAddress Field  `json:"endpoint_sas_address,omitempty"`
	SASAddress         Field  `json:"sas_address"`
	PHYIdentifier      Field  `json:"phy_identifier"`
	NegotiatedRate     Field  `json:"negotiated_linkrate"`
	Enable             Field  `json:"enable"`
	InvalidDWORD       Field  `json:"invalid_dword_count"`
	DisparityErrors    Field  `json:"running_disparity_error_count"`
	LossOfSync         Field  `json:"loss_of_dword_sync_count"`
	ResetProblems      Field  `json:"phy_reset_problem_count"`
	LinkFailures       Field  `json:"link_failure_count"`
	Changed            bool   `json:"changed,omitempty"`
	PreviousLinkState  string `json:"previous_link_state,omitempty"`
	ChangedAt          string `json:"changed_at,omitempty"`
}

// SASPortEvidence is one port found through the SAS transport class or through
// a PHY's port link. SAS exposes no local SAS address on this class; the
// endpoint address comes from the attached sas_device or expander.
type SASPortEvidence struct {
	Name               string   `json:"name"`
	HostName           string   `json:"host,omitempty"`
	ControllerPCI      string   `json:"pci_address,omitempty"`
	HostID             int      `json:"host_id"`
	Kind               string   `json:"kind,omitempty"`
	Target             string   `json:"expander_target,omitempty"`
	NumPHYs            Field    `json:"num_phys"`
	EndpointSASAddress Field    `json:"endpoint_sas_address"`
	EndpointAmbiguous  bool     `json:"endpoint_ambiguous,omitempty"`
	PHYNames           []string `json:"phy_names,omitempty"`
	EndpointName       string   `json:"endpoint_name,omitempty"`
	ParentPortName     string   `json:"parent_port_name,omitempty"`
	Changed            bool     `json:"changed,omitempty"`
	PreviousState      string   `json:"previous_state,omitempty"`
	ChangedAt          string   `json:"changed_at,omitempty"`
}

// SASDeviceEvidence is one end device reported by the SAS transport class. The
// normalized storage-device mapping is completed by drive discovery; this raw
// record supplies SAS identity and every observed SCSI path to topology.
type SASDeviceEvidence struct {
	Name                 string   `json:"name"`
	ControllerPCI        string   `json:"pci_address,omitempty"`
	SASAddress           Field    `json:"sas_address"`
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
	HostID        int      `json:"host_id"`
	Target        string   `json:"target,omitempty"`
	SASAddress    Field    `json:"sas_address"`
	PHYNames      []string `json:"phy_names,omitempty"`
	PortNames     []string `json:"port_names,omitempty"`
	ChangedAt     string   `json:"changed_at,omitempty"`
	Changed       bool     `json:"changed,omitempty"`
}

// EnclosureEvidence is best-effort enclosure metadata. Slot-to-drive mapping is
// completed by drive discovery; an enclosure without readable attributes still
// remains useful evidence instead of disappearing.
type EnclosureEvidence struct {
	Name          string `json:"name"`
	ControllerPCI string `json:"pci_address,omitempty"`
	SlotCount     Field  `json:"slot_count"`
	ChangedAt     string `json:"changed_at,omitempty"`
	// Changed is set by the process-local tracker when this record transitions.
	Changed bool `json:"changed,omitempty"`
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
		Name:            name,
		ControllerPCI:   p.controllerPCIForHost(hostName),
		HostName:        hostName,
		HostID:          ref.HostID,
		Kind:            ref.Kind,
		Target:          ref.Target,
		Index:           ref.Index,
		SASAddress:      normalizeSASAddress(readField(p.reader, base+"/sas_address", nil)),
		PHYIdentifier:   readIntegerField(p.reader, base+"/phy_identifier"),
		NegotiatedRate:  readField(p.reader, base+"/negotiated_linkrate", nil),
		Enable:          readField(p.reader, base+"/enable", nil),
		InvalidDWORD:    readIntegerField(p.reader, base+"/invalid_dword_count"),
		DisparityErrors: readIntegerField(p.reader, base+"/running_disparity_error_count"),
		LossOfSync:      readIntegerField(p.reader, base+"/loss_of_dword_sync_count"),
		ResetProblems:   readIntegerField(p.reader, base+"/phy_reset_problem_count"),
		LinkFailures:    readIntegerField(p.reader, base+"/link_failure_count"),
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
		p.note("sas_port/%s: %d endpoints found; attachment left ambiguous", name, len(endpointCandidates))
	} else if endpoint != "" {
		evidence.EndpointName = endpoint
		evidence.EndpointSASAddress = normalizeSASAddress(readField(p.reader, endpointBase+"/"+endpoint+"/sas_address", nil))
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
		Name:          name,
		ControllerPCI: p.controllerPCIForHost(hostName),
		SASAddress:    normalizeSASAddress(readField(p.reader, base+"/sas_address", nil)),
		SCSIAddresses: scsiAddressesOfSASDevice(p.reader, base),
	}
	evidence.SCSIAddressAmbiguous = len(evidence.SCSIAddresses) > 1
	if len(evidence.SCSIAddresses) > 0 {
		evidence.SCSIAddress = evidence.SCSIAddresses[0]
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
	hostName := sasHostName(parts[0])
	address := normalizeSASAddress(readField(p.reader, base+"/sas_address", nil))
	for index := range p.topology.Expanders {
		if p.topology.Expanders[index].Name != name {
			continue
		}
		// The dedicated sas_expander class and the sas_device fallback can
		// expose different attributes. Merge rather than discarding the first
		// record when a later source has the SAS address.
		existing := &p.topology.Expanders[index]
		if !existing.SASAddress.Available() && address.Available() {
			existing.SASAddress = address
		}
		if existing.ControllerPCI == "" {
			existing.ControllerPCI = p.controllerPCIForHost(hostName)
		}
		return true
	}
	evidence := SASExpanderEvidence{
		Name:          name,
		ControllerPCI: p.controllerPCIForHost(hostName),
		HostID:        parts[0],
		SASAddress:    address,
	}
	if len(parts) > 1 {
		evidence.Target = strconv.Itoa(parts[1])
	}
	p.topology.Expanders = append(p.topology.Expanders, evidence)
	return true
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
		SlotCount:     readIntegerField(p.reader, base+"/components"),
	}
	p.topology.Enclosures = append(p.topology.Enclosures, evidence)
	return true
}

// buildTopology joins PHYs, ports, end devices and expanders after all raw
// sources have been scanned. It deliberately tolerates missing pieces: a PHY
// with no port or endpoint is still a valid topology observation.
func (p *discoveryPass) buildTopology() {
	portIndex, devices, expanders := p.topologyIndexes()
	p.joinPHYPorts(portIndex)
	p.joinPortEndpoints(devices, expanders)
	p.joinExpanderParents(expanders)
	p.joinPHYEndpoints(portIndex)
	p.joinExpanderMembers()
	p.sortTopology()
}

func (p *discoveryPass) topologyIndexes() (
	map[string]int,
	map[string]SASDeviceEvidence,
	map[string]SASExpanderEvidence,
) {
	portIndex := make(map[string]int, len(p.topology.Ports))
	for index := range p.topology.Ports {
		portIndex[p.topology.Ports[index].Name] = index
	}
	deviceByName := make(map[string]SASDeviceEvidence, len(p.topology.Devices))
	for _, device := range p.topology.Devices {
		deviceByName[device.Name] = device
	}
	expanderByName := make(map[string]SASExpanderEvidence, len(p.topology.Expanders))
	for _, expander := range p.topology.Expanders {
		expanderByName[expander.Name] = expander
	}
	return portIndex, deviceByName, expanderByName
}

func (p *discoveryPass) joinPHYPorts(portIndex map[string]int) {
	for index := range p.topology.PHYs {
		if p.topologyExpired("PHY port join") {
			break
		}
		phy := &p.topology.PHYs[index]
		if phy.PortName == "" {
			continue
		}
		portIndex := p.ensureTopologyPort(portIndex, phy.PortName, *phy)
		port := &p.topology.Ports[portIndex]
		applyPHYPortKind(port, phy.Kind)
		port.PHYNames = appendUnique(port.PHYNames, phy.Name)
	}
}

func applyPHYPortKind(port *SASPortEvidence, phyKind string) {
	if port.Kind != "" && port.Kind != sasKindHost {
		return
	}
	if phyKind == sasKindExpander {
		port.Kind = sasKindExpander
	} else if port.Kind == "" {
		port.Kind = sasKindHost
	}
}

func (p *discoveryPass) ensureTopologyPort(
	portIndex map[string]int,
	name string,
	phy SASPHYEvidence,
) int {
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

func (p *discoveryPass) joinPortEndpoints(
	devices map[string]SASDeviceEvidence,
	expanders map[string]SASExpanderEvidence,
) {
	for index := range p.topology.Ports {
		if p.topologyExpired("port endpoint join") {
			break
		}
		port := &p.topology.Ports[index]
		applyPortEndpointAddress(port, devices, expanders)
		if port.Kind == "" {
			port.Kind = sasKindHost
		}
		sort.Strings(port.PHYNames)
	}
}

func applyPortEndpointAddress(
	port *SASPortEvidence,
	devices map[string]SASDeviceEvidence,
	expanders map[string]SASExpanderEvidence,
) {
	if port.EndpointName == "" || port.EndpointAmbiguous || port.EndpointSASAddress.Available() {
		return
	}
	if device, ok := devices[port.EndpointName]; ok {
		port.EndpointSASAddress = device.SASAddress
	}
	if expander, ok := expanders[port.EndpointName]; ok && !port.EndpointSASAddress.Available() {
		port.EndpointSASAddress = expander.SASAddress
	}
}

// joinExpanderParents derives an expander port's parent from the host port
// that reaches the expander. It never infers the relationship from names.
func (p *discoveryPass) joinExpanderParents(expanders map[string]SASExpanderEvidence) {
	for index := range p.topology.Ports {
		port := &p.topology.Ports[index]
		if port.Kind != sasKindExpander {
			continue
		}
		if p.topologyExpired("parent-port join") {
			return
		}
		parent, ok := p.findExpanderParent(port, expanders)
		if !ok {
			return
		}
		port.ParentPortName = parent
	}
}

// The boolean reports whether the scan completed; false means the deadline
// expired, while a true result with an empty parent means no host port matched.
func (p *discoveryPass) findExpanderParent(
	port *SASPortEvidence,
	expanders map[string]SASExpanderEvidence,
) (string, bool) {
	for upstreamIndex := range p.topology.Ports {
		if p.topologyExpired("parent-port join") {
			return "", false
		}
		upstream := &p.topology.Ports[upstreamIndex]
		if upstream.Kind != sasKindHost || upstream.EndpointName == "" {
			continue
		}
		expander, ok := expanders[upstream.EndpointName]
		if ok && expander.HostID == port.HostID && expander.Target == port.Target {
			return upstream.Name, true
		}
	}
	return "", true
}

func (p *discoveryPass) joinPHYEndpoints(portIndex map[string]int) {
	for index := range p.topology.PHYs {
		if p.topologyExpired("PHY endpoint join") {
			break
		}
		phy := &p.topology.PHYs[index]
		portIdx, ok := portIndex[phy.PortName]
		if !ok {
			continue
		}
		copyPortEndpointToPHY(phy, &p.topology.Ports[portIdx])
	}
}

func copyPortEndpointToPHY(phy *SASPHYEvidence, port *SASPortEvidence) {
	if port.EndpointName == "" || port.EndpointAmbiguous {
		return
	}
	phy.EndpointName = port.EndpointName
	phy.EndpointSASAddress = port.EndpointSASAddress
}

// joinExpanderMembers fills expander membership from raw PHY/port records. An
// expander without exposed links remains a partial record.
func (p *discoveryPass) joinExpanderMembers() {
	for index := range p.topology.Expanders {
		if p.topologyExpired("expander membership join") {
			break
		}
		p.fillExpanderMembers(&p.topology.Expanders[index])
		if p.topologyExpired("expander membership join") {
			break
		}
	}
}

func (p *discoveryPass) fillExpanderMembers(expander *SASExpanderEvidence) {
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
}

func (p *discoveryPass) sortTopology() {
	sort.Slice(p.topology.PHYs, func(i, j int) bool {
		return p.topology.PHYs[i].Name < p.topology.PHYs[j].Name
	})
	sort.Slice(p.topology.Ports, func(i, j int) bool {
		return p.topology.Ports[i].Name < p.topology.Ports[j].Name
	})
	sort.Slice(p.topology.Devices, func(i, j int) bool {
		return p.topology.Devices[i].Name < p.topology.Devices[j].Name
	})
	sort.Slice(p.topology.Expanders, func(i, j int) bool {
		return p.topology.Expanders[i].Name < p.topology.Expanders[j].Name
	})
	sort.Slice(p.topology.Enclosures, func(i, j int) bool {
		return p.topology.Enclosures[i].Name < p.topology.Enclosures[j].Name
	})
}

func (p *discoveryPass) topologyExpired(operation string) bool {
	if !time.Now().After(p.deadline) {
		return false
	}
	p.topologyTruncated = true
	p.note("topology: %s stopped at the discovery bound", operation)
	return true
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

func scsiAddressesOfSASDevice(reader sysfsReader, base string) []string {
	// The kernel exposes target children under the SAS device itself. Some
	// drivers and fixtures keep them below the device's rphy link instead, so
	// accept both locations without changing the identity rules. All valid
	// paths are retained; a consumer must not silently pick one of a multipath
	// device's addresses.
	addresses := []string{}
	for _, dir := range []string{base + "/device", base} {
		for _, target := range sortedSysfsNames(reader, dir) {
			if strings.HasPrefix(target, "target") {
				addresses = appendSCSIAddresses(reader, dir+"/"+target, addresses)
			}
		}
	}
	return addresses
}

func sortedSysfsNames(reader sysfsReader, dir string) []string {
	names, err := reader.ReadDirNames(dir)
	if err != nil {
		return nil
	}
	sort.Strings(names)
	return names
}

func appendSCSIAddresses(reader sysfsReader, targetDir string, addresses []string) []string {
	for _, child := range sortedSysfsNames(reader, targetDir) {
		if !validSCSIAddress(child) {
			continue
		}
		addresses = appendUnique(addresses, child)
	}
	// Preserve discovery order for stable, reviewable topology output.
	return addresses
}

func validSCSIAddress(value string) bool {
	parts := strings.Split(value, ":")
	valid := len(parts) == 4
	for _, part := range parts {
		valid = valid && validSCSIPart(part)
	}
	return valid
}

func validSCSIPart(part string) bool {
	_, err := strconv.Atoi(part)
	return part != "" && err == nil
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
		if !topologySourceName(source.Name) {
			continue
		}
		if !topologySourceReadable(source.State) {
			return false
		}
	}
	// Every relevant source is readable or absent, so removals are meaningful.
	return true
}

// topologySourceReadable accepts only states that prove the source was read or
// is genuinely absent. Unknown future states must not authorize removals.
func topologySourceReadable(state string) bool {
	return state == stateOK || state == stateMissing
}

func topologySourceName(name string) bool {
	switch name {
	case "sas_phy", "sas_port", "sas_device", "sas_expander", "enclosure":
		return true
	default:
		return false
	}
}
