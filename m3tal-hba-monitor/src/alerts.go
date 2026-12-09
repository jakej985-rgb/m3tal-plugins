package main

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	alertRuleVersion     = "hba-monitor.alerts/v1"
	alertDeliveryTarget  = "m3tal.collect"
	maxAlertEvidence     = 16
	maxResolvedInPayload = 32
	minAlertCooldown     = 0
	maxAlertCooldown     = 24 * time.Hour
)

// AlertReport is the alert run summary. Delivery is the collector payload;
// Core has no supported push or streaming notification API.
type AlertReport struct {
	RuleVersion      string `json:"rule_version"`
	Enabled          bool   `json:"enabled"`
	State            string `json:"state"`
	Active           int    `json:"active"`
	Resolved         int    `json:"resolved"`
	Suppressed       int    `json:"suppressed"`
	Delivery         string `json:"delivery"`
	DeliveryFailures int    `json:"delivery_failures"`
	LastError        string `json:"last_error,omitempty"`
}

type alertCandidate struct {
	Code     string
	Domain   HealthDomain
	Subject  string
	Severity string
	Message  string
	Evidence []string
}

type alertNotifier interface {
	deliver([]Alert) error
}

// collectAlertNotifier is the only delivery path: alerts travel in the normal
// m3tal.collect response. There is no Core notification provider to call.
type collectAlertNotifier struct{}

func (collectAlertNotifier) deliver([]Alert) error { return nil }

type alertManager struct {
	mu                  sync.Mutex
	enabled             bool
	cooldown            time.Duration
	active              map[string]*Alert
	cooldownUntil       map[string]time.Time
	seenControllers     map[string]bool
	missingControllers  map[string]time.Time
	baselineControllers bool
	lastDiscoveryStatus string
	uncorrectableStreak map[string]int
	recentResolved      []Alert
	notifier            alertNotifier
}

func newAlertManager() *alertManager {
	return &alertManager{
		enabled:             true,
		cooldown:            15 * time.Minute,
		active:              map[string]*Alert{},
		cooldownUntil:       map[string]time.Time{},
		seenControllers:     map[string]bool{},
		missingControllers:  map[string]time.Time{},
		uncorrectableStreak: map[string]int{},
		notifier:            collectAlertNotifier{},
	}
}

var hbaAlerts = newAlertManager()

func (m *alertManager) configure(enabled bool, cooldown string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.enabled = enabled
	if cooldown == "" {
		return
	}
	duration, err := time.ParseDuration(cooldown)
	if err == nil && duration >= minAlertCooldown && duration <= maxAlertCooldown {
		m.cooldown = duration
	}
}

func (m *alertManager) reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	fresh := newAlertManager()
	m.enabled = fresh.enabled
	m.cooldown = fresh.cooldown
	m.active = fresh.active
	m.cooldownUntil = fresh.cooldownUntil
	m.seenControllers = fresh.seenControllers
	m.missingControllers = fresh.missingControllers
	m.baselineControllers = false
	m.lastDiscoveryStatus = ""
	m.uncorrectableStreak = fresh.uncorrectableStreak
	m.recentResolved = nil
	m.notifier = fresh.notifier
}

