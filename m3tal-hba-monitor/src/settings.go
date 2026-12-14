package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// hbaSettings mirrors the settings advertised by plugin.yaml. The daemon keeps
// them in memory, applies Core's startup configuration to them, and persists
// changes so a restart keeps the operator's choices.
type hbaSettings struct {
	SampleInterval   string `json:"sample_interval"`
	RetentionDays    int    `json:"retention_days"`
	CollectSmart     bool   `json:"collect_smart"`
	SmartInterval    string `json:"smart_interval"`
	CollectEvents    bool   `json:"collect_events"`
	EventInterval    string `json:"event_interval"`
	AlertsEnabled    bool   `json:"alerts_enabled"`
	AlertCooldown    string `json:"alert_cooldown"`
	UIRefreshSeconds int    `json:"ui_refresh_seconds"`
	UIShowEmptyPhys  bool   `json:"ui_show_empty_phys"`
}

const (
	minRetentionDays    = 1
	maxRetentionDays    = 3650
	minUIRefreshSeconds = 5
	maxUIRefreshSeconds = 3600
)

func defaultHbaSettings() hbaSettings {
	return hbaSettings{
		SampleInterval:   "30s",
		RetentionDays:    30,
		CollectSmart:     true,
		SmartInterval:    "5m",
		CollectEvents:    true,
		EventInterval:    "10s",
		AlertsEnabled:    true,
		AlertCooldown:    "15m",
		UIRefreshSeconds: 30,
		UIShowEmptyPhys:  false,
	}
}

// applyHbaEnvironment applies the documented environment overrides. They are
// applied after the persisted file loads, so an operator can always override
// saved settings.
func applyHbaEnvironment(settings hbaSettings) hbaSettings {
	if value := strings.TrimSpace(os.Getenv("M3TAL_HBA_SAMPLE_INTERVAL")); value != "" {
		if interval, err := time.ParseDuration(value); err == nil && interval > 0 {
			settings.SampleInterval = interval.String()
		}
	}
	if value := strings.TrimSpace(os.Getenv("M3TAL_HBA_RETENTION_DAYS")); value != "" {
		if days, err := strconv.Atoi(value); err == nil && days >= minRetentionDays && days <= maxRetentionDays {
			settings.RetentionDays = days
		}
	}
	if envFlagDisabled("M3TAL_HBA_COLLECT_SMART") {
		settings.CollectSmart = false
	}
	if envFlagDisabled("M3TAL_HBA_COLLECT_EVENTS") {
		settings.CollectEvents = false
	}
	if envFlagDisabled("M3TAL_HBA_ALERTS_ENABLED") {
		settings.AlertsEnabled = false
	}
	if value := strings.TrimSpace(os.Getenv("M3TAL_HBA_ALERT_COOLDOWN")); value != "" {
		if cooldown, err := time.ParseDuration(value); err == nil && cooldown >= minAlertCooldown && cooldown <= maxAlertCooldown {
			settings.AlertCooldown = cooldown.String()
		}
	}
	return settings
}

// envFlagDisabled reports whether a documented environment flag turns a boolean
// setting off. "0" and "false" both count, in any letter case.
func envFlagDisabled(key string) bool {
	value := strings.TrimSpace(os.Getenv(key))
	return value == "0" || strings.EqualFold(value, "false")
}

func hbaSettingsPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "m3tal", "plugins", "hba-monitor", "config.json")
}

var (
	hbaSettingsMu sync.RWMutex
	hbaConfig     hbaSettings
)

// loadHbaSettings reads the persisted settings. A file that cannot be decoded
// or that fails validation is ignored, so a hand-edited bad value cannot become
// active settings; environment overrides are applied last.
func loadHbaSettings() hbaSettings {
	settings := defaultHbaSettings()
	if persisted, ok := readPersistedHbaSettings(hbaSettingsPath()); ok {
		settings = persisted
	}
	overridden := applyHbaEnvironment(settings)
	if err := validateCompleteHbaSettings(overridden); err == nil {
		settings = overridden
	}
	return settings
}

