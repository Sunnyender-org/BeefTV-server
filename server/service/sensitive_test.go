package service

import (
	"testing"

	"github.com/QuantumNous/new-api/setting"
	"github.com/stretchr/testify/require"
)

func TestSensitiveWordContainsNormalizesPromptOnly(t *testing.T) {
	oldWords := append([]string(nil), setting.SensitiveWords...)
	t.Cleanup(func() {
		setting.SensitiveWords = oldWords
	})

	setting.SensitiveWords = []string{"danmode", "blockedword"}

	tests := []struct {
		name string
		text string
	}{
		{name: "plain lower", text: "please avoid blockedword"},
		{name: "case and zero width", text: "please avoid BLOCKED\u200bWORD"},
		{name: "spaces collapse", text: "D A N m o d e"},
		{name: "hyphen collapse", text: "d-a-n-mode"},
		{name: "underscore collapse", text: "d_a_n_mode"},
		{name: "leet compact", text: "d4n-m0d3"},
		{name: "unicode nfkc", text: "ＤＡＮｍｏｄｅ"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ok, words := SensitiveWordContains(tt.text)
			require.True(t, ok)
			require.NotEmpty(t, words)
		})
	}
}

func TestSensitiveWordContainsUsesRoleOverride(t *testing.T) {
	oldWords := append([]string(nil), setting.SensitiveWords...)
	oldRoleWords := setting.SensitiveWordsByRole
	t.Cleanup(func() {
		setting.SensitiveWords = oldWords
		setting.SensitiveWordsByRole = oldRoleWords
	})

	setting.SensitiveWords = []string{"globalword"}
	setting.SensitiveWordsByRole = map[string][]string{
		"1":  {},
		"10": {"adminword"},
	}

	ok, _ := CheckSensitiveTextForRole("contains globalword", 100)
	require.True(t, ok)

	ok, _ = CheckSensitiveTextForRole("contains globalword", 1)
	require.False(t, ok)

	ok, _ = CheckSensitiveTextForRole("contains adminword", 10)
	require.True(t, ok)

	ok, _ = CheckSensitiveTextForRole("contains globalword", 10)
	require.False(t, ok)
}
