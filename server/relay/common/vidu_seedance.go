package common

import (
	"strings"

	"github.com/QuantumNous/new-api/constant"
)

func IsViduSeedanceBaseURL(baseURL string) bool {
	return strings.TrimSuffix(baseURL, "/") == constant.ChannelBaseURLs[constant.ChannelTypeVidu]+"/ent"
}

func ViduSeedanceFamily(upstream string) string {
	switch upstream {
	case "viduq3.1-drama-fast":
		return "seedance-2.5-flash"
	case "viduq3.1-drama-std":
		return "seedance-2.5"
	case "viduq3-drama-std":
		return "seedance-2.0"
	case "viduq3-drama-fast":
		return "seedance-2.0-fast"
	case "viduq3-drama-mini":
		return "seedance-2.0-mini"
	}
	return ""
}
