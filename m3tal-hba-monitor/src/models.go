package main

// Model contract versions. ModelVersion versions this plugin's normalized
// observation payload; IdentityContractVersion names the Core-owned device
// identity contract the payload is keyed by. Core owns the identity contract,
// so this plugin only emits observations in its shape and never redefines it.
// Additive fields may be appended without breaking consumers; a breaking change
// bumps the version and existing fields are never repurposed.
const (
	ModelVersion            = "hba-monitor.observations/v1"
	IdentityContractVersion = "m3tal.device-identity/v1"
)

// Availability is the normalized read/observation state. It keeps a valid zero
// distinct from every kind of missing evidence: only AvailabilityOK makes a
// value usable, and an unavailable Measurement never carries a zero in Value.
type Availability string

const (
	AvailabilityOK               Availability = "ok"
	AvailabilityUnknown          Availability = "unknown"
	AvailabilityUnavailable      Availability = "unavailable"
	AvailabilityUnsupported      Availability = "unsupported"
	AvailabilityPermissionDenied Availability = "permission_denied"
	AvailabilityMalformed        Availability = "malformed"
	AvailabilityTruncated        Availability = "truncated"
	AvailabilityError            Availability = "error"
)

// HealthStatus grades one health domain. There is deliberately no aggregate
// status across domains: controller, PCIe, PHY, device, SAS/SCSI, ATA SMART,
// NVMe and collector health are independent observations.
type HealthStatus string

const (
	HealthOK          HealthStatus = "ok"
	HealthDegraded    HealthStatus = "degraded"
	HealthUnknown     HealthStatus = "unknown"
	HealthUnavailable HealthStatus = "unavailable"
	HealthUnsupported HealthStatus = "unsupported"
)

// HealthDomain names the evidence domain a finding, alert or snapshot entry
// belongs to. Domains are never summed into one number.
type HealthDomain string

const (
	DomainCollector  HealthDomain = "collector"
	DomainController HealthDomain = "controller"
	DomainPCIe       HealthDomain = "pcie"
	DomainSASPHY     HealthDomain = "sas_phy"
	DomainDevice     HealthDomain = "device"
	DomainSASSCSI    HealthDomain = "sas_scsi"
	DomainATASMART   HealthDomain = "ata_smart"
	DomainNVMe       HealthDomain = "nvme"
)

// Measurement is one normalized observation. Numeric evidence uses Value and
// Unit; textual evidence uses Text. Source, ObservedAt, Availability and Error
// always travel with the value so a consumer never has to guess where a number
// came from or whether it is a real zero. A valid zero is a non-nil Value of 0
// with AvailabilityOK; unavailable evidence leaves Value nil.
type Measurement struct {
	Value        *float64     `json:"value,omitempty"`
	Text         string       `json:"text,omitempty"`
	Unit         string       `json:"unit,omitempty"`
	Source       string       `json:"source"`
	ObservedAt   string       `json:"observed_at"`
	Availability Availability `json:"availability"`
	Error        string       `json:"error,omitempty"`
}

// Available reports whether the measurement is usable evidence.
func (m Measurement) Available() bool {
	return m.Availability == AvailabilityOK
}

// newNumber builds a usable numeric measurement. Zero is a real value here, not
// a stand-in for "not read".
func newNumber(value float64, unit, source string, observedAt string) Measurement {
	number := value
	return Measurement{
		Value:        &number,
		Unit:         unit,
		Source:       source,
		ObservedAt:   observedAt,
		Availability: AvailabilityOK,
	}
}

// newText builds a usable textual measurement.
func newText(value, source, observedAt string) Measurement {
	return Measurement{
		Text:         value,
		Source:       source,
		ObservedAt:   observedAt,
		Availability: AvailabilityOK,
	}
}

// unavailableMeasurement builds an observation that was expected but could not
// be used. It never substitutes zero for the missing value.
func unavailableMeasurement(availability Availability, source, observedAt, detail string) Measurement {
	return Measurement{
		Source:       source,
		ObservedAt:   observedAt,
		Availability: availability,
		Error:        detail,
	}
}

// measurementFromField maps a sysfs Field onto the normalized model. The raw
// read states stay distinct: missing is unavailable, permission denial is not
// unsupported, and only an ok field becomes usable evidence.
func measurementFromField(field Field, source, observedAt string) Measurement {
	availability := availabilityForState(field.State)
	if availability == AvailabilityOK {
		return newText(field.Value, source, observedAt)
	}
	return unavailableMeasurement(availability, source, observedAt, "")
}