// readPersistedHbaSettings reads the persisted settings file and reports
// whether it holds usable settings. A missing, undecodable, or invalid file
// reports false so the caller keeps its current value.
func readPersistedHbaSettings(path string) (hbaSettings, bool) {
	if path == "" {
		return hbaSettings{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return hbaSettings{}, false
	}
	var persisted hbaSettings
	if err := json.Unmarshal(data, &persisted); err != nil {
		return hbaSettings{}, false
	}
	if err := validateCompleteHbaSettings(persisted); err != nil {
		return hbaSettings{}, false
	}
	return persisted, true
}

// initHbaSettings (re)loads the persisted settings into daemon state.
func initHbaSettings() {
	hbaSettingsMu.Lock()
	hbaConfig = loadHbaSettings()
	hbaSettingsMu.Unlock()
}

func currentHbaSettings() hbaSettings {
	hbaSettingsMu.RLock()
	defer hbaSettingsMu.RUnlock()
	return hbaConfig
}

func storeHbaSettings(settings hbaSettings) {
	hbaSettingsMu.Lock()
	hbaConfig = settings
	hbaSettingsMu.Unlock()
}

// positiveDuration accepts a duration string and normalizes it.
func positiveDuration(key string, raw interface{}) (string, error) {
	value, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("%s must be a duration string such as 30s", key)
	}
	interval, err := time.ParseDuration(strings.TrimSpace(value))
	if err != nil || interval <= 0 {
		return "", fmt.Errorf("%s must be a positive duration such as 30s, got %q", key, value)
	}
	return interval.String(), nil
}

// settingInt accepts the numeric shapes JSON and direct callers produce.
func settingInt(raw interface{}) (int, bool) {
	switch value := raw.(type) {
	case float64:
		if math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) {
			return 0, false
		}
		return int(value), true
	case int:
		return value, true
	case json.Number:
		parsed, err := value.Int64()
		if err != nil {
			return 0, false
		}
		return int(parsed), true
	}
	return 0, false
}

// validateHbaSettings checks submitted values without mutating daemon state.
func validateHbaSettings(current hbaSettings, values map[string]interface{}) (hbaSettings, error) {
	settings := current

	if raw, ok := values["sample_interval"]; ok {
		interval, err := positiveDuration("sample_interval", raw)
		if err != nil {
			return settings, err
		}
		settings.SampleInterval = interval
	}
	if raw, ok := values["retention_days"]; ok {
		days, valid := settingInt(raw)
		if !valid || days < minRetentionDays || days > maxRetentionDays {
			return settings, fmt.Errorf(
				"retention_days must be an integer between %d and %d",
				minRetentionDays,
				maxRetentionDays,
			)
		}
		settings.RetentionDays = days
	}
	if raw, ok := values["collect_smart"]; ok {
		value, valid := raw.(bool)
		if !valid {
			return settings, fmt.Errorf("collect_smart must be a boolean")
		}
		settings.CollectSmart = value
	}
	if raw, ok := values["smart_interval"]; ok {
		interval, err := positiveDuration("smart_interval", raw)
		if err != nil {
			return settings, err
		}
		settings.SmartInterval = interval
	}
	if raw, ok := values["collect_events"]; ok {
		value, valid := raw.(bool)
		if !valid {
			return settings, fmt.Errorf("collect_events must be a boolean")
		}
		settings.CollectEvents = value
	}
	if raw, ok := values["event_interval"]; ok {
		interval, err := positiveDuration("event_interval", raw)
		if err != nil {
			return settings, err
		}
		settings.EventInterval = interval
	}
	if raw, ok := values["alerts_enabled"]; ok {
		value, valid := raw.(bool)
		if !valid {
			return settings, fmt.Errorf("alerts_enabled must be a boolean")
		}
		settings.AlertsEnabled = value
	}
	if raw, ok := values["alert_cooldown"]; ok {
		value, valid := raw.(string)
		if !valid {
			return settings, fmt.Errorf("alert_cooldown must be a duration such as 15m")
		}
		if _, err := time.ParseDuration(value); err != nil {
			return settings, fmt.Errorf("alert_cooldown must be a duration such as 15m")
		}
		settings.AlertCooldown = value
	}
	if raw, ok := values["ui_refresh_seconds"]; ok {
		seconds, valid := settingInt(raw)
		if !valid || seconds < minUIRefreshSeconds || seconds > maxUIRefreshSeconds {
			return settings, fmt.Errorf(
				"ui_refresh_seconds must be an integer between %d and %d",
				minUIRefreshSeconds,
				maxUIRefreshSeconds,
			)
		}
		settings.UIRefreshSeconds = seconds
	}
	if raw, ok := values["ui_show_empty_phys"]; ok {
		value, valid := raw.(bool)
		if !valid {
			return settings, fmt.Errorf("ui_show_empty_phys must be a boolean")
		}
		settings.UIShowEmptyPhys = value
	}

	return settings, validateCompleteHbaSettings(settings)
}

