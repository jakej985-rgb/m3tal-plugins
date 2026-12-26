package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

type smartctlATADoc struct {
	SmartStatus *struct {
		Passed *bool `json:"passed"`
	} `json:"smart_status"`
	Temperature *struct {
		Current *float64 `json:"current"`
	} `json:"temperature"`
	PowerOnTime *struct {
		Hours *float64 `json:"hours"`
	} `json:"power_on_time"`
	PowerCycleCount *float64 `json:"power_cycle_count"`
	ATASmartAttr    *struct {
		Table []struct {
			ID     int    `json:"id"`
			Name   string `json:"name"`
			Value  int    `json:"value"`
			Worst  int    `json:"worst"`
			Thresh int    `json:"thresh"`
			Raw    struct {
				Value  int64  `json:"value"`
				String string `json:"string"`
			} `json:"raw"`
			WhenFailed string `json:"when_failed"`
		} `json:"table"`
	} `json:"ata_smart_attributes"`
	Smartctl *struct {
		Messages []struct {
			String   string `json:"string"`
			Severity string `json:"severity"`
		} `json:"messages"`
	} `json:"smartctl"`
}

func firstSmartctlMessage(sc *struct {
	Messages []struct {
		String   string `json:"string"`
		Severity string `json:"severity"`
	} `json:"messages"`
}) string {
	if sc == nil || len(sc.Messages) == 0 {
		return ""
	}
	for _, m := range sc.Messages {
		if strings.EqualFold(m.Severity, "error") && strings.TrimSpace(m.String) != "" {
			return strings.TrimSpace(m.String)
		}
	}
	return strings.TrimSpace(sc.Messages[0].String)
}

func probeATAHealth(ctx context.Context, devPath string, tools ToolAvailability, now time.Time) (*ATAHealth, string, string) {
	if !validateMonitoredDevicePath(devPath) {
		return nil, AvailabilityError, "invalid SATA device path"
	}
	if !tools.SmartctlAvailable {
		return nil, AvailabilityUnavailable, "smartctl not installed"
	}

	out, err := runBoundedCommand(ctx, "smartctl", "-j", "-a", devPath)
	if len(out) > 0 && isJSONObjectStart(out) {
		health, avail, reason := parseSmartctlATAJSON(out, "direct", now)
		if health != nil && avail == AvailabilityOK {
			return health, AvailabilityOK, ""
		}
		if avail == AvailabilityPermDenied {
			return nil, avail, reason
		}
	} else if err != nil && classifyCommandError(err) == AvailabilityPermDenied {
		return nil, AvailabilityPermDenied, err.Error()
	}

	// Retry with SAT pass-through for drives behind HBAs or USB/SAS-ATA bridges.
	satOut, satErr := runBoundedCommand(ctx, "smartctl", "-j", "-d", "sat", "-a", devPath)
	if len(satOut) > 0 && isJSONObjectStart(satOut) {
		health, avail, reason := parseSmartctlATAJSON(satOut, "sat", now)
		if health != nil && avail == AvailabilityOK {
			return health, AvailabilityOK, ""
		}
		if avail != AvailabilityError {
			return nil, avail, reason
		}
	}
	if satErr != nil {
		return nil, classifyCommandError(satErr), satErr.Error()
	}
	if err != nil {
		return nil, classifyCommandError(err), err.Error()
	}
	return nil, AvailabilityUnsupported, "SMART ATA telemetry unsupported or unavailable"
}

func parseSmartctlATAJSON(raw []byte, passthrough string, now time.Time) (*ATAHealth, string, string) {
	var doc smartctlATADoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, AvailabilityError, err.Error()
	}
	if doc.SmartStatus == nil && doc.ATASmartAttr == nil && doc.Temperature == nil {
		msg := firstSmartctlMessage(doc.Smartctl)
		if msg != "" {
			return nil, classifyCommandError(errors.New(msg)), msg
		}
		return nil, AvailabilityUnsupported, "ATA SMART attributes not reported"
	}

	src := "smartctl:ata:" + passthrough
	h := &ATAHealth{
		PassThroughMode:      passthrough,
		TemperatureC:         unavailableValue(AvailabilityUnavailable, "celsius", src, "temperature not reported", now),
		PowerOnHours:         unavailableValue(AvailabilityUnavailable, "hours", src, "power-on hours not reported", now),
		PowerCycleCount:      unavailableValue(AvailabilityUnavailable, "count", src, "power cycle count not reported", now),
		ReallocatedSectors:   unavailableValue(AvailabilityUnavailable, "sectors", src, "attribute 5 not reported", now),
		PendingSectors:       unavailableValue(AvailabilityUnavailable, "sectors", src, "attribute 197 not reported", now),
		UncorrectableSectors: unavailableValue(AvailabilityUnavailable, "sectors", src, "attribute 198 not reported", now),
		InterfaceCRCErrors:   unavailableValue(AvailabilityUnavailable, "errors", src, "attribute 199 not reported", now),
	}
	if doc.SmartStatus != nil && doc.SmartStatus.Passed != nil {
		h.SmartPassed = doc.SmartStatus.Passed
	}
	if doc.Temperature != nil && doc.Temperature.Current != nil {
		h.TemperatureC = newNumberValue(*doc.Temperature.Current, "celsius", src, now)
	}
	if doc.PowerOnTime != nil && doc.PowerOnTime.Hours != nil {
		h.PowerOnHours = newNumberValue(*doc.PowerOnTime.Hours, "hours", src, now)
	}
	if doc.PowerCycleCount != nil {
		h.PowerCycleCount = newNumberValue(*doc.PowerCycleCount, "count", src, now)
	}

	if doc.ATASmartAttr != nil {
		for _, row := range doc.ATASmartAttr.Table {
			h.Attributes = append(h.Attributes, ATAAttribute{
				ID:         row.ID,
				Name:       row.Name,
				Value:      row.Value,
				Worst:      row.Worst,
				Threshold:  row.Thresh,
				RawValue:   row.Raw.Value,
				RawString:  row.Raw.String,
				WhenFailed: row.WhenFailed,
			})
			switch row.ID {
			case 5:
				h.ReallocatedSectors = newNumberValue(float64(row.Raw.Value), "sectors", src, now)
			case 9:
				if h.PowerOnHours.Availability != AvailabilityOK {
					h.PowerOnHours = newNumberValue(float64(row.Raw.Value), "hours", src, now)
				}
			case 12:
				if h.PowerCycleCount.Availability != AvailabilityOK {
					h.PowerCycleCount = newNumberValue(float64(row.Raw.Value), "count", src, now)
				}
			case 190, 194:
				if h.TemperatureC.Availability != AvailabilityOK {
					// Low byte of raw temperature value holds current Celsius on standard ATA drives.
					tempC := float64(row.Raw.Value & 0xff)
					if tempC > 0 && tempC < 150 {
						h.TemperatureC = newNumberValue(tempC, "celsius", src, now)
					}
				}
			case 197:
				h.PendingSectors = newNumberValue(float64(row.Raw.Value), "sectors", src, now)
			case 198:
				h.UncorrectableSectors = newNumberValue(float64(row.Raw.Value), "sectors", src, now)
			case 199:
				h.InterfaceCRCErrors = newNumberValue(float64(row.Raw.Value), "errors", src, now)
			}
		}
	}

	return h, AvailabilityOK, ""
}
