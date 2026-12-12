package service

import (
	"github.com/stretchr/testify/require"
	"net/http"
	"testing"
)

func TestSeedanceBalanceRejectionRequiresStructuredCompleteErrorWithoutReceipt(t *testing.T) {
	const arkBase = "https://ark.ap-southeast.bytepluses.com/api/v3"
	require.Equal(t, "InsufficientBalance", SeedanceBalanceRejectionForResponse(arkBase, http.StatusPaymentRequired, []byte(`{"error":{"code":"InsufficientBalance","message":"积分不足"}}`)))
	for _, body := range []string{
		`InsufficientBalance`,
		`{"error":{"message":"InsufficientBalance"}}`,
		`{"error":{"code":"insufficient_balance"}}`,
		`{"error":{"code":"InsufficientBalance"}`,
		`{"error":{"code":"InsufficientBalance"}} trailing`,
		`{"id":"accepted","error":{"code":"InsufficientBalance"}}`,
		`{"task_id":"accepted","error":{"code":"InsufficientBalance"}}`,
	} {
		require.Empty(t, SeedanceBalanceRejectionForResponse(arkBase, http.StatusPaymentRequired, []byte(body)), body)
	}
}

func TestSeedanceViduCreditRejectionIsNormalisedForFallback(t *testing.T) {
	const viduBase = "https://api.vidu.cn/ent"
	for _, tc := range []struct {
		name   string
		base   string
		status int
		body   string
		want   string
	}{
		{"vidu-400-error-code", viduBase, http.StatusBadRequest, `{"error":{"code":"CreditInsufficient","message":"insufficient credits"}}`, "InsufficientBalance"},
		{"vidu-403-top-level-code", viduBase, http.StatusForbidden, `{"code":"CreditInsufficient","message":"insufficient credits"}`, "InsufficientBalance"},
		{"vidu-400-reason-envelope", viduBase, http.StatusBadRequest, `{"code":400,"reason":"CreditInsufficient","message":"insufficient credits"}`, "InsufficientBalance"},
		{"vidu-400-err-code", viduBase, http.StatusBadRequest, `{"err_code":"CreditInsufficient","message":"insufficient credits"}`, "InsufficientBalance"},
		{"vidu-429", viduBase, http.StatusTooManyRequests, `{"error":{"code":"CreditInsufficient"}}`, "InsufficientBalance"},
		{"vidu-trailing-slash", viduBase + "/", http.StatusPaymentRequired, `{"error":{"code":"CreditInsufficient"}}`, "InsufficientBalance"},
		{"vidu-408-ambiguous", viduBase, http.StatusRequestTimeout, `{"error":{"code":"CreditInsufficient"}}`, ""},
		{"vidu-405-not-definite", viduBase, http.StatusMethodNotAllowed, `{"error":{"code":"CreditInsufficient"}}`, ""},
		{"vidu-200-never", viduBase, http.StatusOK, `{"error":{"code":"CreditInsufficient"}}`, ""},
		{"vidu-500-never", viduBase, http.StatusInternalServerError, `{"error":{"code":"CreditInsufficient"}}`, ""},
		{"vidu-other-error", viduBase, http.StatusBadRequest, `{"error":{"code":"BadRequest"}}`, ""},
		{"vidu-reason-other", viduBase, http.StatusBadRequest, `{"code":400,"reason":"BAD_REQUEST"}`, ""},
		{"vidu-non-string-reason", viduBase, http.StatusBadRequest, `{"code":400,"reason":{"kind":"CreditInsufficient"}}`, ""},
		{"vidu-numeric-reason", viduBase, http.StatusBadRequest, `{"code":400,"reason":123}`, ""},
		{"vidu-accepted", viduBase, http.StatusBadRequest, `{"id":"cgt-1","error":{"code":"CreditInsufficient"}}`, ""},
		{"vidu-accepted-task-id", viduBase, http.StatusBadRequest, `{"task_id":"accepted","reason":"CreditInsufficient"}`, ""},
		{"ark-402", "https://ark.ap-southeast.bytepluses.com/api/v3", http.StatusPaymentRequired, `{"error":{"code":"InsufficientBalance"}}`, "InsufficientBalance"},
		{"ark-402-numeric-top-level-code", "https://ark.ap-southeast.bytepluses.com/api/v3", http.StatusPaymentRequired, `{"code":400,"error":{"code":"InsufficientBalance"}}`, "InsufficientBalance"},
		{"ark-402-non-string-reason", "https://ark.ap-southeast.bytepluses.com/api/v3", http.StatusPaymentRequired, `{"reason":{"kind":"x"},"error":{"code":"InsufficientBalance"}}`, "InsufficientBalance"},
		{"ark-402-vidu-code-only", "https://ark.ap-southeast.bytepluses.com/api/v3", http.StatusPaymentRequired, `{"error":{"code":"CreditInsufficient"}}`, ""},
		{"ark-400-vidu-code-only", "https://ark.ap-southeast.bytepluses.com/api/v3", http.StatusBadRequest, `{"error":{"code":"CreditInsufficient"}}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, SeedanceBalanceRejectionForResponse(tc.base, tc.status, []byte(tc.body)), tc.body)
		})
	}
}

func TestVideoCallbackSignaturesFenceMultipleFallbackAttempts(t *testing.T) {
	t.Cleanup(SetVideoCallbackSigningKeyForTest("multi-attempt-signing-key"))
	for _, attempt := range []int{0, 1, 2, 8} {
		signature := SignVideoCallbackTaskAttempt("task-multi", attempt)
		require.True(t, VerifyVideoCallbackAttemptSignature("task-multi", attempt, signature))
		require.False(t, VerifyVideoCallbackAttemptSignature("task-multi", attempt+1, signature))
	}
}
