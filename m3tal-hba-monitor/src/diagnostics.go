package main

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// Diagnostic rules are versioned so a later rule change is visible in every
// finding it produced. A rule never turns one counter into a definitive fault.
const (
	diagnosticRuleVersion = "hba-monitor.diagnostics/v1"
	diagnosticWindow      = 15 * time.Minute
	maxInconclusiveNotes  = 16
)

// DiagnosticResult is one deterministic rule evaluation. Inconclusive reasons
// are evidence that was real but not strong enough for a finding.
type DiagnosticResult struct {
	RuleVersion  string              `json:"rule_version"`
	Evaluated    int                 `json:"rules_evaluated"`
	Status       string              `json:"status"`
	Findings     []DiagnosticFinding `json:"findings"`
	Inconclusive []string            `json:"inconclusive_reasons,omitempty"`
	Confidence   map[string]int      `json:"confidence_counts,omitempty"`
}

type diagnosticRemoval struct {
	controller string
	subject    string
	at         time.Time
}

type diagnosticAddition struct {
	controller string
	subject    string
	at         time.Time
}

type diagnosticState struct {
	found           DiscoveryResult
	controllers     []Controller
	devices         []StorageDevice
	phys            []SASPhy
	links           []PCIeLinkState
	events          []ControllerEvent
	observedAt      time.Time
	windowStart     time.Time
	removals        map[string][]diagnosticRemoval
	additions       map[string][]diagnosticAddition
	resets          map[string][]time.Time
	risingPHY       map[string][]string
	risingAER       map[string][]string
	linkChanges     map[string]bool
	mediaRising     map[string][]string
	controllerByPCI map[string]string
	inconclusive    []string
}

// evaluateDiagnostics applies the versioned rules to one already-normalized
// pass. It reads only evidence in the pass and its event window; it never
// scans sysfs again.
func evaluateDiagnostics(
	found DiscoveryResult,
	devices []StorageDevice,
	phys []SASPhy,
	links []PCIeLinkState,
	events []ControllerEvent,
	observedAt string,
) DiagnosticResult {
	return evaluateDiagnosticsWithControllers(found, nil, devices, phys, links, events, observedAt)
}

func evaluateDiagnosticsWithControllers(
	found DiscoveryResult,
	controllers []Controller,
	devices []StorageDevice,
	phys []SASPhy,
	links []PCIeLinkState,
	events []ControllerEvent,
	observedAt string,
) DiagnosticResult {
	at, err := time.Parse(time.RFC3339, observedAt)
	if err != nil {
		at = time.Now().UTC()
	}
	state := &diagnosticState{
		found:           found,
		controllers:     controllers,
		devices:         devices,
		phys:            phys,
		links:           links,
		events:          events,
		observedAt:      at,
		windowStart:     at.Add(-diagnosticWindow),
		removals:        map[string][]diagnosticRemoval{},
		additions:       map[string][]diagnosticAddition{},
		resets:          map[string][]time.Time{},
		risingPHY:       map[string][]string{},
		risingAER:       map[string][]string{},
		linkChanges:     map[string]bool{},
		mediaRising:     map[string][]string{},
		controllerByPCI: map[string]string{},
	}
	state.collect()

	findings := []DiagnosticFinding{}
	findings = append(findings, state.ruleMultipleDevicesDisappear()...)
	findings = append(findings, state.ruleResetBeforeDisconnect()...)
	findings = append(findings, state.ruleControllerResetRediscovery()...)
	findings = append(findings, state.rulePCIeChangeInstability()...)
	findings = append(findings, state.rulePHYErrorsWithDisconnect()...)
	findings = append(findings, state.ruleCRCWithoutControllerErrors()...)
	findings = append(findings, state.ruleMediaErrorsWithoutLink()...)
	state.ruleLimitedLinkOnly()

	findings = dedupeFindings(findings)
	sort.SliceStable(findings, func(i, j int) bool {
		if findings[i].Code != findings[j].Code {
			return findings[i].Code < findings[j].Code
		}
		if findings[i].SubjectKey != findings[j].SubjectKey {
			return findings[i].SubjectKey < findings[j].SubjectKey
		}
		return findings[i].ID < findings[j].ID
	})
	if len(state.inconclusive) > maxInconclusiveNotes {
		state.inconclusive = state.inconclusive[:maxInconclusiveNotes]
	}
	sort.Strings(state.inconclusive)

	status := "none"
	if len(findings) > 0 {
		status = "findings"
	} else if len(state.inconclusive) > 0 {
		status = "inconclusive"
	}
	confidence := map[string]int{}
	for _, finding := range findings {
		confidence[finding.Confidence]++
	}
	return DiagnosticResult{
		RuleVersion:  diagnosticRuleVersion,
		Evaluated:    7,
		Status:       status,
		Findings:     findings,
		Inconclusive: state.inconclusive,
		Confidence:   confidence,
	}
}

