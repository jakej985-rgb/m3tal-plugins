package main

import "time"

const (
	ProtocolNVMe           = "nvme"
	ProtocolSATA           = "sata"
	ProtocolSASOutOfScope  = "sas_scsi_out_of_scope"
	ProtocolUnknown        = "unknown"
	AvailabilityOK         = "ok"
	AvailabilityUnsupported = "unsupported"
	AvailabilityUnavailable = "unavailable"
	AvailabilityPermDenied = "permission_denied"
	AvailabilityError      = "error"
)

// MeasuredValue preserves raw numeric values, units, provenance, and distinct availability states
// so a valid zero measurement is never confused with missing or permission-denied telemetry.
type MeasuredValue struct {
	Value        *float64 `json:"value,omitempty"`
	Raw          string   `json:"raw,omitempty"`
	Unit         string   `json:"unit,omitempty"`
	Source       string   `json:"source,omitempty"`
	ObservedAt   string   `json:"observed_at,omitempty"`
	Availability string   `json:"availability"`
	Error        string   `json:"error,omitempty"`
}

func newNumberValue(v float64, unit, source string, at time.Time) MeasuredValue {
	val := v
	return MeasuredValue{
		Value:        &val,
		Unit:         unit,
		Source:       source,
		ObservedAt:   at.UTC().Format(time.RFC3339),
		Availability: AvailabilityOK,
	}
}

func unavailableValue(avail, unit, source, errMsg string, at time.Time) MeasuredValue {
	return MeasuredValue{
		Unit:         unit,
		Source:       source,
		ObservedAt:   at.UTC().Format(time.RFC3339),
		Availability: avail,
		Error:        errMsg,
	}
}

// DiscoveredDrive holds stable hardware identity and Linux sysfs path metadata for a storage device.
type DiscoveredDrive struct {
	Identity          string `json:"identity"`
	IdentityBasis     string `json:"identity_basis"`
	IdentityAmbiguous bool   `json:"identity_ambiguous,omitempty"`
	Protocol          string `json:"protocol"`
	OutOfScope        bool   `json:"out_of_scope,omitempty"`
	OutOfScopeReason  string `json:"out_of_scope_reason,omitempty"`
	DevicePath        string `json:"device_path"`
	KernelName        string `json:"kernel_name"`
	ControllerPCI     string `json:"controller_pci,omitempty"`
	Vendor            string `json:"vendor,omitempty"`
	Model             string `json:"model,omitempty"`
	Serial            string `json:"serial,omitempty"`
	WWN               string `json:"wwn,omitempty"`
	EUI64             string `json:"eui64,omitempty"`
	NGUID             string `json:"nguid,omitempty"`
	Firmware          string `json:"firmware,omitempty"`
	CapacityBytes     uint64 `json:"capacity_bytes,omitempty"`
	FirstSeen         string `json:"first_seen"`
	LastSeen          string `json:"last_seen"`
}

// NVMeHealth captures NVMe SMART / Health Information log fields.
type NVMeHealth struct {
	Healthy                    *bool         `json:"healthy,omitempty"`
	CriticalWarning            MeasuredValue `json:"critical_warning"`
	TemperatureC               MeasuredValue `json:"temperature_celsius"`
	AvailableSparePct          MeasuredValue `json:"available_spare_pct"`
	AvailableSpareThresholdPct MeasuredValue `json:"available_spare_threshold_pct"`
	PercentageUsed             MeasuredValue `json:"percentage_used"`
	DataUnitsRead              MeasuredValue `json:"data_units_read"`
	DataUnitsWritten           MeasuredValue `json:"data_units_written"`
	PowerOnHours               MeasuredValue `json:"power_on_hours"`
	UnsafeShutdowns            MeasuredValue `json:"unsafe_shutdowns"`
	MediaErrors                MeasuredValue `json:"media_errors"`
	ErrorLogEntries            MeasuredValue `json:"error_log_entries"`
}

