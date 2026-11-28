package operation_setting

import (
	"testing"

	"github.com/QuantumNous/new-api/setting/config"
	"github.com/stretchr/testify/require"
)

func TestEpayWxpayRolloutSeparatesTopupAndSubscription(t *testing.T) {
	registered := config.GlobalConfig.Get(EpayWxpayRolloutConfigName)
	_, ok := registered.(*EpayWxpayRolloutSetting)
	require.True(t, ok)

	previous := GetEpayWxpayRolloutSettingSnapshot()
	t.Cleanup(func() {
		require.NoError(t, updateEpayWxpayRolloutRegisteredSetting(previous))
	})

	require.NoError(t, config.UpdateConfigFromMap(registered, map[string]string{
		"topup_mode":         EpayWxpayRolloutModeCanary,
		"subscription_mode":  EpayWxpayRolloutModeOff,
		"allowlist_user_ids": "[1,2]",
	}))
	RefreshEpayWxpayRolloutSettingSnapshot()

	require.True(t, IsEpayWxpayTopupAllowed(1))
	require.True(t, IsEpayWxpayTopupAllowed(2))
	require.False(t, IsEpayWxpayTopupAllowed(3))
	require.False(t, IsEpayWxpaySubscriptionAllowed(1))

	snapshot := GetEpayWxpayRolloutSettingSnapshot()
	snapshot.AllowlistUserIDs[0] = 999
	require.Equal(t, []int{1, 2}, GetEpayWxpayRolloutSettingSnapshot().AllowlistUserIDs)

	require.NoError(t, updateEpayWxpayRolloutRegisteredSetting(EpayWxpayRolloutSetting{
		TopupMode:        EpayWxpayRolloutModeOn,
		SubscriptionMode: EpayWxpayRolloutModeOff,
		AllowlistUserIDs: []int{1, 2},
	}))
	require.True(t, IsEpayWxpayTopupAllowed(9999))
	require.False(t, IsEpayWxpaySubscriptionAllowed(9999))

	require.NoError(t, updateEpayWxpayRolloutRegisteredSetting(EpayWxpayRolloutSetting{
		TopupMode:        EpayWxpayRolloutModeOn,
		SubscriptionMode: EpayWxpayRolloutModeCanary,
		AllowlistUserIDs: []int{1, 2},
	}))
	require.True(t, IsEpayWxpaySubscriptionAllowed(1))
	require.True(t, IsEpayWxpaySubscriptionAllowed(2))
	require.False(t, IsEpayWxpaySubscriptionAllowed(9999))

	require.NoError(t, updateEpayWxpayRolloutRegisteredSetting(EpayWxpayRolloutSetting{
		TopupMode:        EpayWxpayRolloutModeOn,
		SubscriptionMode: EpayWxpayRolloutModeOn,
		AllowlistUserIDs: []int{1, 2},
	}))
	require.True(t, IsEpayWxpayTopupAllowed(9999))
	require.True(t, IsEpayWxpaySubscriptionAllowed(9999))
}

func TestEpayWxpayPaymentMethodsFollowSurfaceRollout(t *testing.T) {
	previousRollout := GetEpayWxpayRolloutSettingSnapshot()
	previousPayMethods := PayMethods
	PayMethods = []map[string]string{{
		"name":  "支付宝",
		"color": "blue",
		"type":  "alipay",
	}}
	t.Cleanup(func() {
		PayMethods = previousPayMethods
		require.NoError(t, updateEpayWxpayRolloutRegisteredSetting(previousRollout))
	})

	require.NoError(t, updateEpayWxpayRolloutRegisteredSetting(EpayWxpayRolloutSetting{
		TopupMode:        EpayWxpayRolloutModeCanary,
		SubscriptionMode: EpayWxpayRolloutModeOff,
		AllowlistUserIDs: []int{1, 2},
	}))

	require.Equal(t, []string{"alipay", "wxpay"}, epayMethodTypes(GetEpayTopupPayMethods(1)))
	require.Equal(t, []string{"alipay"}, epayMethodTypes(GetEpayTopupPayMethods(3)))
	require.Equal(t, []string{"alipay"}, epayMethodTypes(GetEpaySubscriptionPayMethods(1)))
	require.True(t, IsEpayTopupPaymentMethodAllowed("wxpay", 2))
	require.False(t, IsEpayTopupPaymentMethodAllowed("wxpay", 3))
	require.False(t, IsEpaySubscriptionPaymentMethodAllowed("wxpay", 1))
	require.True(t, IsEpayTopupPaymentMethodAllowed("alipay", 3))

	methods := GetEpayTopupPayMethods(1)
	methods[0]["name"] = "mutated"
	require.Equal(t, "支付宝", PayMethods[0]["name"])

	require.NoError(t, updateEpayWxpayRolloutRegisteredSetting(EpayWxpayRolloutSetting{
		TopupMode:        EpayWxpayRolloutModeOn,
		SubscriptionMode: EpayWxpayRolloutModeOn,
		AllowlistUserIDs: []int{1, 2},
	}))
	require.Equal(t, []string{"alipay", "wxpay"}, epayMethodTypes(GetEpaySubscriptionPayMethods(9999)))
	require.True(t, IsEpaySubscriptionPaymentMethodAllowed("wxpay", 9999))
}

func epayMethodTypes(methods []map[string]string) []string {
	result := make([]string, 0, len(methods))
	for _, method := range methods {
		result = append(result, method["type"])
	}
	return result
}

func updateEpayWxpayRolloutRegisteredSetting(next EpayWxpayRolloutSetting) error {
	values, err := config.ConfigToMap(&next)
	if err != nil {
		return err
	}
	if err := config.UpdateConfigFromMap(config.GlobalConfig.Get(EpayWxpayRolloutConfigName), values); err != nil {
		return err
	}
	RefreshEpayWxpayRolloutSettingSnapshot()
	return nil
}
