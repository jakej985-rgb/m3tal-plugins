package main

import (
	"context"
	"errors"
	"io/fs"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestJournalSinceArgumentUsesAbsoluteUnixTime(t *testing.T) {
	at := time.Date(2026, 12, 9, 12, 0, 0, 0, time.FixedZone("UTC+5", 5*60*60))
	if got := journalSinceArgument(at); got != "--since=@1796799600" {
		t.Fatalf("journal since = %q", got)
	}
}

func eventTestResult() DiscoveryResult {
	return DiscoveryResult{
		Timestamp: "2026-12-09T12:00:00Z",
		Adapters: []Adapter{{
			PCIAddress: "0000:03:00.0",
			Family:     familySAS2308,
			Supported:  true,
			SASAddress: Field{Value: "0x56c92bf000048d31", State: stateOK},
			Hosts:      []string{"host0"},
		}},
		Devices: []BlockDevice{{
			KernelName:  "sdb",
			SCSIAddress: "0:0:0:0",
			HostName:    "host0",
			PCIAddress:  "0000:03:00.0",
			DeviceType:  Field{Value: "0", State: stateOK},
			DriveEvidence: DriveEvidence{
				Attachment: driveAttachmentHBA,
				Protocol:   driveProtocolSAS,
			},
			WWID:       Field{Value: "5000c500a1b2c3d4", State: stateOK},
			SASAddress: Field{Value: "0x5000c500a1b2c3d4", State: stateOK},
		}},
	}
}

func journalLine(cursor, micros, message, priority string) string {
	return `{"__CURSOR":"` + cursor + `","__REALTIME_TIMESTAMP":"` + micros +
		`","MESSAGE":"` + message + `","PRIORITY":"` + priority + `"}`
}

func TestParseJournalEventsNormalizesAndAssociates(t *testing.T) {
	found := eventTestResult()
	index := buildEventIndex(found, found.Timestamp)
	data := strings.Join([]string{
		journalLine("c1", "1765281600000000", "mpt3sas_cm0: host0: SAS host reset", "3"),
		journalLine("c2", "1765281601000000", "scsi host0: aborting command due to timeout", "4"),
		journalLine("c3", "1765281602000000", "/dev/sdb: device removed", "3"),
		journalLine("c4", "1765281603000000", "0000:03:00.0: PCIe Bus Error: severity=Uncorrected (Fatal)", "3"),
		journalLine("c5", "1765281604000000", "sas phy-0:3: loss of dword synchronization", "4"),
		journalLine("c6", "1765281605000000", "something unexpected happened", "6"),
		journalLine("c7", "not-a-time", "sd 0:0:0:0: [sdb] attached", "4"),
		`{"__CURSOR":"bad","MESSAGE":`,
	}, "\n")

	events, unclassified, malformed := parseJournalEvents([]byte(data), time.Unix(1765281600, 0), index)
	if len(events) != 7 {
		t.Fatalf("events = %d, want 7: %#v", len(events), events)
	}
	if unclassified != 1 {
		t.Fatalf("unclassified = %d, want 1", unclassified)
	}
	if malformed != 1 {
		t.Fatalf("malformed = %d, want 1", malformed)
	}

	byType := map[string]ControllerEvent{}
	for _, event := range events {
		byType[event.Type] = event
	}
	if event := byType[eventTypeControllerReset]; event.ControllerKey == "" {
		t.Fatalf("controller reset lost its controller association: %#v", event)
	}
	if event := byType[eventTypeSCSITimeout]; event.ControllerKey == "" {
		t.Fatalf("SCSI timeout lost its controller association: %#v", event)
	}
	if event := byType[eventTypeDeviceRemoved]; event.DeviceKey == "" {
		t.Fatalf("device removal lost its device association: %#v", event)
	} else if !strings.HasPrefix(event.DeviceKey, "device:wwid:") {
		t.Fatalf("device key = %q, want a stable identity", event.DeviceKey)
	}
	if event := byType[eventTypePCIeAER]; event.ControllerKey == "" || event.Severity != eventSeverityHigh {
		t.Fatalf("AER event = %#v, want a high-severity controller event", event)
	}
	if event := byType[eventTypePHYTransition]; event.ControllerKey == "" {
		t.Fatalf("PHY event lost its controller association: %#v", event)
	}
	if event := byType[eventTypeUnclassified]; event.Severity != eventSeverityInfo {
		t.Fatalf("unclassified event = %#v, want info severity", event)
	}
	attached := byType[eventTypeDeviceAdded]
	if attached.Availability != AvailabilityMalformed {
		t.Fatalf("bad timestamp availability = %q, want malformed", attached.Availability)
	}
	if _, err := time.Parse(time.RFC3339, attached.ObservedAt); err != nil {
		t.Fatalf("bad timestamp was not replaced with a real observation time: %q", attached.ObservedAt)
	}
}

func TestParseJournalEventsKeepsAmbiguousAssociationsEmpty(t *testing.T) {
	found := eventTestResult()
	found.Adapters = append(found.Adapters, Adapter{
		PCIAddress: "0000:04:00.0",
		SASAddress: Field{Value: "0x56c92bf000048d32", State: stateOK},
		Hosts:      []string{"host1"},
	})
	index := buildEventIndex(found, found.Timestamp)
	data := journalLine("c1", "1765281600000000",
		"controller 0x56c92bf000048d31 and 0x56c92bf000048d32 both reset", "3")

	events, _, _ := parseJournalEvents([]byte(data), time.Unix(1765281600, 0), index)
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1", len(events))
	}
	if events[0].ControllerKey != "" {
		t.Fatalf("ambiguous controller association = %q, want empty", events[0].ControllerKey)
	}
	if !containsAny(strings.Join(events[0].Evidence, ","), "controller_association=ambiguous") {
		t.Fatalf("ambiguity is not recorded: %#v", events[0].Evidence)
	}
}

