package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// traefikSettings mirrors the settings advertised by plugin.yaml. The daemon
// keeps them in memory, applies Core's startup configuration to them, and
// persists changes so a restart keeps the operator's choices.
type traefikSettings struct {
	APIURL string `json:"traefik_api_url"`
}

func defaultTraefikSettings() traefikSettings {
	return traefikSettings{APIURL: "http://127.0.0.1:8080"}
}

// applyTraefikEnvironment applies the documented environment overrides. They are
// applied after the persisted file loads, so an operator can always override
// saved settings.
func applyTraefikEnvironment(settings traefikSettings) traefikSettings {
	if value := strings.TrimSpace(os.Getenv("M3TAL_TRAEFIK_API_URL")); value != "" {
		settings.APIURL = strings.TrimRight(value, "/")
	}
	return settings
}

func traefikSettingsPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "m3tal", "plugins", "traefik", "config.json")
}

var (
	traefikSettingsMu sync.RWMutex
	traefikConfig     traefikSettings
)

// loadTraefikSettings reads the persisted settings. A file that cannot be
// decoded or that fails validation is ignored, so a hand-edited bad value cannot
// become active settings; environment overrides are applied last.
func loadTraefikSettings() traefikSettings {
	settings := defaultTraefikSettings()
	if persisted, ok := readPersistedTraefikSettings(traefikSettingsPath()); ok {
		settings = persisted
	}
	overridden := applyTraefikEnvironment(settings)
	if err := validateCompleteTraefikSettings(overridden); err == nil {
		settings = overridden
	}
	return settings
}

// readPersistedTraefikSettings reads the persisted settings file and reports
// whether it holds usable settings. A missing, undecodable, or invalid file
// reports false so the caller keeps its current value.
func readPersistedTraefikSettings(path string) (traefikSettings, bool) {
	if path == "" {
		return traefikSettings{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return traefikSettings{}, false
	}
	var persisted traefikSettings
	if err := json.Unmarshal(data, &persisted); err != nil {
		return traefikSettings{}, false
	}
	if err := validateCompleteTraefikSettings(persisted); err != nil {
		return traefikSettings{}, false
	}
	return persisted, true
}

// initTraefikSettings (re)loads the persisted settings into daemon state.
func initTraefikSettings() {
	traefikSettingsMu.Lock()
	traefikConfig = loadTraefikSettings()
	traefikSettingsMu.Unlock()
}

func currentTraefikSettings() traefikSettings {
	traefikSettingsMu.RLock()
	defer traefikSettingsMu.RUnlock()
	return traefikConfig
}

func storeTraefikSettings(settings traefikSettings) {
	traefikSettingsMu.Lock()
	traefikConfig = settings
	traefikSettingsMu.Unlock()
}

// validateTraefikSettings checks submitted values without mutating daemon state.
func validateTraefikSettings(current traefikSettings, values map[string]interface{}) (traefikSettings, error) {
	settings := current
	if raw, ok := values["traefik_api_url"]; ok {
		value, valid := raw.(string)
		if !valid {
			return settings, fmt.Errorf("traefik_api_url must be a URL")
		}
		parsed, err := url.Parse(strings.TrimSpace(value))
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return settings, fmt.Errorf("traefik_api_url must be an absolute HTTP or HTTPS URL, got %q", value)
		}
		if parsed.User != nil {
			return settings, fmt.Errorf("traefik_api_url cannot contain credentials")
		}
		settings.APIURL = strings.TrimRight(parsed.String(), "/")
	}
	return settings, nil
}

// validateCompleteTraefikSettings checks a whole settings value, including one
// loaded from disk.
func validateCompleteTraefikSettings(settings traefikSettings) error {
	_, err := validateTraefikSettings(settings, map[string]interface{}{
		"traefik_api_url": settings.APIURL,
	})
	return err
}

func saveTraefikSettings(settings traefikSettings) error {
	path := traefikSettingsPath()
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

// traefikSettingsPayload is the settings view shared by m3tal.init, get_settings
// and set_settings, including the dashboard URL derived from the API endpoint.
func traefikSettingsPayload(settings traefikSettings) map[string]interface{} {
	return map[string]interface{}{
		"traefik_api_url": settings.APIURL,
		"dashboard_url":   settings.APIURL + "/dashboard/",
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
