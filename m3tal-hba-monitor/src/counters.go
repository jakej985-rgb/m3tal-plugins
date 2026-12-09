package main

import (
	"math"
	"sort"
	"sync"
	"time"
)

// Counter semantics describe how a source behaves when its raw value decreases.
// A decrease is never silently treated as a negative delta.
type CounterSemantics string

const (
	counterMonotonicReset   CounterSemantics = "monotonic_reset"
	counterWrap32           CounterSemantics = "wrap32"
	counterSemanticsUnknown CounterSemantics = "unknown"
)

// Counter states are the interpretation of one raw sample against the previous
// one. baseline means there is no previous sample yet.
const (
	counterStateBaseline    = "baseline"
	counterStateOK          = "ok"
	counterStateReset       = "reset"
	counterStateWrap        = "wrap"
	counterStateUnknown     = "unknown"
	counterStateUnavailable = "unavailable"
)

// CounterSample is one raw cumulative reading. ObservedAt is the source or
// collection timestamp; it is never synthesized from a missing clock.
type CounterSample struct {
	Key        string           `json:"key"`
	Source     string           `json:"source"`
	Unit       string           `json:"unit,omitempty"`
	Raw        float64          `json:"raw"`
	ObservedAt string           `json:"observed_at"`
	Semantics  CounterSemantics `json:"semantics,omitempty"`
}

// CounterTrend is the shared interpretation of a counter window. Delta and Rate
// are nil whenever no usable change exists. Samples and coverage let a consumer
// judge how much evidence the trend contains.
type CounterTrend struct {
	Key             string   `json:"key"`
	State           string   `json:"state"`
	Delta           *float64 `json:"delta,omitempty"`
	Rate            *float64 `json:"rate_per_second,omitempty"`
	Unit            string   `json:"unit,omitempty"`
	Samples         int      `json:"samples"`
	WindowStart     string   `json:"window_start,omitempty"`
	WindowEnd       string   `json:"window_end,omitempty"`
	CoverageSeconds float64  `json:"coverage_seconds"`
	Gap             bool     `json:"gap,omitempty"`
}

type counterPoint struct {
	raw float64
	at  time.Time
}

type counterEntry struct {
	lastRaw float64
	lastAt  time.Time
	hasLast bool
	samples []counterPoint
}

// counterTracker keeps bounded per-key windows. It is safe for concurrent use.
type counterTracker struct {
	mu        sync.Mutex
	entries   map[string]*counterEntry
	window    int
	expected  time.Duration
	gapFactor float64
}

func newCounterTracker(window int, expected time.Duration, gapFactor float64) *counterTracker {
	if window <= 0 {
		window = 32
	}
	if gapFactor <= 0 {
		gapFactor = 3
	}
	return &counterTracker{
		entries:   map[string]*counterEntry{},
		window:    window,
		expected:  expected,
		gapFactor: gapFactor,
	}
}

// hbaCounters is the process-wide counter history. HBA-10 persists the current
// samples and HBA-11 uses the same engine for PHY and drive counters.
var hbaCounters = newCounterTracker(32, 30*time.Second, 3)

func (t *counterTracker) setExpected(interval time.Duration) {
	if interval <= 0 {
		return
	}
	t.mu.Lock()
	t.expected = interval
	t.mu.Unlock()
}

func (t *counterTracker) reset() {
	t.mu.Lock()
	t.entries = map[string]*counterEntry{}
	t.mu.Unlock()
}

