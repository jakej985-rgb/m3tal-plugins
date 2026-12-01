package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// smartSettings mirrors the settings advertised by plugin.yaml. The daemon keeps
// them in memory, applies Core's startup configuration to them, and persists
// changes so a restart keeps the operator's choices.
type smartSettings struct {
	ScanInterval   string `json:"scan_interval"`
	EnableSelftest bool   `json:"enable_selftest"`
}

func defaultSmartSettings() smartSettings {
	return smartSettings{ScanInterval: "60s", EnableSelftest: false}
}

// applySmartEnvironment applies the documented environment overrides. They are
// applied after the persisted file loads, so an operator can always override
// saved settings.
func applySmartEnvironment(settings smartSettings) smartSettings {
	if value := strings.TrimSpace(os.Getenv("M3TAL_SMART_SCAN_INTERVAL")); value != "" {
		if interval, err := time.ParseDuration(value); err == nil && interval > 0 {
			settings.ScanInterval = interval.String()
		}
	}
	if value := strings.TrimSpace(os.Getenv("M3TAL_SMART_ENABLE_SELFTEST")); value == "1" || strings.EqualFold(value, "true") {
		settings.EnableSelftest = true
	}
	return settings
}

func smartSettingsPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "m3tal", "plugins", "smart", "config.json")
}

var (
	smartSettingsMu sync.RWMutex
	smartConfig     smartSettings
)

// loadSmartSettings reads the persisted settings. A file that cannot be decoded
// or that fails validation is ignored, so a hand-edited bad value cannot become
// active settings; environment overrides are applied last.
func loadSmartSettings() smartSettings {
	settings := defaultSmartSettings()
	if persisted, ok := readPersistedSmartSettings(smartSettingsPath()); ok {
		settings = persisted
	}
	overridden := applySmartEnvironment(settings)
	if err := validateCompleteSmartSettings(overridden); err == nil {
		settings = overridden
	}
	return settings
}

// readPersistedSmartSettings reads the persisted settings file and reports
// whether it holds usable settings. A missing, undecodable, or invalid file
// reports false so the caller keeps its current value.
func readPersistedSmartSettings(path string) (smartSettings, bool) {
	if path == "" {
		return smartSettings{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return smartSettings{}, false
	}
	var persisted smartSettings
	if err := json.Unmarshal(data, &persisted); err != nil {
		return smartSettings{}, false
	}
	if err := validateCompleteSmartSettings(persisted); err != nil {
		return smartSettings{}, false
	}
	return persisted, true
}

// initSmartSettings (re)loads the persisted settings into daemon state.
func initSmartSettings() {
	smartSettingsMu.Lock()
	smartConfig = loadSmartSettings()
	smartSettingsMu.Unlock()
}

func currentSmartSettings() smartSettings {
	smartSettingsMu.RLock()
	defer smartSettingsMu.RUnlock()
	return smartConfig
}

func storeSmartSettings(settings smartSettings) {
	smartSettingsMu.Lock()
	smartConfig = settings
	smartSettingsMu.Unlock()
}

// validateSmartSettings checks submitted values without mutating daemon state.
func validateSmartSettings(current smartSettings, values map[string]interface{}) (smartSettings, error) {
	settings := current
	if raw, ok := values["scan_interval"]; ok {
		value, valid := raw.(string)
		if !valid {
			return settings, fmt.Errorf("scan_interval must be a duration string such as 60s")
		}
		interval, err := time.ParseDuration(strings.TrimSpace(value))
		if err != nil || interval <= 0 {
			return settings, fmt.Errorf("scan_interval must be a positive duration such as 60s, got %q", value)
		}
		settings.ScanInterval = interval.String()
	}
	if raw, ok := values["enable_selftest"]; ok {
		value, valid := raw.(bool)
		if !valid {
			return settings, fmt.Errorf("enable_selftest must be a boolean")
		}
		settings.EnableSelftest = value
	}
	return settings, nil
}

// validateCompleteSmartSettings checks a whole settings value, including one
// loaded from disk.
func validateCompleteSmartSettings(settings smartSettings) error {
	_, err := validateSmartSettings(settings, map[string]interface{}{
		"scan_interval":   settings.ScanInterval,
		"enable_selftest": settings.EnableSelftest,
	})
	return err
}

func saveSmartSettings(settings smartSettings) error {
	path := smartSettingsPath()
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

// smartSettingsPayload is the settings view shared by m3tal.init, get_settings
// and set_settings, including the values the collector actually applies.
func smartSettingsPayload(settings smartSettings) map[string]interface{} {
	interval, err := time.ParseDuration(settings.ScanInterval)
	if err != nil || interval <= 0 {
		interval = time.Minute
	}
	return map[string]interface{}{
		"scan_interval":         settings.ScanInterval,
		"scan_interval_seconds": interval.Seconds(),
		"enable_selftest":       settings.EnableSelftest,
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
