package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Local settings are outside Git, Windows installers, and extracted artifacts.
// Existing environment variables take precedence, including in CI or production.
type apiConfig struct {
	DatabaseURL            string `json:"DATABASE_URL"`
	SupabaseURL            string `json:"SUPABASE_URL"`
	SupabasePublishableKey string `json:"SUPABASE_PUBLISHABLE_KEY"`
}

func localAPIConfigPath() (string, error) {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		var err error
		base, err = os.UserConfigDir()
		if err != nil {
			return "", err
		}
	}
	return filepath.Join(base, "UnaSeller", "api-config.json"), nil
}

func loadLocalAPIConfig() (apiConfig, error) {
	path, err := localAPIConfigPath()
	if err != nil {
		return apiConfig{}, err
	}
	return readAPIConfig(path)
}

func readAPIConfig(path string) (apiConfig, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return apiConfig{}, nil
	}
	if err != nil {
		return apiConfig{}, fmt.Errorf("read %s: %w", path, err)
	}
	var cfg apiConfig
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}), &cfg); err != nil {
		return apiConfig{}, fmt.Errorf("invalid JSON in %s (please save as UTF-8 without BOM): %w", path, err)
	}
	return cfg, nil
}

func configValue(key, saved string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return strings.TrimSpace(saved)
}

// Reserved batch activation switch; D3.5A cannot enable batch execution.
// Common false spellings are accepted. Invalid values fail closed and are
// reported to the operator without disabling unrelated API services.
func validateBatchCopyStartupGate(value string) error {
	normalized := strings.ToLower(strings.TrimSpace(value))
	switch normalized {
	case "", "0", "false", "off", "no":
		return nil
	case "1", "true", "on", "yes":
		return errors.New("batch copy execution is not available; UNA_SELLER_BATCH_COPY_TASKS_ENABLED must remain disabled")
	default:
		return fmt.Errorf("invalid UNA_SELLER_BATCH_COPY_TASKS_ENABLED value %q; batch copy remains disabled", normalized)
	}
}

// Copy workers start only when explicitly requested, OAuth is configured,
// and the required task schema preflight has passed.
func copyTasksStartupEnabled(requested, serviceAvailable, schemaReady bool) bool {
	return requested && serviceAvailable && schemaReady
}

// applyCopyTasksStartupGate wires the startup decision to a monotonic service
// downgrade, so a missing schema cannot leave copy routes enabled accidentally.
func applyCopyTasksStartupGate(requested, serviceAvailable, schemaReady bool, disable func()) bool {
	enabled := copyTasksStartupEnabled(requested, serviceAvailable, schemaReady)
	if !enabled && serviceAvailable && disable != nil {
		disable()
	}
	return enabled
}
