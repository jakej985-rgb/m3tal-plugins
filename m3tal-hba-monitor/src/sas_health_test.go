package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestMain keeps every RPC test deterministic: the daemon's collect path uses a
// fake prober, so tests never depend on a host smartctl binary or SAS drive.
func TestMain(m *testing.M) {
	newSASHealthProber = func() sasHealthProber {
		return notCollectedSASHealthProber{}
	}
	os.Exit(m.Run())
}

type notCollectedSASHealthProber struct{}

func (notCollectedSASHealthProber) Probe(_ context.Context, _ BlockDevice, observedAt string) SASSCSIHealth {
	return sasSCSIHealthNotCollected(observedAt)
}

// fakeSmartctlRunner returns one prepared process result and records the exact
// arguments the probe built.
type fakeSmartctlRunner struct {
	results []commandResult
	calls   int
	args    [][]string
}

func (f *fakeSmartctlRunner) Run(_ context.Context, _ string, args []string) commandResult {
	f.calls++
	f.args = append(f.args, append([]string(nil), args...))
	if len(f.results) == 0 {
		return commandResult{}
	}
	result := f.results[0]
	f.results = f.results[1:]
	return result
}

// countingSASHealthProber counts probes and records which kernels were probed.
type countingSASHealthProber struct {
	mu      sync.Mutex
	calls   int
	devices []string
	health  SASSCSIHealth
}

func (p *countingSASHealthProber) Probe(_ context.Context, device BlockDevice, observedAt string) SASSCSIHealth {
	p.mu.Lock()
	p.calls++
	p.devices = append(p.devices, device.KernelName)
	p.mu.Unlock()
	health := p.health
	if health.ObservedAt == "" {
		health.ObservedAt = observedAt
	}
	return health
}

func (p *countingSASHealthProber) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func (p *countingSASHealthProber) probedDevices() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.devices...)
}

func sasHealthTestObservedAt() string {
	return fixtureTime().UTC().Format(time.RFC3339)
}

func sasHealthTestDevice() BlockDevice {
	return BlockDevice{
		KernelName:    "sdb",
		SCSIAddress:   "0:0:0:0",
		DriveEvidence: DriveEvidence{Protocol: driveProtocolSAS},
		Serial:        Field{Value: "Z1Z2ABCD", State: stateOK},
		WWID:          Field{Value: "5000c500a1b2c3d4", State: stateOK},
	}
}

func sasHealthTestOK() SASSCSIHealth {
	observedAt := sasHealthTestObservedAt()
	return SASSCSIHealth{
		Availability: AvailabilityOK,
		Status:       HealthOK,
		Source:       sasHealthSource,
		ObservedAt:   observedAt,
		Temperature:  newNumber(34, "celsius", sasHealthSource, observedAt),
		MediaErrors:  newNumber(0, "errors", sasHealthSource, observedAt),
		GrownDefects: newNumber(2, "defects", sasHealthSource, observedAt),
	}
}

func smartctlHealthyJSON() []byte {
	return []byte(`{
		"smart_status": {"passed": true},
		"temperature": {"current": 34},
		"scsi_grown_defect_list": 2,
		"scsi_error_counter_log": {
			"read": {"total_uncorrected_errors": 0},
			"write": {"total_uncorrected_errors": 0},
			"verify": {"total_uncorrected_errors": 0}
		},
		"serial_number": "Z1Z2ABCD"
	}`)
}

func smartctlProbeWithResult(result commandResult) (smartctlProbe, *fakeSmartctlRunner) {
	runner := &fakeSmartctlRunner{results: []commandResult{result}}
	return smartctlProbe{
		binary:  "/usr/sbin/smartctl",
		runner:  runner,
		timeout: time.Second,
	}, runner
}

func TestSmartctlProbeReadsNativeSASHealth(t *testing.T) {
	probe, runner := smartctlProbeWithResult(commandResult{stdout: smartctlHealthyJSON()})
	health := probe.Probe(context.Background(), sasHealthTestDevice(), sasHealthTestObservedAt())

	if health.Availability != AvailabilityOK || health.Status != HealthOK || health.Source != sasHealthSource {
		t.Fatalf("healthy SAS health = %#v", health)
	}
	requireNumberMeasurement(t, health.Temperature, 34, "celsius")
	requireNumberMeasurement(t, health.MediaErrors, 0, "errors")
	requireNumberMeasurement(t, health.GrownDefects, 2, "defects")

	if runner.calls != 1 {
		t.Fatalf("smartctl calls = %d, want 1", runner.calls)
	}
	wantArgs := "--json|--all|--device=scsi|/dev/sdb"
	if len(runner.args) != 1 || strings.Join(runner.args[0], "|") != wantArgs {
		t.Fatalf("smartctl args = %#v, want %s", runner.args, wantArgs)
	}
}

func TestSmartctlProbeDegradesDriveHealthWithoutTurningItIntoACableFault(t *testing.T) {
	t.Run("uncorrected media errors", func(t *testing.T) {
		payload := strings.Replace(string(smartctlHealthyJSON()),
			`"write": {"total_uncorrected_errors": 0}`,
			`"write": {"total_uncorrected_errors": 3}`, 1)
		probe, _ := smartctlProbeWithResult(commandResult{stdout: []byte(payload)})
		health := probe.Probe(context.Background(), sasHealthTestDevice(), sasHealthTestObservedAt())

		if health.Availability != AvailabilityOK || health.Status != HealthDegraded {
			t.Fatalf("media-error health = %#v", health)
		}
		requireNumberMeasurement(t, health.MediaErrors, 3, "errors")
		if !strings.Contains(health.Reason, "uncorrected media error") {
			t.Fatalf("media-error reason = %q", health.Reason)
		}
	})

	t.Run("SMART failure", func(t *testing.T) {
		payload := strings.Replace(string(smartctlHealthyJSON()),
			`"passed": true`, `"passed": false`, 1)
		probe, _ := smartctlProbeWithResult(commandResult{stdout: []byte(payload)})
		health := probe.Probe(context.Background(), sasHealthTestDevice(), sasHealthTestObservedAt())

		if health.Status != HealthDegraded || !strings.Contains(health.Reason, "SMART health failure") {
			t.Fatalf("SMART-failure health = %#v", health)
		}
	})

	t.Run("smartctl exit status", func(t *testing.T) {
		payload := `{
			"smartctl": {"exit_status": 8},
			"temperature": {"current": 31},
			"serial_number": "Z1Z2ABCD"
		}`
		probe, _ := smartctlProbeWithResult(commandResult{stdout: []byte(payload), exitCode: 8})
		health := probe.Probe(context.Background(), sasHealthTestDevice(), sasHealthTestObservedAt())

		if health.Status != HealthDegraded || !strings.Contains(health.Reason, "failing disk") {
			t.Fatalf("exit-status health = %#v", health)
		}
	})
}

