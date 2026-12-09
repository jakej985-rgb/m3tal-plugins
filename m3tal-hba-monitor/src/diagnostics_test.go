package main

import (
	"strings"
	"testing"
	"time"
)

func diagnosticTimestamp(offset time.Duration) string {
	return time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC).Add(offset).Format(time.RFC3339)
}

func diagnosticDevice(key, controller string) StorageDevice {
	return StorageDevice{Key: key, ControllerKey: controller}
}

func diagnosticPHY(controller string, delta float64, name string) SASPhy {
	value := delta
	return SASPhy{
		Key:           "phy:" + controller + ":1",
		ControllerKey: controller,
		ObservedAt:    diagnosticTimestamp(0),
		CounterTrends: map[string]CounterTrend{
			name: {
				Key: "phy:" + controller + ":1:" + name, State: counterStateOK,
				Unit: "count", Delta: &value, Samples: 2, CoverageSeconds: 30,
			},
		},
	}
}

func diagnosticLink(controller string, changed bool, correctable, uncorrectable float64) PCIeLinkState {
	link := PCIeLinkState{
		ControllerKey: controller,
		Changed:       changed,
		State:         pcieLinkOK,
	}
	link.CounterTrends = map[string]CounterTrend{}
	if correctable > 0 {
		link.AER.Correctable.Delta = newNumber(correctable, "count", "sysfs", diagnosticTimestamp(0))
		link.CounterTrends["correctable"] = CounterTrend{
			Key: controller + ":aer:correctable", State: counterStateOK,
			Delta: &correctable, Samples: 2, CoverageSeconds: 30,
		}
	}
	if uncorrectable > 0 {
		link.AER.Uncorrectable.Delta = newNumber(uncorrectable, "count", "sysfs", diagnosticTimestamp(0))
		link.CounterTrends["uncorrectable"] = CounterTrend{
			Key: controller + ":aer:uncorrectable", State: counterStateOK,
			Delta: &uncorrectable, Samples: 2, CoverageSeconds: 30,
		}
	}
	return link
}

func findingCodes(findings []DiagnosticFinding) map[string]DiagnosticFinding {
	result := map[string]DiagnosticFinding{}
	for _, finding := range findings {
		result[finding.Code] = finding
	}
	return result
}

func TestEvaluateDiagnosticsCorrelatesEvidence(t *testing.T) {
	at := diagnosticTimestamp(0)
	found := DiscoveryResult{
		Timestamp: at,
		DriveChanges: []DriveChange{
			{Kind: driveChangeRemoved, SubjectKey: "device:2", ChangedAt: diagnosticTimestamp(-4 * time.Minute)},
		},
		Topology: TopologyEvidence{
			Changes: []TopologyChange{
				{Kind: "device_removed", SubjectKey: "device:1", ChangedAt: diagnosticTimestamp(-5 * time.Minute)},
			},
		},
	}
	devices := []StorageDevice{
		diagnosticDevice("device:1", "controller:1"),
		diagnosticDevice("device:2", "controller:1"),
	}
	phys := []SASPhy{diagnosticPHY("controller:1", 3, "disparity_errors")}
	links := []PCIeLinkState{diagnosticLink("controller:1", true, 2, 1)}
	events := []ControllerEvent{
		{ID: "event:reset", Type: eventTypeControllerReset, ControllerKey: "controller:1", ObservedAt: diagnosticTimestamp(-10 * time.Minute)},
		{ID: "event:added", Type: eventTypeDeviceAdded, ControllerKey: "controller:1", DeviceKey: "device:1", ObservedAt: diagnosticTimestamp(-2 * time.Minute)},
	}

	result := evaluateDiagnostics(found, devices, phys, links, events, at)
	if result.Status != "findings" {
		t.Fatalf("status = %q, want findings", result.Status)
	}
	findings := findingCodes(result.Findings)
	for _, code := range []string{
		"multiple_devices_disappear", "reset_before_disconnect",
		"controller_reset_rediscovery", "pcie_change_instability",
		"phy_errors_with_disconnect",
	} {
		if _, ok := findings[code]; !ok {
			t.Errorf("missing finding %q; got %#v", code, result.Findings)
		}
	}
	if finding := findings["multiple_devices_disappear"]; finding.Severity != "high" || finding.Confidence != "high" {
		t.Errorf("multiple device finding = %#v", finding)
	}
	for _, finding := range result.Findings {
		if finding.ID == "" || finding.RuleVersion != diagnosticRuleVersion {
			t.Errorf("finding has no stable id/rule version: %#v", finding)
		}
		if finding.WindowStart == "" || finding.WindowEnd == "" {
			t.Errorf("finding has no evidence window: %#v", finding)
		}
		if len(finding.Alternatives) == 0 || len(finding.RecommendedChecks) == 0 {
			t.Errorf("finding has no alternatives or checks: %#v", finding)
		}
	}

	again := evaluateDiagnostics(found, devices, phys, links, events, at)
	if len(again.Findings) != len(result.Findings) {
		t.Fatalf("repeat evaluation changed finding count: %d vs %d", len(again.Findings), len(result.Findings))
	}
	for index := range again.Findings {
		if again.Findings[index].ID != result.Findings[index].ID {
			t.Fatalf("finding ids are not deterministic: %q vs %q", again.Findings[index].ID, result.Findings[index].ID)
		}
	}
}

