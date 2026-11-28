package common

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestConsumeVerificationCodeWithKeyIsOneTime(t *testing.T) {
	key := "bind@example.com"
	RegisterVerificationCodeWithKey(key, "123456", EmailBindPurpose)

	require.True(t, ConsumeVerificationCodeWithKey(key, "123456", EmailBindPurpose))
	require.False(t, ConsumeVerificationCodeWithKey(key, "123456", EmailBindPurpose),
		"a consumed code must not be redeemable twice")
}

func TestConsumeVerificationCodeWithKeyRejectsWrongCodeAndPurpose(t *testing.T) {
	key := "purpose@example.com"
	RegisterVerificationCodeWithKey(key, "654321", EmailBindPurpose)

	require.False(t, ConsumeVerificationCodeWithKey(key, "000000", EmailBindPurpose))
	// The failed attempt must not burn the real code.
	require.True(t, ConsumeVerificationCodeWithKey(key, "654321", EmailBindPurpose))

	RegisterVerificationCodeWithKey(key, "111111", EmailVerificationPurpose)
	require.False(t, ConsumeVerificationCodeWithKey(key, "111111", EmailBindPurpose),
		"a registration code is not a bind credential")
	require.False(t, ConsumeVerificationCodeWithKey(key, "111111", PasswordResetPurpose),
		"a registration code is not a password-reset credential")
	require.True(t, ConsumeVerificationCodeWithKey(key, "111111", EmailVerificationPurpose))
}

func TestConsumeVerificationCodeWithKeyRejectsExpiredCode(t *testing.T) {
	key := "expired@example.com"
	RegisterVerificationCodeWithKey(key, "222222", EmailBindPurpose)

	previous := VerificationValidMinutes
	VerificationValidMinutes = 0
	t.Cleanup(func() { VerificationValidMinutes = previous })

	require.False(t, ConsumeVerificationCodeWithKey(key, "222222", EmailBindPurpose))
}

func TestConsumeVerificationCodeConcurrentRedemptionHasOneWinner(t *testing.T) {
	key := "race@example.com"
	RegisterVerificationCodeWithKey(key, "333333", EmailBindPurpose)

	const workers = 16
	var winners int64
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			if ConsumeVerificationCodeWithKey(key, "333333", EmailBindPurpose) {
				atomic.AddInt64(&winners, 1)
			}
		}()
	}
	wg.Wait()

	require.EqualValues(t, 1, winners, "exactly one concurrent redemption may win")
}

func TestVerifyCodeWithKeyStillDoesNotConsume(t *testing.T) {
	key := "compare@example.com"
	RegisterVerificationCodeWithKey(key, "444444", EmailVerificationPurpose)

	// Registration keeps using the compare-only helper, so this must stay true
	// on repeated calls.
	require.True(t, VerifyCodeWithKey(key, "444444", EmailVerificationPurpose))
	require.True(t, VerifyCodeWithKey(key, "444444", EmailVerificationPurpose))
	DeleteKey(key, EmailVerificationPurpose)
	require.False(t, VerifyCodeWithKey(key, "444444", EmailVerificationPurpose))
}
