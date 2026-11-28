package operation_setting

import (
	"fmt"
	"github.com/QuantumNous/new-api/setting/config"
	"net/url"
	"strings"
	"sync/atomic"
)

const ZpayConfigName = "zpay_setting"

// ZPAY uses separate credentials; legacy Epay orders must retain their provider.
type ZpaySetting struct {
	Gateway                string `json:"gateway"`
	PID                    string `json:"pid"`
	APIKey                 string `json:"api_key"`
	CID                    string `json:"cid"`
	TopupMode              string `json:"topup_mode"`
	SubscriptionMode       string `json:"subscription_mode"`
	AllowlistUserIDs       []int  `json:"allowlist_user_ids"`
	AlipayCID              string `json:"alipay_cid"`
	AlipayTopupMode        string `json:"alipay_topup_mode"`
	AlipaySubscriptionMode string `json:"alipay_subscription_mode"`
	AlipayAllowlistUserIDs []int  `json:"alipay_allowlist_user_ids"`
}

var zpaySetting = ZpaySetting{Gateway: "https://zpayz.cn", TopupMode: "off", SubscriptionMode: "off", AllowlistUserIDs: []int{}, AlipayTopupMode: "off", AlipaySubscriptionMode: "off", AlipayAllowlistUserIDs: []int{}}
var zpaySnapshot atomic.Pointer[ZpaySetting]

func init() { config.GlobalConfig.Register(ZpayConfigName, &zpaySetting); RefreshZpaySettingSnapshot() }
func RefreshZpaySettingSnapshot() {
	s := zpaySetting
	s.AllowlistUserIDs = append([]int{}, s.AllowlistUserIDs...)
	s.AlipayAllowlistUserIDs = append([]int{}, s.AlipayAllowlistUserIDs...)
	zpaySnapshot.Store(&s)
}
func GetZpaySettingSnapshot() ZpaySetting {
	s := *zpaySnapshot.Load()
	s.AllowlistUserIDs = append([]int{}, s.AllowlistUserIDs...)
	s.AlipayAllowlistUserIDs = append([]int{}, s.AlipayAllowlistUserIDs...)
	return s
}
func ValidateZpayGateway(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "zpayz.cn" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("ZPAY gateway must be https://zpayz.cn")
	}
	return nil
}
func (s ZpaySetting) Configured() bool {
	return s.ConfiguredFor("wxpay")
}
func (s ZpaySetting) ConfiguredFor(method string) bool {
	cid := ""
	switch method {
	case "wxpay":
		cid = s.CID
	case "alipay":
		cid = s.AlipayCID
	default:
		return false
	}
	return ValidateZpayGateway(s.Gateway) == nil && strings.TrimSpace(s.PID) != "" && strings.TrimSpace(s.APIKey) != "" && strings.TrimSpace(cid) != ""
}
func (s ZpaySetting) Allows(userID int, subscription bool) bool {
	return s.AllowsMethod(userID, subscription, "wxpay")
}
func (s ZpaySetting) AllowsMethod(userID int, subscription bool, method string) bool {
	mode, allowlist := s.TopupMode, s.AllowlistUserIDs
	if subscription {
		mode = s.SubscriptionMode
	}
	if method == "alipay" {
		mode, allowlist = s.AlipayTopupMode, s.AlipayAllowlistUserIDs
		if subscription {
			mode = s.AlipaySubscriptionMode
		}
	}
	return s.ConfiguredFor(method) && epayWxpayRolloutAllowsUser(mode, allowlist, userID)
}
func IsZpayTradeNo(tradeNo string) bool {
	return strings.HasPrefix(tradeNo, "ZPT") || strings.HasPrefix(tradeNo, "ZPS")
}