func (s *diagnosticState) collect() {
	for _, controller := range s.controllers {
		for _, reference := range controller.Identity.Transient {
			if reference.Kind == transientKindPCIAddress && reference.Value != "" {
				s.controllerByPCI[reference.Value] = controller.Key
			}
		}
	}
	devicesByKey := map[string]StorageDevice{}
	for _, device := range s.devices {
		devicesByKey[device.Key] = device
		if delta := trendDelta(device.Health.SASSCSI.CounterTrends["media_errors"]); delta > 0 {
			s.mediaRising[device.ControllerKey] = append(s.mediaRising[device.ControllerKey],
				fmt.Sprintf("%s media_errors=%.0f", device.Key, delta))
		}
	}
	for _, phy := range s.phys {
		for name, trend := range phy.CounterTrends {
			if delta := trendDelta(trend); delta > 0 {
				s.risingPHY[phy.ControllerKey] = append(s.risingPHY[phy.ControllerKey],
					fmt.Sprintf("%s %s=%.0f", phy.Key, name, delta))
			}
		}
	}
	for _, link := range s.links {
		if link.Changed {
			s.linkChanges[link.ControllerKey] = true
		}
		if delta := trendDelta(link.CounterTrends["correctable"]); delta > 0 {
			s.risingAER[link.ControllerKey] = append(s.risingAER[link.ControllerKey],
				fmt.Sprintf("%s aer_correctable=%.0f", link.ControllerKey, delta))
		}
		if delta := trendDelta(link.CounterTrends["uncorrectable"]); delta > 0 {
			s.risingAER[link.ControllerKey] = append(s.risingAER[link.ControllerKey],
				fmt.Sprintf("%s aer_uncorrectable=%.0f", link.ControllerKey, delta))
		}
	}

	for _, change := range s.found.DriveChanges {
		at, err := time.Parse(time.RFC3339, change.ChangedAt)
		if err != nil || at.Before(s.windowStart) || at.After(s.observedAt.Add(time.Second)) {
			continue
		}
		controller := s.controllerByPCI[change.PCIAddress]
		if controller == "" {
			controller = devicesByKey[change.SubjectKey].ControllerKey
		}
		if controller == "" {
			continue
		}
		switch change.Kind {
		case driveChangeRemoved:
			s.removals[controller] = append(s.removals[controller], diagnosticRemoval{
				controller: controller, subject: change.SubjectKey, at: at,
			})
		case driveChangeAdded, driveChangeRediscovered:
			s.additions[controller] = append(s.additions[controller], diagnosticAddition{
				controller: controller, subject: change.SubjectKey, at: at,
			})
		}
	}
	for _, change := range s.found.Topology.Changes {
		if change.Kind != "device_removed" {
			continue
		}
		at, err := time.Parse(time.RFC3339, change.ChangedAt)
		if err != nil || at.Before(s.windowStart) || at.After(s.observedAt.Add(time.Second)) {
			continue
		}
		controller := controllerFromTopologySubject(change.SubjectKey, devicesByKey, s.controllerByPCI)
		if controller == "" {
			continue
		}
		s.removals[controller] = append(s.removals[controller], diagnosticRemoval{
			controller: controller, subject: change.SubjectKey, at: at,
		})
	}

	for _, event := range s.events {
		at, ok := diagnosticEventTime(event, s.observedAt)
		if !ok || at.Before(s.windowStart) || at.After(s.observedAt.Add(time.Second)) {
			continue
		}
		controller := event.ControllerKey
		if controller == "" && event.DeviceKey != "" {
			controller = devicesByKey[event.DeviceKey].ControllerKey
		}
		switch event.Type {
		case eventTypeControllerReset:
			if controller != "" {
				s.resets[controller] = append(s.resets[controller], at)
			}
		case eventTypeDeviceRemoved:
			if controller != "" {
				subject := event.DeviceKey
				if subject == "" {
					subject = event.ID
				}
				s.removals[controller] = append(s.removals[controller], diagnosticRemoval{
					controller: controller, subject: subject, at: at,
				})
			}
		case eventTypeDeviceAdded:
			if controller != "" {
				subject := event.DeviceKey
				if subject == "" {
					subject = event.ID
				}
				s.additions[controller] = append(s.additions[controller], diagnosticAddition{
					controller: controller, subject: subject, at: at,
				})
			}
		}
	}
	for controller := range s.risingPHY {
		if len(s.removals[controller]) == 0 && len(s.resets[controller]) == 0 {
			s.addInconclusive(controller +
				": PHY counters are rising, but no disconnect or reset corroborates a link fault")
		}
	}
	for controller := range s.risingAER {
		if !s.linkChanges[controller] && len(s.removals[controller]) == 0 && len(s.resets[controller]) == 0 {
			s.addInconclusive(controller +
				": AER counters are rising, but no link change, disconnect or reset corroborates instability")
		}
	}
}

