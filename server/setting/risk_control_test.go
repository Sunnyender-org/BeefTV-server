package setting

import "testing"

func TestNormalizeRiskControlModeDefaultsUnknownToOff(t *testing.T) {
	tests := []string{"", " ", "unknown"}
	for _, input := range tests {
		if got := NormalizeRiskControlMode(input); got != RiskControlModeOff {
			t.Fatalf("NormalizeRiskControlMode(%q) = %q, want %q", input, got, RiskControlModeOff)
		}
	}
}

func TestEffectiveOpenAISafetyIdentifierModeDoesNotInheritGlobalMode(t *testing.T) {
	oldEnabled := RiskControlEnabled
	oldMode := RiskControlMode
	oldSafetyMode := RiskControlOpenAISafetyIdentifierMode
	t.Cleanup(func() {
		RiskControlEnabled = oldEnabled
		RiskControlMode = oldMode
		RiskControlOpenAISafetyIdentifierMode = oldSafetyMode
	})

	RiskControlEnabled = true
	RiskControlMode = RiskControlModeShadow
	for _, safetyMode := range []string{"", "invalid"} {
		RiskControlOpenAISafetyIdentifierMode = safetyMode
		if got := EffectiveOpenAISafetyIdentifierMode(); got != RiskControlModeOff {
			t.Fatalf("EffectiveOpenAISafetyIdentifierMode() with safety mode %q = %q, want %q", safetyMode, got, RiskControlModeOff)
		}
	}
}

func TestRiskControlUserWhitelistParsesFlexibleUserIds(t *testing.T) {
	users, err := ParseRiskControlUserWhitelist("#1102, 1139\n1383，1315")
	if err != nil {
		t.Fatalf("ParseRiskControlUserWhitelist returned error: %v", err)
	}
	for _, userID := range []int{1102, 1139, 1383, 1315} {
		if _, ok := users[userID]; !ok {
			t.Fatalf("expected user %d in whitelist", userID)
		}
	}
}

func TestRiskControlUserWhitelistRejectsInvalidUserId(t *testing.T) {
	if _, err := ParseRiskControlUserWhitelist("1102, boss"); err == nil {
		t.Fatal("expected invalid user id error")
	}
}

func TestSetRiskControlUserWhitelistValueAddsAndRemovesUser(t *testing.T) {
	value, changed, err := SetRiskControlUserWhitelistValue("#1139, 1102", 1383, true)
	if err != nil {
		t.Fatalf("SetRiskControlUserWhitelistValue add returned error: %v", err)
	}
	if !changed {
		t.Fatal("expected add to report changed")
	}
	if value != "1102,1139,1383" {
		t.Fatalf("value = %q, want sorted whitelist", value)
	}

	value, changed, err = SetRiskControlUserWhitelistValue(value, 1139, false)
	if err != nil {
		t.Fatalf("SetRiskControlUserWhitelistValue remove returned error: %v", err)
	}
	if !changed {
		t.Fatal("expected remove to report changed")
	}
	if value != "1102,1383" {
		t.Fatalf("value = %q, want removed user", value)
	}

	value, changed, err = SetRiskControlUserWhitelistValue(value, 1139, false)
	if err != nil {
		t.Fatalf("SetRiskControlUserWhitelistValue no-op returned error: %v", err)
	}
	if changed {
		t.Fatal("expected no-op remove to report unchanged")
	}
	if value != "1102,1383" {
		t.Fatalf("value = %q, want unchanged value", value)
	}
}

func TestIsRiskControlWhitelistedUser(t *testing.T) {
	oldWhitelist := RiskControlUserWhitelist
	t.Cleanup(func() {
		RiskControlUserWhitelist = oldWhitelist
	})

	RiskControlUserWhitelist = "1102, #1139"
	if !IsRiskControlWhitelistedUser(1102) {
		t.Fatal("expected user 1102 to be whitelisted")
	}
	if IsRiskControlWhitelistedUser(1315) {
		t.Fatal("expected user 1315 not to be whitelisted")
	}
}
