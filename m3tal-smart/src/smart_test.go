package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseNVMeCLIJSONAndZeroPreservation(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	raw := []byte(`{
		"critical_warning": 0,
		"temperature": 312,
		"avail_spare": 100,
		"spare_thresh": 10,
		"percent_used": 0,
		"data_units_read": 123456,
		"data_units_written": 654321,
		"power_on_hours": 420,
		"unsafe_shutdowns": 2,
		"media_errors": 0,
		"num_err_log_entries": 0
	}`)

	h, err := parseNVMeCLIJSON(raw, now)
	if err != nil {
		t.Fatalf("parseNVMeCLIJSON failed: %v", err)
	}
	if h.Healthy == nil || !*h.Healthy {
		t.Fatalf("expected Healthy=true, got %v", h.Healthy)
	}
	if h.TemperatureC.Value == nil || *h.TemperatureC.Value < 38 || *h.TemperatureC.Value > 39 {
		t.Fatalf("expected ~38.85C from 312K, got %+v", h.TemperatureC)
	}
	if h.MediaErrors.Availability != AvailabilityOK || h.MediaErrors.Value == nil || *h.MediaErrors.Value != 0 {
		t.Fatalf("expected valid zero media_errors, got %+v", h.MediaErrors)
	}
	if h.PercentageUsed.Availability != AvailabilityOK || *h.PercentageUsed.Value != 0 {
		t.Fatalf("expected valid zero percent_used, got %+v", h.PercentageUsed)
	}
}

func TestParseSmartctlNVMeAndSATATelemetry(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	nvmeDoc := []byte(`{
		"smart_status": {"passed": true},
		"nvme_smart_health_information_log": {
			"critical_warning": 0,
			"temperature": 41,
			"available_spare": 98,
			"available_spare_threshold": 10,
			"percentage_used": 4,
			"power_on_hours": 1500,
			"media_errors": 0
		}
	}`)
	nh, avail, reason := parseSmartctlNVMeJSON(nvmeDoc, now)
	if avail != AvailabilityOK || nh == nil || reason != "" {
		t.Fatalf("unexpected nvme smartctl parse: avail=%s reason=%s", avail, reason)
	}
	if *nh.TemperatureC.Value != 41 || *nh.PercentageUsed.Value != 4 {
		t.Fatalf("unexpected nvme values: temp=%v wear=%v", *nh.TemperatureC.Value, *nh.PercentageUsed.Value)
	}

	ataDoc := []byte(`{
		"smart_status": {"passed": true},
		"temperature": {"current": 34},
		"power_on_time": {"hours": 9000},
		"power_cycle_count": 25,
		"ata_smart_attributes": {
			"table": [
				{"id": 5, "name": "Reallocated_Sector_Ct", "value": 100, "worst": 100, "thresh": 10, "raw": {"value": 0, "string": "0"}},
				{"id": 197, "name": "Current_Pending_Sector", "value": 100, "worst": 100, "thresh": 0, "raw": {"value": 0, "string": "0"}},
				{"id": 198, "name": "Offline_Uncorrectable", "value": 100, "worst": 100, "thresh": 0, "raw": {"value": 0, "string": "0"}},
				{"id": 199, "name": "UDMA_CRC_Error_Count", "value": 200, "worst": 200, "thresh": 0, "raw": {"value": 3, "string": "3"}}
			]
		}
	}`)
	ah, aAvail, aReason := parseSmartctlATAJSON(ataDoc, "sat", now)
	if aAvail != AvailabilityOK || ah == nil || aReason != "" {
		t.Fatalf("unexpected ata smartctl parse: avail=%s reason=%s", aAvail, aReason)
	}
	if ah.PassThroughMode != "sat" || *ah.InterfaceCRCErrors.Value != 3 || *ah.ReallocatedSectors.Value != 0 {
		t.Fatalf("unexpected ata parsed values: %+v", ah)
	}
	if status, _ := evaluateATAStatus(ah, aAvail, aReason); status != "healthy" {
		t.Fatalf("expected healthy ATA status, got %s", status)
	}
}