// validateCompleteHbaSettings checks a whole settings value, including one
// loaded from disk.
func validateCompleteHbaSettings(settings hbaSettings) error {
	sampleInterval, err := time.ParseDuration(settings.SampleInterval)
	if err != nil || sampleInterval <= 0 {
		return fmt.Errorf("sample_interval must be a positive duration such as 30s")
	}
	smartInterval, err := time.ParseDuration(settings.SmartInterval)
	if err != nil || smartInterval <= 0 {
		return fmt.Errorf("smart_interval must be a positive duration such as 5m")
	}
	if smartInterval < sampleInterval {
		return fmt.Errorf(
			"smart_interval (%s) cannot be shorter than sample_interval (%s)",
			settings.SmartInterval,
			settings.SampleInterval,
		)
	}
	if interval, err := time.ParseDuration(settings.EventInterval); err != nil || interval <= 0 {
		return fmt.Errorf("event_interval must be a positive duration such as 10s")
	}
	if cooldown, err := time.ParseDuration(settings.AlertCooldown); err != nil || cooldown < minAlertCooldown || cooldown > maxAlertCooldown {
		return fmt.Errorf("alert_cooldown must be a duration between 0s and 24h")
	}
	if settings.RetentionDays < minRetentionDays || settings.RetentionDays > maxRetentionDays {
		return fmt.Errorf("retention_days must be an integer between %d and %d", minRetentionDays, maxRetentionDays)
	}
	if settings.UIRefreshSeconds < minUIRefreshSeconds || settings.UIRefreshSeconds > maxUIRefreshSeconds {
		return fmt.Errorf("ui_refresh_seconds must be an integer between %d and %d", minUIRefreshSeconds, maxUIRefreshSeconds)
	}
	return nil
}

func saveHbaSettings(settings hbaSettings) error {
	path := hbaSettingsPath()
	if path == "" {
		return fmt.Errorf("cannot locate the user configuration directory")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func durationSeconds(key, value string, fallback time.Duration) float64 {
	interval, err := time.ParseDuration(value)
	if err != nil || interval <= 0 {
		return fallback.Seconds()
	}
	return interval.Seconds()
}

// hbaSettingsPayload is the settings view shared by get_settings, set_settings
// and the collector, including the values the collector and dashboard apply.
func hbaSettingsPayload(settings hbaSettings) map[string]interface{} {
	return map[string]interface{}{
		"sample_interval":         settings.SampleInterval,
		"sample_interval_seconds": durationSeconds("sample_interval", settings.SampleInterval, 30*time.Second),
		"retention_days":          settings.RetentionDays,
		"collect_smart":           settings.CollectSmart,
		"smart_interval":          settings.SmartInterval,
		"smart_interval_seconds":  durationSeconds("smart_interval", settings.SmartInterval, 5*time.Minute),
		"collect_events":          settings.CollectEvents,
		"event_interval":          settings.EventInterval,
		"event_interval_seconds":  durationSeconds("event_interval", settings.EventInterval, 10*time.Second),
		"alerts_enabled":          settings.AlertsEnabled,
		"alert_cooldown":          settings.AlertCooldown,
		"alert_cooldown_seconds":  durationSeconds("alert_cooldown", settings.AlertCooldown, 15*time.Minute),
		"ui_refresh_seconds":      settings.UIRefreshSeconds,
		"ui_show_empty_phys":      settings.UIShowEmptyPhys,
	}
}

// settingsFromInitParams extracts Core's startup configuration envelope.
func settingsFromInitParams(raw json.RawMessage) (map[string]interface{}, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var params struct {
		Config map[string]interface{} `json:"config"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, fmt.Errorf("invalid init parameters: %w", err)
	}
	return params.Config, nil
}