func TestSmartctlProbeKeepsMissingHealthPagesUnavailable(t *testing.T) {
	t.Run("partial evidence", func(t *testing.T) {
		payload := `{"smart_status": {"passed": true}, "serial_number": "Z1Z2ABCD"}`
		probe, _ := smartctlProbeWithResult(commandResult{stdout: []byte(payload)})
		health := probe.Probe(context.Background(), sasHealthTestDevice(), sasHealthTestObservedAt())

		if health.Availability != AvailabilityOK || health.Status != HealthOK {
			t.Fatalf("partial health = %#v", health)
		}
		for name, measurement := range map[string]Measurement{
			"temperature":   health.Temperature,
			"media_errors":  health.MediaErrors,
			"grown_defects": health.GrownDefects,
		} {
			if measurement.Availability != AvailabilityUnsupported {
				t.Fatalf("%s availability = %q, want unsupported (%#v)", name, measurement.Availability, health)
			}
		}
	})

	t.Run("no health evidence", func(t *testing.T) {
		probe, _ := smartctlProbeWithResult(commandResult{stdout: []byte(`{"serial_number": "Z1Z2ABCD"}`)})
		health := probe.Probe(context.Background(), sasHealthTestDevice(), sasHealthTestObservedAt())

		if health.Availability != AvailabilityUnsupported || health.Status != HealthUnknown {
			t.Fatalf("unsupported health = %#v", health)
		}
		if !strings.Contains(health.Reason, "did not report") {
			t.Fatalf("unsupported reason = %q", health.Reason)
		}
	})

	t.Run("temperature without a verdict", func(t *testing.T) {
		payload := `{"temperature": {"current": 30}, "serial_number": "Z1Z2ABCD"}`
		probe, _ := smartctlProbeWithResult(commandResult{stdout: []byte(payload)})
		health := probe.Probe(context.Background(), sasHealthTestDevice(), sasHealthTestObservedAt())

		if health.Availability != AvailabilityOK || health.Status != HealthUnknown {
			t.Fatalf("temperature-only health = %#v", health)
		}
		if !strings.Contains(health.Reason, "did not report a health verdict") {
			t.Fatalf("temperature-only reason = %q", health.Reason)
		}
	})
}

func TestSmartctlProbeReportsDistinctAccessStates(t *testing.T) {
	cases := []struct {
		name       string
		binary     string
		result     commandResult
		want       Availability
		wantReason string
		wantCalls  int
	}{
		{
			name:       "permission denied",
			binary:     "/usr/sbin/smartctl",
			result:     commandResult{stderr: []byte("Permission denied\n"), exitCode: 2},
			want:       AvailabilityPermissionDenied,
			wantReason: "denied access",
			wantCalls:  1,
		},
		{
			name:       "missing tool",
			binary:     "",
			result:     commandResult{},
			want:       AvailabilityUnavailable,
			wantReason: "not found",
			wantCalls:  0,
		},
		{
			name:       "timeout",
			binary:     "/usr/sbin/smartctl",
			result:     commandResult{timedOut: true},
			want:       AvailabilityError,
			wantReason: "timed out",
			wantCalls:  1,
		},
		{
			name:       "malformed output",
			binary:     "/usr/sbin/smartctl",
			result:     commandResult{stdout: []byte("{not json")},
			want:       AvailabilityMalformed,
			wantReason: "malformed",
			wantCalls:  1,
		},
		{
			name:       "truncated output",
			binary:     "/usr/sbin/smartctl",
			result:     commandResult{stdout: smartctlHealthyJSON(), truncated: true},
			want:       AvailabilityTruncated,
			wantReason: "exceeded",
			wantCalls:  1,
		},
		{
			name:       "unsupported pages",
			binary:     "/usr/sbin/smartctl",
			result:     commandResult{stdout: []byte(`{"serial_number": "Z1Z2ABCD"}`)},
			want:       AvailabilityUnsupported,
			wantReason: "did not report",
			wantCalls:  1,
		},
		{
			name:       "tool not executable",
			binary:     "/usr/sbin/smartctl",
			result:     commandResult{err: fs.ErrPermission},
			want:       AvailabilityPermissionDenied,
			wantReason: "not executable",
			wantCalls:  1,
		},
		{
			name:       "tool missing at exec",
			binary:     "/usr/sbin/smartctl",
			result:     commandResult{err: fs.ErrNotExist},
			want:       AvailabilityUnavailable,
			wantReason: "not found",
			wantCalls:  1,
		},
		{
			name:       "command failure",
			binary:     "/usr/sbin/smartctl",
			result:     commandResult{err: errors.New("boom")},
			want:       AvailabilityError,
			wantReason: "smartctl failed",
			wantCalls:  1,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			runner := &fakeSmartctlRunner{results: []commandResult{testCase.result}}
			probe := smartctlProbe{binary: testCase.binary, runner: runner, timeout: time.Second}
			health := probe.Probe(context.Background(), sasHealthTestDevice(), sasHealthTestObservedAt())

			if health.Availability != testCase.want || health.Status != HealthUnknown {
				t.Fatalf("health = %#v, want availability %q and unknown status", health, testCase.want)
			}
			if !strings.Contains(health.Reason, testCase.wantReason) {
				t.Fatalf("reason = %q, want %q", health.Reason, testCase.wantReason)
			}
			if runner.calls != testCase.wantCalls {
				t.Fatalf("calls = %d, want %d", runner.calls, testCase.wantCalls)
			}
			for name, measurement := range map[string]Measurement{
				"temperature":   health.Temperature,
				"media_errors":  health.MediaErrors,
				"grown_defects": health.GrownDefects,
			} {
				if measurement.Availability != testCase.want {
					t.Fatalf("%s availability = %q, want %q", name, measurement.Availability, testCase.want)
				}
			}
		})
	}
}