// availabilityForState maps one sysfs read state onto the normalized contract.
func availabilityForState(state string) Availability {
	switch state {
	case stateOK:
		return AvailabilityOK
	case stateMissing:
		return AvailabilityUnavailable
	case statePermissionDenied:
		return AvailabilityPermissionDenied
	case stateMalformed:
		return AvailabilityMalformed
	case stateUnsupported:
		return AvailabilityUnsupported
	case stateTruncated:
		return AvailabilityTruncated
	case stateError:
		return AvailabilityError
	default:
		return AvailabilityUnknown
	}
}

// TransientRef is a Linux path or kernel-assigned name that helps an operator
// find a device right now. It is never an identity: kernel names, SCSI
// addresses, PCI addresses and sysfs paths move across boots and hotplug.
type TransientRef struct {
	Kind       string `json:"kind"`
	Value      string `json:"value"`
	ObservedAt string `json:"observed_at,omitempty"`
}

// DeviceIdentity is the shared correlation contract. StableID is empty when the
// evidence is not stable; Transient then carries the operator-facing paths.
// Correlatable is false for unresolved and ambiguous identities so consumers
// cannot merge records that only happen to share a path.
type DeviceIdentity struct {
	StableID     string         `json:"stable_id,omitempty"`
	Basis        IdentityBasis  `json:"basis"`
	Status       IdentityStatus `json:"status"`
	Correlatable bool           `json:"correlatable"`
	Detail       string         `json:"detail,omitempty"`
	Transient    []TransientRef `json:"transient,omitempty"`
}

// Controller is the normalized controller observation. Raw PCI evidence and
// transient host names stay in Identity.Transient and the discovery snapshot;
// this model carries the stable evidence needed to identify and correlate the
// controller without coupling to that structure.
type Controller struct {
	Key        string         `json:"key"`
	Identity   DeviceIdentity `json:"identity"`
	Family     string         `json:"family"`
	Model      string         `json:"model"`
	Supported  bool           `json:"supported"`
	Driver     Measurement    `json:"driver"`
	Firmware   Measurement    `json:"firmware"`
	SASAddress Measurement    `json:"sas_address"`
}

// LinkSpec keeps capability and negotiated PCIe speed/width as independent
// measurements. A negotiated value below capability is an observation, not a
// fault.
type LinkSpec struct {
	Speed      Measurement `json:"speed"`
	Width      Measurement `json:"width"`
	Generation string      `json:"generation,omitempty"`
}

// AERClassState is one AER class. Total is the kernel's authoritative
// TOTAL_ERR_* counter; Delta is a per-pass change and is unavailable whenever no
// numeric delta is meaningful.
type AERClassState struct {
	Total      Measurement `json:"total"`
	Delta      Measurement `json:"delta"`
	DeltaState string      `json:"delta_state"`
	Trend      string      `json:"trend"`
	PreviousAt string      `json:"previous_at,omitempty"`
}

// AERState keeps correctable, fatal and nonfatal classes separate and exposes
// their uncorrectable aggregate as its own field.
type AERState struct {
	Correctable   AERClassState `json:"correctable"`
	Fatal         AERClassState `json:"fatal"`
	NonFatal      AERClassState `json:"nonfatal"`
	Uncorrectable AERClassState `json:"uncorrectable"`
}

// PCIeLinkState is one controller's normalized PCIe link and AER observation.
type PCIeLinkState struct {
	ControllerKey string                  `json:"controller_key"`
	Capability    LinkSpec                `json:"capability"`
	Negotiated    LinkSpec                `json:"negotiated"`
	State         string                  `json:"state"`
	Detail        string                  `json:"detail,omitempty"`
	Baseline      bool                    `json:"baseline,omitempty"`
	Changed       bool                    `json:"changed"`
	Previous      string                  `json:"previous,omitempty"`
	ChangedAt     string                  `json:"changed_at,omitempty"`
	AER           AERState                `json:"aer"`
	CounterTrends map[string]CounterTrend `json:"counter_trends,omitempty"`
}

