package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func simBaselineFixture(maxSpeed, maxWidth, curSpeed, curWidth string, aerCorr, invalidDW string) *fixtureSysfs {
	f := driveFixture()
	pciBase := pciDevicesDir + "/0000:03:00.0"
	f.file(pciBase+"/max_link_speed", maxSpeed+"\n")
	f.file(pciBase+"/max_link_width", maxWidth+"\n")
	f.file(pciBase+"/current_link_speed", curSpeed+"\n")
	f.file(pciBase+"/current_link_width", curWidth+"\n")
	f.file(pciBase+"/aer_dev_correctable", "TOTAL_ERR_COR "+aerCorr+"\n")
	f.file(pciBase+"/aer_dev_fatal", "TOTAL_ERR_FATAL 0\n")
	f.file(pciBase+"/aer_dev_nonfatal", "TOTAL_ERR_NONFATAL 0\n")
	phyBase := addSASPHYRecord(f, "phy-0:0", "0x56c92bf000048d31", "6.0 Gbit", 0)
	f.file(phyBase+"/invalid_dword_count", invalidDW+"\n")
	return f
}

func resetSimTrackers() {
	pcieHistory = newPCIeTracker()
	topologyHistory = newTopologyTracker()
	driveHistory = newDriveTracker()
	sasHealthHistory = newSASHealthCache()
	kernelEventHistory = newEventHistory()
	hbaCounters = newCounterTracker(32, 30*time.Second, 3)
	hbaAlerts.reset()
}

func runSimPass(t *testing.T, f *fixtureSysfs, at time.Time, store *historyStore, events []ControllerEvent) ObservationSet {
	t.Helper()
	found := discoverHardware(f, at, "linux")
	pcieHistory.observe(found.Adapters, at)
	topologyHistory.observe(&found.Topology, at)
	found.DriveChanges = driveHistory.observe(found.Devices, drivePassComplete(found), at)
	obs := buildObservationSetWithHealthAndEvents(found, nil, events)
	if store != nil {
		store.Record(historyRecordFromCollect(defaultHbaSettings(), found, events, EventSourceReport{
			Source: eventSourceJournal, State: stateOK, Events: len(events),
		}, obs))
	}
	return obs
}

