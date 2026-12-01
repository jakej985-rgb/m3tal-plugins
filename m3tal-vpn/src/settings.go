package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// vpnSettings mirrors the settings advertised by plugin.yaml. The daemon keeps
// them in memory, applies Core's startup configuration to them, and persists
// changes so a restart keeps the operator's choices.
type vpnSettings struct {
	ControlPort int `json:"control_port"`
}

func defaultVPNSettings() vpnSettings {
	return vpnSettings{ControlPort: 8000}
}

// applyVPNEnvironment applies the documented environment overrides. They are
// applied after the persisted file loads, so an operator can always override
// saved settings.
func applyVPNEnvironment(settings vpnSettings) vpnSettings {
	if value := strings.TrimSpace(os.Getenv("M3TAL_VPN_CONTROL_PORT")); value != "" {
		if port, err := strconv.Atoi(value); err == nil && port > 0 && port <= 65535 {
			settings.ControlPort = port
		}
	}
	return settings
}

func vpnSettingsPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "m3tal", "plugins", "vpn", "config.json")
}

var (
	vpnSettingsMu sync.RWMutex
	vpnConfig     vpnSettings
)

// loadVPNSettings reads the persisted settings. A file that cannot be decoded or
// that fails validation is ignored, so a hand-edited bad value cannot become
// active settings; environment overrides are applied last.
func loadVPNSettings() vpnSettings {
	settings := defaultVPNSettings()
	if persisted, ok := readPersistedVPNSettings(vpnSettingsPath()); ok {
		settings = persisted
	}
	overridden := applyVPNEnvironment(settings)
	if err := validateCompleteVPNSettings(overridden); err == nil {
		settings = overridden
	}
	return settings
}

// readPersistedVPNSettings reads the persisted settings file and reports
// whether it holds usable settings. A missing, undecodable, or invalid file
// reports false so the caller keeps its current value.
func readPersistedVPNSettings(path string) (vpnSettings, bool) {
	if path == "" {
		return vpnSettings{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return vpnSettings{}, false
	}
	var persisted vpnSettings
	if err := json.Unmarshal(data, &persisted); err != nil {
		return vpnSettings{}, false
	}
	if err := validateCompleteVPNSettings(persisted); err != nil {
		return vpnSettings{}, false
	}
	return persisted, true
}

// initVPNSettings (re)loads the persisted settings into daemon state.
func initVPNSettings() {
	vpnSettingsMu.Lock()
	vpnConfig = loadVPNSettings()
	vpnSettingsMu.Unlock()
}

func currentVPNSettings() vpnSettings {
	vpnSettingsMu.RLock()
	defer vpnSettingsMu.RUnlock()
	return vpnConfig
}

func storeVPNSettings(settings vpnSettings) {
	vpnSettingsMu.Lock()
	vpnConfig = settings
	vpnSettingsMu.Unlock()
}

// validateVPNSettings checks submitted values without mutating daemon state.
func validateVPNSettings(current vpnSettings, values map[string]interface{}) (vpnSettings, error) {
	settings := current
	if raw, ok := values["control_port"]; ok {
		var port int
		switch value := raw.(type) {
		case float64:
			if value != float64(int(value)) {
				return settings, fmt.Errorf("control_port must be a whole number")
			}
			port = int(value)
		case int:
			port = value
		case string:
			parsed, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil {
				return settings, fmt.Errorf("control_port must be a whole number, got %q", value)
			}
			port = parsed
		default:
			return settings, fmt.Errorf("control_port must be a whole number")
		}
		if port < 1 || port > 65535 {
			return settings, fmt.Errorf("control_port must be between 1 and 65535, got %d", port)
		}
		settings.ControlPort = port
	}
	return settings, nil
}

// validateCompleteVPNSettings checks a whole settings value, including one loaded
// from disk.
func validateCompleteVPNSettings(settings vpnSettings) error {
	_, err := validateVPNSettings(settings, map[string]interface{}{
		"control_port": settings.ControlPort,
	})
	return err
}

func saveVPNSettings(settings vpnSettings) error {
	path := vpnSettingsPath()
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

// vpnSettingsPayload is the settings view shared by m3tal.init, get_settings and
// set_settings, including the status URL derived from the control port.
func vpnSettingsPayload(settings vpnSettings) map[string]interface{} {
	return map[string]interface{}{
		"control_port": settings.ControlPort,
		"status_url":   fmt.Sprintf("http://127.0.0.1:%d/v1/publicip/ip", settings.ControlPort),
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
