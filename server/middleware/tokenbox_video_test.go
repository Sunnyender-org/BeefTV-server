package middleware

import (
	"testing"

	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestTokenBoxGroupRejectsUnpricedEndpoints(t *testing.T) {
	for _, path := range []string{"/v1/chat/completions", "/v1/responses", "/v1/images/generations", "/v1/videos/task/remix"} {
		require.False(t, tokenBoxVideoRouteAllowed("POST", path))
	}
	require.True(t, tokenBoxVideoRouteAllowed("POST", "/v1/videos"))
	require.True(t, tokenBoxVideoRouteAllowed("POST", "/v1/video-references/uploads"))
	require.True(t, tokenBoxVideoRouteAllowed("POST", "/v1/video-references/uploads/complete"))
	require.True(t, tokenBoxVideoRouteAllowed("POST", "/v1/video-references/uploads/resume"))
	require.True(t, tokenBoxVideoRouteAllowed("POST", "/v1/video-references/uploads/abort"))
	require.True(t, tokenBoxVideoRouteAllowed("GET", "/v1/videos"))
	require.True(t, tokenBoxVideoRouteAllowed("GET", "/v1/videos/task_123"))
	require.True(t, tokenBoxVideoRouteAllowed("DELETE", "/v1/videos/task_123"))
	require.False(t, tokenBoxVideoRouteAllowed("DELETE", "/v1/videos/task_123/content"))
}

func TestWorkBuddySeedanceIsConfinedToVideoEndpoints(t *testing.T) {
	wb := ratio_setting.WorkBuddyCNYPricebookGroup
	seedance := ratio_setting.TokenBoxVideoModel
	for _, path := range []string{"/v1/chat/completions", "/v1/responses", "/v1/images/generations", "/v1/videos/edits", "/v1/videos/task/remix"} {
		message, violated := tokenBoxVideoOnlyViolation(wb, seedance, "POST", path)
		require.True(t, violated, path)
		require.Equal(t, "This model supports video generation only", message)
	}
	_, violated := tokenBoxVideoOnlyViolation(wb, seedance, "POST", "/v1/videos")
	require.False(t, violated)
	_, violated = tokenBoxVideoOnlyViolation(wb, "claude-opus-5", "POST", "/v1/chat/completions")
	require.False(t, violated, "other WorkBuddy models are unaffected")
	_, violated = tokenBoxVideoOnlyViolation(wb, "", "GET", "/v1/videos/task_123")
	require.False(t, violated, "fetches carry no model and stay allowed")

	message, violated := tokenBoxVideoOnlyViolation(ratio_setting.TokenBoxVideoGroup, "", "POST", "/v1/chat/completions")
	require.True(t, violated, "the dedicated group stays video-only regardless of model")
	require.Equal(t, "This group supports video generation only", message)
}

func TestWhatsTokenMiniOnlyAllowsVideoEndpoints(t *testing.T) {
	for _, group := range []string{"seedance", "workbuddy", "bflabs"} {
		for _, path := range []string{"/v1/chat/completions", "/v1/responses", "/v1/images/generations", "/v1/videos/edits"} {
			_, blocked := tokenBoxVideoOnlyViolation(group, "seedance-2.0-mini", "POST", path)
			require.True(t, blocked)
		}
		_, blocked := tokenBoxVideoOnlyViolation(group, "seedance-2.0-mini", "POST", "/v1/videos")
		require.False(t, blocked)
		_, blocked = tokenBoxVideoOnlyViolation(group, "seedance-2.0-mini", "POST", "/v1/video-references/uploads")
		require.False(t, blocked)
		_, blocked = tokenBoxVideoOnlyViolation(group, "seedance-2.0-mini", "POST", "/v1/video-references/uploads/complete")
		require.False(t, blocked)
		_, blocked = tokenBoxVideoOnlyViolation(group, "seedance-2.0-mini", "GET", "/v1/videos/task_123")
		require.False(t, blocked)
		_, blocked = tokenBoxVideoOnlyViolation(group, "seedance-2.0-mini", "GET", "/v1/videos")
		require.False(t, blocked)
		_, blocked = tokenBoxVideoOnlyViolation(group, "seedance-2.0-mini", "DELETE", "/v1/videos/task_123")
		require.False(t, blocked)
	}
}
