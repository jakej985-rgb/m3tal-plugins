package main

import (
	"errors"
	"testing"
	"time"
)

func alertTestTime(offset time.Duration) string {
	return time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC).Add(offset).Format(time.RFC3339)
}

func alertTestFinding(code, subject string) DiagnosticFinding {
	return DiagnosticFinding{
		ID: "finding:" + code, Domain: DomainSASPHY, Code: code, Severity: "high",
		SubjectKey: subject, Message: code + " evidence", Evidence: []string{"counter=3"},
	}
}

type countingNotifier struct {
	calls int
	err   error
}

func (n *countingNotifier) deliver(alerts []Alert) error {
	n.calls += len(alerts)
	return n.err
}

func TestAlertManagerMapsSeverityAndEvidence(t *testing.T) {
	manager := newAlertManager()
	manager.configure(true, "15m")
	at := alertTestTime(0)
	found := DiscoveryResult{
		Timestamp: at, Status: discoveryOK,
		DriveChanges: []DriveChange{
			{Kind: driveChangeRemoved, SubjectKey: "device:1", ChangedAt: at},
			{Kind: driveChangeAdded, SubjectKey: "device:2", ChangedAt: at},
		},
	}
	controllers := []Controller{{Key: "controller:1"}}
	uncorrectable := 2.0
	links := []PCIeLinkState{{
		ControllerKey: "controller:1",
		AER: AERState{Uncorrectable: AERClassState{
			Delta: newNumber(2, "count", "sysfs", at),
		}},
		CounterTrends: map[string]CounterTrend{
			"uncorrectable": {
				Key: "controller:1:aer:uncorrectable", State: counterStateOK,
				Delta: &uncorrectable, Samples: 2, CoverageSeconds: 30,
			},
		},
	}}
	events := []ControllerEvent{
		{ID: "reset:1", Type: eventTypeControllerReset, ControllerKey: "controller:1", ObservedAt: at},
		{ID: "reset:2", Type: eventTypeControllerReset, ControllerKey: "controller:1", ObservedAt: at},
	}
	diagnostics := DiagnosticResult{Findings: []DiagnosticFinding{
		alertTestFinding("multiple_devices_disappear", "controller:1"),
		alertTestFinding("phy_crc_growth", "controller:1"),
	}}

	report, alerts := manager.evaluate(found, controllers, links, events, diagnostics, at)
	if report.Active == 0 || len(alerts) == 0 {
		t.Fatalf("no alerts: %#v %#v", report, alerts)
	}
	severities := map[string]string{}
	for _, alert := range alerts {
		severities[alert.Code] = alert.Severity
		if alert.RuleVersion != alertRuleVersion || len(alert.Evidence) == 0 {
			t.Fatalf("alert lacks rule/evidence: %#v", alert)
		}
	}
	for code, want := range map[string]string{
		"multiple_devices_disappear": "critical",
		"phy_crc_growth":             "warning",
		"device_disconnected":        "high",
		"drive_change":               "notice",
		"aer_uncorrectable":          "high",
		"repeated_controller_resets": "high",
	} {
		if severities[code] != want {
			t.Errorf("severity[%s] = %q, want %q", code, severities[code], want)
		}
	}
	if report.Delivery != alertDeliveryTarget {
		t.Fatalf("delivery = %q", report.Delivery)
	}
}

