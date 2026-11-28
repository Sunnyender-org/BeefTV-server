package model

import (
	"testing"

	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/require"
)

func TestPaymentRolloutOptionValidation(t *testing.T) {
	prefix := operation_setting.PaymentRolloutConfigName + "."
	for _, value := range []string{
		operation_setting.PaymentRolloutModeOff,
		operation_setting.PaymentRolloutModeCanary,
		operation_setting.PaymentRolloutModeOn,
	} {
		require.NoError(t, validateOptionValue(prefix+"mode", value))
	}
	for _, value := range []string{"", "ON", "beta", " canary"} {
		require.Error(t, validateOptionValue(prefix+"mode", value))
	}

	require.NoError(t, validateOptionValue(prefix+"allowlist_user_ids", "[1,18]"))
	for _, value := range []string{"not-json", "{}", "null", "[0]", "[-1]", "[18,18]"} {
		require.Error(t, validateOptionValue(prefix+"allowlist_user_ids", value))
	}
}