func TestSmartctlProbeRefusesMismatchedIdentityAndInvalidPaths(t *testing.T) {
	t.Run("serial mismatch", func(t *testing.T) {
		payload := strings.Replace(string(smartctlHealthyJSON()), `"Z1Z2ABCD"`, `"OTHERDRIVE"`, 1)
		probe, _ := smartctlProbeWithResult(commandResult{stdout: []byte(payload)})
		health := probe.Probe(context.Background(), sasHealthTestDevice(), sasHealthTestObservedAt())

		if health.Availability != AvailabilityError || health.Failure != sasFailureIdentity ||
			!strings.Contains(health.Reason, "does not match") {
			t.Fatalf("identity-mismatch health = %#v", health)
		}
	})

	t.Run("placeholder serial", func(t *testing.T) {
		payload := strings.Replace(string(smartctlHealthyJSON()), `"Z1Z2ABCD"`, `"unknown"`, 1)
		probe, _ := smartctlProbeWithResult(commandResult{stdout: []byte(payload)})
		health := probe.Probe(context.Background(), sasHealthTestDevice(), sasHealthTestObservedAt())

		if health.Availability != AvailabilityOK || health.Status != HealthOK || health.Failure != "" {
			t.Fatalf("placeholder-serial health = %#v", health)
		}
	})

	t.Run("partition path", func(t *testing.T) {
		probe, runner := smartctlProbeWithResult(commandResult{stdout: smartctlHealthyJSON()})
		device := sasHealthTestDevice()
		device.KernelName = "sda1"
		health := probe.Probe(context.Background(), device, sasHealthTestObservedAt())

		if health.Availability != AvailabilityUnsupported || !strings.Contains(health.Reason, "whole SCSI disk") {
			t.Fatalf("partition health = %#v", health)
		}
		if runner.calls != 0 {
			t.Fatalf("partition path reached smartctl: %d calls", runner.calls)
		}
	})

	t.Run("SATA device", func(t *testing.T) {
		probe, runner := smartctlProbeWithResult(commandResult{stdout: smartctlHealthyJSON()})
		device := sasHealthTestDevice()
		device.Protocol = driveProtocolSATA
		health := probe.Probe(context.Background(), device, sasHealthTestObservedAt())

		if health.Availability != AvailabilityUnknown || health.Status != HealthUnknown {
			t.Fatalf("SATA SAS/SCSI health = %#v", health)
		}
		if !strings.Contains(health.Reason, "owned by "+healthProcessSmart) {
			t.Fatalf("SATA reason = %q", health.Reason)
		}
		if runner.calls != 0 {
			t.Fatalf("SATA device reached smartctl: %d calls", runner.calls)
		}
	})
}

func TestSmartctlProbeTimesOutARealProcess(t *testing.T) {
	script := filepath.Join(t.TempDir(), "smartctl")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexec sleep 5\n"), 0o755); err != nil {
		t.Fatalf("write fake smartctl: %v", err)
	}
	probe := smartctlProbe{binary: script, runner: execSmartctlRunner{}, timeout: 40 * time.Millisecond}

	started := time.Now()
	health := probe.Probe(context.Background(), sasHealthTestDevice(), sasHealthTestObservedAt())
	elapsed := time.Since(started)

	if health.Availability != AvailabilityError || health.Failure != sasFailureTimeout ||
		!strings.Contains(health.Reason, "timed out") {
		t.Fatalf("timeout health = %#v", health)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("timeout took %s, want a bounded return", elapsed)
	}
}

func TestSmartctlProbeTreatsSignalAsCommandFailure(t *testing.T) {
	script := filepath.Join(t.TempDir(), "smartctl")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nkill -TERM $$\n"), 0o755); err != nil {
		t.Fatalf("write fake smartctl: %v", err)
	}
	probe := smartctlProbe{binary: script, runner: execSmartctlRunner{}, timeout: time.Second}
	health := probe.Probe(context.Background(), sasHealthTestDevice(), sasHealthTestObservedAt())

	if health.Availability != AvailabilityError || health.Failure != sasFailureCommandFailed ||
		!strings.Contains(health.Reason, "smartctl failed") {
		t.Fatalf("signal health = %#v", health)
	}
}

func TestBoundedBufferCapsChildOutput(t *testing.T) {
	buffer := &boundedBuffer{limit: 4}
	written, err := buffer.Write([]byte("abcdef"))
	if err != nil || written != 6 {
		t.Fatalf("write = %d, err %v", written, err)
	}
	if !buffer.truncated || string(buffer.Bytes()) != "abcd" {
		t.Fatalf("buffer = %q, truncated %v", buffer.Bytes(), buffer.truncated)
	}
}