func (s *diagnosticState) addInconclusive(reason string) {
	for _, existing := range s.inconclusive {
		if existing == reason {
			return
		}
	}
	s.inconclusive = append(s.inconclusive, reason)
}

func measurementDelta(measurement Measurement) float64 {
	if !measurement.Available() || measurement.Value == nil {
		return 0
	}
	return *measurement.Value
}

func trendDelta(trend CounterTrend) float64 {
	if trend.Delta == nil || trend.State != counterStateOK && trend.State != counterStateWrap {
		return 0
	}
	return *trend.Delta
}

func diagnosticEventTime(event ControllerEvent, fallback time.Time) (time.Time, bool) {
	at, err := time.Parse(time.RFC3339, event.ObservedAt)
	if err != nil {
		return fallback, false
	}
	return at, true
}

func controllerFromTopologySubject(subject string, devicesByKey map[string]StorageDevice, controllerByPCI map[string]string) string {
	if device, ok := devicesByKey[subject]; ok {
		return device.ControllerKey
	}
	// A topology device key is device:<controller-pci>:<kernel-name>. The PCI
	// address itself contains colons, so split at the last colon.
	if strings.HasPrefix(subject, "device:") {
		rest := strings.TrimPrefix(subject, "device:")
		if index := strings.LastIndex(rest, ":"); index > 0 {
			if controller := controllerByPCI[rest[:index]]; controller != "" {
				return controller
			}
		}
	}
	// Device keys are stable observation keys and can be embedded in a
	// topology key. Match only a whole suffix, never a loose substring.
	bestKey, bestController := "", ""
	for key, device := range devicesByKey {
		if key == "" || device.ControllerKey == "" {
			continue
		}
		if subject != key && !strings.HasSuffix(subject, ":"+key) {
			continue
		}
		if len(key) > len(bestKey) {
			bestKey, bestController = key, device.ControllerKey
		}
	}
	return bestController
}

func (s *diagnosticState) ruleMultipleDevicesDisappear() []DiagnosticFinding {
	findings := []DiagnosticFinding{}
	for controller, removals := range s.removals {
		subjects := uniqueRemovalSubjects(removals)
		if len(subjects) < 2 {
			continue
		}
		evidence := []string{"disconnected_devices=" + strings.Join(subjects, ","), "window=" + s.windowStart.Format(time.RFC3339) + ".." + s.observedAt.Format(time.RFC3339)}
		findings = append(findings, s.finding(
			"multiple_devices_disappear", DomainController, "high", "high", controller,
			fmt.Sprintf("%d devices behind one controller disappeared inside the evidence window", len(subjects)),
			evidence,
			[]string{"controller or backplane fault", "power or cabling event", "expander failure", "planned maintenance"},
			[]string{"check controller health and kernel log", "check power and cabling to the enclosure", "inspect expander PHY state"},
		))
	}
	return findings
}

func uniqueRemovalSubjects(removals []diagnosticRemoval) []string {
	seen := map[string]bool{}
	subjects := []string{}
	for _, removal := range removals {
		if removal.subject == "" || seen[removal.subject] {
			continue
		}
		seen[removal.subject] = true
		subjects = append(subjects, removal.subject)
	}
	sort.Strings(subjects)
	return subjects
}