// evaluate maps findings, events, changes and counters onto alert candidates,
// then applies deduplication, cooldown and recovery. It never blocks collection:
// all state is process-local and the notifier is a small hook.
func (m *alertManager) evaluate(
	found DiscoveryResult,
	controllers []Controller,
	links []PCIeLinkState,
	events []ControllerEvent,
	diagnostics DiagnosticResult,
	observedAt string,
) (AlertReport, []Alert) {
	at, err := time.Parse(time.RFC3339, observedAt)
	if err != nil {
		at = time.Now().UTC()
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.recentResolved = nil

	if !m.enabled {
		m.recentResolved = nil
		now := at.UTC().Format(time.RFC3339)
		for key, alert := range m.active {
			alert.Active = false
			alert.ResolvedAt = now
			alert.LastSeen = now
			m.recentResolved = append(m.recentResolved, *alert)
			delete(m.active, key)
			m.cooldownUntil[key] = at.Add(m.cooldown)
		}
		m.updateControllers(found, controllers, at)
		m.lastDiscoveryStatus = found.Status
		report := m.reportLocked()
		report.Enabled = false
		report.State = "disabled"
		report.Resolved = len(m.recentResolved)
		return report, m.snapshotLocked()
	}

	suppressed := 0
	newAlerts := []Alert{}
	candidates := map[string]alertCandidate{}
	add := func(candidate alertCandidate) {
		if candidate.Subject == "" {
			candidate.Subject = "collector"
		}
		key := candidate.Code + "|" + candidate.Subject
		if existing, ok := candidates[key]; ok {
			if alertSeverityRank(candidate.Severity) > alertSeverityRank(existing.Severity) {
				existing.Severity = candidate.Severity
			}
			existing.Evidence = mergeAlertEvidence(existing.Evidence, candidate.Evidence)
			candidates[key] = existing
			return
		}
		candidate.Evidence = mergeAlertEvidence(nil, candidate.Evidence)
		candidates[key] = candidate
	}

	for _, finding := range diagnostics.Findings {
		severity, ok := alertFindingSeverity[finding.Code]
		if !ok {
			continue
		}
		add(alertCandidate{
			Code: finding.Code, Domain: finding.Domain, Subject: finding.SubjectKey,
			Severity: severity, Message: finding.Message, Evidence: finding.Evidence,
		})
	}
	for _, candidate := range m.controllerCandidates(found, controllers, at) {
		add(candidate)
	}
	if found.Status == discoveryOK && m.lastDiscoveryStatus != "" && m.lastDiscoveryStatus != discoveryOK {
		add(alertCandidate{
			Code: "discovery_recovered", Domain: DomainCollector, Subject: "collector",
			Severity: "info", Message: "Discovery recovered after a degraded or unavailable pass",
			Evidence: []string{"previous_status=" + m.lastDiscoveryStatus, "status=ok"},
		})
	}

	instability := map[string]bool{}
	for _, finding := range diagnostics.Findings {
		if finding.Code == "pcie_change_instability" {
			instability[finding.SubjectKey] = true
		}
	}
	for _, link := range links {
		subject := link.ControllerKey
		uncorrectable := trendDelta(link.CounterTrends["uncorrectable"])
		if uncorrectable > 0 {
			m.uncorrectableStreak[subject]++
			severity := "high"
			if m.uncorrectableStreak[subject] >= 2 {
				severity = "critical"
			}
			add(alertCandidate{
				Code: "aer_uncorrectable", Domain: DomainPCIe, Subject: subject, Severity: severity,
				Message: "PCIe uncorrectable AER errors are increasing",
				Evidence: []string{
					fmt.Sprintf("uncorrectable_delta=%.0f", uncorrectable),
					fmt.Sprintf("consecutive_passes=%d", m.uncorrectableStreak[subject]),
				},
			})
		} else {
			delete(m.uncorrectableStreak, subject)
		}
		if correctable := trendDelta(link.CounterTrends["correctable"]); correctable > 0 && !instability[subject] {
			add(alertCandidate{
				Code: "aer_correctable_rising", Domain: DomainPCIe, Subject: subject, Severity: "warning",
				Message:  "PCIe correctable AER errors are increasing",
				Evidence: []string{fmt.Sprintf("correctable_delta=%.0f", correctable)},
			})
		}
		if link.Changed && !instability[subject] {
			add(alertCandidate{
				Code: "pcie_link_changed", Domain: DomainPCIe, Subject: subject, Severity: "warning",
				Message:  "The negotiated PCIe link changed",
				Evidence: []string{"previous=" + link.Previous, "detail=" + link.Detail},
			})
		}
	}

	resetCounts := map[string]int{}
	for _, event := range events {
		controller := event.ControllerKey
		if event.Type == eventTypeControllerReset && controller != "" {
			resetCounts[controller]++
		}
		if event.Type == eventTypeDeviceRemoved && controller != "" {
			subject := event.DeviceKey
			if subject == "" {
				subject = event.ID
			}
			add(alertCandidate{
				Code: "device_disconnected", Domain: DomainController, Subject: subject, Severity: "high",
				Message:  "A device disconnected from the controller",
				Evidence: []string{"event=" + event.ID, "observed_at=" + event.ObservedAt, event.Message},
			})
		}
	}
	for controller, count := range resetCounts {
		if count < 2 {
			continue
		}
		add(alertCandidate{
			Code: "repeated_controller_resets", Domain: DomainController, Subject: controller, Severity: "high",
			Message:  "The controller reset repeatedly inside the event window",
			Evidence: []string{fmt.Sprintf("resets=%d", count)},
		})
	}

	for _, change := range found.DriveChanges {
		subject := change.SubjectKey
		if subject == "" {
			subject = change.LinuxPath
		}
		switch change.Kind {
		case driveChangeRemoved:
			add(alertCandidate{
				Code: "device_disconnected", Domain: DomainSASSCSI, Subject: subject, Severity: "high",
				Message:  "A monitored drive disappeared",
				Evidence: []string{"changed_at=" + change.ChangedAt, change.Detail, "linux_path=" + change.LinuxPath},
			})
		case driveChangeAdded, driveChangeRediscovered, driveChangePathChanged:
			add(alertCandidate{
				Code: "drive_change", Domain: DomainSASSCSI, Subject: subject, Severity: "notice",
				Message:  "A drive was added, rediscovered or changed its Linux path",
				Evidence: []string{"kind=" + change.Kind, "changed_at=" + change.ChangedAt, "linux_path=" + change.LinuxPath},
			})
		}
	}
	for _, change := range found.Topology.Changes {
		if change.Kind == "device_removed" {
			add(alertCandidate{
				Code: "device_disconnected", Domain: DomainController, Subject: change.SubjectKey, Severity: "high",
				Message:  "A device disappeared from SAS topology",
				Evidence: []string{"kind=" + change.Kind, "changed_at=" + change.ChangedAt, change.Detail},
			})
			continue
		}
		add(alertCandidate{
			Code: "topology_change", Domain: DomainSASPHY, Subject: change.SubjectKey, Severity: "notice",
			Message:  "SAS topology changed",
			Evidence: []string{"kind=" + change.Kind, "changed_at=" + change.ChangedAt, change.Detail},
		})
	}

	now := at.UTC().Format(time.RFC3339)
	for key, alert := range m.active {
		if _, ok := candidates[key]; ok {
			continue
		}
		alert.Active = false
		alert.ResolvedAt = now
		alert.LastSeen = now
		m.recentResolved = append(m.recentResolved, *alert)
		delete(m.active, key)
		m.cooldownUntil[key] = at.Add(m.cooldown)
	}

	for _, key := range sortedCandidateKeys(candidates) {
		candidate := candidates[key]
		if existing, ok := m.active[key]; ok {
			existing.LastSeen = now
			existing.Occurrences++
			existing.Message = candidate.Message
			existing.Evidence = mergeAlertEvidence(existing.Evidence, candidate.Evidence)
			if alertSeverityRank(candidate.Severity) > alertSeverityRank(existing.Severity) {
				existing.Severity = candidate.Severity
			}
			continue
		}
		if until, ok := m.cooldownUntil[key]; ok && at.Before(until) {
			suppressed++
			continue
		}
		alert := Alert{
			ID:          "alert:" + candidate.Code + ":" + shortEventHash(key),
			DedupeKey:   key,
			Domain:      candidate.Domain,
			SubjectKey:  candidate.Subject,
			Code:        candidate.Code,
			Severity:    candidate.Severity,
			Message:     candidate.Message,
			FirstSeen:   now,
			LastSeen:    now,
			Active:      true,
			Occurrences: 1,
			Evidence:    candidate.Evidence,
			RuleVersion: alertRuleVersion,
		}
		m.active[key] = &alert
		newAlerts = append(newAlerts, alert)
	}

	m.updateControllers(found, controllers, at)
	m.lastDiscoveryStatus = found.Status
	report := m.reportLocked()
	alerts := m.snapshotLocked()
	report.Active = len(m.active)
	report.Resolved = len(m.recentResolved)
	report.Suppressed = suppressed
	report.State = "ok"
	if m.notifier != nil {
		if err := m.notifier.deliver(newAlerts); err != nil {
			report.State = "delivery_error"
			report.DeliveryFailures = 1
			report.LastError = boundedAlertError(err)
		}
	}
	return report, alerts
}

func (m *alertManager) controllerCandidates(found DiscoveryResult, controllers []Controller, at time.Time) []alertCandidate {
	current := map[string]bool{}
	if found.Status == discoveryOK {
		for _, controller := range controllers {
			if controller.Key != "" {
				current[controller.Key] = true
			}
		}
	}
	candidates := []alertCandidate{}
	for key, since := range m.missingControllers {
		if found.Status == discoveryOK && current[key] {
			continue
		}
		candidates = append(candidates, alertCandidate{
			Code: "controller_disappeared", Domain: DomainController, Subject: key, Severity: "critical",
			Message:  "A monitored controller is absent",
			Evidence: []string{"missing_since=" + since.UTC().Format(time.RFC3339)},
		})
	}
	if found.Status != discoveryOK || !m.baselineControllers {
		return candidates
	}
	for key := range m.seenControllers {
		if !current[key] {
			candidates = append(candidates, alertCandidate{
				Code: "controller_disappeared", Domain: DomainController, Subject: key, Severity: "critical",
				Message:  "A monitored controller is absent",
				Evidence: []string{"missing_since=" + at.UTC().Format(time.RFC3339)},
			})
		}
	}
	for key := range current {
		if _, ok := m.missingControllers[key]; ok {
			candidates = append(candidates, alertCandidate{
				Code: "controller_recovered", Domain: DomainController, Subject: key, Severity: "info",
				Message:  "A previously missing controller is visible again",
				Evidence: []string{"returned_at=" + at.UTC().Format(time.RFC3339)},
			})
		}
	}
	return candidates
}

func (m *alertManager) updateControllers(found DiscoveryResult, controllers []Controller, at time.Time) {
	if found.Status != discoveryOK {
		return
	}
	current := map[string]bool{}
	for _, controller := range controllers {
		if controller.Key != "" {
			current[controller.Key] = true
		}
	}
	if !m.baselineControllers {
		m.seenControllers = current
		m.baselineControllers = true
		return
	}
	for key := range m.seenControllers {
		if !current[key] {
			m.missingControllers[key] = at
			delete(m.seenControllers, key)
		}
	}
	for key := range current {
		delete(m.missingControllers, key)
		m.seenControllers[key] = true
	}
}

func (m *alertManager) reportLocked() AlertReport {
	return AlertReport{
		RuleVersion: alertRuleVersion,
		Enabled:     m.enabled,
		Active:      len(m.active),
		Resolved:    len(m.recentResolved),
		Delivery:    alertDeliveryTarget,
	}
}

func (m *alertManager) snapshotLocked() []Alert {
	alerts := make([]Alert, 0, len(m.active)+len(m.recentResolved))
	for _, alert := range m.active {
		alerts = append(alerts, *alert)
	}
	resolved := m.recentResolved
	if len(resolved) > maxResolvedInPayload {
		resolved = resolved[len(resolved)-maxResolvedInPayload:]
	}
	alerts = append(alerts, resolved...)
	sort.SliceStable(alerts, func(i, j int) bool {
		if alertSeverityRank(alerts[i].Severity) != alertSeverityRank(alerts[j].Severity) {
			return alertSeverityRank(alerts[i].Severity) > alertSeverityRank(alerts[j].Severity)
		}
		if alerts[i].LastSeen != alerts[j].LastSeen {
			return alerts[i].LastSeen > alerts[j].LastSeen
		}
		return alerts[i].DedupeKey < alerts[j].DedupeKey
	})
	return alerts
}

var alertFindingSeverity = map[string]string{
	"multiple_devices_disappear":   "critical",
	"reset_before_disconnect":      "high",
	"phy_errors_with_disconnect":   "high",
	"controller_reset_rediscovery": "warning",
	"pcie_change_instability":      "warning",
	"phy_crc_growth":               "warning",
	"media_errors_without_link":    "warning",
}

func alertSeverityRank(severity string) int {
	switch severity {
	case eventSeverityCritical:
		return 5
	case eventSeverityHigh:
		return 4
	case eventSeverityWarning:
		return 3
	case eventSeverityNotice:
		return 2
	case eventSeverityInfo:
		return 1
	default:
		return 0
	}
}

func mergeAlertEvidence(existing, added []string) []string {
	seen := map[string]bool{}
	result := make([]string, 0, len(existing)+len(added))
	for _, item := range append(append([]string{}, existing...), added...) {
		item = strings.TrimSpace(item)
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		result = append(result, item)
		if len(result) >= maxAlertEvidence {
			break
		}
	}
	return result
}

func sortedCandidateKeys(candidates map[string]alertCandidate) []string {
	keys := make([]string, 0, len(candidates))
	for key := range candidates {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func boundedAlertError(err error) string {
	const limit = 256
	value := err.Error()
	if len(value) > limit {
		return value[:limit]
	}
	return value
}

func hbaAlertMetrics(report AlertReport) []map[string]interface{} {
	return []map[string]interface{}{
		hbaMetric("hba_alerts_active", float64(report.Active), "count"),
		hbaMetric("hba_alerts_resolved_total", float64(report.Resolved), "count"),
		hbaMetric("hba_alerts_suppressed", float64(report.Suppressed), "count"),
		hbaMetric("hba_alert_delivery_failures", float64(report.DeliveryFailures), "count"),
	}
}

func hbaAlertRows(alerts []Alert) [][]string {
	rows := make([][]string, 0, len(alerts))
	for _, alert := range alerts {
		state := "active"
		if !alert.Active {
			state = "resolved"
		}
		rows = append(rows, []string{
			alert.Severity, state, alert.Code, string(alert.Domain), alert.SubjectKey,
			alert.FirstSeen, alert.LastSeen, fmt.Sprintf("%d", alert.Occurrences), alert.Message,
		})
	}
	return rows
}

func hbaAlertReportRows(report AlertReport) [][]string {
	return [][]string{{
		report.RuleVersion, fmt.Sprintf("%t", report.Enabled), report.State,
		fmt.Sprintf("%d", report.Active), fmt.Sprintf("%d", report.Resolved),
		fmt.Sprintf("%d", report.Suppressed), report.Delivery,
		fmt.Sprintf("%d", report.DeliveryFailures), report.LastError,
	}}
}