func TestCollectSASHealthProbesOnlySASAndCachesForSmartInterval(t *testing.T) {
	now := fixtureTime()
	found := discoverHardware(driveFixture(), now, "linux")
	settings := defaultHbaSettings()
	settings.SmartInterval = "5m"
	prober := &countingSASHealthProber{health: sasHealthTestOK()}
	cache := newSASHealthCache()

	first := collectSASHealth(settings, found, prober, cache, now)
	if len(first) != 1 || first["kernel:sdb"].Status != HealthOK {
		t.Fatalf("first health = %#v", first)
	}
	if prober.count() != 1 || strings.Join(prober.probedDevices(), ",") != "sdb" {
		t.Fatalf("first probes = %d %#v, want only sdb", prober.count(), prober.probedDevices())
	}

	second := collectSASHealth(settings, found, prober, cache, now.Add(time.Minute))
	if len(second) != 1 || second["kernel:sdb"].Status != HealthOK {
		t.Fatalf("cached health = %#v", second)
	}
	if prober.count() != 1 {
		t.Fatalf("smart_interval cache did not suppress a second probe: %d calls", prober.count())
	}

	third := collectSASHealth(settings, found, prober, cache, now.Add(6*time.Minute))
	if len(third) != 1 || prober.count() != 2 {
		t.Fatalf("expired cache calls = %d, health = %#v", prober.count(), third)
	}
}

func TestCollectSASHealthHonorsCollectSmart(t *testing.T) {
	found := discoverHardware(driveFixture(), fixtureTime(), "linux")
	settings := defaultHbaSettings()
	settings.CollectSmart = false
	prober := &countingSASHealthProber{health: sasHealthTestOK()}
	cache := newSASHealthCache()
	cache.put(sasHealthCacheKey(driveByKernel(t, found, "sdb")), sasHealthTestOK(), fixtureTime())

	health := collectSASHealth(settings, found, prober, cache, fixtureTime())
	if prober.count() != 0 {
		t.Fatalf("collect_smart=false still probed %d drive(s)", prober.count())
	}
	entry, ok := health["kernel:sdb"]
	if !ok || entry.Availability != AvailabilityUnknown || !strings.Contains(entry.Reason, "disabled") {
		t.Fatalf("disabled health = %#v", health)
	}
	if cached, ok := cache.get(sasHealthCacheKey(driveByKernel(t, found, "sdb")), fixtureTime(), time.Minute); ok {
		t.Fatalf("disabled collection kept a cached result: %#v", cached)
	}
}

func TestCollectSASHealthBoundsTheProbeCount(t *testing.T) {
	f := driveFixture()
	addDriveRecord(f, driveRecord{
		KernelName: "sdd", SCSIAddress: "0:0:2:0", Vendor: "SEAGATE",
		Model: "ST4000NM0035", Serial: "Z9Z9ZZZZ", WWID: "5000c500a1b2c3d5", Size: "1000",
	})
	addSASDriveEvidence(f, "end_device-0:1", "0x5000c500a1b2c3d5", "0:0:2:0")
	found := discoverHardware(f, fixtureTime(), "linux")
	if len(hbaStorageDevices(found)) != 3 {
		t.Fatalf("fixture drives = %#v", hbaStorageDevices(found))
	}

	previousLimit := maxSASHealthProbes
	maxSASHealthProbes = 1
	t.Cleanup(func() { maxSASHealthProbes = previousLimit })

	prober := &countingSASHealthProber{health: sasHealthTestOK()}
	health := collectSASHealth(defaultHbaSettings(), found, prober, nil, fixtureTime())
	if prober.count() != 1 {
		t.Fatalf("probe limit calls = %d, want 1", prober.count())
	}
	if len(health) != 2 {
		t.Fatalf("limited health = %#v, want both drives visible", health)
	}
	limited := 0
	for _, entry := range health {
		if strings.Contains(entry.Reason, "probe limit") {
			if entry.Failure != sasFailureProbeLimit {
				t.Fatalf("probe-limit failure = %q", entry.Failure)
			}
			limited++
		}
	}
	if limited != 1 {
		t.Fatalf("limited drives = %d, want 1 (%#v)", limited, health)
	}
}

func TestObservationSetCarriesSASHealthOnlyOnTheProbedDrive(t *testing.T) {
	found := discoverHardware(driveFixture(), fixtureTime(), "linux")
	sasDevice := driveByKernel(t, found, "sdb")
	health := map[string]SASSCSIHealth{sasHealthKey(sasDevice): sasHealthTestOK()}

	set := buildObservationSetWithHealth(found, health)
	sas := storageDeviceByPath(t, set, "/dev/sdb")
	if sas.Health.SASSCSI.Status != HealthOK || sas.Health.SASSCSI.Availability != AvailabilityOK {
		t.Fatalf("SAS drive health = %#v", sas.Health.SASSCSI)
	}
	requireNumberMeasurement(t, sas.Health.SASSCSI.Temperature, 34, "celsius")
	requireNumberMeasurement(t, sas.Health.SASSCSI.MediaErrors, 0, "errors")
	requireNumberMeasurement(t, sas.Health.SASSCSI.GrownDefects, 2, "defects")

	sata := storageDeviceByPath(t, set, "/dev/sdc")
	if sata.Health.SASSCSI.Availability != AvailabilityUnknown ||
		sata.Health.SASSCSI.Status != HealthUnknown {
		t.Fatalf("SATA SAS/SCSI health = %#v", sata.Health.SASSCSI)
	}

	if set.Health.SASSCSI.Domain != DomainSASSCSI ||
		set.Health.SASSCSI.Status != HealthOK ||
		set.Health.SASSCSI.Availability != AvailabilityOK {
		t.Fatalf("SAS/SCSI domain = %#v", set.Health.SASSCSI)
	}
	if !strings.Contains(set.Health.SASSCSI.Summary, "1 SAS drive(s): 1 ok") {
		t.Fatalf("SAS/SCSI summary = %q", set.Health.SASSCSI.Summary)
	}
	if set.Health.Device.Status != HealthUnknown {
		t.Fatalf("device domain was merged with SAS/SCSI health: %#v", set.Health.Device)
	}
}