// observe interprets one raw sample. A missing sample is represented by the
// caller as an unavailable trend and never reaches this function as zero.
func (t *counterTracker) observe(sample CounterSample) CounterTrend {
	trend := CounterTrend{Key: sample.Key, Unit: sample.Unit}
	at, err := time.Parse(time.RFC3339, sample.ObservedAt)
	if err != nil {
		trend.State = counterStateUnavailable
		return trend
	}
	if math.IsNaN(sample.Raw) || math.IsInf(sample.Raw, 0) || sample.Raw < 0 {
		trend.State = counterStateUnavailable
		return trend
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	entry := t.entries[sample.Key]
	if entry == nil {
		entry = &counterEntry{}
		t.entries[sample.Key] = entry
	}

	trend.Samples = len(entry.samples) + 1
	trend.WindowStart = at.UTC().Format(time.RFC3339)
	trend.WindowEnd = at.UTC().Format(time.RFC3339)

	if !entry.hasLast {
		trend.State = counterStateBaseline
		entry.remember(sample.Raw, at)
		entry.append(counterPoint{raw: sample.Raw, at: at}, t.window)
		return trend
	}

	elapsed := at.Sub(entry.lastAt)
	if elapsed > 0 && t.expected > 0 && elapsed > time.Duration(float64(t.expected)*t.gapFactor) {
		trend.Gap = true
	}

	switch {
	case sample.Raw >= entry.lastRaw:
		delta := sample.Raw - entry.lastRaw
		trend.State = counterStateOK
		trend.Delta = &delta
		if elapsed > 0 {
			rate := delta / elapsed.Seconds()
			trend.Rate = &rate
		}
	case sample.Semantics == counterMonotonicReset:
		trend.State = counterStateReset
	case sample.Semantics == counterWrap32:
		delta, ok := wrapDelta(entry.lastRaw, sample.Raw, math.Pow(2, 32), math.Pow(2, 31))
		if !ok {
			trend.State = counterStateUnknown
			break
		}
		trend.State = counterStateWrap
		trend.Delta = &delta
		if elapsed > 0 {
			rate := delta / elapsed.Seconds()
			trend.Rate = &rate
		}
	default:
		trend.State = counterStateUnknown
	}

	entry.remember(sample.Raw, at)
	entry.append(counterPoint{raw: sample.Raw, at: at}, t.window)
	trend.Samples = len(entry.samples)
	trend.WindowStart = entry.samples[0].at.UTC().Format(time.RFC3339)
	trend.WindowEnd = entry.samples[len(entry.samples)-1].at.UTC().Format(time.RFC3339)
	trend.CoverageSeconds = entry.samples[len(entry.samples)-1].at.Sub(entry.samples[0].at).Seconds()
	if trend.CoverageSeconds < 0 {
		trend.CoverageSeconds = 0
	}
	return trend
}

// wrapDelta computes a plausible wrap distance. Values outside the counter range
// or a distance beyond half the range are unknown, not a guessed wrap.
func wrapDelta(last, raw, modulus, halfRange float64) (float64, bool) {
	if last < 0 || raw < 0 || last > modulus || raw > modulus {
		return 0, false
	}
	delta := modulus - last + raw
	if math.IsNaN(delta) || math.IsInf(delta, 0) || delta <= 0 || delta > halfRange {
		return 0, false
	}
	return delta, true
}

func (e *counterEntry) remember(raw float64, at time.Time) {
	e.lastRaw = raw
	e.lastAt = at
	e.hasLast = true
}

func (e *counterEntry) append(point counterPoint, window int) {
	e.samples = append(e.samples, point)
	if len(e.samples) > window {
		e.samples = append([]counterPoint{}, e.samples[len(e.samples)-window:]...)
	}
}

func unavailableCounterTrend(key, unit string) CounterTrend {
	return CounterTrend{Key: key, Unit: unit, State: counterStateUnavailable}
}

// counterTrendForMeasurement observes one available measurement or returns an
// unavailable trend. A missing value never becomes a zero sample.
func counterTrendForMeasurement(key string, measurement Measurement, source string, observedAt string, semantics CounterSemantics) CounterTrend {
	if !measurement.Available() || measurement.Value == nil {
		return unavailableCounterTrend(key, measurement.Unit)
	}
	return hbaCounters.observe(CounterSample{
		Key:        key,
		Source:     source,
		Unit:       measurement.Unit,
		Raw:        *measurement.Value,
		ObservedAt: observedAt,
		Semantics:  semantics,
	})
}

// observePHYTrends annotates every PHY counter with its shared trend. Raw
// measurements stay untouched; the trend is additive evidence.
func observePHYTrends(phys []SASPhy, observedAt string) {
	for index := range phys {
		phy := &phys[index]
		trends := map[string]CounterTrend{}
		for _, counter := range []struct {
			name        string
			measurement Measurement
		}{
			{"invalid_dwords", phy.InvalidDWORDs},
			{"disparity_errors", phy.DisparityErrors},
			{"loss_of_sync", phy.LossOfSync},
			{"reset_problems", phy.ResetProblems},
			{"link_failures", phy.LinkFailures},
		} {
			key := phy.Key + ":" + counter.name
			trends[counter.name] = counterTrendForMeasurement(
				key, counter.measurement, "sysfs:sas_phy", observedAt, counterMonotonicReset,
			)
		}
		phy.CounterTrends = trends
	}
}

// observeAERTrends annotates the cumulative AER totals. The existing per-pass
// AER delta stays in the PCIe model; this trend adds rate, sample count and
// coverage from the same shared engine as PHY and drive counters.
func observeAERTrends(links []PCIeLinkState, observedAt string) {
	for index := range links {
		link := &links[index]
		if link.ControllerKey == "" {
			continue
		}
		trends := map[string]CounterTrend{}
		for _, counter := range []struct {
			name        string
			measurement Measurement
		}{
			{"correctable", link.AER.Correctable.Total},
			{"fatal", link.AER.Fatal.Total},
			{"nonfatal", link.AER.NonFatal.Total},
			{"uncorrectable", link.AER.Uncorrectable.Total},
		} {
			key := link.ControllerKey + ":aer:" + counter.name
			trends[counter.name] = counterTrendForMeasurement(
				key, counter.measurement, "sysfs:aer", observedAt, counterMonotonicReset,
			)
		}
		link.CounterTrends = trends
	}
}

// observeDriveTrends annotates drive media and grown-defect counters. A SAS
// probe that did not run leaves the trend unavailable.
func observeDriveTrends(devices []StorageDevice, observedAt string) {
	for index := range devices {
		device := &devices[index]
		trends := map[string]CounterTrend{}
		for _, counter := range []struct {
			name        string
			measurement Measurement
		}{
			{"media_errors", device.Health.SASSCSI.MediaErrors},
			{"grown_defects", device.Health.SASSCSI.GrownDefects},
		} {
			key := device.Key + ":" + counter.name
			trends[counter.name] = counterTrendForMeasurement(
				key, counter.measurement, sasHealthSource, observedAt, counterMonotonicReset,
			)
		}
		device.Health.SASSCSI.CounterTrends = trends
	}
}

// CounterRecord is one persisted counter sample with its interpreted trend.
type CounterRecord struct {
	Key             string           `json:"key"`
	Source          string           `json:"source"`
	ObservedAt      string           `json:"observed_at"`
	Unit            string           `json:"unit,omitempty"`
	Raw             *float64         `json:"raw,omitempty"`
	State           string           `json:"state"`
	Delta           *float64         `json:"delta,omitempty"`
	Rate            *float64         `json:"rate_per_second,omitempty"`
	Samples         int              `json:"samples"`
	CoverageSeconds float64          `json:"coverage_seconds"`
	Gap             bool             `json:"gap,omitempty"`
	Semantics       CounterSemantics `json:"semantics,omitempty"`
}

// counterRecordsFromObservations flattens the trends for durable storage. The
// raw value comes from the same measurement the trend was built from.
func counterRecordsFromObservations(observations ObservationSet) []CounterRecord {
	records := []CounterRecord{}
	for _, phy := range observations.SASPHYs {
		for name, measurement := range map[string]Measurement{
			"invalid_dwords":   phy.InvalidDWORDs,
			"disparity_errors": phy.DisparityErrors,
			"loss_of_sync":     phy.LossOfSync,
			"reset_problems":   phy.ResetProblems,
			"link_failures":    phy.LinkFailures,
		} {
			trend, ok := phy.CounterTrends[name]
			if !ok || trend.Key == "" {
				continue
			}
			records = append(records, counterRecordFromTrend("sysfs:sas_phy", phy.ObservedAt, measurement, trend))
		}
	}
	for _, device := range observations.StorageDevices {
		for name, measurement := range map[string]Measurement{
			"media_errors":  device.Health.SASSCSI.MediaErrors,
			"grown_defects": device.Health.SASSCSI.GrownDefects,
		} {
			trend, ok := device.Health.SASSCSI.CounterTrends[name]
			if !ok || trend.Key == "" {
				continue
			}
			records = append(records, counterRecordFromTrend(sasHealthSource, device.Health.SASSCSI.ObservedAt, measurement, trend))
		}
	}
	for _, link := range observations.PCIeLinks {
		for name, measurement := range map[string]Measurement{
			"correctable":   link.AER.Correctable.Total,
			"fatal":         link.AER.Fatal.Total,
			"nonfatal":      link.AER.NonFatal.Total,
			"uncorrectable": link.AER.Uncorrectable.Total,
		} {
			trend, ok := link.CounterTrends[name]
			if !ok || trend.Key == "" {
				continue
			}
			records = append(records, counterRecordFromTrend("sysfs:aer", measurement.ObservedAt, measurement, trend))
		}
	}
	sort.SliceStable(records, func(i, j int) bool {
		if records[i].Key != records[j].Key {
			return records[i].Key < records[j].Key
		}
		return records[i].ObservedAt < records[j].ObservedAt
	})
	return records
}

func counterRecordFromTrend(source, observedAt string, measurement Measurement, trend CounterTrend) CounterRecord {
	record := CounterRecord{
		Key:             trend.Key,
		Source:          source,
		ObservedAt:      observedAt,
		Unit:            trend.Unit,
		State:           trend.State,
		Delta:           trend.Delta,
		Rate:            trend.Rate,
		Samples:         trend.Samples,
		CoverageSeconds: trend.CoverageSeconds,
		Gap:             trend.Gap,
		Semantics:       counterMonotonicReset,
	}
	if record.State == "" {
		record.State = counterStateUnavailable
	}
	if measurement.Available() && measurement.Value != nil {
		raw := *measurement.Value
		record.Raw = &raw
	}
	if record.Unit == "" {
		record.Unit = measurement.Unit
	}
	return record
}
