package operation_setting

import "testing"

func TestPaymentRolloutAllowsOnlyCanaryUsers(t *testing.T) {
	original := paymentRolloutSetting
	t.Cleanup(func() {
		paymentRolloutSetting = original
		RefreshPaymentRolloutSettingSnapshot()
	})

	paymentRolloutSetting = PaymentRolloutSetting{
		Mode:             PaymentRolloutModeCanary,
		AllowlistUserIDs: []int{1, 18},
	}
	RefreshPaymentRolloutSettingSnapshot()

	if !IsPaymentRolloutAllowed(1) || !IsPaymentRolloutAllowed(18) {
		t.Fatal("expected Sunny and Lucas to be allowed")
	}
	if IsPaymentRolloutAllowed(2) || IsPaymentRolloutAllowed(0) {
		t.Fatal("expected non-canary and anonymous users to be denied")
	}
}

func TestPaymentRolloutModes(t *testing.T) {
	original := paymentRolloutSetting
	t.Cleanup(func() {
		paymentRolloutSetting = original
		RefreshPaymentRolloutSettingSnapshot()
	})

	paymentRolloutSetting = PaymentRolloutSetting{Mode: PaymentRolloutModeOff, AllowlistUserIDs: []int{1}}
	RefreshPaymentRolloutSettingSnapshot()
	if IsPaymentRolloutAllowed(1) {
		t.Fatal("off mode must deny allowlisted users")
	}

	paymentRolloutSetting = PaymentRolloutSetting{Mode: PaymentRolloutModeOn}
	RefreshPaymentRolloutSettingSnapshot()
	if !IsPaymentRolloutAllowed(999) {
		t.Fatal("on mode must allow authenticated users")
	}
}