func TestSASSCSIDomainGradesOnlySASDevices(t *testing.T) {
	observedAt := sasHealthTestObservedAt()
	degraded := sasHealthTestOK()
	degraded.Status = HealthDegraded
	degraded.Reason = "media errors"
	devices := []StorageDevice{
		{
			DriveEvidence: DriveEvidence{Protocol: driveProtocolSAS},
			Health:        DriveHealth{SASSCSI: degraded},
		},
		{
			DriveEvidence: DriveEvidence{Protocol: driveProtocolSATA},
			Health:        DriveHealth{SASSCSI: sasSCSIHealthOtherProtocol(driveProtocolSATA, observedAt)},
		},
	}
	domain := sasSCSIHealthDomain(devices, observedAt)
	if domain.Status != HealthDegraded || domain.Availability != AvailabilityOK {
		t.Fatalf("degraded SAS domain = %#v", domain)
	}

	permission := sasSCSIHealthFailure(AvailabilityPermissionDenied, observedAt, "denied")
	domain = sasSCSIHealthDomain([]StorageDevice{{
		DriveEvidence: DriveEvidence{Protocol: driveProtocolSAS},
		Health:        DriveHealth{SASSCSI: permission},
	}}, observedAt)
	if domain.Status != HealthUnknown || domain.Availability != AvailabilityPermissionDenied {
		t.Fatalf("permission SAS domain = %#v", domain)
	}

	empty := sasSCSIHealthDomain(nil, observedAt)
	if empty.Status != HealthUnknown || empty.Availability != AvailabilityUnknown {
		t.Fatalf("empty SAS domain = %#v", empty)
	}
}

func TestSASHealthTableAndMetricsExposeCollectedEvidence(t *testing.T) {
	found := discoverHardware(driveFixture(), fixtureTime(), "linux")
	sasDevice := driveByKernel(t, found, "sdb")
	health := map[string]SASSCSIHealth{sasHealthKey(sasDevice): sasHealthTestOK()}

	rows := hbaDeviceRowsWithHealth(found, health)
	sasRow := sasHealthTestRowByPath(t, rows, "/dev/sdb")
	if len(sasRow) != 19 {
		t.Fatalf("SAS row columns = %d, want 19 (%#v)", len(sasRow), sasRow)
	}
	if sasRow[15] != "ok" || sasRow[16] != "34 celsius" ||
		sasRow[17] != "0 errors" || sasRow[18] != "2 defects" {
		t.Fatalf("SAS health row = %#v", sasRow)
	}
	sataRow := sasHealthTestRowByPath(t, rows, "/dev/sdc")
	if sataRow[15] != "unknown" {
		t.Fatalf("SATA health row = %#v", sataRow)
	}

	settings := currentHbaSettingsForTest(t)
	values := metricValues(hbaCollectMetricsWithHealth(settings, startSamplerForTest(t), found, health))
	requireMetric(t, values, "hba_sas_scsi_health_drives_total", 1)
	requireMetric(t, values, "hba_sas_scsi_health_ok_total", 1)
	requireMetric(t, values, "hba_sas_scsi_health_degraded_total", 0)
	requireMetric(t, values, "hba_sas_scsi_health_unknown_total", 0)

	tables := hbaCollectTablesWithHealth(found, health)
	if len(tables) != 3 {
		t.Fatalf("collector tables = %#v", tables)
	}
	var deviceTable map[string]interface{}
	for _, table := range tables {
		if table["id"] == "hba_devices" {
			deviceTable = table
		}
	}
	if deviceTable == nil {
		t.Fatalf("hba_devices table missing: %#v", tables)
	}
	headers, _ := deviceTable["headers"].([]string)
	if len(headers) != 19 || headers[15] != "SAS Health" {
		t.Fatalf("drive table headers = %#v", headers)
	}
}

func TestCollectResponseCarriesSASHealth(t *testing.T) {
	found := discoverHardware(driveFixture(), fixtureTime(), "linux")
	sasDevice := driveByKernel(t, found, "sdb")
	health := map[string]SASSCSIHealth{sasHealthKey(sasDevice): sasHealthTestOK()}

	response := collectResponseWithHealth(currentHbaSettingsForTest(t), startSamplerForTest(t), found, health)
	telemetry, ok := response["telemetry"].(map[string]interface{})
	if !ok {
		t.Fatalf("telemetry missing: %#v", response)
	}
	observations, ok := telemetry["observations"].(ObservationSet)
	if !ok {
		t.Fatalf("observations missing: %#v", telemetry)
	}
	device := storageDeviceByPath(t, observations, "/dev/sdb")
	if device.Health.SASSCSI.Status != HealthOK {
		t.Fatalf("response drive health = %#v", device.Health.SASSCSI)
	}

	tables, _ := response["tables"].([]map[string]interface{})
	for _, table := range tables {
		if table["id"] != "hba_devices" {
			continue
		}
		rows, _ := table["rows"].([][]string)
		row := sasHealthTestRowByPath(t, rows, "/dev/sdb")
		if row[15] != "ok" {
			t.Fatalf("response health row = %#v", row)
		}
		return
	}
	t.Fatalf("hba_devices table missing: %#v", tables)
}

func sasHealthTestRowByPath(t *testing.T, rows [][]string, path string) []string {
	t.Helper()
	for _, row := range rows {
		if len(row) > 2 && row[2] == path {
			return row
		}
	}
	t.Fatalf("row for %s missing from %#v", path, rows)
	return nil
}

func TestSmartctlExitReasonUsesStderrFirstLine(t *testing.T) {
	reason := smartctlExitReason(2, []byte("\n  device open failed  \nsecond line\n"))
	if !strings.Contains(reason, "status 2") || !strings.Contains(reason, "device open failed") {
		t.Fatalf("exit reason = %q", reason)
	}
}

