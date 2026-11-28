package common

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWhatsTokenQueryErrorsCannotBecomeGenerationFailures(t *testing.T) {
	for _, tc := range []struct{ code, kind, want string }{
		{"", "permission_error", "permission_error"},
		{"invalid_request_error", "permission_error", "permission_error"},
		{"", "authentication_error", "authentication_error"},
		{"invalid_api_key", "invalid_request_error", "authentication_error"},
		{"insufficient_quota", "invalid_request_error", "insufficient_quota"},
		{"wallet_balance_not_enough", "", "insufficient_quota"},
		{"rate_limit_exceeded", "", "rate_limit_error"},
		{"", "rate_limit_error", "rate_limit_error"},
		{"503", "", "server_error"},
		{"", "internal_server_error", "server_error"},
		{"task_not_found", "", "not_found_error"},
	} {
		t.Run(tc.code+"/"+tc.kind, func(t *testing.T) {
			const message = "The request failed because the input image may contain sensitive information. https://private.invalid/secret?key=sensitive"
			_, _, terminal := ParseWhatsTokenPollRejection(tc.code, tc.kind, message)
			require.False(t, terminal)
			err := NewWhatsTokenPollQueryError(tc.code, tc.kind, message)
			require.Equal(t, tc.want, err.Type)
			require.NotContains(t, err.Error(), "private.invalid")
			require.NotContains(t, err.Error(), "sensitive")
		})
	}
	// The broad invalid_request_error type must still permit a verified task rejection.
	_, _, terminal := ParseWhatsTokenPollRejection("InputImageSensitiveContentDetected", "invalid_request_error", "rejected")
	require.True(t, terminal)
	err := NewWhatsTokenPollQueryError("unknown-secret", "unknown-secret", "secret prompt")
	require.Equal(t, "query_error", err.Type)
	require.NotContains(t, err.Error(), "secret")
}