func TestSimulationControllerDisappearDowngradeAndRestart(t *testing.T) {
	resetSimTrackers()
	defer resetSimTrackers()

	dbPath := filepath.Join(t.TempDir(), historyFileName)
	store, err := openHistoryStore(dbPath, 30)
	if err != nil {
		t.Fatalf("open temp history store: %v", err)
	}
	t0 := time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC)

	// Pass 1: healthy Gen3 x8 baseline.
	f1 := simBaselineFixture("8.0 GT/s PCIe", "8", "8.0 GT/s PCIe", "8", "10", "5")
	obs1 := runSimPass(t, f1, t0, store, nil)
	if len(obs1.Controllers) != 1 || obs1.PCIeLinks[0].State != pcieLinkOK {
		t.Fatalf("pass 1 unexpected controller/link: %#v %#v", obs1.Controllers, obs1.PCIeLinks)
	}
	if len(obs1.StorageDevices) != 2 {
		t.Fatalf("pass 1 expected 2 HBA drives, got %d", len(obs1.StorageDevices))
	}

	// Pass 2: PCIe downgraded to Gen2 x4, AER rises from 10 -> 14, invalid_dwords 5 -> 9, /dev/sdb renumbered to /dev/sdz.
	f2 := simBaselineFixture("8.0 GT/s PCIe", "8", "5.0 GT/s PCIe", "4", "14", "9")
	delete(f2.dirs, blockDevicesDir+"/sdb")
	addDriveRecord(f2, driveRecord{
		KernelName: "sdz", SCSIAddress: "0:0:0:0", Vendor: "SEAGATE",
		Model: "ST4000NM0035", Serial: "Z1Z2ABCD", WWID: "5000c500a1b2c3d4", Size: "7814037168",
	})
	// Rebuild block dir listing cleanly without sdb.
	kept := []string{}
	for _, name := range f2.dirs[blockDevicesDir] {
		if name != "sdb" {
			kept = append(kept, name)
		}
	}
	f2.dirs[blockDevicesDir] = kept
	obs2 := runSimPass(t, f2, t0.Add(30*time.Second), store, nil)
	if obs2.PCIeLinks[0].State != pcieLinkLimited || !obs2.PCIeLinks[0].Changed {
		t.Fatalf("pass 2 expected limited+changed PCIe link: %#v", obs2.PCIeLinks[0])
	}
	// Stable ID must stay intact across /dev/sdb -> /dev/sdz renumbering.
	foundSDZ := false
	for _, dev := range obs2.StorageDevices {
		if dev.LinuxPath == "/dev/sdz" {
			foundSDZ = true
			if !dev.PathChanged || dev.PreviousLinuxPath != "/dev/sdb" {
				t.Fatalf("expected path change /dev/sdb -> /dev/sdz, got %#v", dev)
			}
		}
	}
	if !foundSDZ {
		t.Fatalf("renumbered /dev/sdz missing from observations: %#v", obs2.StorageDevices)
	}

	// Pass 3: counter reset (14 -> 2, 9 -> 1) must never produce a negative delta.
	f3 := simBaselineFixture("8.0 GT/s PCIe", "8", "8.0 GT/s PCIe", "8", "2", "1")
	obs3 := runSimPass(t, f3, t0.Add(60*time.Second), store, nil)
	if obs3.PCIeLinks[0].AER.Correctable.DeltaState != aerDeltaReset {
		t.Fatalf("expected AER reset state on decrease, got %#v", obs3.PCIeLinks[0].AER.Correctable)
	}
	if obs3.PCIeLinks[0].AER.Correctable.Delta.Value != nil {
		t.Fatalf("reset must not emit numeric negative delta: %#v", obs3.PCIeLinks[0].AER.Correctable.Delta)
	}

	// Pass 4: controller disappears completely -> critical/missing alert raised.
	f4 := newFixture()
	obs4 := runSimPass(t, f4, t0.Add(90*time.Second), store, nil)
	if len(obs4.Controllers) != 0 {
		t.Fatalf("expected 0 controllers when removed, got %#v", obs4.Controllers)
	}
	hasMissingAlert := false
	for _, a := range obs4.Alerts {
		if a.Active && a.Domain == DomainController && a.Severity == "critical" {
			hasMissingAlert = true
		}
	}
	if !hasMissingAlert {
		t.Fatalf("expected active critical controller alert on disappearance, got %#v", obs4.Alerts)
	}

	// Simulate collector crash/restart: flush, close, reset memory trackers, reopen SQLite DB.
	if !store.flush(5 * time.Second) {
		t.Fatal("flush timed out")
	}
	store.Close()
	resetSimTrackers()

	reopened, err := openHistoryStore(dbPath, 30)
	if err != nil {
		t.Fatalf("reopen history store after restart: %v", err)
	}
	defer reopened.Close()
	if got := historyRowCount(t, reopened.db, "passes"); got != 4 {
		t.Fatalf("persisted passes after restart = %d, want 4", got)
	}
	// First pass after restart starts fresh at baseline.
	obsAfter := runSimPass(t, f1, t0.Add(120*time.Second), reopened, nil)
	if obsAfter.PCIeLinks[0].AER.Correctable.DeltaState != aerDeltaBaseline {
		t.Fatalf("first pass after restart should be baseline, got %#v", obsAfter.PCIeLinks[0].AER.Correctable)
	}
}

func TestSimulationIsolatedCounterNeverProducesHighConfidenceFailure(t *testing.T) {
	resetSimTrackers()
	defer resetSimTrackers()

	t0 := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
	runSimPass(t, simBaselineFixture("8.0 GT/s PCIe", "8", "8.0 GT/s PCIe", "8", "0", "0"), t0, nil, nil)
	obs := runSimPass(t, simBaselineFixture("8.0 GT/s PCIe", "8", "8.0 GT/s PCIe", "8", "0", "3"), t0.Add(30*time.Second), nil, nil)
	if len(obs.SASPHYs) != 1 || obs.SASPHYs[0].InvalidDWORDs.Value == nil || *obs.SASPHYs[0].InvalidDWORDs.Value != 3 {
		t.Fatalf("expected populated PHY with invalid_dwords=3, got %#v", obs.SASPHYs)
	}
	for _, finding := range obs.Findings {
		if finding.Confidence == "high" {
			t.Fatalf("isolated counter bump must never yield high-confidence hardware failure: %#v", finding)
		}
	}
}