// SASPort is a normalized SAS port. A port is a logical set of one or more
// PHYs; an expander port has Kind "expander" and references its physical
// expander through its identity. SASAddress is the single attached endpoint
// address when exactly one endpoint is exposed. EndpointAmbiguous means no
// endpoint was chosen.
type SASPort struct {
	Key               string         `json:"key"`
	Identity          DeviceIdentity `json:"identity"`
	ControllerKey     string         `json:"controller_key"`
	Kind              string         `json:"kind,omitempty"`
	ParentPortKey     string         `json:"parent_port_key,omitempty"`
	EndpointAmbiguous bool           `json:"endpoint_ambiguous,omitempty"`
	SASAddress        Measurement    `json:"sas_address"`
	NumPHYs           Measurement    `json:"num_phys"`
	State             string         `json:"state"`
	PHYKeys           []string       `json:"phy_keys"`
	DeviceKeys        []string       `json:"device_keys"`
	Changed           bool           `json:"changed,omitempty"`
	PreviousState     string         `json:"previous_state,omitempty"`
	ChangedAt         string         `json:"changed_at,omitempty"`
	ObservedAt        string         `json:"observed_at"`
	Availability      Availability   `json:"availability"`
}

// SASPhy is one normalized SAS PHY. Identity and Key use the local PHY SAS
// address when it is available; a PHY without one stays visible with a
// plugin-local key. Counters are raw observations: missing optional counters
// are unsupported, never zero.
type SASPhy struct {
	Key                string                  `json:"key"`
	Identity           DeviceIdentity          `json:"identity"`
	ControllerKey      string                  `json:"controller_key"`
	Kind               string                  `json:"kind,omitempty"`
	PortKey            string                  `json:"port_key,omitempty"`
	Index              Measurement             `json:"index"`
	PHYIdentifier      Measurement             `json:"phy_identifier"`
	SASAddress         Measurement             `json:"sas_address"`
	AttachedSASAddress Measurement             `json:"attached_sas_address"`
	NegotiatedRate     Measurement             `json:"negotiated_rate"`
	InvalidDWORDs      Measurement             `json:"invalid_dwords"`
	DisparityErrors    Measurement             `json:"disparity_errors"`
	LossOfSync         Measurement             `json:"loss_of_sync"`
	ResetProblems      Measurement             `json:"reset_problems"`
	LinkFailures       Measurement             `json:"link_failures"`
	LinkState          string                  `json:"link_state"`
	Changed            bool                    `json:"changed,omitempty"`
	PreviousLinkState  string                  `json:"previous_link_state,omitempty"`
	ChangedAt          string                  `json:"changed_at,omitempty"`
	Transient          []TransientRef          `json:"transient,omitempty"`
	ObservedAt         string                  `json:"observed_at"`
	Availability       Availability            `json:"availability"`
	CounterTrends      map[string]CounterTrend `json:"counter_trends,omitempty"`
}

// SASEnclosure is best-effort enclosure evidence. Enclosure slot-to-device
// mapping is completed with drive discovery; an enclosure without readable
// slot or SAS evidence is still retained as an unavailable record.
type SASEnclosure struct {
	Key           string         `json:"key"`
	Identity      DeviceIdentity `json:"identity"`
	ControllerKey string         `json:"controller_key"`
	SASAddress    Measurement    `json:"sas_address"`
	Slots         Measurement    `json:"slots"`
	State         string         `json:"state"`
	Changed       bool           `json:"changed,omitempty"`
	ChangedAt     string         `json:"changed_at,omitempty"`
	ObservedAt    string         `json:"observed_at"`
	Availability  Availability   `json:"availability"`
}

// SASSCSIHealth carries the health evidence reported through the SAS/SCSI
// command set. It is kept separate from ATA SMART and NVMe health.
type SASSCSIHealth struct {
	Availability  Availability            `json:"availability"`
	Status        HealthStatus            `json:"status"`
	Source        string                  `json:"source"`
	ObservedAt    string                  `json:"observed_at"`
	Reason        string                  `json:"reason,omitempty"`
	Failure       string                  `json:"failure,omitempty"`
	Temperature   Measurement             `json:"temperature"`
	MediaErrors   Measurement             `json:"media_errors"`
	GrownDefects  Measurement             `json:"grown_defects"`
	CounterTrends map[string]CounterTrend `json:"counter_trends,omitempty"`
}

