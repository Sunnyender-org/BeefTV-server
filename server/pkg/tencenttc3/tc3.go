package tencenttc3

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// ContentTypeJSON is the exact canonical Content-Type signed by Sign.
	ContentTypeJSON = "application/json; charset=utf-8"
	signedHeaders   = "content-type;host;x-tc-action"
)

// ValidateOrigin ensures endpoint is a signing-safe Tencent Cloud API origin
// (HTTPS, or loopback HTTP for local tests) with no userinfo, non-root path,
// query string, or fragment, matching CanonicalURI="/" and empty query in Sign.
func ValidateOrigin(endpoint string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || parsed.Host == "" {
		return nil, errors.New("invalid tc3 endpoint")
	}
	if parsed.User != nil {
		return nil, errors.New("tc3 endpoint must not include userinfo")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("tc3 endpoint must not include query or fragment")
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return nil, errors.New("tc3 endpoint must use root path")
	}
	scheme := strings.ToLower(parsed.Scheme)
	switch scheme {
	case "https":
		return parsed, nil
	case "http":
		host := strings.ToLower(parsed.Hostname())
		if host == "localhost" {
			return parsed, nil
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return parsed, nil
		}
		return nil, errors.New("non-loopback http tc3 endpoint is not allowed")
	default:
		return nil, errors.New("unsupported tc3 endpoint scheme")
	}
}

// Sign computes the Tencent Cloud API v3 (TC3-HMAC-SHA256) Authorization header
// and Unix timestamp string for a POST / JSON request.
func Sign(secretID, secretKey, service, action, host string, payload []byte, now time.Time) (string, string) {
	utc := now.UTC()
	ts := strconv.FormatInt(utc.Unix(), 10)
	date := utc.Format("2006-01-02")
	actionLower := strings.ToLower(strings.TrimSpace(action))

	payloadSum := sha256.Sum256(payload)
	canonicalHeaders := fmt.Sprintf("content-type:%s\nhost:%s\nx-tc-action:%s\n",
		ContentTypeJSON, strings.ToLower(strings.TrimSpace(host)), actionLower)
	canonicalReq := fmt.Sprintf("POST\n/\n\n%s\n%s\n%s",
		canonicalHeaders, signedHeaders, hex.EncodeToString(payloadSum[:]))
	canonicalSum := sha256.Sum256([]byte(canonicalReq))

	scope := fmt.Sprintf("%s/%s/tc3_request", date, service)
	stringToSign := fmt.Sprintf("TC3-HMAC-SHA256\n%s\n%s\n%s",
		ts, scope, hex.EncodeToString(canonicalSum[:]))

	kDate := hmacSHA256([]byte("TC3"+secretKey), date)
	kService := hmacSHA256(kDate, service)
	kSigning := hmacSHA256(kService, "tc3_request")
	signature := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))

	auth := fmt.Sprintf("TC3-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		secretID, scope, signedHeaders, signature)
	return auth, ts
}

func hmacSHA256(key []byte, msg string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(msg))
	return mac.Sum(nil)
}
