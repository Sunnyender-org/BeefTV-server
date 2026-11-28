package controller

import (
	"net/url"
	"strings"
)

// analyticsSafePath keeps a recorded path free of query strings and fragments.
// Public pages are reached with campaign parameters, click IDs and OAuth
// callback values in the query string. None of those belong in an analytics
// path, and a page that mirrors the request URI would store them verbatim.
func analyticsSafePath(rawPath string) string {
	path := strings.TrimSpace(rawPath)
	if path == "" {
		return ""
	}
	if index := strings.IndexAny(path, "?#"); index >= 0 {
		path = path[:index]
	}
	return path
}

// analyticsSafeReferrer keeps the scheme, host and path of a referrer and drops
// its query string and fragment, for the same reason as analyticsSafePath.
// A referrer that cannot be parsed into an absolute URL is not recorded.
func analyticsSafeReferrer(rawReferrer string) string {
	referrer := strings.TrimSpace(rawReferrer)
	if referrer == "" {
		return ""
	}
	parsed, err := url.Parse(referrer)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	return parsed.Scheme + "://" + parsed.Host + parsed.EscapedPath()
}

// publicAnalyticsInternalHost reports whether a referrer host belongs to
// BeefAPI itself. Navigating between our own pages must not be recorded as a
// new external acquisition source.
func publicAnalyticsInternalHost(host string) bool {
	normalized := strings.ToLower(strings.TrimSpace(host))
	normalized = strings.TrimSuffix(normalized, ".")
	if normalized == "" {
		return false
	}
	switch normalized {
	case "beefapi.com", "localhost", "127.0.0.1", "::1":
		return true
	}
	for _, suffix := range []string{".beefapi.com", ".localhost"} {
		if strings.HasSuffix(normalized, suffix) {
			return true
		}
	}
	return false
}
