package meli

import (
	"errors"
	"strings"
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
)

func TestCopyControlConfigStrictParsing(t *testing.T) {
	ownerA := "6cbe41df-69cb-4594-9bad-a5473aa1a5fb"
	ownerB := "6cbe41df-69cb-4594-9bad-a5473aa1a5fc"
	storeA := "aa000000-0000-4000-8000-000000000123"
	storeB := "aa000000-0000-4000-8000-000000000124"
	env := func(values map[string]string) func(string) string {
		return func(key string) string { return values[key] }
	}
	base := func() map[string]string {
		return map[string]string{
			CopyControlModeEnv:          "on",
			CopyControlSessionModeEnv:   "verified_session",
			CopyControlPolicyVersionEnv: "7",
			CopyControlAccessPolicyEnv:  ownerA + ":" + storeA + ", " + ownerB + ":" + storeB,
		}
	}

	cfg, err := ParseCopyControlConfig(env(base()), false)
	if err != nil || !cfg.Configured || cfg.Mode != "on" || cfg.SessionMode != copycontrol.SessionVerified || cfg.PolicyVersion != 7 || len(cfg.access.keys) != 2 {
		t.Fatalf("valid config: %+v %v", cfg, err)
	}
	// Reordered pairs normalize to the same digest.
	reordered := base()
	reordered[CopyControlAccessPolicyEnv] = strings.ToUpper(ownerB+":"+storeB) + "," + ownerA + ":" + storeA
	other, err := ParseCopyControlConfig(env(reordered), false)
	if err != nil || other.PolicyDigest != cfg.PolicyDigest {
		t.Fatalf("pair order changed digest: %v %q %q", err, other.PolicyDigest, cfg.PolicyDigest)
	}
	if zero, err := ParseCopyControlConfig(env(map[string]string{}), false); err != nil || zero.Configured {
		t.Fatalf("default off: %+v %v", zero, err)
	}
	if legacy, err := ParseCopyControlConfig(env(map[string]string{legacyBatchCopySwitchEnv: "1"}), true); err != nil || legacy.Configured {
		t.Fatalf("isolated legacy path changed: %+v %v", legacy, err)
	}

	for name, mutate := range map[string]func(map[string]string){
		"unknown mode":     func(m map[string]string) { m[CopyControlModeEnv] = "auto" },
		"missing session":  func(m map[string]string) { delete(m, CopyControlSessionModeEnv) },
		"transaction pool": func(m map[string]string) { m[CopyControlSessionModeEnv] = "transaction" },
		"unknown session":  func(m map[string]string) { m[CopyControlSessionModeEnv] = "unknown" },
		"empty non-off":    func(m map[string]string) { m[CopyControlAccessPolicyEnv] = "" },
		"wildcard":         func(m map[string]string) { m[CopyControlAccessPolicyEnv] = ownerA + ":*" },
		"duplicate pair": func(m map[string]string) {
			m[CopyControlAccessPolicyEnv] = ownerA + ":" + storeA + "," + strings.ToUpper(ownerA) + ":" + strings.ToUpper(storeA)
		},
		"invalid uuid":       func(m map[string]string) { m[CopyControlAccessPolicyEnv] = "not-a-uuid:" + storeA },
		"missing version":    func(m map[string]string) { delete(m, CopyControlPolicyVersionEnv) },
		"zero version":       func(m map[string]string) { m[CopyControlPolicyVersionEnv] = "0" },
		"negative version":   func(m map[string]string) { m[CopyControlPolicyVersionEnv] = "-1" },
		"legacy conflict":    func(m map[string]string) { m[legacyBatchCopySwitchEnv] = "1" },
		"empty policy entry": func(m map[string]string) { m[CopyControlAccessPolicyEnv] = ownerA + ":" + storeA + "," },
	} {
		values := base()
		mutate(values)
		if _, err := ParseCopyControlConfig(env(values), false); !errors.Is(err, ErrCopyControlConfig) && err == nil {
			t.Fatalf("%s accepted", name)
		} else if err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	if _, err := ParseCopyControlConfig(env(map[string]string{legacyBatchCopySwitchEnv: "1"}), false); err == nil {
		t.Fatal("standard build legacy switch accepted")
	}
	// OFF may keep an explicit access set for local read/cancel only.
	off := map[string]string{
		CopyControlModeEnv:          "off",
		CopyControlPolicyVersionEnv: "3",
		CopyControlAccessPolicyEnv:  ownerA + ":" + storeA,
	}
	offCfg, err := ParseCopyControlConfig(env(off), false)
	if err != nil || !offCfg.Configured || offCfg.Mode != "off" || offCfg.SessionMode != "" {
		t.Fatalf("off access config: %+v %v", offCfg, err)
	}
}
