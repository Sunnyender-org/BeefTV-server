package service

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestSeedanceBalanceRejectionRequiresStructuredCompleteErrorWithoutReceipt(t *testing.T) {
	require.Equal(t, "InsufficientBalance", SeedanceBalanceRejectionCode([]byte(`{"error":{"code":"InsufficientBalance","message":"积分不足"}}`)))
	for _, body := range []string{
		`InsufficientBalance`,
		`{"error":{"message":"InsufficientBalance"}}`,
		`{"error":{"code":"insufficient_balance"}}`,
		`{"error":{"code":"InsufficientBalance"}`,
		`{"error":{"code":"InsufficientBalance"}} trailing`,
		`{"id":"accepted","error":{"code":"InsufficientBalance"}}`,
		`{"task_id":"accepted","error":{"code":"InsufficientBalance"}}`,
	} {
		require.Empty(t, SeedanceBalanceRejectionCode([]byte(body)), body)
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
