package setting

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSensitiveWordsByRoleFromString(t *testing.T) {
	oldRoleWords := SensitiveWordsByRole
	oldWords := append([]string(nil), SensitiveWords...)
	t.Cleanup(func() {
		SensitiveWordsByRole = oldRoleWords
		SensitiveWords = oldWords
	})

	SensitiveWords = []string{"globalword"}
	SensitiveWordsByRoleFromString(`{"1":"","10":"one\ntwo"}`)

	require.Empty(t, SensitiveWordsForRole(1))
	require.Equal(t, []string{"one", "two"}, SensitiveWordsForRole(10))
	require.Equal(t, []string{"globalword"}, SensitiveWordsForRole(100))
}

func TestSensitiveWordsByRoleFromLegacyGroupString(t *testing.T) {
	oldRoleWords := SensitiveWordsByRole
	oldWords := append([]string(nil), SensitiveWords...)
	t.Cleanup(func() {
		SensitiveWordsByRole = oldRoleWords
		SensitiveWords = oldWords
	})

	SensitiveWords = []string{"globalword"}
	SensitiveWordsByRole = map[string][]string{}
	SensitiveWordsByRoleFromLegacyGroupString(`{"2":"advancedword","trusted":"ignored"}`)

	require.Equal(t, []string{"advancedword"}, SensitiveWordsForRole(2))
	require.Equal(t, []string{"globalword"}, SensitiveWordsForRole(1))
}