func TestAlertManagerDeduplicatesCoolsDownAndReopens(t *testing.T) {
	manager := newAlertManager()
	manager.configure(true, "15m")
	notifier := &countingNotifier{}
	manager.notifier = notifier
	found := DiscoveryResult{Status: discoveryOK}
	controllers := []Controller{{Key: "controller:1"}}
	diagnostics := DiagnosticResult{Findings: []DiagnosticFinding{alertTestFinding("phy_crc_growth", "controller:1")}}

	first, alerts := manager.evaluate(found, controllers, nil, nil, diagnostics, alertTestTime(0))
	if first.Active != 1 || alerts[0].Occurrences != 1 {
		t.Fatalf("first alert = %#v %#v", first, alerts)
	}
	second, alerts := manager.evaluate(found, controllers, nil, nil, diagnostics, alertTestTime(30*time.Second))
	if second.Active != 1 || alerts[0].Occurrences != 2 {
		t.Fatalf("duplicate was not folded into the active alert: %#v %#v", second, alerts)
	}
	if notifier.calls != 1 {
		t.Fatalf("notifier deliveries = %d, want one for a new alert only", notifier.calls)
	}

	resolved, alerts := manager.evaluate(found, controllers, nil, nil, DiagnosticResult{}, alertTestTime(time.Minute))
	if resolved.Active != 0 || resolved.Resolved != 1 {
		t.Fatalf("resolution = %#v", resolved)
	}
	if len(alerts) != 1 || alerts[0].Active || alerts[0].ResolvedAt == "" {
		t.Fatalf("resolved alert = %#v", alerts)
	}

	suppressed, _ := manager.evaluate(found, controllers, nil, nil, diagnostics, alertTestTime(2*time.Minute))
	if suppressed.Suppressed != 1 || suppressed.Active != 0 {
		t.Fatalf("cooldown did not suppress the repeat: %#v", suppressed)
	}
	reopened, alerts := manager.evaluate(found, controllers, nil, nil, diagnostics, alertTestTime(16*time.Minute))
	if reopened.Active != 1 || alerts[0].Occurrences != 1 {
		t.Fatalf("cooldown did not expire: %#v %#v", reopened, alerts)
	}
}

func TestAlertManagerResolvesControllerRecovery(t *testing.T) {
	manager := newAlertManager()
	manager.configure(true, "15m")
	found := DiscoveryResult{Status: discoveryOK}
	controllers := []Controller{{Key: "controller:1"}}
	manager.evaluate(found, controllers, nil, nil, DiagnosticResult{}, alertTestTime(0))

	missing, alerts := manager.evaluate(found, nil, nil, nil, DiagnosticResult{}, alertTestTime(time.Minute))
	if missing.Active != 1 || alerts[0].Code != "controller_disappeared" || alerts[0].Severity != "critical" {
		t.Fatalf("missing controller = %#v %#v", missing, alerts)
	}
	recovered, alerts := manager.evaluate(found, controllers, nil, nil, DiagnosticResult{}, alertTestTime(2*time.Minute))
	if recovered.Active != 1 || recovered.Resolved != 1 {
		t.Fatalf("recovery = %#v %#v", recovered, alerts)
	}
	codes := map[string]bool{}
	for _, alert := range alerts {
		codes[alert.Code] = true
	}
	if !codes["controller_recovered"] || !codes["controller_disappeared"] {
		t.Fatalf("recovery payload = %#v", alerts)
	}
}

func TestAlertManagerDeliveryFailureDoesNotStopMonitoring(t *testing.T) {
	manager := newAlertManager()
	manager.configure(true, "15m")
	manager.notifier = &countingNotifier{err: errors.New("no provider")}
	found := DiscoveryResult{Status: discoveryOK}
	diagnostics := DiagnosticResult{Findings: []DiagnosticFinding{alertTestFinding("phy_crc_growth", "controller:1")}}

	report, alerts := manager.evaluate(found, nil, nil, nil, diagnostics, alertTestTime(0))
	if report.State != "delivery_error" || report.DeliveryFailures != 1 || len(alerts) != 1 {
		t.Fatalf("delivery failure report = %#v %#v", report, alerts)
	}
	next, alerts := manager.evaluate(found, nil, nil, nil, diagnostics, alertTestTime(30*time.Second))
	if next.Active != 1 || len(alerts) != 1 {
		t.Fatalf("monitoring stopped after delivery failure: %#v %#v", next, alerts)
	}
}