func TestSimulationSmartctlAndJournalFaultInjection(t *testing.T) {
	dev := sasHealthTestDevice()
	at := sasHealthTestObservedAt()

	faults := []struct {
		name      string
		res       commandResult
		wantAvail Availability
	}{
		{"missing smartctl", commandResult{err: fs.ErrNotExist}, AvailabilityUnavailable},
		{"permission denied", commandResult{err: fs.ErrPermission}, AvailabilityPermissionDenied},
		{"timeout", commandResult{timedOut: true}, AvailabilityError},
		{"truncated", commandResult{truncated: true}, AvailabilityTruncated},
		{"malformed json", commandResult{stdout: []byte("{bad json")}, AvailabilityMalformed},
		{"serial mismatch", commandResult{stdout: []byte(`{"serial_number":"WRONG-SN","temperature":{"current":33},"smart_status":{"passed":true}}`)}, AvailabilityError},
	}
	for _, tc := range faults {
		t.Run("smartctl_"+tc.name, func(t *testing.T) {
			probe := smartctlProbe{
				runner:  &fakeSmartctlRunner{results: []commandResult{tc.res}},
				timeout: time.Second,
			}
			got := probe.Probe(context.Background(), dev, at)
			if got.Availability != tc.wantAvail {
				t.Fatalf("availability = %q, want %q (%#v)", got.Availability, tc.wantAvail, got)
			}
			if got.Status == HealthOK {
				t.Fatalf("faulty smartctl result must never report ok health: %#v", got)
			}
		})
	}

	// Journal permission denied and missing binary are non-fatal.
	for _, tc := range []struct {
		name      string
		err       error
		wantState string
	}{
		{"missing", fs.ErrNotExist, stateMissing},
		{"permission_denied", fs.ErrPermission, statePermissionDenied},
		{"generic_error", errors.New("journal corrupted"), stateError},
	} {
		t.Run("journal_"+tc.name, func(t *testing.T) {
			h := newEventHistory()
			h.reader = &fakeEventReader{reads: []journalRead{{err: tc.err}}}
			settings := defaultHbaSettings()
			events, report := h.poll(settings, DiscoveryResult{}, time.Now())
			if len(events) != 0 || report.State != tc.wantState {
				t.Fatalf("events=%d state=%q, want 0 %q", len(events), report.State, tc.wantState)
			}
		})
	}
}

func TestSimulationDuplicateIdentityStaysAmbiguous(t *testing.T) {
	resetSimTrackers()
	defer resetSimTrackers()

	f := sas2308Fixture()
	addDriveRecord(f, driveRecord{
		KernelName: "sdb", SCSIAddress: "0:0:0:0", Vendor: "SEAGATE",
		Model: "ST4000NM0035", Serial: "DUP-1", WWID: "5000c500deadbeef", Size: "7814037168",
	})
	addDriveRecord(f, driveRecord{
		KernelName: "sdc", SCSIAddress: "0:0:1:0", Vendor: "SEAGATE",
		Model: "ST4000NM0035", Serial: "DUP-2", WWID: "5000c500deadbeef", Size: "7814037168",
	})
	obs := runSimPass(t, f, time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC), nil, nil)
	if len(obs.StorageDevices) != 2 {
		t.Fatalf("duplicate WWID must not collapse drives, got %d", len(obs.StorageDevices))
	}
	for _, d := range obs.StorageDevices {
		if d.Identity.Status != IdentityAmbiguous || d.Identity.Correlatable {
			t.Fatalf("duplicate WWID must stay ambiguous and non-correlatable: %#v", d.Identity)
		}
	}
}

func TestSimulationDeterministicDiagnosisAndRegressionFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "sas2308_regression.json"))
	if err != nil {
		t.Fatalf("read regression fixture: %v", err)
	}
	var fixture struct {
		ObservedAt string              `json:"observed_at"`
		Events     []ControllerEvent   `json:"events"`
		Links      []PCIeLinkState     `json:"pcie_links"`
		PHYs       []SASPhy            `json:"sas_phys"`
		Devices    []StorageDevice     `json:"storage_devices"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("decode regression fixture: %v", err)
	}
	found := DiscoveryResult{Timestamp: fixture.ObservedAt}
	first := evaluateDiagnostics(found, fixture.Devices, fixture.PHYs, fixture.Links, fixture.Events, fixture.ObservedAt)
	second := evaluateDiagnostics(found, fixture.Devices, fixture.PHYs, fixture.Links, fixture.Events, fixture.ObservedAt)
	if first.Status != second.Status || len(first.Findings) != len(second.Findings) {
		t.Fatalf("diagnosis not deterministic:\n%#v\n%#v", first, second)
	}
	for i := range first.Findings {
		if first.Findings[i].Code != second.Findings[i].Code || first.Findings[i].Confidence != second.Findings[i].Confidence {
			t.Fatalf("finding %d differed across identical runs: %#v vs %#v", i, first.Findings[i], second.Findings[i])
		}
	}
}
