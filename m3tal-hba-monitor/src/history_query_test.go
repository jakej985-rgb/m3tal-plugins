package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func seedHistoryQueryStore(t *testing.T) (*historyStore, func()) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, historyFileName)
	store, err := openHistoryStore(path, 30)
	if err != nil {
		t.Fatalf("open history store: %v", err)
	}
	orig := hbaHistory
	hbaHistory = &historyManager{
		store:         store,
		path:          path,
		retentionDays: 30,
	}
	cleanup := func() {
		hbaHistory = orig
		store.Close()
	}
	return store, cleanup
}

func makeQueryTestRecord(ts, ctrlSAS, driveWWID, linuxPath string, speed float64, width float64, aerCorr *float64, mediaErr *float64, event ControllerEvent, finding DiagnosticFinding, alert Alert) historyRecord {
	found := DiscoveryResult{
		Timestamp:  ts,
		Status:     discoveryOK,
		DurationMS: 10,
		Sources:    []SourceReport{{Name: "pci", State: stateOK}},
		Adapters: []Adapter{{
			PCIAddress: "0000:03:00.0",
			Family:     familySAS2308,
			Model:      "9207-8i",
			Supported:  true,
			SASAddress: Field{Value: ctrlSAS, State: stateOK},
			Hosts:      []string{"host0"},
			PCIe: PCIeInfo{
				Link: PCIeLink{
					State:        "ok",
					CurrentSpeed: Field{Value: "8.0", State: stateOK},
					CurrentWidth: Field{Value: "8", State: stateOK},
				},
			},
		}},
	}
	ctrlKey := "controller:sas:" + strings.TrimPrefix(strings.ToLower(ctrlSAS), "0x")
	devKey := "device:wwid:" + strings.ToLower(driveWWID)
	sasHealth := SASSCSIHealth{
		Availability: AvailabilityOK,
		Status:       HealthOK,
		Source:       sasHealthSource,
		ObservedAt:   ts,
		Temperature:  unavailableMeasurement(AvailabilityUnavailable, sasHealthSource, ts, ""),
		MediaErrors:  unavailableMeasurement(AvailabilityUnavailable, sasHealthSource, ts, ""),
		GrownDefects: unavailableMeasurement(AvailabilityUnavailable, sasHealthSource, ts, ""),
	}
	if mediaErr != nil {
		sasHealth.MediaErrors = newNumber(*mediaErr, "count", sasHealthSource, ts)
	}
	aerCorrectable := unavailableMeasurement(AvailabilityUnavailable, "sysfs:pcie", ts, "")
	if aerCorr != nil {
		aerCorrectable = newNumber(*aerCorr, "count", "sysfs:pcie", ts)
	}
	obs := ObservationSet{
		ModelVersion:     ModelVersion,
		IdentityContract: IdentityContractVersion,
		ObservedAt:       ts,
		Controllers: []Controller{{
			Key:       ctrlKey,
			Family:    familySAS2308,
			Model:     "9207-8i",
			Supported: true,
		}},
		PCIeLinks: []PCIeLinkState{{
			ControllerKey: ctrlKey,
			Negotiated: LinkSpec{
				Speed: newNumber(speed, "GT/s", "sysfs:pcie", ts),
				Width: newNumber(width, "lanes", "sysfs:pcie", ts),
			},
			State: "ok",
			AER: AERState{
				Correctable:   AERClassState{Total: aerCorrectable},
				Uncorrectable: AERClassState{Total: unavailableMeasurement(AvailabilityUnavailable, "sysfs:pcie", ts, "")},
			},
		}},
		StorageDevices: []StorageDevice{{
			Key:           devKey,
			ControllerKey: ctrlKey,
			LinuxPath:     linuxPath,
			DriveEvidence: DriveEvidence{Attachment: driveAttachmentHBA, Protocol: driveProtocolSAS},
			Health:        DriveHealth{SASSCSI: sasHealth},
		}},
		Events:   []ControllerEvent{event},
		Findings: []DiagnosticFinding{finding},
		Alerts:   []Alert{alert},
		Health: HealthSnapshot{
			Collector:  DomainHealth{Domain: DomainCollector, Status: HealthOK, Availability: AvailabilityOK},
			Controller: DomainHealth{Domain: DomainController, Status: HealthUnknown, Availability: AvailabilityOK},
			PCIe:       DomainHealth{Domain: DomainPCIe, Status: HealthOK, Availability: AvailabilityOK},
			SASPHY:     DomainHealth{Domain: DomainSASPHY, Status: HealthUnknown, Availability: AvailabilityOK},
			Device:     DomainHealth{Domain: DomainDevice, Status: HealthUnknown, Availability: AvailabilityOK},
			SASSCSI:    DomainHealth{Domain: DomainSASSCSI, Status: HealthOK, Availability: AvailabilityOK},
			ATASMART:   DomainHealth{Domain: DomainATASMART, Status: HealthUnsupported, Availability: AvailabilityUnsupported},
			NVMe:       DomainHealth{Domain: DomainNVMe, Status: HealthUnsupported, Availability: AvailabilityUnsupported},
		},
	}
	return historyRecord{
		ObservedAt:    ts,
		Found:         found,
		Observations:  obs,
		Events:        []ControllerEvent{event},
		Findings:      []DiagnosticFinding{finding},
		Alerts:        []Alert{alert},
		EventSource:   EventSourceReport{Source: eventSourceJournal, State: stateOK, Events: 1},
		RetentionDays: 30,
	}
}

