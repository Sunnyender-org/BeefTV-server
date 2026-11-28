package operation_setting

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/setting/config"
)

const (
	SupplyPackLimitOnce    = "once"
	SupplyPackLimitWeekly  = "weekly"
	SupplyPackLimitMonthly = "monthly"

	DefaultSupplyPackKey    = "default"
	DefaultNewUserPackKey   = "new-user-welcome"
	DefaultNewUserPackName  = "新人福利包"
	DefaultNewUserPackBadge = "新人专享"
)

var supplyPackKeyPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// SupplyPackSetting describes a configurable top-up product where the paid
// amount and credited amount can differ, e.g. pay 25 and receive 50 credits.
type SupplyPackSetting struct {
	Enabled                bool   `json:"enabled"`
	Key                    string `json:"key"`
	Name                   string `json:"name"`
	Badge                  string `json:"badge"`
	Description            string `json:"description"`
	PayAmount              int64  `json:"pay_amount"`
	GrantAmount            int64  `json:"grant_amount"`
	OnlySubscription       bool   `json:"only_subscription"`
	LimitPeriod            string `json:"limit_period"`
	StartAt                int64  `json:"start_at"`
	EndAt                  int64  `json:"end_at"`
	PendingOrderTTLSeconds int64  `json:"pending_order_ttl_seconds"`
}

var supplyPackSetting = SupplyPackSetting{
	Enabled:                false,
	Key:                    DefaultSupplyPackKey,
	Name:                   "端午补给包",
	Badge:                  "限时",
	Description:            "¥25 购买 ¥50 额度，每个账号限购 1 次",
	PayAmount:              25,
	GrantAmount:            50,
	OnlySubscription:       false,
	LimitPeriod:            SupplyPackLimitOnce,
	StartAt:                0,
	EndAt:                  0,
	PendingOrderTTLSeconds: 30 * 60,
}

var newUserPackSetting = SupplyPackSetting{
	Enabled:                false,
	Key:                    DefaultNewUserPackKey,
	Name:                   DefaultNewUserPackName,
	Badge:                  DefaultNewUserPackBadge,
	Description:            "25 元购买 50 元额度，仅限新人首单一次",
	PayAmount:              25,
	GrantAmount:            50,
	OnlySubscription:       false,
	LimitPeriod:            SupplyPackLimitOnce,
	StartAt:                0,
	EndAt:                  0,
	PendingOrderTTLSeconds: 30 * 60,
}

func init() {
	config.GlobalConfig.Register("supply_pack_setting", &supplyPackSetting)
	config.GlobalConfig.Register("new_user_pack_setting", &newUserPackSetting)
}

func GetSupplyPackSetting() *SupplyPackSetting {
	return &supplyPackSetting
}

func GetNewUserPackSetting() *SupplyPackSetting {
	return &newUserPackSetting
}

func NormalizeSupplyPackLimitPeriod(period string) string {
	switch strings.TrimSpace(period) {
	case SupplyPackLimitWeekly:
		return SupplyPackLimitWeekly
	case SupplyPackLimitMonthly:
		return SupplyPackLimitMonthly
	default:
		return SupplyPackLimitOnce
	}
}

func NormalizeSupplyPackKey(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return DefaultSupplyPackKey
	}
	return key
}

func ValidateSupplyPackKey(key string) error {
	key = NormalizeSupplyPackKey(key)
	if !supplyPackKeyPattern.MatchString(key) {
		return fmt.Errorf("补给包标识只能包含字母、数字、下划线或短横线，长度 1-64")
	}
	return nil
}

func ValidateSupplyPackLimitPeriod(period string) error {
	switch strings.TrimSpace(period) {
	case SupplyPackLimitOnce, SupplyPackLimitWeekly, SupplyPackLimitMonthly:
		return nil
	default:
		return fmt.Errorf("补给包限购周期无效")
	}
}

func (s SupplyPackSetting) Normalized() SupplyPackSetting {
	s.Key = NormalizeSupplyPackKey(s.Key)
	s.Name = strings.TrimSpace(s.Name)
	if s.Name == "" {
		s.Name = "补给包"
	}
	s.Badge = strings.TrimSpace(s.Badge)
	s.Description = strings.TrimSpace(s.Description)
	s.LimitPeriod = NormalizeSupplyPackLimitPeriod(s.LimitPeriod)
	if s.PayAmount < 0 {
		s.PayAmount = 0
	}
	if s.GrantAmount < 0 {
		s.GrantAmount = 0
	}
	if s.PendingOrderTTLSeconds <= 0 {
		s.PendingOrderTTLSeconds = 30 * 60
	}
	return s
}

func (s SupplyPackSetting) ActiveAt(now int64) bool {
	s = s.Normalized()
	if !s.Enabled {
		return false
	}
	if s.PayAmount <= 0 || s.GrantAmount <= 0 {
		return false
	}
	if s.StartAt > 0 && now < s.StartAt {
		return false
	}
	if s.EndAt > 0 && now > s.EndAt {
		return false
	}
	return true
}

func (s SupplyPackSetting) WindowStartAt(now int64) int64 {
	s = s.Normalized()
	switch s.LimitPeriod {
	case SupplyPackLimitWeekly:
		t := time.Unix(now, 0).Local()
		weekday := int(t.Weekday())
		if weekday == 0 {
			weekday = 7
		}
		start := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location()).
			AddDate(0, 0, -(weekday - 1))
		return start.Unix()
	case SupplyPackLimitMonthly:
		t := time.Unix(now, 0).Local()
		return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location()).Unix()
	default:
		if s.StartAt > 0 {
			return s.StartAt
		}
		return 0
	}
}
