package model

import (
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"strings"
)

// Configure credentials while stopped; keep them stable for outstanding orders.
func validateZpayOptionWrite(key, value string) error {
	if !strings.HasPrefix(key, operation_setting.ZpayConfigName+".") {
		return nil
	}
	s := operation_setting.GetZpaySettingSnapshot()
	field := strings.TrimPrefix(key, operation_setting.ZpayConfigName+".")
	if (field == "topup_mode" || field == "subscription_mode") && value != "off" && !s.Configured() {
		return errors.New("configure ZPAY gateway, PID, key and CID before enabling")
	}
	if (field == "alipay_topup_mode" || field == "alipay_subscription_mode") && value != "off" && !s.ConfiguredFor("alipay") {
		return errors.New("configure ZPAY gateway, PID, key and Alipay CID before enabling")
	}
	old := ""
	switch field {
	case "gateway":
		old = s.Gateway
	case "pid":
		old = s.PID
	case "api_key":
		old = s.APIKey
	case "cid":
		old = s.CID
	case "alipay_cid":
		old = s.AlipayCID
	default:
		return nil
	}
	if old == value {
		return nil
	}
	active := s.TopupMode != "off" || s.SubscriptionMode != "off" || s.AlipayTopupMode == "canary" || s.AlipayTopupMode == "on" || s.AlipaySubscriptionMode == "canary" || s.AlipaySubscriptionMode == "on"
	if field == "alipay_cid" {
		active = s.AlipayTopupMode == "canary" || s.AlipayTopupMode == "on" || s.AlipaySubscriptionMode == "canary" || s.AlipaySubscriptionMode == "on"
	}
	if active {
		return errors.New("stop ZPAY checkout before changing credentials")
	}
	for _, table := range []interface{}{&TopUp{}, &SubscriptionOrder{}} {
		var count int64
		query := DB.Model(table).Where("status = ? AND (trade_no LIKE ? OR trade_no LIKE ?)", common.TopUpStatusPending, "ZPT%", "ZPS%")
		if field == "alipay_cid" {
			query = query.Where("payment_method = ?", "alipay")
		}
		if err := query.Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return errors.New("pending ZPAY orders must be reconciled before changing credentials")
		}
	}
	return nil
}
