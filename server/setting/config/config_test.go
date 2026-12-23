package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUpdateConfigFromMapReplacesMapKeysAndPreservesOnInvalidJSON(t *testing.T) {
	type sampleModelLimit struct {
		MaxConcurrent int `json:"max_concurrent,omitempty"`
		RequestRPM    int `json:"request_rpm,omitempty"`
	}
	type sampleCfg struct {
		Limits map[string]sampleModelLimit `json:"limits"`
	}

	cfg := &sampleCfg{
		Limits: map[string]sampleModelLimit{
			"old-model":  {MaxConcurrent: 10, RequestRPM: 60},
			"keep-model": {MaxConcurrent: 5},
		},
	}

	err := UpdateConfigFromMap(cfg, map[string]string{
		"limits": `{"keep-model":{"max_concurrent":30,"request_rpm":120}}`,
	})
	require.NoError(t, err)
	require.Equal(t, map[string]sampleModelLimit{
		"keep-model": {MaxConcurrent: 30, RequestRPM: 120},
	}, cfg.Limits)

	// Invalid JSON must leave existing map untouched.
	err = UpdateConfigFromMap(cfg, map[string]string{
		"limits": `{not-valid-json`,
	})
	require.NoError(t, err)
	require.Equal(t, map[string]sampleModelLimit{
		"keep-model": {MaxConcurrent: 30, RequestRPM: 120},
	}, cfg.Limits)

	// Empty object removes all keys cleanly.
	err = UpdateConfigFromMap(cfg, map[string]string{
		"limits": `{}`,
	})
	require.NoError(t, err)
	require.Empty(t, cfg.Limits)
}
