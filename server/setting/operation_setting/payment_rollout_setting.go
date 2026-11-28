package operation_setting

import (
	"strings"
	"sync/atomic"

	"github.com/QuantumNous/new-api/setting/config"
)

const (
	PaymentRolloutConfigName = "payment_rollout_setting"

	PaymentRolloutModeOff    = "off"
	PaymentRolloutModeCanary = "canary"
	PaymentRolloutModeOn     = "on"
	MaxPaymentAllowlistUsers = 100
)

// PaymentRolloutSetting gates creation of Creem and PayPal orders. Provider
// callbacks deliberately do not consult this setting so already-paid pending
// orders can still complete when a rollout is paused.
type PaymentRolloutSetting struct {
	Mode             string `json:"mode"`
	AllowlistUserIDs []int  `json:"allowlist_user_ids"`
}

var paymentRolloutSetting = PaymentRolloutSetting{
	Mode:             PaymentRolloutModeOff,
	AllowlistUserIDs: []int{},
}

var paymentRolloutSettingSnapshot atomic.Pointer[PaymentRolloutSetting]

func init() {
	config.GlobalConfig.Register(PaymentRolloutConfigName, &paymentRolloutSetting)
	RefreshPaymentRolloutSettingSnapshot()
}

func RefreshPaymentRolloutSettingSnapshot() {
	snapshot := paymentRolloutSetting
	snapshot.AllowlistUserIDs = append([]int{}, paymentRolloutSetting.AllowlistUserIDs...)
	paymentRolloutSettingSnapshot.Store(&snapshot)
}

func GetPaymentRolloutSettingSnapshot() PaymentRolloutSetting {
	snapshot := paymentRolloutSettingSnapshot.Load()
	if snapshot == nil {
		return PaymentRolloutSetting{Mode: PaymentRolloutModeOff, AllowlistUserIDs: []int{}}
	}
	result := *snapshot
	result.AllowlistUserIDs = append([]int{}, snapshot.AllowlistUserIDs...)
	return result
}

func IsPaymentRolloutAllowed(userID int) bool {
	if userID <= 0 {
		return false
	}
	setting := GetPaymentRolloutSettingSnapshot()
	switch strings.ToLower(strings.TrimSpace(setting.Mode)) {
	case PaymentRolloutModeOn:
		return true
	case PaymentRolloutModeCanary:
		for _, allowedUserID := range setting.AllowlistUserIDs {
			if allowedUserID == userID {
				return true
			}
		}
	}
	return false
}