func TestSysfsDiscoveryBoundaryAndIdentityStability(t *testing.T) {
	sysBlock := t.TempDir()

	writeFile := func(rel, content string) {
		full := filepath.Join(sysBlock, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Virtual device ignored
	writeFile("loop0/size", "1024\n")
	// NVMe device
	writeFile("nvme0n1/size", "3907029168\n")
	writeFile("nvme0n1/eui", "0025388a11223344\n")
	writeFile("nvme0n1/device/model", "Samsung SSD 990 PRO 2TB\n")
	writeFile("nvme0n1/device/serial", "S7HDNF0W123456\n")
	// SATA device
	writeFile("sda/size", "1953525168\n")
	writeFile("sda/device/vendor", "ATA\n")
	writeFile("sda/device/model", "WDC WD10EZEX\n")
	writeFile("sda/device/wwid", "naa.50014ee2b1234567\n")
	// Out-of-scope SAS device
	writeFile("sdb/size", "7814037168\n")
	writeFile("sdb/device/vendor", "SEAGATE\n")
	writeFile("sdb/device/model", "ST4000NM0023\n")
	writeFile("sdb/device/sas_address", "0x5000c50055112233\n")

	drives := discoverBlockDevices(sysBlock)
	if len(drives) != 3 {
		t.Fatalf("expected 3 physical devices (loop0 ignored), got %d", len(drives))
	}

	firstSeen := make(map[string]string)
	t1 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	reconciled := reconcileDriveIdentities(drives, firstSeen, t1)

	var sataID, sasProtocol string
	for _, d := range reconciled {
		switch d.KernelName {
		case "sda":
			sataID = d.Identity
			if d.Protocol != ProtocolSATA || d.OutOfScope {
				t.Fatalf("expected sda to be monitored SATA, got %+v", d)
			}
		case "sdb":
			sasProtocol = d.Protocol
			if !d.OutOfScope || !strings.Contains(d.OutOfScopeReason, "m3tal-hba-monitor") {
				t.Fatalf("expected sdb SAS device to be out_of_scope, got %+v", d)
			}
		}
	}
	if sasProtocol != ProtocolSASOutOfScope {
		t.Fatalf("expected sas_scsi_out_of_scope, got %s", sasProtocol)
	}

	// Simulate Linux renumbering sda -> sdc while preserving WWN identity and first_seen.
	renamed := []DiscoveredDrive{{
		KernelName: "sdc",
		DevicePath: "/dev/sdc",
		Protocol:   ProtocolSATA,
		Model:      "WDC WD10EZEX",
		WWN:        "naa.50014ee2b1234567",
	}}
	t2 := t1.Add(5 * time.Minute)
	afterRename := reconcileDriveIdentities(renamed, firstSeen, t2)
	if afterRename[0].Identity != sataID {
		t.Fatalf("identity changed on device renumbering: %s vs %s", afterRename[0].Identity, sataID)
	}
	if afterRename[0].FirstSeen != t1.Format(time.RFC3339) {
		t.Fatalf("first_seen not preserved across renumbering: %s", afterRename[0].FirstSeen)
	}

	// Ambiguous duplicate identities must never be merged.
	dups := []DiscoveredDrive{
		{KernelName: "sdd", DevicePath: "/dev/sdd", Protocol: ProtocolSATA, WWN: "naa.1111"},
		{KernelName: "sde", DevicePath: "/dev/sde", Protocol: ProtocolSATA, WWN: "naa.1111"},
	}
	resolvedDups := reconcileDriveIdentities(dups, firstSeen, t2)
	if !resolvedDups[0].IdentityAmbiguous || !resolvedDups[1].IdentityAmbiguous || resolvedDups[0].Identity == resolvedDups[1].Identity {
		t.Fatalf("expected distinct ambiguous identities, got %+v", resolvedDups)
	}
}

func TestClassifyCommandErrorDistinction(t *testing.T) {
	if got := classifyCommandError(errors.New("open /dev/sda: Permission denied")); got != AvailabilityPermDenied {
		t.Fatalf("expected permission_denied, got %s", got)
	}
	if got := classifyCommandError(exec.ErrNotFound); got != AvailabilityUnavailable {
		t.Fatalf("expected unavailable, got %s", got)
	}
	if got := classifyCommandError(errors.New("SMART is not supported on this device")); got != AvailabilityUnsupported {
		t.Fatalf("expected unsupported, got %s", got)
	}
}

func TestCollectorIndependentOfHBAMonitorAndIPC(t *testing.T) {
	sysBlock := t.TempDir()
	collector := NewSmartCollector(sysBlock)
	snap := collector.LatestOrCollect(context.Background())
	if snap.Summary.MonitoredDrives != 0 || snap.Summary.OverallHealthSummary != "NO MONITORED DRIVES" {
		t.Fatalf("unexpected empty collector summary: %+v", snap.Summary)
	}

	var out bytes.Buffer
	in := strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"m3tal.init"}` + "\n" +
			`{"jsonrpc":"2.0","id":2,"method":"m3tal.collect"}` + "\n" +
			`{"jsonrpc":"2.0","id":3,"method":"m3tal.action","params":{"action_id":"refresh_now"}}` + "\n",
	)
	runServerWithCollector(in, &out, collector, false)
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 JSON-RPC responses, got %d: %s", len(lines), out.String())
	}
	var resp RPCResponse
	if err := json.Unmarshal([]byte(lines[1]), &resp); err != nil || resp.Error != nil {
		t.Fatalf("unexpected collect response: %s (%v)", lines[1], err)
	}
}
