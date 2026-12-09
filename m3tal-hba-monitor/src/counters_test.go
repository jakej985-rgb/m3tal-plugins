package main

import (
	"math"
	"testing"
	"time"
)

func counterTestTime(offset time.Duration) string {
	return time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC).Add(offset).Format(time.RFC3339)
}

func observeTestSample(tracker *counterTracker, raw float64, at time.Time, semantics CounterSemantics) CounterTrend {
	return tracker.observe(CounterSample{
		Key: "counter:test", Source: "test", Unit: "count", Raw: raw,
		ObservedAt: at.Format(time.RFC3339), Semantics: semantics,
	})
}

func TestCounterTrackerBaselineIncreaseResetAndUnknown(t *testing.T) {
	tracker := newCounterTracker(8, 30*time.Second, 3)
	start := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

	baseline := observeTestSample(tracker, 10, start, counterMonotonicReset)
	if baseline.State != counterStateBaseline || baseline.Delta != nil || baseline.Samples != 1 {
		t.Fatalf("baseline = %#v", baseline)
	}
	increased := observeTestSample(tracker, 15, start.Add(30*time.Second), counterMonotonicReset)
	if increased.State != counterStateOK || increased.Delta == nil || *increased.Delta != 5 {
		t.Fatalf("increase = %#v", increased)
	}
	if increased.Rate == nil || math.Abs(*increased.Rate-5.0/30.0) > 1e-9 {
		t.Fatalf("rate = %#v, want 5/30 per second", increased.Rate)
	}
	reset := observeTestSample(tracker, 3, start.Add(60*time.Second), counterMonotonicReset)
	if reset.State != counterStateReset || reset.Delta != nil || reset.Rate != nil {
		t.Fatalf("reset = %#v", reset)
	}
	unknown := observeTestSample(tracker, 2, start.Add(90*time.Second), counterSemanticsUnknown)
	if unknown.State != counterStateUnknown || unknown.Delta != nil {
		t.Fatalf("unknown decrease = %#v", unknown)
	}
}

func TestCounterTrackerClassifiesWrap(t *testing.T) {
	tracker := newCounterTracker(8, 30*time.Second, 3)
	start := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	modulus := math.Pow(2, 32)
	observeTestSample(tracker, modulus-2, start, counterWrap32)
	wrapped := observeTestSample(tracker, 1, start.Add(30*time.Second), counterWrap32)
	if wrapped.State != counterStateWrap || wrapped.Delta == nil || *wrapped.Delta != 3 {
		t.Fatalf("wrap = %#v, want delta 3", wrapped)
	}

	bad := newCounterTracker(8, 30*time.Second, 3)
	observeTestSample(bad, 1, start, counterWrap32)
	tooLarge := observeTestSample(bad, 0, start.Add(30*time.Second), counterWrap32)
	if tooLarge.State != counterStateUnknown || tooLarge.Delta != nil {
		t.Fatalf("implausible wrap = %#v", tooLarge)
	}
}

func TestCounterTrackerRecordsGapsAndActualElapsedTime(t *testing.T) {
	tracker := newCounterTracker(8, 30*time.Second, 3)
	start := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	observeTestSample(tracker, 1, start, counterMonotonicReset)
	gap := observeTestSample(tracker, 1, start.Add(5*time.Minute), counterMonotonicReset)
	if !gap.Gap {
		t.Fatalf("long interval was not flagged as a gap: %#v", gap)
	}
	if gap.Delta == nil || *gap.Delta != 0 {
		t.Fatalf("delta = %#v, want zero", gap.Delta)
	}
	if gap.Rate == nil || *gap.Rate != 0 {
		t.Fatalf("rate = %#v, want zero over elapsed time", gap.Rate)
	}
}

func TestCounterTrackerWindowCoverageAndReset(t *testing.T) {
	tracker := newCounterTracker(8, time.Second, 3)
	start := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	var trend CounterTrend
	for index := 0; index < 20; index++ {
		trend = observeTestSample(tracker, float64(index), start.Add(time.Duration(index)*time.Second), counterMonotonicReset)
	}
	if trend.Samples != 8 {
		t.Fatalf("samples = %d, want window size 8", trend.Samples)
	}
	if trend.CoverageSeconds != 7 {
		t.Fatalf("coverage = %v, want 7 seconds", trend.CoverageSeconds)
	}
	if trend.WindowStart != counterTestTime(12*time.Second) || trend.WindowEnd != counterTestTime(19*time.Second) {
		t.Fatalf("window = %s..%s", trend.WindowStart, trend.WindowEnd)
	}

	tracker.reset()
	afterReset := observeTestSample(tracker, 100, start, counterMonotonicReset)
	if afterReset.State != counterStateBaseline {
		t.Fatalf("tracker reset did not start at baseline: %#v", afterReset)
	}
}

func TestCounterMeasurementUnavailableIsNotZero(t *testing.T) {
	tracker := newCounterTracker(8, time.Second, 3)
	previous := hbaCounters
	hbaCounters = tracker
	defer func() { hbaCounters = previous }()

	trend := counterTrendForMeasurement(
		"counter:missing",
		unavailableMeasurement(AvailabilityPermissionDenied, "sysfs", counterTestTime(0), "denied"),
		"test", counterTestTime(0), counterMonotonicReset,
	)
	if trend.State != counterStateUnavailable || trend.Samples != 0 || trend.Delta != nil {
		t.Fatalf("unavailable trend = %#v", trend)
	}
}