func TestSmartIntervalDurationFallsBackToDefault(t *testing.T) {
	settings := defaultHbaSettings()
	settings.SmartInterval = "not-a-duration"
	if got := smartIntervalDuration(settings); got != defaultSmartInterval {
		t.Fatalf("invalid interval = %s, want %s", got, defaultSmartInterval)
	}
	settings.SmartInterval = "90s"
	if got := smartIntervalDuration(settings); got != 90*time.Second {
		t.Fatalf("valid interval = %s, want 90s", got)
	}
}

func TestSASHealthCacheKeyChangesWithIdentity(t *testing.T) {
	device := sasHealthTestDevice()
	first := sasHealthCacheKey(device)
	device.Serial = Field{Value: "DIFFERENT", State: stateOK}
	second := sasHealthCacheKey(device)
	if first == second {
		t.Fatalf("cache key did not change with serial: %q", first)
	}
	device.KernelName = "sdc"
	if got := sasHealthCacheKey(device); got != second {
		t.Fatalf("cache key changed with only a kernel rename: %q, want %q", got, second)
	}
}

func TestFindSmartctlBinaryUsesFixedExecutablePaths(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "smartctl")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write fake smartctl: %v", err)
	}
	old := smartctlBinaryPaths
	smartctlBinaryPaths = []string{filepath.Join(dir, "missing"), binary}
	t.Cleanup(func() { smartctlBinaryPaths = old })

	if got := findSmartctlBinary(); got != binary {
		t.Fatalf("binary = %q, want %q", got, binary)
	}
	probe := newSmartctlProbe()
	if probe.binary != binary || probe.runner == nil || probe.timeout != defaultSASHealthProbeTimeout {
		t.Fatalf("probe = %#v", probe)
	}

	smartctlBinaryPaths = []string{filepath.Join(dir, "missing")}
	if got := findSmartctlBinary(); got != "" {
		t.Fatalf("missing binary = %q, want empty", got)
	}

	notExecutable := filepath.Join(dir, "smartctl-noexec")
	if err := os.WriteFile(notExecutable, []byte("not executable"), 0o644); err != nil {
		t.Fatalf("write non-executable smartctl: %v", err)
	}
	smartctlBinaryPaths = []string{notExecutable}
	if got := findSmartctlBinary(); got != notExecutable {
		t.Fatalf("non-executable binary = %q, want %q", got, notExecutable)
	}
}

func TestSmartctlProbeWithoutRunner(t *testing.T) {
	health := smartctlProbe{binary: "/usr/sbin/smartctl", timeout: time.Second}.
		Probe(context.Background(), sasHealthTestDevice(), sasHealthTestObservedAt())
	if health.Availability != AvailabilityUnavailable || !strings.Contains(health.Reason, "runner") {
		t.Fatalf("missing-runner health = %#v", health)
	}
}

func TestSmartctlProbeHonorsCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	probe, _ := smartctlProbeWithResult(commandResult{stdout: smartctlHealthyJSON()})
	health := probe.Probe(ctx, sasHealthTestDevice(), sasHealthTestObservedAt())

	if health.Availability != AvailabilityError || !strings.Contains(health.Reason, "cancelled") {
		t.Fatalf("cancelled health = %#v", health)
	}
}

func TestBoundedBufferExactLimitAndDisabled(t *testing.T) {
	buffer := &boundedBuffer{limit: 4}
	if written, _ := buffer.Write([]byte("abcd")); written != 4 || buffer.truncated {
		t.Fatalf("exact write = %d, truncated %v", written, buffer.truncated)
	}
	if written, _ := buffer.Write([]byte("e")); written != 1 || !buffer.truncated {
		t.Fatalf("overflow write = %d, truncated %v", written, buffer.truncated)
	}

	disabled := &boundedBuffer{limit: 0}
	if written, _ := disabled.Write([]byte("abc")); written != 3 || disabled.truncated || len(disabled.Bytes()) != 0 {
		t.Fatalf("disabled buffer = %d, truncated %v, bytes %q", written, disabled.truncated, disabled.Bytes())
	}
}

func TestSASHealthKeyFallsBackToStableIdentity(t *testing.T) {
	device := sasHealthTestDevice()
	device.KernelName = ""
	key := sasHealthKey(device)
	if key == "" || strings.HasPrefix(key, "kernel:") {
		t.Fatalf("fallback key = %q", key)
	}
}

func TestSmartctlExitReasonWithoutStderr(t *testing.T) {
	if got := smartctlExitReason(4, nil); got != "smartctl exited with status 4" {
		t.Fatalf("exit reason = %q", got)
	}
}

func TestMeasurementTableText(t *testing.T) {
	if got := measurementTableText(newNumber(34, "celsius", "src", "t")); got != "34 celsius" {
		t.Fatalf("number text = %q", got)
	}
	if got := measurementTableText(newText("ok", "src", "t")); got != "ok" {
		t.Fatalf("text = %q", got)
	}
	if got := measurementTableText(Measurement{Availability: AvailabilityOK}); got != "ok" {
		t.Fatalf("empty ok text = %q", got)
	}
	denied := unavailableMeasurement(AvailabilityPermissionDenied, "src", "t", "denied")
	if got := measurementTableText(denied); got != "unavailable (permission_denied)" {
		t.Fatalf("unavailable text = %q", got)
	}
}

func TestSASHealthTableText(t *testing.T) {
	if got := sasHealthTableText(SASSCSIHealth{Status: HealthOK, Availability: AvailabilityOK}); got != "ok" {
		t.Fatalf("healthy text = %q", got)
	}
	if got := sasHealthTableText(SASSCSIHealth{Status: HealthUnknown, Availability: AvailabilityUnknown}); got != "unknown" {
		t.Fatalf("unknown text = %q", got)
	}
	denied := SASSCSIHealth{Status: HealthUnknown, Availability: AvailabilityPermissionDenied}
	if got := sasHealthTableText(denied); got != "unknown (permission_denied)" {
		t.Fatalf("denied text = %q", got)
	}
	timedOut := SASSCSIHealth{Status: HealthUnknown, Availability: AvailabilityError, Failure: sasFailureTimeout}
	if got := sasHealthTableText(timedOut); got != "unknown (error: timeout)" {
		t.Fatalf("timeout text = %q", got)
	}
}

