package common

import (
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"net/url"
	"strings"
)

// Legacy portrait IDs keep their family identity while allowing the explicitly
// approved official fallback. Unknown endpoints and cross-family mappings fail closed.
func WhatsTokenPortraitMappingAllowed(publicModel, baseURL, upstream string) bool {
	base := ratio_setting.SeedancePortraitBase(publicModel)
	if base == "" {
		return true
	}
	if !IsWhatsTokenBaseURL(baseURL) {
		if IsBytePlusArkBaseURL(baseURL) {
			return BytePlusSeedanceFamily(upstream) == base
		}
		u, err := url.Parse(baseURL)
		if err != nil || !strings.EqualFold(u.Hostname(), "ark.cn-beijing.volces.com") {
			return false
		}
		return base == "seedance-2.0" && upstream == "doubao-seedance-2-0-260128" ||
			base == "seedance-2.5" && upstream == "doubao-seedance-2-5-260628"
	}
	switch base {
	case "seedance-2.0":
		switch upstream {
		case "seedance-2.0-self-developed", "seedance-2.0-self-developed-NSFW", "seedance-2.0-aicc", "seedance-2.0", "seedance-2-0-pro-NSFW", "seedance-2.0-proxy":
			return true
		}
	case "seedance-2.5":
		return upstream == "seedance-2.5" || upstream == "seedance-2-5-NSFW" || upstream == "seedance-2.5-official-relay"
	}
	return false
}
