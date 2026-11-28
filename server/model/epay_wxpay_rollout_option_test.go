package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/require"
)

func TestEpayWxpayRolloutOptionValidation(t *testing.T) {
	configPrefix := operation_setting.EpayWxpayRolloutConfigName + "."
	for _, key := range []string{"topup_mode", "subscription_mode"} {
		for _, value := range []string{
			operation_setting.EpayWxpayRolloutModeOff,
			operation_setting.EpayWxpayRolloutModeCanary,
			operation_setting.EpayWxpayRolloutModeOn,
		} {
			require.NoError(t, validateOptionValue(configPrefix+key, value))
		}
		for _, value := range []string{"", "ON", "beta", " canary"} {
			require.Error(t, validateOptionValue(configPrefix+key, value))
		}
	}

	require.NoError(t, validateOptionValue(configPrefix+"allowlist_user_ids", "[1,2]"))
	for _, value := range []string{"not-json", "{}", "[0]", "[-1]", "[2,2]"} {
		require.Error(t, validateOptionValue(configPrefix+"allowlist_user_ids", value))
	}

	tooManyIDs := make([]int, operation_setting.MaxEpayWxpayAllowlistUsers+1)
	for i := range tooManyIDs {
		tooManyIDs[i] = i + 1
	}
	encoded, err := common.Marshal(tooManyIDs)
	require.NoError(t, err)
	require.Error(t, validateOptionValue(configPrefix+"allowlist_user_ids", string(encoded)))
}
