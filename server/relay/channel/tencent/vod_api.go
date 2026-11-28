package tencent

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ParseVODCredential deliberately excludes legacy Hunyuan and TokenHub keys.
func ParseVODCredential(key string) (appID int64, secretID, secretKey string, err error) {
	parts := strings.Split(key, "|")
	if len(parts) != 4 || parts[0] != "vod" || strings.TrimSpace(parts[2]) == "" || strings.TrimSpace(parts[3]) == "" {
		return 0, "", "", errors.New("VOD key must use vod|SubAppId|SecretId|SecretKey")
	}
	appID, err = strconv.ParseInt(parts[1], 10, 64)
	if err != nil || appID <= 0 {
		return 0, "", "", errors.New("VOD SubAppId must be a positive integer")
	}
	return appID, parts[2], parts[3], nil
}

// SignVODRequest signs the final bytes, after all body overrides.
func SignVODRequest(req *http.Request, key, action string, body []byte, timestamp int64) error {
	_, secretID, secretKey, err := ParseVODCredential(key)
	if err != nil {
		return err
	}
	endpoint, err := url.Parse(req.URL.String())
	if err != nil || endpoint.Host == "" || endpoint.User != nil || (endpoint.Path != "" && endpoint.Path != "/") || endpoint.RawQuery != "" || endpoint.Fragment != "" || (endpoint.Scheme != "https" && endpoint.Scheme != "http") {
		return errors.New("VOD endpoint must be an HTTP origin URL")
	}
	req.Header.Set("Authorization", vodAuthorization(secretID, secretKey, endpoint.Host, action, body, timestamp))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-TC-Action", action)
	req.Header.Set("X-TC-Version", "2018-07-17")
	req.Header.Set("X-TC-Timestamp", strconv.FormatInt(timestamp, 10))
	return nil
}

func vodAuthorization(secretID, secretKey, host, action string, body []byte, timestamp int64) string {
	date := time.Unix(timestamp, 0).UTC().Format("2006-01-02")
	scope := date + "/vod/tc3_request"
	signed := "content-type;host;x-tc-action"
	headers := "content-type:application/json\nhost:" + host + "\nx-tc-action:" + strings.ToLower(action) + "\n"
	canonical := "POST\n/\n\n" + headers + "\n" + signed + "\n" + sha256hex(string(body))
	toSign := "TC3-HMAC-SHA256\n" + strconv.FormatInt(timestamp, 10) + "\n" + scope + "\n" + sha256hex(canonical)
	derived := hmacSha256("tc3_request", hmacSha256("vod", hmacSha256(date, "TC3"+secretKey)))
	signature := fmt.Sprintf("%x", []byte(hmacSha256(toSign, derived)))
	return "TC3-HMAC-SHA256 Credential=" + secretID + "/" + scope + ", SignedHeaders=" + signed + ", Signature=" + signature
}
