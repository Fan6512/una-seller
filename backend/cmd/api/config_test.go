package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/meli"
)

func TestPersistentLocalAPIConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOCALAPPDATA", dir)
	path, err := localAPIConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(dir, "UnaSeller", "api-config.json") {
		t.Fatalf("path mismatch: %q", path)
	}
	cfg, err := loadLocalAPIConfig()
	if err != nil || cfg.DatabaseURL != "" {
		t.Fatalf("missing config should not block API: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	data := `{"DATABASE_URL":"postgresql://test:test@127.0.0.1:5432/test","SUPABASE_URL":"https://example.supabase.co","SUPABASE_PUBLISHABLE_KEY":"sb_publishable_test"}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		cfg, err = loadLocalAPIConfig()
		if err != nil || !strings.HasPrefix(cfg.DatabaseURL, "postgresql://") ||
			cfg.SupabaseURL != "https://example.supabase.co" || cfg.SupabasePublishableKey != "sb_publishable_test" {
			t.Fatalf("persistent read %d failed: %+v %v", i, cfg, err)
		}
	}
}

func TestLocalConfigOverrideAndBrokenJSON(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgresql://override")
	if v := configValue("DATABASE_URL", "postgresql://saved"); v != "postgresql://override" {
		t.Fatalf("environment override failed: %q", v)
	}
	t.Setenv("UNA_SELLER_CONFIG_FALLBACK_TEST", "")
	if v := configValue("UNA_SELLER_CONFIG_FALLBACK_TEST", " saved "); v != "saved" {
		t.Fatalf("file fallback failed: %q", v)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte("{broken json"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readAPIConfig(path); err == nil || !strings.Contains(err.Error(), "invalid JSON") {
		t.Fatalf("invalid config must fail clearly: %v", err)
	}
}

func TestLocalConfigFileEncoding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "api-config.json")
	content := []byte(`{"SUPABASE_URL":"https://example.supabase.co"}`)
	if err := os.WriteFile(path, append([]byte{0xEF, 0xBB, 0xBF}, content...), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := readAPIConfig(path)
	if err != nil || cfg.SupabaseURL != "https://example.supabase.co" {
		t.Fatalf("UTF-8 BOM should be accepted: %+v %v", cfg, err)
	}

	utf16LE := []byte{0xFF, 0xFE}
	for _, b := range content {
		utf16LE = append(utf16LE, b, 0)
	}
	if err := os.WriteFile(path, utf16LE, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readAPIConfig(path); err == nil || !strings.Contains(err.Error(), "UTF-8") {
		t.Fatalf("UTF-16LE config should explain required UTF-8 encoding: %v", err)
	}
}

func TestBatchCopyStartupGateRequiresExplicitOptIn(t *testing.T) {
	if expected := os.Getenv("WB06_EXPECT_ISOLATED_BUILD"); expected != "" && isolatedBatchBuild != (expected == "1") {
		t.Fatalf("unexpected batch build mode: isolated=%t, expected %s", isolatedBatchBuild, expected)
	}
	for _, value := range []string{"", "  ", "0", " 0 ", "false", " FALSE ", "off", " OFF ", "no", " No "} {
		if enabled, err := batchCopyRequested(value); enabled || err != nil {
			t.Fatalf("disabled gate %q rejected: %v", value, err)
		}
	}
	for _, value := range []string{"1", " 1 ", "true", "TRUE", "on", "yes"} {
		enabled, err := batchCopyRequested(value)
		want := isolatedBatchBuild && strings.TrimSpace(value) == "1"
		if enabled != want || (err == nil) != want {
			t.Fatalf("unexpected batch gate %q: %v, %v", value, enabled, err)
		}
	}
	for _, value := range []string{"invalid", "2", "enabled"} {
		if enabled, err := batchCopyRequested(value); enabled || err == nil {
			t.Fatalf("invalid value %q did not fail closed", value)
		}
	}
}

func TestCopyTasksStartupRequiresExplicitConfigAndSchema(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		requested, service, schema bool
		want                       bool
	}{
		{"all ready", true, true, true, true},
		{"not requested", false, true, true, false},
		{"OAuth unavailable", true, false, true, false},
		{"schema unavailable", true, true, false, false},
		{"nothing configured", false, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			disabled := false
			var disable func()
			if tc.service {
				disable = func() { disabled = true }
			}
			got := applyCopyTasksStartupGate(tc.requested, tc.service, tc.schema, disable)
			if got != tc.want {
				t.Fatalf("startup enabled=%t want=%t", got, tc.want)
			}
			if disabled != (tc.service && !tc.want) {
				t.Fatalf("service downgraded=%t want=%t", disabled, tc.service && !tc.want)
			}
		})
	}
}

func TestFormalCopyTasksStartupMode(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mode   string
		legacy bool
		policy bool
		want   bool
	}{
		{"default disabled", "", false, false, false},
		{"legacy single unchanged", "", true, false, true},
		{"formal on alone", "on", false, true, true},
		{"formal drain alone", "drain", false, true, true},
		{"explicit off without policy", "off", true, false, false},
		{"off with read policy", "off", true, true, false},
		{"invalid formal mode", "invalid", true, true, false},
		{"on missing policy", "on", true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			values := map[string]string{meli.CopyControlModeEnv: tc.mode}
			if tc.policy {
				values[meli.CopyControlSessionModeEnv] = "direct"
				values[meli.CopyControlPolicyVersionEnv] = "1"
				values[meli.CopyControlAccessPolicyEnv] = "aa000000-0000-4000-8000-000000000123:aa000000-0000-4000-8000-000000000124"
			}
			control, err := meli.ParseCopyControlConfig(func(key string) string { return values[key] }, false)
			if got := copyTasksRequestedForControl(tc.legacy, control, err); got != tc.want {
				t.Fatalf("request=%t want=%t parse error=%v", got, tc.want, err)
			}
		})
	}
}
