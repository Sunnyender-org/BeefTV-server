package middleware

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

func tokenBoxVideoRouteAllowed(method, path string) bool {
	if method == http.MethodPost {
		return path == "/v1/videos" || path == "/v1/video/generations" || path == "/v1/videos/generations" ||
			path == "/v1/video-references/uploads" || path == "/v1/video-references/uploads/complete" ||
			path == "/v1/video-references/uploads/resume" || path == "/v1/video-references/uploads/abort"
	}
	if method == http.MethodGet {
		return path == "/v1/videos" || strings.HasPrefix(path, "/v1/videos/") || strings.HasPrefix(path, "/v1/video/generations/")
	}
	if method == http.MethodDelete {
		return strings.HasPrefix(path, "/v1/videos/") && !strings.HasSuffix(path, "/content") && !strings.HasSuffix(path, "/remix")
	}
	return false
}

// tokenBoxVideoOnlyViolation returns a client message when a request that is
// billed by TokenBox per-second pricing targets an endpoint that pricing does
// not cover. The dedicated group is video-only for every model; other groups
// (WorkBuddy) are only constrained for models sourced from TokenBox.
func tokenBoxVideoOnlyViolation(usingGroup, modelName, method, path string) (string, bool) {
	videoOnly := modelName == ratio_setting.WhatsTokenSeedanceMiniModel || ratio_setting.IsTokenBoxVideoRoute(usingGroup, modelName)
	if !videoOnly || tokenBoxVideoRouteAllowed(method, path) {
		return "", false
	}
	if usingGroup == ratio_setting.TokenBoxVideoGroup {
		return "This group supports video generation only", true
	}
	return "This model supports video generation only", true
}
