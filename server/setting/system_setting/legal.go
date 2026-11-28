package system_setting

import (
	"strings"

	"github.com/QuantumNous/new-api/setting/config"
)

type LegalSettings struct {
	UserAgreement       string `json:"user_agreement"`
	BeefTVUserAgreement string `json:"beeftv_user_agreement"`
	PrivacyPolicy       string `json:"privacy_policy"`
}

// UserAgreementForBrand returns the brand-specific user agreement when
// configured for BeefTV, falling back to the shared UserAgreement so rollout
// remains zero-downtime and other brands never inherit BeefTV-only terms.
func (s *LegalSettings) UserAgreementForBrand(brand string) string {
	if s == nil {
		return ""
	}
	if brand == "beeftv" && strings.TrimSpace(s.BeefTVUserAgreement) != "" {
		return s.BeefTVUserAgreement
	}
	return s.UserAgreement
}

var defaultLegalSettings = LegalSettings{
	UserAgreement:       "",
	BeefTVUserAgreement: "",
	PrivacyPolicy:       "",
}

func init() {
	config.GlobalConfig.Register("legal", &defaultLegalSettings)
}

func GetLegalSettings() *LegalSettings {
	return &defaultLegalSettings
}
