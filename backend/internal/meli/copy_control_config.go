package meli

import (
	"errors"
	"regexp"
	"strconv"
	"strings"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
)

// Formal deployment configuration for the controlled copy runtime. It is
// parsed from deployment-managed environment variables only; no HTTP route or
// desktop setting can change it. Default is OFF. Any malformed value disables
// batch/controlled copy instead of falling back to a bypass worker.
const (
	CopyControlModeEnv          = "UNA_SELLER_COPY_CONTROL_MODE"
	CopyControlSessionModeEnv   = "UNA_SELLER_COPY_SESSION_MODE"
	CopyControlPolicyVersionEnv = "UNA_SELLER_COPY_POLICY_VERSION"
	CopyControlAccessPolicyEnv  = "UNA_SELLER_COPY_ACCESS_POLICY"
	legacyBatchCopySwitchEnv    = "UNA_SELLER_BATCH_COPY_TASKS_ENABLED"
)

var (
	ErrCopyControlConfig = errors.New("invalid copy control deployment configuration")
	positiveDecimal      = regexp.MustCompile(`^[0-9]+$`)
)

type CopyControlConfig struct {
	Configured    bool
	Mode          string
	SessionMode   copycontrol.SessionMode
	PolicyVersion int64
	PolicyDigest  string
	access        *copyAccessPolicy
}

type copyControlRuntime struct {
	mode        string
	sessionMode copycontrol.SessionMode
	access      *copyAccessPolicy
}

func configReason(reason string) error {
	return errors.New("copy control configuration rejected: " + reason)
}

func legacyBatchSwitchTruthy(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "on", "yes":
		return true
	default:
		return false
	}
}

// ParseCopyControlConfig strictly validates the deployment policy. Errors
// carry fixed reason codes only and never echo configured values or secrets.
func ParseCopyControlConfig(getenv func(string) string, isolatedBuild bool) (CopyControlConfig, error) {
	if getenv == nil {
		return CopyControlConfig{}, configReason("environment unavailable")
	}
	modeRaw := strings.TrimSpace(getenv(CopyControlModeEnv))
	sessionRaw := strings.TrimSpace(getenv(CopyControlSessionModeEnv))
	versionRaw := strings.TrimSpace(getenv(CopyControlPolicyVersionEnv))
	policyRaw := strings.TrimSpace(getenv(CopyControlAccessPolicyEnv))
	legacyRaw := strings.TrimSpace(getenv(legacyBatchCopySwitchEnv))
	anyFormal := modeRaw != "" || sessionRaw != "" || versionRaw != "" || policyRaw != ""
	if !anyFormal {
		// Preserve the dedicated isolated build path. Standard builds reject
		// the legacy switch independently in batchCopyRequested.
		if legacyBatchSwitchTruthy(legacyRaw) && !isolatedBuild {
			return CopyControlConfig{}, configReason("legacy batch switch requires isolated build")
		}
		return CopyControlConfig{}, nil
	}
	if legacyBatchSwitchTruthy(legacyRaw) {
		return CopyControlConfig{}, configReason("legacy batch switch conflicts with formal copy control")
	}
	mode := strings.ToLower(modeRaw)
	if mode == "" {
		mode = "off"
	}
	switch mode {
	case "off", "drain", "on":
	default:
		return CopyControlConfig{}, configReason("unknown control mode")
	}
	var sessionMode copycontrol.SessionMode
	if sessionRaw != "" {
		switch strings.ToLower(sessionRaw) {
		case string(copycontrol.SessionDirect):
			sessionMode = copycontrol.SessionDirect
		case string(copycontrol.SessionVerified):
			sessionMode = copycontrol.SessionVerified
		default:
			return CopyControlConfig{}, configReason("session mode must be direct or verified_session")
		}
	}
	if mode != "off" && sessionMode == "" {
		return CopyControlConfig{}, configReason("non-off mode requires explicit session mode")
	}
	var version int64
	if versionRaw != "" {
		if !positiveDecimal.MatchString(versionRaw) {
			return CopyControlConfig{}, configReason("policy version must be a positive integer")
		}
		parsed, err := strconv.ParseInt(versionRaw, 10, 64)
		if err != nil || parsed <= 0 {
			return CopyControlConfig{}, configReason("policy version must be a positive integer")
		}
		version = parsed
	}
	var pairs []copyAccessPair
	if policyRaw != "" {
		if strings.ContainsAny(policyRaw, "*?") {
			return CopyControlConfig{}, configReason("wildcards are not allowed in access policy")
		}
		seen := make(map[string]bool)
		for _, entry := range strings.Split(policyRaw, ",") {
			entry = strings.TrimSpace(entry)
			if entry == "" {
				return CopyControlConfig{}, configReason("empty access policy entry")
			}
			parts := strings.Split(entry, ":")
			if len(parts) != 2 || !validUUID(parts[0]) || !validUUID(parts[1]) {
				return CopyControlConfig{}, configReason("access policy entries must be owner_uuid:store_uuid pairs")
			}
			key := strings.ToLower(parts[0]) + "/" + strings.ToLower(parts[1])
			if seen[key] {
				return CopyControlConfig{}, configReason("duplicate access policy pair")
			}
			seen[key] = true
			pairs = append(pairs, copyAccessPair{owner: strings.ToLower(parts[0]), store: strings.ToLower(parts[1])})
		}
	}
	if mode != "off" && len(pairs) == 0 {
		return CopyControlConfig{}, configReason("non-off mode requires a non-empty access policy")
	}
	if (mode != "off" || len(pairs) > 0) && version == 0 {
		return CopyControlConfig{}, configReason("policy version is required")
	}
	if mode == "off" && len(pairs) == 0 && version == 0 {
		// Explicit OFF without an access set installs no policy, but must
		// still suppress the legacy single-copy startup switch.
		return CopyControlConfig{Mode: "off"}, nil
	}
	access, err := newCopyAccessPolicy(version, pairs)
	if err != nil {
		return CopyControlConfig{}, configReason("access policy could not be normalized")
	}
	return CopyControlConfig{
		Configured: true, Mode: mode, SessionMode: sessionMode,
		PolicyVersion: version, PolicyDigest: access.digest, access: access,
	}, nil
}

// ConfigureCopyControl installs the immutable formal policy before serving or
// starting a worker. It never opens the runtime row by itself.
func (s *Service) ConfigureCopyControl(cfg CopyControlConfig) error {
	if s == nil {
		return ErrCopyControlConfig
	}
	if !cfg.Configured {
		s.copyControl = nil
		s.copyWorkerAccess = nil
		s.copyBatchUnavailable.Store(false)
		return nil
	}
	if cfg.access == nil || cfg.PolicyVersion <= 0 || cfg.Mode == "" {
		return ErrCopyControlConfig
	}
	s.copyControl = &copyControlRuntime{mode: cfg.Mode, sessionMode: cfg.SessionMode, access: cfg.access}
	s.copyWorkerAccess = cfg.access
	s.copyBatchUnavailable.Store(false)
	return nil
}

func (s *Service) copyControlMode() string {
	if s == nil || s.copyControl == nil {
		return ""
	}
	return s.copyControl.mode
}