func TestHistoryQueryFiltersAndPagination(t *testing.T) {
	store, cleanup := seedHistoryQueryStore(t)
	defer cleanup()

	base := time.Now().UTC().Truncate(time.Second).Add(-2 * time.Hour)
	ts1 := base.Format(time.RFC3339)
	ts2 := base.Add(15 * time.Minute).Format(time.RFC3339)
	ts3 := base.Add(30 * time.Minute).Format(time.RFC3339)

	ctrlA := "0x56c92bf000048d31"
	ctrlAKey := "controller:sas:56c92bf000048d31"
	ctrlB := "0x56c92bf000099999"
	ctrlBKey := "controller:sas:56c92bf000099999"
	wwid := "5000c500a1b2c3d4"
	devKey := "device:wwid:" + wwid

	zero := 0.0
	two := 2.0
	five := 5.0

	store.Record(makeQueryTestRecord(ts1, ctrlA, wwid, "/dev/sdb", 8.0, 8, &zero, nil,
		ControllerEvent{
			ID: "ev-1", DedupeKey: "dk-1", ControllerKey: ctrlAKey, DeviceKey: devKey,
			Type: eventTypePHYTransition, Severity: eventSeverityWarning, Source: eventSourceJournal,
			Message: "phy-0:2 link reset", ObservedAt: ts1, Availability: AvailabilityOK,
			Evidence: []string{"phy_host=host0", "phy-0:2"},
		},
		DiagnosticFinding{
			ID: "fd-1", Domain: DomainSASPHY, Code: "phy_flap", Severity: "warning", SubjectKey: ctrlAKey,
			Confidence: "low", Message: "isolated PHY reset", ObservedAt: ts1, Availability: AvailabilityOK,
			Evidence: []string{"phy-0:2"}, Alternatives: []string{"cable"}, RecommendedChecks: []string{"reseat"},
			WindowStart: ts1, WindowEnd: ts1, RuleVersion: "v1",
		},
		Alert{
			ID: "al-1", DedupeKey: "adk-1", Domain: DomainSASPHY, SubjectKey: ctrlAKey, Code: "phy_flap",
			Severity: "warning", Message: "PHY reset warning", FirstSeen: ts1, LastSeen: ts1,
			Active: true, Occurrences: 1, Evidence: []string{"ev-1"}, RuleVersion: alertRuleVersion,
		},
	))
	// Drive renumbered from /dev/sdb to /dev/sdz; media error measured as real 0 (not null).
	store.Record(makeQueryTestRecord(ts2, ctrlA, wwid, "/dev/sdz", 5.0, 4, &two, &zero,
		ControllerEvent{
			ID: "ev-2", DedupeKey: "dk-2", ControllerKey: ctrlAKey, DeviceKey: devKey,
			Type: eventTypeSCSITimeout, Severity: eventSeverityHigh, Source: eventSourceJournal,
			Message: "scsi timeout on sdz", ObservedAt: ts2, Availability: AvailabilityOK,
			Evidence: []string{"kernel_name=sdz"},
		},
		DiagnosticFinding{
			ID: "fd-2", Domain: DomainDevice, Code: "media_vs_link", Severity: "high", SubjectKey: devKey,
			Confidence: "medium", Message: "timeout after renumber", ObservedAt: ts2, Availability: AvailabilityOK,
			Evidence: []string{"ev-2"}, Alternatives: []string{}, RecommendedChecks: []string{},
			WindowStart: ts1, WindowEnd: ts2, RuleVersion: "v1",
		},
		Alert{
			ID: "al-1", DedupeKey: "adk-1", Domain: DomainSASPHY, SubjectKey: ctrlAKey, Code: "phy_flap",
			Severity: "warning", Message: "PHY reset resolved", FirstSeen: ts1, LastSeen: ts2,
			Active: false, ResolvedAt: ts2, Occurrences: 2, Evidence: []string{"ev-1"}, RuleVersion: alertRuleVersion,
		},
	))
	// Controller replaced in same PCI slot 0000:03:00.0 with a new SAS address.
	store.Record(makeQueryTestRecord(ts3, ctrlB, wwid, "/dev/sdz", 8.0, 8, &five, &two,
		ControllerEvent{
			ID: "ev-3", DedupeKey: "dk-3", ControllerKey: ctrlBKey, DeviceKey: devKey,
			Type: eventTypeControllerReset, Severity: eventSeverityHigh, Source: eventSourceJournal,
			Message: "controller reset on replacement HBA", ObservedAt: ts3, Availability: AvailabilityOK,
			Evidence: []string{"phy_host=host1"},
		},
		DiagnosticFinding{
			ID: "fd-3", Domain: DomainController, Code: "ctrl_reset", Severity: "high", SubjectKey: ctrlBKey,
			Confidence: "medium", Message: "replacement reset", ObservedAt: ts3, Availability: AvailabilityOK,
			Evidence: []string{"ev-3"}, Alternatives: []string{}, RecommendedChecks: []string{},
			WindowStart: ts3, WindowEnd: ts3, RuleVersion: "v1",
		},
		Alert{
			ID: "al-2", DedupeKey: "adk-2", Domain: DomainController, SubjectKey: ctrlBKey, Code: "ctrl_reset",
			Severity: "high", Message: "replacement controller reset", FirstSeen: ts3, LastSeen: ts3,
			Active: true, Occurrences: 1, Evidence: []string{"ev-3"}, RuleVersion: alertRuleVersion,
		},
	))
	if !store.flush(5 * time.Second) {
		t.Fatal("timed out waiting for history writes")
	}

	// Events: PHY filter matches exact evidence only; non-UTC RFC3339 since works.
	evResp := handleHistoryQuery("list_events", map[string]interface{}{
		"phy":   "phy-0:2",
		"since": base.In(time.FixedZone("MST", -7*3600)).Format(time.RFC3339),
	})
	if !evResp.Success || !evResp.Available {
		t.Fatalf("list_events failed: %#v", evResp)
	}
	evItems := evResp.Items.([]HistoryEventItem)
	if len(evItems) != 1 || evItems[0].ID != "ev-1" {
		t.Fatalf("phy filter returned %#v, want [ev-1]", evItems)
	}

	// Events: pagination with limit=1 yields has_more=true.
	evPage := handleHistoryQuery("list_events", map[string]interface{}{"limit": float64(1), "offset": float64(0)})
	if !evPage.HasMore || len(evPage.Items.([]HistoryEventItem)) != 1 {
		t.Fatalf("pagination failed: %#v", evPage)
	}
	if evPage.Items.([]HistoryEventItem)[0].ID != "ev-3" {
		t.Fatalf("expected newest event ev-3 first, got %#v", evPage.Items)
	}

	// Findings: filter by domain and severity.
	fdResp := handleHistoryQuery("list_findings", map[string]interface{}{"domain": string(DomainDevice), "severity": "HIGH"})
	fdItems := fdResp.Items.([]HistoryFindingItem)
	if !fdResp.Success || len(fdItems) != 1 || fdItems[0].ID != "fd-2" {
		t.Fatalf("list_findings returned %#v, want [fd-2]", fdResp)
	}

	// Alerts: active filter separates active vs resolved.
	alResp := handleHistoryQuery("list_alerts", map[string]interface{}{"active": true})
	alItems := alResp.Items.([]HistoryAlertItem)
	if !alResp.Success || len(alItems) != 1 || alItems[0].ID != "al-2" {
		t.Fatalf("list_alerts(active=true) returned %#v, want [al-2]", alResp)
	}
	alResolved := handleHistoryQuery("list_alerts", map[string]interface{}{"active": false})
	alResItems := alResolved.Items.([]HistoryAlertItem)
	if len(alResItems) != 1 || alResItems[0].ID != "al-1" || alResItems[0].Occurrences != 2 {
		t.Fatalf("list_alerts(active=false) returned %#v, want resolved al-1 with 2 occurrences", alResolved)
	}

	// Drive history preserves stable identity across /dev/sdb -> /dev/sdz AND keeps nil distinct from 0.
	dhResp := handleHistoryQuery("list_drive_history", map[string]interface{}{"device_key": devKey})
	dhItems := dhResp.Items.([]HistoryDrivePassItem)
	if !dhResp.Success || len(dhItems) != 3 {
		t.Fatalf("list_drive_history returned %#v, want 3 rows", dhResp)
	}
	if dhItems[0].LinuxPath != "/dev/sdz" || dhItems[0].MediaErrors == nil || *dhItems[0].MediaErrors != 2 {
		t.Fatalf("newest drive row = %#v", dhItems[0])
	}
	if dhItems[1].LinuxPath != "/dev/sdz" || dhItems[1].MediaErrors == nil || *dhItems[1].MediaErrors != 0 {
		t.Fatalf("middle drive row should keep real 0 media error: %#v", dhItems[1])
	}
	if dhItems[2].LinuxPath != "/dev/sdb" || dhItems[2].MediaErrors != nil {
		t.Fatalf("oldest drive row should keep unavailable media error nil, not 0: %#v", dhItems[2])
	}

	// PCIe history keeps replacement controller separate even though PCI slot matched.
	phA := handleHistoryQuery("list_pcie_history", map[string]interface{}{"controller_key": ctrlAKey})
	phAItems := phA.Items.([]HistoryPCIePassItem)
	if len(phAItems) != 2 {
		t.Fatalf("controller A PCIe history = %#v, want 2 passes", phAItems)
	}
	phB := handleHistoryQuery("list_pcie_history", map[string]interface{}{"controller_key": ctrlBKey})
	phBItems := phB.Items.([]HistoryPCIePassItem)
	if len(phBItems) != 1 || phBItems[0].AERCorrectableTotal == nil || *phBItems[0].AERCorrectableTotal != 5 {
		t.Fatalf("controller B PCIe history = %#v, want 1 isolated pass", phBItems)
	}
	if phA.SchemaVersion != historySchemaVersion {
		t.Fatalf("schema_version = %d, want %d", phA.SchemaVersion, historySchemaVersion)
	}
}

