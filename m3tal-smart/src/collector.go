package main

import (
	"context"
	"os/exec"
	"sync"
	"time"
)

const maxDriveHistoryPoints = 60

// SmartCollector coordinates read-only device discovery, protocol-specific health probes,
// stable identity tracking, and bounded history for Smart Disk.
type SmartCollector struct {
	mu           sync.RWMutex
	sysBlockRoot string
	firstSeen    map[string]string
	history      map[string][]DriveHistoryPoint
	last         *CollectionSnapshot
	stopCh       chan struct{}
	wg           sync.WaitGroup
}

func NewSmartCollector(sysBlockRoot string) *SmartCollector {
	if sysBlockRoot == "" {
		sysBlockRoot = "/sys/block"
	}
	return &SmartCollector{
		sysBlockRoot: sysBlockRoot,
		firstSeen:    make(map[string]string),
		history:      make(map[string][]DriveHistoryPoint),
	}
}

func detectToolAvailability() ToolAvailability {
	tools := ToolAvailability{}
	if p, err := exec.LookPath("smartctl"); err == nil {
		tools.SmartctlAvailable = true
		tools.SmartctlPath = p
	}
	if p, err := exec.LookPath("nvme"); err == nil {
		tools.NVMeAvailable = true
		tools.NVMePath = p
	}
	return tools
}

// Start launches the bounded background sampler according to scan_interval.
// It never triggers SMART self-tests automatically.
func (c *SmartCollector) Start() {
	c.mu.Lock()
	if c.stopCh != nil {
		c.mu.Unlock()
		return
	}
	c.stopCh = make(chan struct{})
	stopCh := c.stopCh
	c.mu.Unlock()

	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.CollectOnce(context.Background())

		for {
			settings := currentSmartSettings()
			interval, err := time.ParseDuration(settings.ScanInterval)
			if err != nil || interval < 5*time.Second {
				interval = 60 * time.Second
			}
			timer := time.NewTimer(interval)
			select {
			case <-stopCh:
				timer.Stop()
				return
			case <-timer.C:
				c.CollectOnce(context.Background())
			}
		}
	}()
}

func (c *SmartCollector) Stop() {
	c.mu.Lock()
	stopCh := c.stopCh
	c.stopCh = nil
	c.mu.Unlock()
	if stopCh != nil {
		close(stopCh)
	}
	c.wg.Wait()
}

// LatestOrCollect returns the most recent cached snapshot or performs one bounded collection.
func (c *SmartCollector) LatestOrCollect(ctx context.Context) CollectionSnapshot {
	c.mu.RLock()
	if c.last != nil {
		snap := *c.last
		c.mu.RUnlock()
		return snap
	}
	c.mu.RUnlock()
	return c.CollectOnce(ctx)
}

// CollectOnce runs a single read-only discovery + probe pass and updates bounded history.
func (c *SmartCollector) CollectOnce(ctx context.Context) CollectionSnapshot {
	start := time.Now()
	now := start.UTC()
	tools := detectToolAvailability()

	rawDrives := discoverBlockDevices(c.sysBlockRoot)

	c.mu.Lock()
	drives := reconcileDriveIdentities(rawDrives, c.firstSeen, now)
	c.mu.Unlock()

	nvmeDrives := make([]DriveSnapshot, 0)
	sataDrives := make([]DriveSnapshot, 0)
	outOfScope := make([]DriveSnapshot, 0)
	var errorsList []string

	for _, d := range drives {
		if d.OutOfScope {
			outOfScope = append(outOfScope, DriveSnapshot{
				Drive:        d,
				Availability: AvailabilityUnsupported,
				Status:       "out_of_scope",
				StatusReason: d.OutOfScopeReason,
				CollectedAt:  now.Format(time.RFC3339),
			})
			continue
		}

		switch d.Protocol {
		case ProtocolNVMe:
			health, avail, reason := probeNVMeHealth(ctx, d.DevicePath, tools, now)
			status, statusReason := evaluateNVMeStatus(health, avail, reason)
			var tempPtr, wearPtr *float64
			if health != nil {
				tempPtr = health.TemperatureC.Value
				wearPtr = health.PercentageUsed.Value
			}
			hist := c.appendHistory(d.Identity, DriveHistoryPoint{
				Timestamp:      now.Format(time.RFC3339),
				TemperatureC:   tempPtr,
				PercentageUsed: wearPtr,
			})
			nvmeDrives = append(nvmeDrives, DriveSnapshot{
				Drive:        d,
				NVMe:         health,
				Availability: avail,
				Status:       status,
				StatusReason: statusReason,
				CollectedAt:  now.Format(time.RFC3339),
				History:      hist,
			})
		default:
			health, avail, reason := probeATAHealth(ctx, d.DevicePath, tools, now)
			status, statusReason := evaluateATAStatus(health, avail, reason)
			var tempPtr *float64
			if health != nil {
				tempPtr = health.TemperatureC.Value
			}
			hist := c.appendHistory(d.Identity, DriveHistoryPoint{
				Timestamp:    now.Format(time.RFC3339),
				TemperatureC: tempPtr,
			})
			sataDrives = append(sataDrives, DriveSnapshot{
				Drive:        d,
				ATA:          health,
				Availability: avail,
				Status:       status,
				StatusReason: statusReason,
				CollectedAt:  now.Format(time.RFC3339),
				History:      hist,
			})
		}
	}

	summary := buildCollectionSummary(nvmeDrives, sataDrives, outOfScope)
	snap := CollectionSnapshot{
		CollectedAt:       now.Format(time.RFC3339),
		DurationMS:        time.Since(start).Milliseconds(),
		ToolStatus:        tools,
		Summary:           summary,
		NVMeDrives:        nvmeDrives,
		SATADrives:        sataDrives,
		OutOfScopeDevices: outOfScope,
		Errors:            errorsList,
	}

	c.mu.Lock()
	c.last = &snap
	c.mu.Unlock()
	return snap
}