// ATAAttribute represents a single device-reported ATA SMART attribute row.
type ATAAttribute struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Value      int    `json:"value"`
	Worst      int    `json:"worst"`
	Threshold  int    `json:"threshold"`
	RawValue   int64  `json:"raw_value"`
	RawString  string `json:"raw_string,omitempty"`
	WhenFailed string `json:"when_failed,omitempty"`
}

// ATAHealth captures SATA/ATA SMART health status and key endurance/error counters.
type ATAHealth struct {
	SmartPassed          *bool          `json:"smart_passed,omitempty"`
	PassThroughMode      string         `json:"passthrough_mode,omitempty"`
	TemperatureC         MeasuredValue  `json:"temperature_celsius"`
	PowerOnHours         MeasuredValue  `json:"power_on_hours"`
	PowerCycleCount      MeasuredValue  `json:"power_cycle_count"`
	ReallocatedSectors   MeasuredValue  `json:"reallocated_sectors"`
	PendingSectors       MeasuredValue  `json:"pending_sectors"`
	UncorrectableSectors MeasuredValue  `json:"uncorrectable_sectors"`
	InterfaceCRCErrors   MeasuredValue  `json:"interface_crc_errors"`
	Attributes           []ATAAttribute `json:"attributes,omitempty"`
}

// DriveHistoryPoint records bounded temperature and wear history per stable drive identity.
type DriveHistoryPoint struct {
	Timestamp      string   `json:"timestamp"`
	TemperatureC   *float64 `json:"temperature_celsius,omitempty"`
	PercentageUsed *float64 `json:"percentage_used,omitempty"`
}

// DriveSnapshot combines discovery metadata, protocol-specific health, and availability.
type DriveSnapshot struct {
	Drive        DiscoveredDrive     `json:"drive"`
	NVMe         *NVMeHealth         `json:"nvme,omitempty"`
	ATA          *ATAHealth          `json:"ata,omitempty"`
	Availability string              `json:"availability"`
	Status       string              `json:"status"`
	StatusReason string              `json:"status_reason,omitempty"`
	CollectedAt  string              `json:"collected_at"`
	History      []DriveHistoryPoint `json:"history,omitempty"`
}

// ToolAvailability reports whether smartctl and nvme CLIs are present on the host.
type ToolAvailability struct {
	SmartctlAvailable bool   `json:"smartctl_available"`
	SmartctlPath      string `json:"smartctl_path,omitempty"`
	NVMeAvailable     bool   `json:"nvme_available"`
	NVMePath          string `json:"nvme_path,omitempty"`
}

// CollectionSummary provides aggregate counts and metrics across monitored drives.
type CollectionSummary struct {
	MonitoredDrives      int      `json:"monitored_drives"`
	NVMeCount            int      `json:"nvme_count"`
	SATACount            int      `json:"sata_count"`
	OutOfScopeCount      int      `json:"out_of_scope_count"`
	HealthyCount         int      `json:"healthy_count"`
	WarningCount         int      `json:"warning_count"`
	CriticalCount        int      `json:"critical_count"`
	PermissionDenied     int      `json:"permission_denied_count"`
	UnavailableCount     int      `json:"unavailable_count"`
	MaxTempCelsius       *float64 `json:"max_temp_celsius,omitempty"`
	AvgNVMeWearUsedPct   *float64 `json:"avg_nvme_wear_used_pct,omitempty"`
	OverallHealthSummary string   `json:"overall_health_summary"`
}

// CollectionSnapshot is the complete telemetry payload returned by Smart Disk.
type CollectionSnapshot struct {
	CollectedAt       string           `json:"collected_at"`
	DurationMS        int64            `json:"duration_ms"`
	ToolStatus        ToolAvailability `json:"tool_status"`
	Summary           CollectionSummary `json:"summary"`
	NVMeDrives        []DriveSnapshot  `json:"nvme_drives"`
	SATADrives        []DriveSnapshot  `json:"sata_drives"`
	OutOfScopeDevices []DriveSnapshot  `json:"out_of_scope_devices"`
	Errors            []string         `json:"errors,omitempty"`
}