func TestHistoryQueryValidationAndSQLSafety(t *testing.T) {
	store, cleanup := seedHistoryQueryStore(t)
	defer cleanup()

	badCases := []struct {
		name   string
		action string
		args   map[string]interface{}
	}{
		{"unknown filter key", "list_events", map[string]interface{}{"sql": "SELECT 1"}},
		{"injection in controller_key", "list_events", map[string]interface{}{"controller_key": "' OR '1'='1"}},
		{"bad timestamp", "list_findings", map[string]interface{}{"since": "yesterday"}},
		{"since after until", "list_drive_history", map[string]interface{}{
			"since": "2026-12-29T10:00:00Z", "until": "2026-12-29T09:00:00Z",
		}},
		{"negative offset", "list_alerts", map[string]interface{}{"offset": float64(-1)}},
		{"zero limit", "list_pcie_history", map[string]interface{}{"limit": float64(0)}},
		{"non-bool active", "list_alerts", map[string]interface{}{"active": "true"}},
		{"oversized token", "list_events", map[string]interface{}{"device_key": strings.Repeat("a", maxHistoryFilterKeyLength+1)}},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			resp := handleHistoryQuery(tc.action, tc.args)
			if resp.Success {
				t.Fatalf("expected failure for %s, got %#v", tc.name, resp)
			}
		})
	}

	// Limit above cap clamps cleanly to maxHistoryQueryLimit.
	resp := handleHistoryQuery("list_events", map[string]interface{}{"limit": float64(999)})
	if !resp.Success || resp.Limit != maxHistoryQueryLimit {
		t.Fatalf("expected limit clamp to %d, got %#v", maxHistoryQueryLimit, resp)
	}

	// Verify closed/unavailable DB reports available=false cleanly.
	store.Close()
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("write blocker file: %v", err)
	}
	hbaHistory = newHistoryManager()
	t.Setenv("M3TAL_HBA_DATA_DIR", blocker)
	unavail := handleHistoryQuery("list_events", nil)
	if unavail.Success || unavail.Available {
		t.Fatalf("expected unavailable response, got %#v", unavail)
	}
}

func TestHistoryQueryOverJSONRPC(t *testing.T) {
	_, cleanup := seedHistoryQueryStore(t)
	defer cleanup()

	// Ensure runServer won't overwrite our seeded hbaHistory when HOME changes.
	orig := hbaHistory
	t.Setenv("HOME", t.TempDir())
	hbaHistory = orig

	raw := hbaRequest(
		`{"jsonrpc":"2.0","id":1,"method":"m3tal.action","params":{"action_id":"list_events","args":{"limit":5}}}`,
	)
	responses := runRawHbaRPC(t, raw)
	if len(responses) != 1 || responses[0].Error != nil {
		t.Fatalf("unexpected RPC response: %#v", responses)
	}
	var decoded HistoryQueryResponse
	if err := json.Unmarshal(responses[0].Result, &decoded); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !decoded.Success || !decoded.Available || decoded.Limit != 5 || decoded.SchemaVersion != historySchemaVersion {
		t.Fatalf("unexpected decoded response: %#v", decoded)
	}
}