// ATASMARTHealth carries ATA SMART attributes. The smart-disk plugin owns this telemetry;
// the model exists here so a device observation can carry it without coupling
// the plugins.
type ATASMARTHealth struct {
	Availability       Availability `json:"availability"`
	Status             HealthStatus `json:"status"`
	Source             string       `json:"source"`
	ObservedAt         string       `json:"observed_at"`
	Reason             string       `json:"reason,omitempty"`
	Temperature        Measurement  `json:"temperature"`
	ReallocatedSectors Measurement  `json:"reallocated_sectors"`
	PendingSectors     Measurement  `json:"pending_sectors"`
}

// NVMeHealth carries NVMe SMART/health log values, owned by smart-disk.
type NVMeHealth struct {
	Availability   Availability `json:"availability"`
	Status         HealthStatus `json:"status"`
	Source         string       `json:"source"`
	ObservedAt     string       `json:"observed_at"`
	Reason         string       `json:"reason,omitempty"`
	Temperature    Measurement  `json:"temperature"`
	PercentageUsed Measurement  `json:"percentage_used"`
	MediaErrors    Measurement  `json:"media_errors"`
}

// DriveHealth keeps each protocol's health separate. There is no merged drive
// verdict: a device may have SAS/SCSI evidence while ATA SMART and NVMe are
// absent, and a missing protocol is never treated as a healthy one.
type DriveHealth struct {
	SASSCSI  SASSCSIHealth  `json:"sas_scsi"`
	ATASMART ATASMARTHealth `json:"ata_smart"`
	NVMe     NVMeHealth     `json:"nvme"`
}

// HealthOwnership names the plugin that owns each protocol health domain for a
// drive. It keeps the SAS/SCSI and ATA SMART/NVMe split explicit without adding
// a runtime dependency between the plugins.
type HealthOwnership struct {
	SASSCSI  string `json:"sas_scsi"`
	ATASMART string `json:"ata_smart"`
	NVMe     string `json:"nvme"`
}

// StorageDevice is one block device reached through a monitored controller.
// Attachment, protocol and controller/port links are evidence-based: a device
// on a motherboard SATA, NVMe, USB or virtio path never appears here. LinuxPath
// and SCSIAddress are transient references; Identity is the stable one.
type StorageDevice struct {
	Key           string         `json:"key"`
	Identity      DeviceIdentity `json:"identity"`
	ControllerKey string         `json:"controller_key,omitempty"`
	PortKeys      []string       `json:"port_keys,omitempty"`
	DriveEvidence
	LinuxPath         string          `json:"linux_path,omitempty"`
	SCSIAddress       string          `json:"scsi_address,omitempty"`
	Vendor            Measurement     `json:"vendor"`
	Model             Measurement     `json:"model"`
	Serial            Measurement     `json:"serial"`
	WWN               Measurement     `json:"wwn"`
	SASAddress        Measurement     `json:"sas_address"`
	Capacity          Measurement     `json:"capacity"`
	Firmware          Measurement     `json:"firmware"`
	FirstSeen         string          `json:"first_seen,omitempty"`
	LastSeen          string          `json:"last_seen,omitempty"`
	PathChanged       bool            `json:"path_changed,omitempty"`
	PreviousLinuxPath string          `json:"previous_linux_path,omitempty"`
	Rediscovered      bool            `json:"rediscovered,omitempty"`
	HealthOwnership   HealthOwnership `json:"health_ownership"`
	Health            DriveHealth     `json:"health"`
}

// ControllerEvent is one normalized controller/fabric event. Collection arrives
// in the event task; the model preserves source timestamp, severity, type and
// the evidence that ties it to hardware.
type ControllerEvent struct {
	ID            string       `json:"id"`
	DedupeKey     string       `json:"dedupe_key"`
	ControllerKey string       `json:"controller_key,omitempty"`
	DeviceKey     string       `json:"device_key,omitempty"`
	Type          string       `json:"type"`
	Severity      string       `json:"severity"`
	Source        string       `json:"source"`
	Message       string       `json:"message"`
	ObservedAt    string       `json:"observed_at"`
	Evidence      []string     `json:"evidence,omitempty"`
	Availability  Availability `json:"availability"`
}

