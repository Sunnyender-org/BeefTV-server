package common

import (
	"net/url"
	"strings"
)

// The generation host identifies protocol behavior, not a media-download allowlist.
func IsBytePlusArkBaseURL(baseURL string) bool {
	u, err := url.Parse(baseURL)
	return err == nil && strings.EqualFold(u.Hostname(), "ark.ap-southeast.bytepluses.com")
}

// Keep exact dated IDs: unknown revisions must be verified before cost routing.
func BytePlusSeedanceFamily(model string) string {
	switch model {
	case "dreamina-seedance-2-0-260128":
		return "seedance-2.0"
	case "dreamina-seedance-2-0-fast-260128":
		return "seedance-2.0-fast"
	case "dreamina-seedance-2-0-mini-260615":
		return "seedance-2.0-mini"
	case "dreamina-seedance-2-5-260628":
		return "seedance-2.5"
	}
	return ""
}