func TestEvaluateDiagnosticsSingleCounterIsNotDefinitive(t *testing.T) {
	at := diagnosticTimestamp(0)
	result := evaluateDiagnostics(
		DiscoveryResult{Timestamp: at},
		[]StorageDevice{diagnosticDevice("device:1", "controller:1")},
		[]SASPhy{diagnosticPHY("controller:1", 2, "disparity_errors")},
		nil, nil, at,
	)
	finding, ok := findingCodes(result.Findings)["phy_crc_growth"]
	if !ok {
		t.Fatalf("missing phy_crc_growth: %#v", result.Findings)
	}
	if finding.Confidence != "low" || len(finding.Alternatives) == 0 {
		t.Fatalf("single counter finding is too strong: %#v", finding)
	}
	if finding.Severity == "critical" || finding.Severity == "high" {
		t.Fatalf("single counter finding has fault severity: %#v", finding)
	}
}

func TestEvaluateDiagnosticsLimitedLinkAloneIsInconclusive(t *testing.T) {
	at := diagnosticTimestamp(0)
	link := diagnosticLink("controller:1", false, 0, 0)
	link.State = pcieLinkLimited
	result := evaluateDiagnostics(DiscoveryResult{Timestamp: at}, nil, nil, []PCIeLinkState{link}, nil, at)
	if result.Status != "inconclusive" || len(result.Findings) != 0 {
		t.Fatalf("limited link result = %#v", result)
	}
	if len(result.Inconclusive) != 1 || !strings.Contains(result.Inconclusive[0], "negotiated link") {
		t.Fatalf("inconclusive reasons = %#v", result.Inconclusive)
	}
}

func TestEvaluateDiagnosticsMediaErrorsWithoutLink(t *testing.T) {
	at := diagnosticTimestamp(0)
	device := diagnosticDevice("device:1", "controller:1")
	delta := 4.0
	device.Health.SASSCSI.CounterTrends = map[string]CounterTrend{
		"media_errors": {
			Key: "device:1:media_errors", State: counterStateOK, Unit: "errors",
			Delta: &delta, Samples: 2,
		},
	}
	result := evaluateDiagnostics(DiscoveryResult{Timestamp: at}, []StorageDevice{device}, nil, nil, nil, at)
	finding, ok := findingCodes(result.Findings)["media_errors_without_link"]
	if !ok || finding.Confidence != "medium" || len(finding.Alternatives) == 0 {
		t.Fatalf("media finding = %#v", result.Findings)
	}

	withLink := evaluateDiagnostics(
		DiscoveryResult{Timestamp: at},
		[]StorageDevice{device},
		[]SASPhy{diagnosticPHY("controller:1", 1, "loss_of_sync")},
		nil, nil, at,
	)
	if len(withLink.Findings) != 1 {
		t.Fatalf("conflicting evidence should keep only the low-confidence CRC finding: %#v", withLink)
	}
	for _, reason := range withLink.Inconclusive {
		if strings.Contains(reason, "both present") {
			return
		}
	}
	t.Fatalf("missing conflicting-evidence reason: %#v", withLink.Inconclusive)
}

func TestEvaluateDiagnosticsDriveRemovalWithoutCurrentDevice(t *testing.T) {
	at := diagnosticTimestamp(0)
	found := DiscoveryResult{
		Timestamp: at,
		DriveChanges: []DriveChange{
			{Kind: driveChangeRemoved, SubjectKey: "device:1", PCIAddress: "0000:01:00.0", ChangedAt: diagnosticTimestamp(-4 * time.Minute)},
			{Kind: driveChangeRemoved, SubjectKey: "device:2", PCIAddress: "0000:01:00.0", ChangedAt: diagnosticTimestamp(-3 * time.Minute)},
		},
	}
	controllers := []Controller{{
		Key: "controller:1",
		Identity: DeviceIdentity{Transient: []TransientRef{
			{Kind: transientKindPCIAddress, Value: "0000:01:00.0"},
		}},
	}}
	events := []ControllerEvent{{
		ID: "reset:1", Type: eventTypeControllerReset, ControllerKey: "controller:1",
		ObservedAt: diagnosticTimestamp(-5 * time.Minute),
	}}
	result := evaluateDiagnosticsWithControllers(found, controllers, nil, nil, nil, events, at)
	findings := findingCodes(result.Findings)
	if _, ok := findings["multiple_devices_disappear"]; !ok {
		t.Fatalf("drive-only removals were not correlated: %#v", result.Findings)
	}
	if _, ok := findings["reset_before_disconnect"]; !ok {
		t.Fatalf("drive-only reset correlation missing: %#v", result.Findings)
	}
}

func TestControllerFromTopologySubjectUsesWholeKey(t *testing.T) {
	devices := map[string]StorageDevice{
		"device:1":  {Key: "device:1", ControllerKey: "controller:1"},
		"device:10": {Key: "device:10", ControllerKey: "controller:10"},
	}
	if got := controllerFromTopologySubject("phy:device:10", devices, nil); got != "controller:10" {
		t.Fatalf("controller = %q, want controller:10", got)
	}
	if got := controllerFromTopologySubject("device:0000:01:00.0:sda", devices, map[string]string{"0000:01:00.0": "controller:1"}); got != "controller:1" {
		t.Fatalf("topology PCI controller = %q, want controller:1", got)
	}
}

func TestEvaluateDiagnosticsStablePassIsClean(t *testing.T) {
	at := diagnosticTimestamp(0)
	result := evaluateDiagnostics(
		DiscoveryResult{Timestamp: at},
		[]StorageDevice{diagnosticDevice("device:1", "controller:1")},
		nil,
		[]PCIeLinkState{diagnosticLink("controller:1", false, 0, 0)},
		nil, at,
	)
	if result.Status != "none" || len(result.Findings) != 0 || len(result.Inconclusive) != 0 {
		t.Fatalf("stable pass = %#v", result)
	}
}