func TestSASSCSIHealthDomainUsesAvailability(t *testing.T) {
	observedAt := sasHealthTestObservedAt()
	unsupported := sasSCSIHealthFailure(AvailabilityUnsupported, observedAt, "no pages")
	unavailable := sasSCSIHealthFailure(AvailabilityUnavailable, observedAt, "not found")
	domain := sasSCSIHealthDomain([]StorageDevice{{
		DriveEvidence: DriveEvidence{Protocol: driveProtocolSAS},
		Health:        DriveHealth{SASSCSI: unsupported},
	}}, observedAt)
	if domain.Status != HealthUnsupported || domain.Availability != AvailabilityUnsupported {
		t.Fatalf("unsupported domain = %#v", domain)
	}

	domain = sasSCSIHealthDomain([]StorageDevice{{
		DriveEvidence: DriveEvidence{Protocol: driveProtocolSAS},
		Health:        DriveHealth{SASSCSI: unavailable},
	}}, observedAt)
	if domain.Status != HealthUnavailable || domain.Availability != AvailabilityUnavailable {
		t.Fatalf("unavailable domain = %#v", domain)
	}
}

func TestCollectSASHealthWithoutSASDrivesClearsCache(t *testing.T) {
	cache := newSASHealthCache()
	cache.put("stale", sasHealthTestOK(), fixtureTime())
	if _, ok := cache.get("stale", fixtureTime(), time.Minute); !ok {
		t.Fatal("stale cache entry was not stored")
	}

	found := discoverHardware(newFixture(), fixtureTime(), "linux")
	health := collectSASHealth(defaultHbaSettings(), found, &countingSASHealthProber{}, cache, fixtureTime())
	if len(health) != 0 {
		t.Fatalf("health without SAS drives = %#v", health)
	}
	if _, ok := cache.get("stale", fixtureTime(), time.Minute); ok {
		t.Fatal("cache entry survived a pass with no SAS drives")
	}
}

func TestCollectSASHealthWithoutProber(t *testing.T) {
	found := discoverHardware(driveFixture(), fixtureTime(), "linux")
	health := collectSASHealth(defaultHbaSettings(), found, nil, nil, fixtureTime())
	sas := health["kernel:sdb"]
	if sas.Availability != AvailabilityUnknown || sas.Status != HealthUnknown {
		t.Fatalf("missing-prober health = %#v", sas)
	}
	if !strings.Contains(sas.Reason, "not collected") {
		t.Fatalf("missing-prober reason = %q", sas.Reason)
	}
}

func TestSmartctlProbeTreatsCommandFailureAsError(t *testing.T) {
	probe, _ := smartctlProbeWithResult(commandResult{
		stdout:   smartctlHealthyJSON(),
		stderr:   []byte("command failed\n"),
		exitCode: 4,
	})
	health := probe.Probe(context.Background(), sasHealthTestDevice(), sasHealthTestObservedAt())

	if health.Availability != AvailabilityError || health.Status != HealthUnknown ||
		health.Failure != sasFailureCommandFailed {
		t.Fatalf("command-failure health = %#v", health)
	}
	if !strings.Contains(health.Reason, "status 4") {
		t.Fatalf("command-failure reason = %q", health.Reason)
	}
	requireNumberMeasurement(t, health.Temperature, 34, "celsius")
}

func TestSmartctlProbeTreatsOpenFailurePermissionAsPermissionDenied(t *testing.T) {
	probe, _ := smartctlProbeWithResult(commandResult{
		stdout:   smartctlHealthyJSON(),
		stderr:   []byte("Permission denied\n"),
		exitCode: 2,
	})
	health := probe.Probe(context.Background(), sasHealthTestDevice(), sasHealthTestObservedAt())

	if health.Availability != AvailabilityPermissionDenied || health.Status != HealthUnknown ||
		health.Failure != sasFailureDeviceAccess {
		t.Fatalf("open-failure health = %#v", health)
	}
}

func TestSmartctlProbeDoesNotInventCompleteMediaTotals(t *testing.T) {
	for _, testCase := range []struct {
		name       string
		payload    string
		wantStatus HealthStatus
		wantReason string
	}{
		{
			name: "partial zero",
			payload: `{"smart_status":{"passed":true},"scsi_error_counter_log":` +
				`{"read":{"total_uncorrected_errors":0}},"serial_number":"Z1Z2ABCD"}`,
			wantStatus: HealthOK,
		},
		{
			name: "partial nonzero",
			payload: `{"smart_status":{"passed":true},"scsi_error_counter_log":` +
				`{"read":{"total_uncorrected_errors":3}},"serial_number":"Z1Z2ABCD"}`,
			wantStatus: HealthDegraded,
			wantReason: "at least 3",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			probe, _ := smartctlProbeWithResult(commandResult{stdout: []byte(testCase.payload)})
			health := probe.Probe(context.Background(), sasHealthTestDevice(), sasHealthTestObservedAt())

			if health.Status != testCase.wantStatus {
				t.Fatalf("status = %q, want %q", health.Status, testCase.wantStatus)
			}
			if health.MediaErrors.Availability != AvailabilityUnsupported {
				t.Fatalf("partial media availability = %q", health.MediaErrors.Availability)
			}
			if !strings.Contains(health.MediaErrors.Error, "complete") {
				t.Fatalf("partial media reason = %q", health.MediaErrors.Error)
			}
			if testCase.wantReason != "" && !strings.Contains(health.Reason, testCase.wantReason) {
				t.Fatalf("reason = %q, want %q", health.Reason, testCase.wantReason)
			}
		})
	}
}

