package model

import "testing"

func TestValidateOptionValueBeefTVSMTPAccountPool(t *testing.T) {
	if err := validateOptionValue("BeefTVSMTPAccountPool", `[{"server":"smtp.feishu.cn","port":465,"account":"notifications@beeftv.app","token":"fixture"}]`); err != nil {
		t.Fatal(err)
	}
	if err := validateOptionValue("BeefTVSMTPAccountPool", `[{"server":"smtp.feishu.cn","port":465,"account":"sender@beefapi.com","token":"fixture"}]`); err == nil {
		t.Fatal("other brand sender must be rejected")
	}
}

func TestValidateOptionValueSubscriptionNewUserDiscountSetting(t *testing.T) {
	validCases := map[string]string{
		"subscription_new_user_discount_setting.enabled":     "true",
		"subscription_new_user_discount_setting.discount":    "0.9",
		"subscription_new_user_discount_setting.window_days": "7",
	}
	for key, value := range validCases {
		if err := validateOptionValue(key, value); err != nil {
			t.Fatalf("expected %s=%s to be valid, got %v", key, value, err)
		}
	}

	invalidCases := map[string]string{
		"subscription_new_user_discount_setting.enabled":     "maybe",
		"subscription_new_user_discount_setting.discount":    "1.1",
		"subscription_new_user_discount_setting.window_days": "0",
	}
	for key, value := range invalidCases {
		if err := validateOptionValue(key, value); err == nil {
			t.Fatalf("expected %s=%s to be invalid", key, value)
		}
	}
}
