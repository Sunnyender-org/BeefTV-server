package system_setting

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

func TestLegalSettingsUserAgreementForBrand(t *testing.T) {
	var nilSettings *LegalSettings
	if got := nilSettings.UserAgreementForBrand("beeftv"); got != "" {
		t.Fatalf("expected empty string for nil settings, got %q", got)
	}

	s := &LegalSettings{
		UserAgreement:       "default-terms",
		BeefTVUserAgreement: "",
	}
	if got := s.UserAgreementForBrand("beeftv"); got != "default-terms" {
		t.Fatalf("expected fallback to default terms when BeefTV agreement empty, got %q", got)
	}

	s.BeefTVUserAgreement = "   \n\t  "
	if got := s.UserAgreementForBrand("beeftv"); got != "default-terms" {
		t.Fatalf("expected fallback to default terms when BeefTV agreement is whitespace, got %q", got)
	}

	s.BeefTVUserAgreement = "beeftv-terms"
	if got := s.UserAgreementForBrand("beeftv"); got != "beeftv-terms" {
		t.Fatalf("expected dedicated BeefTV terms on beeftv brand, got %q", got)
	}
	for _, brand := range []string{"", "beefapi", "enterprise", "global"} {
		if got := s.UserAgreementForBrand(brand); got != "default-terms" {
			t.Fatalf("expected default terms for brand %q, got %q", brand, got)
		}
	}
}

func TestLegalSettingsConfigKeyMapping(t *testing.T) {
	common.OptionMapRWMutex.Lock()
	previous := *GetLegalSettings()
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		*GetLegalSettings() = previous
		common.OptionMapRWMutex.Unlock()
	})

	common.OptionMapRWMutex.Lock()
	err := config.GlobalConfig.LoadFromDB(map[string]string{
		"legal.user_agreement":        "shared-agreement",
		"legal.beeftv_user_agreement": "beeftv-agreement",
	})
	gotBeefTV := GetLegalSettings().UserAgreementForBrand("beeftv")
	gotDefault := GetLegalSettings().UserAgreementForBrand("")
	common.OptionMapRWMutex.Unlock()
	if err != nil {
		t.Fatalf("LoadFromDB: %v", err)
	}
	if gotBeefTV != "beeftv-agreement" {
		t.Fatalf("expected beeftv-agreement, got %q", gotBeefTV)
	}
	if gotDefault != "shared-agreement" {
		t.Fatalf("expected shared-agreement, got %q", gotDefault)
	}
}