func TestAlertManagerDisabledResolvesActiveAlerts(t *testing.T) {
	manager := newAlertManager()
	manager.configure(true, "15m")
	diagnostics := DiagnosticResult{Findings: []DiagnosticFinding{alertTestFinding("phy_crc_growth", "controller:1")}}
	manager.evaluate(DiscoveryResult{Status: discoveryOK}, nil, nil, nil, diagnostics, alertTestTime(0))

	manager.configure(false, "15m")
	report, alerts := manager.evaluate(DiscoveryResult{Status: discoveryOK}, nil, nil, nil, diagnostics, alertTestTime(time.Minute))
	if report.Enabled || report.Active != 0 || report.Resolved != 1 {
		t.Fatalf("disabled report = %#v", report)
	}
	if len(alerts) != 1 || alerts[0].Active {
		t.Fatalf("disabled alerts = %#v", alerts)
	}
}

func TestObservationSetIncludesAlertsForValidatedEvidence(t *testing.T) {
	hbaAlerts.reset()
	defer hbaAlerts.reset()
	at := alertTestTime(0)
	found := DiscoveryResult{
		Timestamp: at, Status: discoveryOK,
		DriveChanges: []DriveChange{{Kind: driveChangeRemoved, SubjectKey: "device:1", ChangedAt: at}},
	}
	set := buildObservationSetWithHealthAndEvents(found, nil, nil)
	if len(set.Alerts) == 0 || set.AlertReport.Active == 0 {
		t.Fatalf("observations do not carry an alert: %#v %#v", set.Alerts, set.AlertReport)
	}
	if set.AlertReport.RuleVersion != alertRuleVersion || set.Summary.Alerts != len(set.Alerts) {
		t.Fatalf("alert summary = %#v", set.AlertReport)
	}
	if set.Alerts[0].Code != "device_disconnected" || set.Alerts[0].Severity != "high" {
		t.Fatalf("alert mapping = %#v", set.Alerts[0])
	}
}

func TestCollectUsesOneObservationSet(t *testing.T) {
	hbaAlerts.reset()
	defer hbaAlerts.reset()
	at := alertTestTime(0)
	found := DiscoveryResult{
		Timestamp: at, Status: discoveryOK,
		DriveChanges: []DriveChange{{Kind: driveChangeRemoved, SubjectKey: "device:1", ChangedAt: at}},
	}
	observations := buildObservationSetWithHealthAndEvents(found, nil, nil)
	if len(observations.Alerts) == 0 {
		t.Fatal("fixture produced no alert")
	}
	occurrences := observations.Alerts[0].Occurrences
	record := historyRecordFromCollect(defaultHbaSettings(), found, nil, EventSourceReport{}, observations)
	if len(record.Alerts) == 0 || record.Alerts[0].Occurrences != occurrences {
		t.Fatalf("history changed the observation alerts: %#v", record.Alerts)
	}
	response := collectResponseFromObservations(
		defaultHbaSettings(), startSamplerForTest(t), found, nil, nil, EventSourceReport{}, observations,
	)
	telemetry, _ := response["telemetry"].(map[string]interface{})
	returned, _ := telemetry["observations"].(ObservationSet)
	if len(returned.Alerts) == 0 || returned.Alerts[0].Occurrences != occurrences {
		t.Fatalf("response changed the observation alerts: %#v", returned.Alerts)
	}
}

func TestAlertCooldownValidation(t *testing.T) {
	settings := defaultHbaSettings()
	for _, value := range []string{"not-a-duration", "-1m", "25h"} {
		if _, err := validateHbaSettings(settings, map[string]interface{}{"alert_cooldown": value}); err == nil {
			t.Errorf("alert_cooldown %q was accepted", value)
		}
	}
	for _, value := range []string{"0s", "45m", "24h"} {
		updated, err := validateHbaSettings(settings, map[string]interface{}{"alert_cooldown": value})
		if err != nil || updated.AlertCooldown != value {
			t.Errorf("alert_cooldown %q = %#v, %v", value, updated.AlertCooldown, err)
		}
	}
	if _, err := validateHbaSettings(settings, map[string]interface{}{"alerts_enabled": "yes"}); err == nil {
		t.Fatal("non-boolean alerts_enabled was accepted")
	}
}