func (s *diagnosticState) ruleResetBeforeDisconnect() []DiagnosticFinding {
	findings := []DiagnosticFinding{}
	for controller, removals := range s.removals {
		if len(s.resets[controller]) == 0 {
			continue
		}
		for _, removal := range removals {
			for _, reset := range s.resets[controller] {
				if reset.After(removal.at) {
					continue
				}
				findings = append(findings, s.finding(
					"reset_before_disconnect", DomainController, "high", "medium", controller,
					"A controller reset preceded a device disconnect",
					[]string{
						"reset_at=" + reset.UTC().Format(time.RFC3339),
						"disconnect_at=" + removal.at.UTC().Format(time.RFC3339),
						"device=" + removal.subject,
					},
					[]string{"controller firmware or driver fault", "link or backplane fault", "device fault", "power event"},
					[]string{"check controller firmware and driver messages", "inspect the device and its cabling", "compare other devices on the controller"},
				))
				break
			}
		}
	}
	return findings
}

func (s *diagnosticState) ruleControllerResetRediscovery() []DiagnosticFinding {
	findings := []DiagnosticFinding{}
	for controller, resets := range s.resets {
		additions := s.additions[controller]
		if len(additions) == 0 {
			continue
		}
		for _, reset := range resets {
			matched := false
			for _, addition := range additions {
				if addition.at.Before(reset) {
					continue
				}
				matched = true
				break
			}
			if !matched {
				continue
			}
			findings = append(findings, s.finding(
				"controller_reset_rediscovery", DomainController, "warning", "medium", controller,
				"A controller reset was followed by device rediscovery",
				[]string{
					"reset_at=" + reset.UTC().Format(time.RFC3339),
					"rediscovered_devices=" + fmt.Sprintf("%d", len(additions)),
				},
				[]string{"transient controller reset", "firmware or driver fault", "power or link event"},
				[]string{"check controller reset counters", "review driver and firmware messages", "watch for a repeated reset"},
			))
			break
		}
	}
	return findings
}

func (s *diagnosticState) rulePCIeChangeInstability() []DiagnosticFinding {
	findings := []DiagnosticFinding{}
	for controller := range s.linkChanges {
		corroborated := len(s.risingAER[controller]) > 0 ||
			len(s.removals[controller]) > 0 || len(s.resets[controller]) > 0
		if !corroborated {
			continue
		}
		evidence := []string{"negotiated_link_changed=true"}
		evidence = append(evidence, s.risingAER[controller]...)
		findings = append(findings, s.finding(
			"pcie_change_instability", DomainPCIe, "warning", "medium", controller,
			"A negotiated PCIe link changed during observed instability",
			evidence,
			[]string{"link retraining or power management", "slot or riser contact", "controller thermal state", "upstream port limit"},
			[]string{"check the link capability and negotiated values", "reseat the card and riser", "check AER counters and temperature"},
		))
	}
	return findings
}

func (s *diagnosticState) rulePHYErrorsWithDisconnect() []DiagnosticFinding {
	findings := []DiagnosticFinding{}
	for controller, evidence := range s.risingPHY {
		if len(s.removals[controller]) == 0 {
			continue
		}
		message := "SAS PHY counters are rising near a device disconnect"
		findings = append(findings, s.finding(
			"phy_errors_with_disconnect", DomainSASPHY, "high", "medium", controller,
			message,
			append(evidence, "disconnects="+strings.Join(uniqueRemovalSubjects(s.removals[controller]), ",")),
			[]string{"cable or backplane fault", "expander fault", "drive fault", "transient reset"},
			[]string{"check the SAS cable and backplane", "compare counters on all PHYs", "move the drive to a known-good port"},
		))
	}
	return findings
}

func (s *diagnosticState) ruleCRCWithoutControllerErrors() []DiagnosticFinding {
	findings := []DiagnosticFinding{}
	for controller, evidence := range s.risingPHY {
		if len(s.risingAER[controller]) > 0 || len(s.resets[controller]) > 0 {
			continue
		}
		if !phyHasCRCGrowth(evidence) {
			continue
		}
		findings = append(findings, s.finding(
			"phy_crc_growth", DomainSASPHY, "warning", "low", controller,
			"SAS PHY error counters are growing without controller or PCIe errors",
			evidence,
			[]string{"cable or connector degradation", "expander or backplane issue", "drive-side link problem", "old accumulated counters"},
			[]string{"confirm the counters grow across two samples", "check the cable and connector", "inspect the drive on that PHY"},
		))
	}
	return findings
}

func phyHasCRCGrowth(evidence []string) bool {
	for _, item := range evidence {
		if strings.Contains(item, "disparity_errors=") ||
			strings.Contains(item, "invalid_dwords=") ||
			strings.Contains(item, "loss_of_sync=") {
			return true
		}
	}
	return false
}

