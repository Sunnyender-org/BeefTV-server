package operation_setting

import "github.com/QuantumNous/new-api/setting/config"

const (
	DefaultSubscriptionNewUserDiscountRate       = 0.9
	DefaultSubscriptionNewUserDiscountWindowDays = 7
)

type SubscriptionNewUserDiscountSetting struct {
	Enabled    bool    `json:"enabled"`
	Discount   float64 `json:"discount"`
	WindowDays int     `json:"window_days"`
}

var subscriptionNewUserDiscountSetting = SubscriptionNewUserDiscountSetting{
	Enabled:    true,
	Discount:   DefaultSubscriptionNewUserDiscountRate,
	WindowDays: DefaultSubscriptionNewUserDiscountWindowDays,
}

func init() {
	config.GlobalConfig.Register("subscription_new_user_discount_setting", &subscriptionNewUserDiscountSetting)
}

func GetSubscriptionNewUserDiscountSetting() *SubscriptionNewUserDiscountSetting {
	return &subscriptionNewUserDiscountSetting
}

func (s SubscriptionNewUserDiscountSetting) Normalized() SubscriptionNewUserDiscountSetting {
	if s.Discount <= 0 || s.Discount > 1 {
		s.Discount = DefaultSubscriptionNewUserDiscountRate
	}
	if s.WindowDays <= 0 {
		s.WindowDays = DefaultSubscriptionNewUserDiscountWindowDays
	}
	return s
}

func (s SubscriptionNewUserDiscountSetting) WindowSeconds() int64 {
	s = s.Normalized()
	return int64(s.WindowDays) * 24 * 60 * 60
}
