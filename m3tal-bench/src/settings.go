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

// benchSettings mirrors the settings advertised by plugin.yaml. The daemon keeps
// them in memory, applies Core's startup configuration to them, and persists
// changes so a restart keeps the operator's choices.
type benchSettings struct {
	CPUThreads int    `json:"cpu_threads"`
	DiskTarget string `json:"disk_target"`
}

func defaultBenchSettings() benchSettings {
	return benchSettings{CPUThreads: 8, DiskTarget: "/tmp"}
}

// applyBenchEnvironment applies the documented environment overrides. They are
// applied after the persisted file loads, so an operator can always override
// saved settings.
func applyBenchEnvironment(settings benchSettings) benchSettings {
	if value := strings.TrimSpace(os.Getenv("M3TAL_BENCH_CPU_THREADS")); value != "" {
		if threads, err := strconv.Atoi(value); err == nil && threads > 0 {
			settings.CPUThreads = threads
		}
	}
	if value := strings.TrimSpace(os.Getenv("M3TAL_BENCH_DISK_TARGET")); value != "" {
		settings.DiskTarget = value
	}
	return settings
}

func benchSettingsPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "m3tal", "plugins", "bench", "config.json")
}

var (
	benchSettingsMu sync.RWMutex
	benchConfig     benchSettings
)

// loadBenchSettings reads the persisted settings. A file that cannot be decoded
// or that fails validation is ignored, so a hand-edited bad value cannot become
// active settings; environment overrides are applied last.
func loadBenchSettings() benchSettings {
	settings := defaultBenchSettings()
	if persisted, ok := readPersistedBenchSettings(benchSettingsPath()); ok {
		settings = persisted
	}
	overridden := applyBenchEnvironment(settings)
	if err := validateCompleteBenchSettings(overridden); err == nil {
		settings = overridden
	}
	return settings
}

// readPersistedBenchSettings reads the persisted settings file and reports
// whether it holds usable settings. A missing, undecodable, or invalid file
// reports false so the caller keeps its current value.
func readPersistedBenchSettings(path string) (benchSettings, bool) {
	if path == "" {
		return benchSettings{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return benchSettings{}, false
	}
	var persisted benchSettings
	if err := json.Unmarshal(data, &persisted); err != nil {
		return benchSettings{}, false
	}
	if err := validateCompleteBenchSettings(persisted); err != nil {
		return benchSettings{}, false
	}
	return persisted, true
}

// initBenchSettings (re)loads the persisted settings into daemon state.
func initBenchSettings() {
	benchSettingsMu.Lock()
	benchConfig = loadBenchSettings()
	benchSettingsMu.Unlock()
}

func currentBenchSettings() benchSettings {
	benchSettingsMu.RLock()
	defer benchSettingsMu.RUnlock()
	return benchConfig
}

func storeBenchSettings(settings benchSettings) {
	benchSettingsMu.Lock()
	benchConfig = settings
	benchSettingsMu.Unlock()
}

// validateBenchSettings checks submitted values without mutating daemon state.
func validateBenchSettings(current benchSettings, values map[string]interface{}) (benchSettings, error) {
	settings := current
	if raw, ok := values["cpu_threads"]; ok {
		var threads int
		switch value := raw.(type) {
		case float64:
			if value != float64(int(value)) {
				return settings, fmt.Errorf("cpu_threads must be a whole number")
			}
			threads = int(value)
		case int:
			threads = value
		case string:
			parsed, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil {
				return settings, fmt.Errorf("cpu_threads must be a whole number, got %q", value)
			}
			threads = parsed
		default:
			return settings, fmt.Errorf("cpu_threads must be a whole number")
		}
		if threads < 1 || threads > 1024 {
			return settings, fmt.Errorf("cpu_threads must be between 1 and 1024, got %d", threads)
		}
		settings.CPUThreads = threads
	}
	if raw, ok := values["disk_target"]; ok {
		value, valid := raw.(string)
		if !valid {
			return settings, fmt.Errorf("disk_target must be a filesystem path")
		}
		target := strings.TrimSpace(value)
		if target == "" || !filepath.IsAbs(target) {
			return settings, fmt.Errorf("disk_target must be an absolute path, got %q", value)
		}
		settings.DiskTarget = filepath.Clean(target)
	}
	return settings, nil
}

// validateCompleteBenchSettings checks a whole settings value, including one
// loaded from disk.
func validateCompleteBenchSettings(settings benchSettings) error {
	_, err := validateBenchSettings(settings, map[string]interface{}{
		"cpu_threads": settings.CPUThreads,
		"disk_target": settings.DiskTarget,
	})
	return err
}

func saveBenchSettings(settings benchSettings) error {
	path := benchSettingsPath()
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

// benchSettingsPayload is the settings view shared by m3tal.init, get_settings
// and set_settings, including the values the collector actually applies.
func benchSettingsPayload(settings benchSettings) map[string]interface{} {
	return map[string]interface{}{
		"cpu_threads": settings.CPUThreads,
		"disk_target": settings.DiskTarget,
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