func (s *diagnosticState) ruleMediaErrorsWithoutLink() []DiagnosticFinding {
	findings := []DiagnosticFinding{}
	for controller, evidence := range s.mediaRising {
		if len(s.risingPHY[controller]) > 0 || len(s.risingAER[controller]) > 0 || len(s.resets[controller]) > 0 {
			s.addInconclusive(controller +
				": drive media errors and link errors are both present; the cause is unresolved")
			continue
		}
		findings = append(findings, s.finding(
			"media_errors_without_link", DomainSASSCSI, "warning", "medium", controller,
			"Drive media errors are rising without link or controller errors",
			evidence,
			[]string{"drive media degradation", "drive firmware issue", "background media scan", "bad sector remapping"},
			[]string{"check the drive SMART and error counters", "run a read scan during a maintenance window", "plan drive replacement if errors keep growing"},
		))
	}
	return findings
}

func (s *diagnosticState) ruleLimitedLinkOnly() {
	for _, link := range s.links {
		if link.State != pcieLinkLimited {
			continue
		}
		if len(s.risingAER[link.ControllerKey]) > 0 || s.linkChanges[link.ControllerKey] ||
			len(s.removals[link.ControllerKey]) > 0 || len(s.resets[link.ControllerKey]) > 0 {
			continue
		}
		s.addInconclusive(link.ControllerKey +
			": the negotiated link is below capability, but no change or error corroborates a fault")
	}
}

func dedupeFindings(findings []DiagnosticFinding) []DiagnosticFinding {
	seen := map[string]bool{}
	result := []DiagnosticFinding{}
	for _, finding := range findings {
		key := finding.Code + "|" + finding.SubjectKey
		if seen[key] {
			continue
		}
		seen[key] = true
		result = append(result, finding)
	}
	return result
}

func (s *diagnosticState) finding(
	code string,
	domain HealthDomain,
	severity, confidence, subject, message string,
	evidence, alternatives, checks []string,
) DiagnosticFinding {
	windowStart := s.windowStart.UTC().Format(time.RFC3339)
	windowEnd := s.observedAt.UTC().Format(time.RFC3339)
	return DiagnosticFinding{
		ID:                "finding:" + code + ":" + shortEventHash(subject+"|"+windowStart+"|"+diagnosticRuleVersion),
		Domain:            domain,
		Code:              code,
		Severity:          severity,
		SubjectKey:        subject,
		Message:           message,
		Evidence:          evidence,
		Confidence:        confidence,
		Alternatives:      alternatives,
		RecommendedChecks: checks,
		WindowStart:       windowStart,
		WindowEnd:         windowEnd,
		RuleVersion:       diagnosticRuleVersion,
		ObservedAt:        windowEnd,
		Availability:      AvailabilityOK,
	}
}

// hbaFindingRows renders the findings for the collector.
func hbaFindingRows(findings []DiagnosticFinding) [][]string {
	rows := make([][]string, 0, len(findings))
	for _, finding := range findings {
		rows = append(rows, []string{
			finding.ObservedAt, string(finding.Domain), finding.Code, finding.Severity,
			finding.Confidence, finding.SubjectKey, finding.Message,
		})
	}
	return rows
}

func hbaFindingMetrics(result DiagnosticResult) []map[string]interface{} {
	counts := map[string]int{}
	for _, finding := range result.Findings {
		counts[finding.Severity]++
	}
	return []map[string]interface{}{
		hbaMetric("hba_diagnostic_findings_total", float64(len(result.Findings)), "count"),
		hbaMetric("hba_diagnostic_critical_total", float64(counts[eventSeverityCritical]), "count"),
		hbaMetric("hba_diagnostic_high_total", float64(counts[eventSeverityHigh]), "count"),
		hbaMetric("hba_diagnostic_warning_total", float64(counts[eventSeverityWarning]), "count"),
		hbaMetric("hba_diagnostic_inconclusive_total", float64(len(result.Inconclusive)), "count"),
	}
}

func hbaDiagnosticRows(result DiagnosticResult) [][]string {
	return [][]string{{
		result.RuleVersion, fmt.Sprintf("%d", result.Evaluated), result.Status,
		fmt.Sprintf("%d", len(result.Findings)), fmt.Sprintf("%d", len(result.Inconclusive)),
	}}
}