func TestParseJournalEventsDoesNotClaimUnrelatedHardware(t *testing.T) {
	found := eventTestResult()
	index := buildEventIndex(found, found.Timestamp)
	data := journalLine("c1", "1765281600000000", "0000:04:00.0: PCIe Bus Error", "4")

	events, _, _ := parseJournalEvents([]byte(data), time.Unix(1765281600, 0), index)
	if len(events) != 1 || events[0].ControllerKey != "" {
		t.Fatalf("unrelated PCI address was claimed: %#v", events)
	}
}

type fakeEventReader struct {
	reads []journalRead
	calls int
}

func (f *fakeEventReader) Read(context.Context, time.Time) journalRead {
	read := journalRead{}
	if f.calls < len(f.reads) {
		read = f.reads[f.calls]
	}
	f.calls++
	return read
}

func TestEventHistoryPollsAndDeduplicatesByCursor(t *testing.T) {
	found := eventTestResult()
	line := journalLine("same-cursor", "1765281600000000", "mpt3sas_cm0: SAS host reset", "3")
	reader := &fakeEventReader{reads: []journalRead{
		{data: []byte(line)},
		{data: []byte(line)},
	}}
	history := newEventHistory()
	history.setReader(reader)
	settings := defaultHbaSettings()
	settings.EventInterval = "1ms"
	now := time.Unix(1765281600, 0)

	events, report := history.poll(settings, found, now)
	if len(events) != 1 || report.Events != 1 {
		t.Fatalf("first poll = %d events, report %#v", len(events), report)
	}
	events, report = history.poll(settings, found, now.Add(time.Second))
	if len(events) != 1 {
		t.Fatalf("duplicate cursor produced %d events, want 1", len(events))
	}
	if report.State != stateOK {
		t.Fatalf("report state = %q, want ok", report.State)
	}
}

func TestEventHistoryKeepsPermissionFailureNonFatal(t *testing.T) {
	found := eventTestResult()
	reader := &fakeEventReader{reads: []journalRead{{
		err:    errors.New("exit status 1"),
		stderr: "Failed to open journal: Permission denied",
	}}}
	history := newEventHistory()
	history.setReader(reader)
	settings := defaultHbaSettings()
	settings.EventInterval = "1ms"

	events, report := history.poll(settings, found, time.Unix(1765281600, 0))
	if len(events) != 0 {
		t.Fatalf("permission failure returned events: %#v", events)
	}
	if report.State != statePermissionDenied {
		t.Fatalf("report state = %q, want permission_denied", report.State)
	}
}

func TestEventHistoryReportsMissingJournalAndDisabledCollection(t *testing.T) {
	found := eventTestResult()
	history := newEventHistory()
	history.setReader(&fakeEventReader{reads: []journalRead{{err: fs.ErrNotExist}}})
	settings := defaultHbaSettings()
	settings.EventInterval = "1ms"

	_, report := history.poll(settings, found, time.Unix(1765281600, 0))
	if report.State != stateMissing {
		t.Fatalf("missing journal state = %q", report.State)
	}

	settings.CollectEvents = false
	_, report = history.poll(settings, found, time.Unix(1765281601, 0))
	if report.State != eventStateDisabled {
		t.Fatalf("disabled state = %q", report.State)
	}
}

func TestEventHistoryBoundsTheRing(t *testing.T) {
	found := eventTestResult()
	lines := []string{}
	for index := 0; index < maxStoredKernelEvents+10; index++ {
		lines = append(lines, journalLine(
			"cursor-"+strconv.Itoa(index),
			strconv.FormatInt(1765281600+int64(index), 10)+"000000",
			"mpt3sas_cm0: SAS host reset",
			"3",
		))
	}
	history := newEventHistory()
	history.setReader(&fakeEventReader{reads: []journalRead{{data: []byte(strings.Join(lines, "\n"))}}})
	settings := defaultHbaSettings()
	settings.EventInterval = "1ms"

	events, _ := history.poll(settings, found, time.Unix(1765281600, 0))
	if len(events) != maxStoredKernelEvents {
		t.Fatalf("ring size = %d, want %d", len(events), maxStoredKernelEvents)
	}
}

func TestCollectResponseIncludesKernelEvents(t *testing.T) {
	found := eventTestResult()
	event := ControllerEvent{
		ID: "event:1", DedupeKey: "c1", Type: eventTypeControllerReset,
		Severity: eventSeverityHigh, Source: eventSourceJournal,
		Message: "reset", ObservedAt: found.Timestamp, Availability: AvailabilityOK,
	}
	report := EventSourceReport{
		Source: eventSourceJournal, State: statePermissionDenied,
		Detail: "denied", Events: 1, PolledAt: found.Timestamp,
	}
	response := collectResponseWithHealthAndEvents(
		defaultHbaSettings(), &collectClock{}, found, nil, []ControllerEvent{event}, report,
	)
	telemetry, _ := response["telemetry"].(map[string]interface{})
	observations, _ := telemetry["observations"].(ObservationSet)
	if len(observations.Events) != 1 || observations.Summary.Events != 1 {
		t.Fatalf("observations events = %d, summary = %d", len(observations.Events), observations.Summary.Events)
	}
	if source, _ := telemetry["event_source"].(EventSourceReport); source.State != statePermissionDenied {
		t.Fatalf("event source report = %#v", source)
	}
	tables, _ := response["tables"].([]map[string]interface{})
	foundEvents := false
	for _, table := range tables {
		if table["id"] == "hba_events" {
			foundEvents = true
		}
	}
	if !foundEvents {
		t.Fatalf("collect response has no hba_events table")
	}
}