func TestSmartctlProbeAcceptsReadWriteMediaBase(t *testing.T) {
	payload := `{"smart_status":{"passed":true},"scsi_error_counter_log":` +
		`{"read":{"total_uncorrected_errors":0},"write":{"total_uncorrected_errors":0}},` +
		`"serial_number":"Z1Z2ABCD"}`
	probe, _ := smartctlProbeWithResult(commandResult{stdout: []byte(payload)})
	health := probe.Probe(context.Background(), sasHealthTestDevice(), sasHealthTestObservedAt())

	if health.Status != HealthOK || health.MediaErrors.Availability != AvailabilityOK {
		t.Fatalf("read/write media health = %#v", health)
	}
	requireNumberMeasurement(t, health.MediaErrors, 0, "errors")
}

func TestSmartctlProbeFailingDiskBitOverridesPassedStatus(t *testing.T) {
	payload := `{"smartctl":{"exit_status":8},"smart_status":{"passed":true},` +
		`"serial_number":"Z1Z2ABCD"}`
	probe, _ := smartctlProbeWithResult(commandResult{stdout: []byte(payload)})
	health := probe.Probe(context.Background(), sasHealthTestDevice(), sasHealthTestObservedAt())

	if health.Availability != AvailabilityOK || health.Status != HealthDegraded {
		t.Fatalf("failing-disk health = %#v", health)
	}
	if !strings.Contains(health.Reason, "failing disk") {
		t.Fatalf("failing-disk reason = %q", health.Reason)
	}
}

func TestSmartctlProbeKeepsFailingDiskWithoutHealthPages(t *testing.T) {
	payload := `{"smartctl":{"exit_status":8},"serial_number":"Z1Z2ABCD"}`
	probe, _ := smartctlProbeWithResult(commandResult{stdout: []byte(payload)})
	health := probe.Probe(context.Background(), sasHealthTestDevice(), sasHealthTestObservedAt())

	if health.Availability != AvailabilityOK || health.Status != HealthDegraded {
		t.Fatalf("failing-disk verdict = %#v", health)
	}
	if health.MediaErrors.Availability != AvailabilityUnsupported {
		t.Fatalf("failing-disk media = %#v", health.MediaErrors)
	}
}

func TestSmartctlExitStatusCombinesProcessAndReportBits(t *testing.T) {
	report, err := decodeSmartctlReport([]byte(`{"smartctl":{"exit_status":8}}`))
	if err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if got := smartctlExitStatus(commandResult{exitCode: 4}, report); got != 12 {
		t.Fatalf("combined exit status = %d, want 12", got)
	}
}

func TestExecSmartctlRunnerReadsHealthyReport(t *testing.T) {
	script := filepath.Join(t.TempDir(), "smartctl")
	payload := "#!/bin/sh\ncat <<'EOF'\n" + string(smartctlHealthyJSON()) + "\nEOF\n"
	if err := os.WriteFile(script, []byte(payload), 0o755); err != nil {
		t.Fatalf("write fake smartctl: %v", err)
	}
	probe := smartctlProbe{binary: script, runner: execSmartctlRunner{}, timeout: time.Second}
	health := probe.Probe(context.Background(), sasHealthTestDevice(), sasHealthTestObservedAt())

	if health.Availability != AvailabilityOK || health.Status != HealthOK {
		t.Fatalf("real-runner health = %#v", health)
	}
}

func TestSASHealthMetricsUseStatusAndAvailability(t *testing.T) {
	observedAt := sasHealthTestObservedAt()
	values := metricValues(hbaSASHealthMetrics(map[string]SASSCSIHealth{
		"ok":          sasHealthTestOK(),
		"denied":      sasSCSIHealthFailure(AvailabilityPermissionDenied, observedAt, "denied"),
		"unsupported": sasSCSIHealthFailure(AvailabilityUnsupported, observedAt, "no pages"),
		"unavailable": sasSCSIHealthFailure(AvailabilityUnavailable, observedAt, "not found"),
		"error":       sasSCSIHealthProbeFailure(observedAt, AvailabilityError, sasFailureTimeout, "timeout"),
	}))
	requireMetric(t, values, "hba_sas_scsi_health_drives_total", 5)
	requireMetric(t, values, "hba_sas_scsi_health_ok_total", 1)
	requireMetric(t, values, "hba_sas_scsi_health_degraded_total", 0)
	requireMetric(t, values, "hba_sas_scsi_health_unknown_total", 4)
	requireMetric(t, values, "hba_sas_scsi_health_unavailable_total", 1)
	requireMetric(t, values, "hba_sas_scsi_health_unsupported_total", 1)
	requireMetric(t, values, "hba_sas_scsi_health_permission_denied_total", 1)
	requireMetric(t, values, "hba_sas_scsi_health_error_total", 1)
}

func TestCollectSASHealthRetriesUncacheableResults(t *testing.T) {
	now := fixtureTime()
	found := discoverHardware(driveFixture(), now, "linux")
	settings := defaultHbaSettings()
	settings.SmartInterval = "5m"
	prober := &countingSASHealthProber{
		health: sasSCSIHealthFailure(AvailabilityError, "", "timeout"),
	}
	cache := newSASHealthCache()

	collectSASHealth(settings, found, prober, cache, now)
	collectSASHealth(settings, found, prober, cache, now.Add(time.Minute))
	if prober.count() != 2 {
		t.Fatalf("uncacheable result was cached: %d probes", prober.count())
	}

	prober.health = sasHealthTestOK()
	collectSASHealth(settings, found, prober, cache, now.Add(2*time.Minute))
	collectSASHealth(settings, found, prober, cache, now.Add(3*time.Minute))
	if prober.count() != 3 {
		t.Fatalf("usable result was not cached: %d probes", prober.count())
	}
}