// DiagnosticFinding is one diagnostic conclusion with the domain and evidence
// it came from. Findings never become a cross-domain health score.
type DiagnosticFinding struct {
	ID                string       `json:"id"`
	Domain            HealthDomain `json:"domain"`
	Code              string       `json:"code"`
	Severity          string       `json:"severity"`
	SubjectKey        string       `json:"subject_key,omitempty"`
	Message           string       `json:"message"`
	Evidence          []string     `json:"evidence,omitempty"`
	Confidence        string       `json:"confidence,omitempty"`
	Alternatives      []string     `json:"alternatives,omitempty"`
	RecommendedChecks []string     `json:"recommended_checks,omitempty"`
	WindowStart       string       `json:"window_start,omitempty"`
	WindowEnd         string       `json:"window_end,omitempty"`
	RuleVersion       string       `json:"rule_version,omitempty"`
	ObservedAt        string       `json:"observed_at"`
	Availability      Availability `json:"availability"`
}

// Alert is one active or historical alert. Alerts are model data, not UI rows;
// the dashboard decides how to render them.
type Alert struct {
	ID          string       `json:"id"`
	DedupeKey   string       `json:"dedupe_key,omitempty"`
	Domain      HealthDomain `json:"domain"`
	SubjectKey  string       `json:"subject_key,omitempty"`
	Code        string       `json:"code"`
	Severity    string       `json:"severity"`
	Message     string       `json:"message"`
	FirstSeen   string       `json:"first_seen"`
	LastSeen    string       `json:"last_seen"`
	Active      bool         `json:"active"`
	ResolvedAt  string       `json:"resolved_at,omitempty"`
	Occurrences int          `json:"occurrences,omitempty"`
	Evidence    []string     `json:"evidence,omitempty"`
	RuleVersion string       `json:"rule_version,omitempty"`
}

// DomainHealth is one domain's independent health observation.
type DomainHealth struct {
	Domain       HealthDomain `json:"domain"`
	Status       HealthStatus `json:"status"`
	Availability Availability `json:"availability"`
	Summary      string       `json:"summary"`
	ObservedAt   string       `json:"observed_at"`
}

// HealthSnapshot keeps every health domain separate. It intentionally has no
// aggregate status: a PCIe link problem must not be reported as drive failure,
// and a missing ATA SMART reading must not make controller health unknown.
type HealthSnapshot struct {
	Collector  DomainHealth `json:"collector"`
	Controller DomainHealth `json:"controller"`
	PCIe       DomainHealth `json:"pcie"`
	SASPHY     DomainHealth `json:"sas_phy"`
	Device     DomainHealth `json:"device"`
	SASSCSI    DomainHealth `json:"sas_scsi"`
	ATASMART   DomainHealth `json:"ata_smart"`
	NVMe       DomainHealth `json:"nvme"`
}

// ObservationSummary counts the records in one payload. It is a model summary,
// not a UI table and not a health rollup.
type ObservationSummary struct {
	Controllers    int `json:"controllers"`
	PCIeLinks      int `json:"pcie_links"`
	SASPorts       int `json:"sas_ports"`
	SASPHYs        int `json:"sas_phys"`
	Enclosures     int `json:"enclosures"`
	StorageDevices int `json:"storage_devices"`
	Events         int `json:"events"`
	Findings       int `json:"findings"`
	Alerts         int `json:"alerts"`
}

// ObservationSet is the versioned, UI-independent payload for one collection
// pass. Plugin identity and version are deliberately not duplicated here: the
// manifest owns the release version and m3tal.init keeps its own handshake
// value, so a copy here would go stale.
type ObservationSet struct {
	ModelVersion     string              `json:"model_version"`
	IdentityContract string              `json:"identity_contract"`
	ObservedAt       string              `json:"observed_at"`
	Controllers      []Controller        `json:"controllers"`
	PCIeLinks        []PCIeLinkState     `json:"pcie_links"`
	SASPorts         []SASPort           `json:"sas_ports"`
	SASPHYs          []SASPhy            `json:"sas_phys"`
	Enclosures       []SASEnclosure      `json:"enclosures"`
	StorageDevices   []StorageDevice     `json:"storage_devices"`
	Events           []ControllerEvent   `json:"events"`
	Findings         []DiagnosticFinding `json:"findings"`
	Alerts           []Alert             `json:"alerts"`
	AlertReport      AlertReport         `json:"alert_report"`
	Diagnostics      DiagnosticResult    `json:"diagnostics"`
	Health           HealthSnapshot      `json:"health"`
	Summary          ObservationSummary  `json:"summary"`
}