func (c *SmartCollector) appendHistory(identity string, pt DriveHistoryPoint) []DriveHistoryPoint {
	if pt.TemperatureC == nil && pt.PercentageUsed == nil {
		c.mu.RLock()
		existing := append([]DriveHistoryPoint(nil), c.history[identity]...)
		c.mu.RUnlock()
		return existing
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	h := append(c.history[identity], pt)
	if len(h) > maxDriveHistoryPoints {
		h = append([]DriveHistoryPoint(nil), h[len(h)-maxDriveHistoryPoints:]...)
	}
	c.history[identity] = h
	return append([]DriveHistoryPoint(nil), h...)
}

func evaluateNVMeStatus(h *NVMeHealth, avail, reason string) (string, string) {
	if avail != AvailabilityOK || h == nil {
		return avail, reason
	}
	if (h.Healthy != nil && !*h.Healthy) || (h.CriticalWarning.Value != nil && *h.CriticalWarning.Value > 0) {
		return "critical", "NVMe critical warning or health check failed"
	}
	if h.MediaErrors.Value != nil && *h.MediaErrors.Value > 0 {
		return "warning", "NVMe media/data integrity errors recorded"
	}
	if h.PercentageUsed.Value != nil && *h.PercentageUsed.Value >= 90 {
		return "warning", "NVMe endurance percentage used >= 90%"
	}
	return "healthy", "NVMe SMART health nominal"
}

func evaluateATAStatus(h *ATAHealth, avail, reason string) (string, string) {
	if avail != AvailabilityOK || h == nil {
		return avail, reason
	}
	if h.SmartPassed != nil && !*h.SmartPassed {
		return "critical", "ATA SMART overall health check failed"
	}
	if (h.ReallocatedSectors.Value != nil && *h.ReallocatedSectors.Value > 0) ||
		(h.PendingSectors.Value != nil && *h.PendingSectors.Value > 0) ||
		(h.UncorrectableSectors.Value != nil && *h.UncorrectableSectors.Value > 0) {
		return "warning", "ATA reallocated/pending/uncorrectable sectors > 0"
	}
	return "healthy", "ATA SMART health nominal"
}

func buildCollectionSummary(nvme, sata, outOfScope []DriveSnapshot) CollectionSummary {
	sum := CollectionSummary{
		MonitoredDrives: len(nvme) + len(sata),
		NVMeCount:       len(nvme),
		SATACount:       len(sata),
		OutOfScopeCount: len(outOfScope),
	}
	var maxTemp *float64
	var wearSum float64
	var wearCount int

	record := func(d DriveSnapshot) {
		switch d.Status {
		case "healthy":
			sum.HealthyCount++
		case "warning":
			sum.WarningCount++
		case "critical":
			sum.CriticalCount++
		case AvailabilityPermDenied:
			sum.PermissionDenied++
		default:
			sum.UnavailableCount++
		}
		var t *float64
		if d.NVMe != nil {
			t = d.NVMe.TemperatureC.Value
			if d.NVMe.PercentageUsed.Value != nil {
				wearSum += *d.NVMe.PercentageUsed.Value
				wearCount++
			}
		} else if d.ATA != nil {
			t = d.ATA.TemperatureC.Value
		}
		if t != nil && (maxTemp == nil || *t > *maxTemp) {
			val := *t
			maxTemp = &val
		}
	}

	for _, d := range nvme {
		record(d)
	}
	for _, d := range sata {
		record(d)
	}

	sum.MaxTempCelsius = maxTemp
	if wearCount > 0 {
		avg := wearSum / float64(wearCount)
		sum.AvgNVMeWearUsedPct = &avg
	}

	switch {
	case sum.MonitoredDrives == 0:
		sum.OverallHealthSummary = "NO MONITORED DRIVES"
	case sum.CriticalCount > 0:
		sum.OverallHealthSummary = "CRITICAL"
	case sum.WarningCount > 0:
		sum.OverallHealthSummary = "WARNING"
	case sum.HealthyCount > 0:
		sum.OverallHealthSummary = "HEALTHY"
	case sum.PermissionDenied > 0:
		sum.OverallHealthSummary = "PERMISSION DENIED"
	default:
		sum.OverallHealthSummary = "UNAVAILABLE"
	}
	return sum
}
