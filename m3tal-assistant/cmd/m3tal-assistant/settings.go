package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"m3tal-plugin-assistant/internal/assistant"
)

// assistantSettings mirrors the settings advertised by plugin.yaml. The daemon
// keeps them in memory, applies Core's startup configuration to them, and
// persists changes so a restart keeps the operator's choices.
type assistantSettings struct {
	LLMURL string `json:"llm_url"`
	APIURL string `json:"api_url"`
}

func defaultAssistantSettings() assistantSettings {
	return assistantSettings{
		LLMURL: "http://127.0.0.1:8080",
		APIURL: "http://localhost:5050",
	}
}

// applyAssistantEnvironment applies the documented environment overrides. They
// are applied after the persisted file loads, so an operator can always override
// saved settings.
func applyAssistantEnvironment(settings assistantSettings) assistantSettings {
	if value := strings.TrimSpace(os.Getenv("M3TAL_LLM_URL")); value != "" {
		settings.LLMURL = strings.TrimRight(value, "/")
	}
	if value := strings.TrimSpace(os.Getenv("M3TAL_API_URL")); value != "" {
		settings.APIURL = strings.TrimRight(value, "/")
	}
	return settings
}

func assistantSettingsPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "m3tal", "plugins", "assistant", "config.json")
}

var (
	assistantSettingsMu sync.RWMutex
	assistantConfig     assistantSettings
)

// loadAssistantSettings reads the persisted settings. A file that cannot be
// decoded or that fails validation is ignored, so a hand-edited bad value cannot
// become active settings; environment overrides are applied last.
func loadAssistantSettings() assistantSettings {
	settings := defaultAssistantSettings()
	if persisted, ok := readPersistedAssistantSettings(assistantSettingsPath()); ok {
		settings = persisted
	}
	overridden := applyAssistantEnvironment(settings)
	if err := validateCompleteAssistantSettings(overridden); err == nil {
		settings = overridden
	}
	return settings
}

// readPersistedAssistantSettings reads the persisted settings file and reports
// whether it holds usable settings. A missing, undecodable, or invalid file
// reports false so the caller keeps its current value.
func readPersistedAssistantSettings(path string) (assistantSettings, bool) {
	if path == "" {
		return assistantSettings{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return assistantSettings{}, false
	}
	var persisted assistantSettings
	if err := json.Unmarshal(data, &persisted); err != nil {
		return assistantSettings{}, false
	}
	if err := validateCompleteAssistantSettings(persisted); err != nil {
		return assistantSettings{}, false
	}
	return persisted, true
}

// initAssistantSettings (re)loads the persisted settings into daemon state.
func initAssistantSettings() {
	assistantSettingsMu.Lock()
	assistantConfig = loadAssistantSettings()
	assistantSettingsMu.Unlock()
}

func currentAssistantSettings() assistantSettings {
	assistantSettingsMu.RLock()
	defer assistantSettingsMu.RUnlock()
	return assistantConfig
}

func storeAssistantSettings(settings assistantSettings) {
	assistantSettingsMu.Lock()
	assistantConfig = settings
	assistantSettingsMu.Unlock()
}

// validateAssistantSettings checks submitted values without mutating daemon state.
func validateAssistantSettings(current assistantSettings, values map[string]interface{}) (assistantSettings, error) {
	settings := current
	if raw, ok := values["llm_url"]; ok {
		value, valid := raw.(string)
		if !valid {
			return settings, fmt.Errorf("llm_url must be a URL")
		}
		parsed, err := url.Parse(strings.TrimSpace(value))
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return settings, fmt.Errorf("llm_url must be an absolute HTTP or HTTPS URL, got %q", value)
		}
		if parsed.User != nil {
			return settings, fmt.Errorf("llm_url cannot contain credentials")
		}
		settings.LLMURL = strings.TrimRight(parsed.String(), "/")
	}
	if raw, ok := values["api_url"]; ok {
		value, valid := raw.(string)
		if !valid {
			return settings, fmt.Errorf("api_url must be a URL")
		}
		target := strings.TrimSpace(value)
		// Reuse the assistant's Core API URL rules: absolute, no credentials or
		// query, plain HTTP only for loopback.
		if err := assistant.ValidateCoreAPIURL(target); err != nil {
			return settings, fmt.Errorf("api_url is invalid: %w", err)
		}
		settings.APIURL = strings.TrimRight(target, "/")
	}
	return settings, nil
}

// validateCompleteAssistantSettings checks a whole settings value, including one
// loaded from disk.
func validateCompleteAssistantSettings(settings assistantSettings) error {
	_, err := validateAssistantSettings(settings, map[string]interface{}{
		"llm_url": settings.LLMURL,
		"api_url": settings.APIURL,
	})
	return err
}

func saveAssistantSettings(settings assistantSettings) error {
	path := assistantSettingsPath()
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

// assistantSettingsPayload is the settings view shared by m3tal.init,
// get_settings and set_settings.
func assistantSettingsPayload(settings assistantSettings) map[string]interface{} {
	return map[string]interface{}{
		"llm_url": settings.LLMURL,
		"api_url": settings.APIURL,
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
