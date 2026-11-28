package model

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestOnlineExperienceOptionValidationAcceptsSafeRuntimeValues(t *testing.T) {
	validCases := map[string][]string{
		"online_experience_setting.mode":               {"off", "canary", "on"},
		"online_experience_setting.canary_percent":     {"0", "25", "100"},
		"online_experience_setting.allowlist_user_ids": {"[]", "[1,42,999999]"},
		"online_experience_setting.rollout_version":    {"v3-stage2a", "灰度-2026-07"},
	}
	for key, values := range validCases {
		for _, value := range values {
			require.NoError(t, validateOptionValue(key, value), "%s=%q", key, value)
		}
	}
}

func TestOnlineExperienceOptionValidationRejectsUnsafeRuntimeValues(t *testing.T) {
	tooManyIDs := make([]int, 1001)
	for i := range tooManyIDs {
		tooManyIDs[i] = i + 1
	}
	tooManyIDsJSON, err := common.Marshal(tooManyIDs)
	require.NoError(t, err)

	invalidCases := map[string][]string{
		"online_experience_setting.mode": {
			"", "ON", "beta", " canary",
		},
		"online_experience_setting.canary_percent": {
			"-1", "101", "50.5", "many",
		},
		"online_experience_setting.allowlist_user_ids": {
			"not-json", "{}", "[0]", "[-1]", "[42,42]", string(tooManyIDsJSON),
		},
		"online_experience_setting.rollout_version": {
			"", "   ", " leading-space", "line\nbreak", strings.Repeat("v", 65),
		},
	}
	for key, values := range invalidCases {
		for _, value := range values {
			require.Error(t, validateOptionValue(key, value), "%s=%q", key, value)
		}
	}
}
