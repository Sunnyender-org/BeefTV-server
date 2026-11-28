package system_setting

import (
	"strings"

	"github.com/QuantumNous/new-api/setting/config"
)

type GoogleSettings struct {
	Enabled            bool   `json:"enabled"`
	ClientId           string `json:"client_id"`
	ClientSecret       string `json:"client_secret"`
	BeefTVClientId     string `json:"beeftv_client_id"`
	BeefTVClientSecret string `json:"beeftv_client_secret"`
}

func (s *GoogleSettings) HasDedicatedBeefTVCredentials() bool {
	if s == nil {
		return false
	}
	return strings.TrimSpace(s.BeefTVClientId) != "" && strings.TrimSpace(s.BeefTVClientSecret) != ""
}

// CredentialsForBrand returns the Google OAuth client ID and secret for the
// resolved site brand. BeefTV uses its dedicated Google Cloud project
// credentials once both client ID and secret are configured, and falls back to
// the default credentials beforehand so deployment and secret rollout stay zero-downtime.
func (s *GoogleSettings) CredentialsForBrand(brand string) (clientID, clientSecret string) {
	if s == nil {
		return "", ""
	}
	if brand == "beeftv" && s.HasDedicatedBeefTVCredentials() {
		return strings.TrimSpace(s.BeefTVClientId), strings.TrimSpace(s.BeefTVClientSecret)
	}
	return strings.TrimSpace(s.ClientId), strings.TrimSpace(s.ClientSecret)
}

var defaultGoogleSettings = GoogleSettings{}

func init() {
	config.GlobalConfig.Register("google", &defaultGoogleSettings)
}

func GetGoogleSettings() *GoogleSettings {
	return &defaultGoogleSettings
}