func TestObservePHYAndDriveTrends(t *testing.T) {
	previous := hbaCounters
	hbaCounters = newCounterTracker(8, time.Second, 3)
	defer func() { hbaCounters = previous }()

	at := counterTestTime(0)
	phy := SASPhy{
		Key: "phy:1", ObservedAt: at,
		InvalidDWORDs:   newNumber(5, "count", "sysfs", at),
		DisparityErrors: newNumber(0, "count", "sysfs", at),
		LossOfSync:      unavailableMeasurement(AvailabilityUnsupported, "sysfs", at, "not exposed"),
		ResetProblems:   newNumber(0, "count", "sysfs", at),
		LinkFailures:    newNumber(1, "count", "sysfs", at),
	}
	phys := []SASPhy{phy}
	observePHYTrends(phys, at)
	if len(phys[0].CounterTrends) != 5 {
		t.Fatalf("PHY trends = %d, want 5", len(phys[0].CounterTrends))
	}
	if phys[0].CounterTrends["invalid_dwords"].State != counterStateBaseline {
		t.Fatalf("PHY baseline = %#v", phys[0].CounterTrends["invalid_dwords"])
	}
	if phys[0].CounterTrends["loss_of_sync"].State != counterStateUnavailable {
		t.Fatalf("missing PHY counter = %#v", phys[0].CounterTrends["loss_of_sync"])
	}

	device := StorageDevice{Key: "device:test", Health: DriveHealth{SASSCSI: SASSCSIHealth{
		ObservedAt:   at,
		MediaErrors:  newNumber(2, "errors", "smartctl", at),
		GrownDefects: newNumber(1, "count", "smartctl", at),
	}}}
	devices := []StorageDevice{device}
	observeDriveTrends(devices, at)
	if devices[0].Health.SASSCSI.CounterTrends["media_errors"].State != counterStateBaseline {
		t.Fatalf("drive trends = %#v", devices[0].Health.SASSCSI.CounterTrends)
	}
}

func TestObserveAERTrends(t *testing.T) {
	previous := hbaCounters
	hbaCounters = newCounterTracker(8, time.Second, 3)
	defer func() { hbaCounters = previous }()

	at := counterTestTime(0)
	links := []PCIeLinkState{{
		ControllerKey: "controller:1",
		AER: AERState{Correctable: AERClassState{
			Total: newNumber(5, "count", "sysfs", at),
		}},
	}}
	observeAERTrends(links, at)
	if links[0].CounterTrends["correctable"].State != counterStateBaseline {
		t.Fatalf("AER baseline = %#v", links[0].CounterTrends["correctable"])
	}
	links[0].AER.Correctable.Total = newNumber(9, "count", "sysfs", counterTestTime(30*time.Second))
	observeAERTrends(links, counterTestTime(30*time.Second))
	trend := links[0].CounterTrends["correctable"]
	if trend.State != counterStateOK || trend.Delta == nil || *trend.Delta != 4 {
		t.Fatalf("AER trend = %#v", trend)
	}
	if trend.Samples != 2 || trend.CoverageSeconds != 30 {
		t.Fatalf("AER coverage = %#v", trend)
	}
	records := counterRecordsFromObservations(ObservationSet{PCIeLinks: links})
	found := false
	for _, record := range records {
		if record.Key == "controller:1:aer:correctable" {
			found = true
			if record.Raw == nil || *record.Raw != 9 || record.Delta == nil || *record.Delta != 4 {
				t.Fatalf("AER record = %#v", record)
			}
		}
	}
	if !found {
		t.Fatalf("AER record missing: %#v", records)
	}
}

func TestCounterRecordsFromObservations(t *testing.T) {
	at := counterTestTime(0)
	delta := 3.0
	observations := ObservationSet{
		SASPHYs: []SASPhy{{
			Key: "phy:1", ObservedAt: at,
			InvalidDWORDs: newNumber(9, "count", "sysfs", at),
			CounterTrends: map[string]CounterTrend{
				"invalid_dwords": {
					Key: "phy:1:invalid_dwords", State: counterStateOK, Unit: "count",
					Delta: &delta, Samples: 3, CoverageSeconds: 60,
				},
			},
		}},
		StorageDevices: []StorageDevice{{
			Key: "device:1",
			Health: DriveHealth{SASSCSI: SASSCSIHealth{
				ObservedAt:  at,
				MediaErrors: newNumber(1, "errors", "smartctl", at),
				CounterTrends: map[string]CounterTrend{
					"media_errors": {
						Key: "device:1:media_errors", State: counterStateBaseline,
						Unit: "errors", Samples: 1,
					},
				},
			}},
		}},
	}
	records := counterRecordsFromObservations(observations)
	if len(records) != 2 {
		t.Fatalf("records = %d, want 2: %#v", len(records), records)
	}
	if records[0].Key == "" || records[1].Key == "" {
		t.Fatalf("record keys are empty: %#v", records)
	}
}
