package operation_setting

import (
	"sync/atomic"

	"github.com/QuantumNous/new-api/setting/config"
)

const (
	EpayWxpayRolloutConfigName = "epay_wxpay_rollout_setting"
	EpayPaymentMethodWxpay     = "wxpay"

	EpayWxpayRolloutModeOff    = "off"
	EpayWxpayRolloutModeCanary = "canary"
	EpayWxpayRolloutModeOn     = "on"

	MaxEpayWxpayAllowlistUsers = 100
)

// EpayWxpayRolloutSetting controls creation of new WeChat Pay orders.
// Callback fulfillment is intentionally independent from this setting so
// turning off an entry point cannot strand already-paid pending orders.
type EpayWxpayRolloutSetting struct {
	TopupMode        string `json:"topup_mode"`
	SubscriptionMode string `json:"subscription_mode"`
	AllowlistUserIDs []int  `json:"allowlist_user_ids"`
}

var epayWxpayRolloutSetting = EpayWxpayRolloutSetting{
	TopupMode:        EpayWxpayRolloutModeOff,
	SubscriptionMode: EpayWxpayRolloutModeOff,
	AllowlistUserIDs: []int{},
}

var epayWxpayRolloutSettingSnapshot atomic.Pointer[EpayWxpayRolloutSetting]

func init() {
	config.GlobalConfig.Register(EpayWxpayRolloutConfigName, &epayWxpayRolloutSetting)
	RefreshEpayWxpayRolloutSettingSnapshot()
}

// RefreshEpayWxpayRolloutSettingSnapshot publishes an immutable snapshot after
// the generic option registry mutates its registered configuration target.
func RefreshEpayWxpayRolloutSettingSnapshot() {
	snapshot := epayWxpayRolloutSetting
	snapshot.AllowlistUserIDs = append([]int{}, epayWxpayRolloutSetting.AllowlistUserIDs...)
	epayWxpayRolloutSettingSnapshot.Store(&snapshot)
}

func GetEpayWxpayRolloutSettingSnapshot() EpayWxpayRolloutSetting {
	snapshot := epayWxpayRolloutSettingSnapshot.Load()
	if snapshot == nil {
		return EpayWxpayRolloutSetting{
			TopupMode:        EpayWxpayRolloutModeOff,
			SubscriptionMode: EpayWxpayRolloutModeOff,
			AllowlistUserIDs: []int{},
		}
	}
	result := *snapshot
	result.AllowlistUserIDs = append([]int{}, snapshot.AllowlistUserIDs...)
	return result
}

func IsEpayWxpayTopupAllowed(userID int) bool {
	setting := GetEpayWxpayRolloutSettingSnapshot()
	return epayWxpayRolloutAllowsUser(setting.TopupMode, setting.AllowlistUserIDs, userID)
}

func IsEpayWxpaySubscriptionAllowed(userID int) bool {
	setting := GetEpayWxpayRolloutSettingSnapshot()
	return epayWxpayRolloutAllowsUser(setting.SubscriptionMode, setting.AllowlistUserIDs, userID)
}

func IsEpayTopupPaymentMethodAllowed(method string, userID int) bool {
	if method == EpayPaymentMethodWxpay {
		return IsEpayWxpayTopupAllowed(userID)
	}
	return ContainsPayMethod(method)
}

func IsEpaySubscriptionPaymentMethodAllowed(method string, userID int) bool {
	if method == EpayPaymentMethodWxpay {
		return IsEpayWxpaySubscriptionAllowed(userID)
	}
	return ContainsPayMethod(method)
}

func GetEpayTopupPayMethods(userID int) []map[string]string {
	return epayPayMethodsWithWxpay(IsEpayWxpayTopupAllowed(userID))
}

func GetEpaySubscriptionPayMethods(userID int) []map[string]string {
	return epayPayMethodsWithWxpay(IsEpayWxpaySubscriptionAllowed(userID))
}

func epayPayMethodsWithWxpay(includeWxpay bool) []map[string]string {
	methods := make([]map[string]string, 0, len(PayMethods)+1)
	foundWxpay := false
	for _, method := range PayMethods {
		if method["type"] == EpayPaymentMethodWxpay {
			foundWxpay = true
			if !includeWxpay {
				continue
			}
		}
		methods = append(methods, cloneEpayPayMethod(method))
	}
	if includeWxpay && !foundWxpay {
		methods = append(methods, map[string]string{
			"name":  "微信",
			"color": "rgba(var(--semi-green-5), 1)",
			"type":  EpayPaymentMethodWxpay,
		})
	}
	return methods
}

func cloneEpayPayMethod(method map[string]string) map[string]string {
	result := make(map[string]string, len(method))
	for key, value := range method {
		result[key] = value
	}
	return result
}

func epayWxpayRolloutAllowsUser(mode string, allowlist []int, userID int) bool {
	if userID <= 0 {
		return false
	}
	switch mode {
	case EpayWxpayRolloutModeOn:
		return true
	case EpayWxpayRolloutModeCanary:
		for _, allowedUserID := range allowlist {
			if allowedUserID == userID {
				return true
			}
		}
	}
	return false
}
