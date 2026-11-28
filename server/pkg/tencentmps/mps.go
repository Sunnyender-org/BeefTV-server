package tencentmps

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultEndpoint         = "https://mps.tencentcloudapi.com"
	HunyuanDefaultEndpoint  = "https://hunyuan.tencentcloudapi.com"
	APIVersion              = "2019-06-12"
	StagingPrefix           = "mps-transient/v1/"
	MaxStagingSubtitleBytes = 512 << 10
)

// ResolveEndpoint normalizes a channel BaseURL for Tencent Cloud MPS, treating an
// empty value or ChannelTypeTencent's default Hunyuan endpoint as unset.
func ResolveEndpoint(raw string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" || strings.EqualFold(trimmed, HunyuanDefaultEndpoint) {
		return DefaultEndpoint
	}
	return trimmed
}

// StagingObjectHex derives a deterministic 32-char lowercase hex token from a
// public task ID so MPS output paths never embed raw task IDs or user input.
func StagingObjectHex(publicTaskID string) string {
	sum := sha256.Sum256([]byte("beefapi-mps-staging-v1:" + strings.TrimSpace(publicTaskID)))
	return hex.EncodeToString(sum[:16])
}

// StagingInputObjectKey derives the transient COS input key with an explicit
// container suffix (.mp4 or .mov) so MPS SmartErase .{format} substitution
// never fails on extensionless or query-signed source URLs.
func StagingInputObjectKey(publicTaskID, ext string) string {
	normalized := "mp4"
	if strings.EqualFold(strings.TrimPrefix(strings.TrimSpace(ext), "."), "mov") {
		normalized = "mov"
	}
	return StagingPrefix + StagingObjectHex(publicTaskID) + "-in." + normalized
}

// ParseCredential accepts:
//   - mps|Region|Bucket|SecretId|SecretKey
//   - mps|SecretId|SecretKey
//   - vod|SubAppId|SecretId|SecretKey
func ParseCredential(key string) (secretID, secretKey string, err error) {
	parts := strings.Split(strings.TrimSpace(key), "|")
	switch {
	case len(parts) == 5 && parts[0] == "mps":
		secretID, secretKey = strings.TrimSpace(parts[3]), strings.TrimSpace(parts[4])
	case len(parts) == 3 && parts[0] == "mps":
		secretID, secretKey = strings.TrimSpace(parts[1]), strings.TrimSpace(parts[2])
	case len(parts) == 4 && parts[0] == "vod":
		appID, parseErr := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
		if parseErr != nil || appID <= 0 {
			return "", "", errors.New("VOD SubAppId must be a positive integer")
		}
		secretID, secretKey = strings.TrimSpace(parts[2]), strings.TrimSpace(parts[3])
	default:
		return "", "", errors.New("MPS key must use mps|Region|Bucket|SecretId|SecretKey, mps|SecretId|SecretKey, or vod|SubAppId|SecretId|SecretKey")
	}
	if secretID == "" || secretKey == "" {
		return "", "", errors.New("MPS SecretId and SecretKey must not be empty")
	}
	return secretID, secretKey, nil
}

// ParseStorage resolves the transient COS staging region & bucket for MPS.
func ParseStorage(key string) (region, bucket, secretID, secretKey string, err error) {
	secretID, secretKey, err = ParseCredential(key)
	if err != nil {
		return "", "", "", "", err
	}
	parts := strings.Split(strings.TrimSpace(key), "|")
	if len(parts) == 5 && parts[0] == "mps" {
		region = strings.TrimSpace(parts[1])
		bucket = strings.TrimSpace(parts[2])
	} else {
		region = strings.TrimSpace(os.Getenv("MPS_COS_REGION"))
		bucket = strings.TrimSpace(os.Getenv("MPS_COS_BUCKET"))
	}
	if !ValidDNSLabel(region) || !ValidDNSLabel(bucket) {
		return "", "", "", "", errors.New("MPS COS staging region and bucket are required")
	}
	return region, bucket, secretID, secretKey, nil
}

func ValidDNSLabel(v string) bool {
	if len(v) < 3 || len(v) > 63 {
		return false
	}
	for i := 0; i < len(v); i++ {
		ch := v[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || (ch == '-' && i > 0 && i < len(v)-1) {
			continue
		}
		return false
	}
	return true
}

// SignRequest signs a Tencent Cloud MPS v2019-06-12 JSON POST request using TC3-HMAC-SHA256.
func SignRequest(req *http.Request, key, action, region string, body []byte, timestamp int64) error {
	secretID, secretKey, err := ParseCredential(key)
	if err != nil {
		return err
	}
	endpoint, err := url.Parse(req.URL.String())
	isLoopbackHTTP := endpoint != nil && endpoint.Scheme == "http" && (endpoint.Hostname() == "127.0.0.1" || endpoint.Hostname() == "localhost" || endpoint.Hostname() == "::1")
	if err != nil || endpoint.Host == "" || endpoint.User != nil || (endpoint.Path != "" && endpoint.Path != "/") || endpoint.RawQuery != "" || endpoint.Fragment != "" || (endpoint.Scheme != "https" && !isLoopbackHTTP) {
		return errors.New("MPS endpoint must be an HTTPS origin URL")
	}
	req.Header.Set("Authorization", buildTC3Authorization(secretID, secretKey, endpoint.Host, action, body, timestamp))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-TC-Action", action)
	req.Header.Set("X-TC-Version", APIVersion)
	req.Header.Set("X-TC-Timestamp", strconv.FormatInt(timestamp, 10))
	if trimmedRegion := strings.TrimSpace(region); trimmedRegion != "" {
		req.Header.Set("X-TC-Region", trimmedRegion)
	}
	return nil
}

func buildTC3Authorization(secretID, secretKey, host, action string, body []byte, timestamp int64) string {
	date := time.Unix(timestamp, 0).UTC().Format("2006-01-02")
	scope := date + "/mps/tc3_request"
	signed := "content-type;host;x-tc-action"
	headers := "content-type:application/json\nhost:" + host + "\nx-tc-action:" + strings.ToLower(action) + "\n"
	canonical := "POST\n/\n\n" + headers + "\n" + signed + "\n" + sha256Hex(body)
	toSign := "TC3-HMAC-SHA256\n" + strconv.FormatInt(timestamp, 10) + "\n" + scope + "\n" + sha256Hex([]byte(canonical))
	kDate := hmacSHA256([]byte("TC3"+secretKey), []byte(date))
	kService := hmacSHA256(kDate, []byte("mps"))
	derived := hmacSHA256(kService, []byte("tc3_request"))
	signature := hex.EncodeToString(hmacSHA256(derived, []byte(toSign)))
	return "TC3-HMAC-SHA256 Credential=" + secretID + "/" + scope + ", SignedHeaders=" + signed + ", Signature=" + signature
}

// ValidStagingOutputPath ensures an MPS Output.Path belongs to the expected task's
// transient staging prefix and ends with an allowed video extension.
func ValidStagingOutputPath(rawPath, publicTaskID string) (string, bool) {
	clean := strings.TrimPrefix(strings.TrimSpace(rawPath), "/")
	if clean == "" || strings.Contains(clean, "..") || strings.TrimSpace(publicTaskID) == "" {
		return "", false
	}
	expectedPrefix := StagingPrefix + StagingObjectHex(publicTaskID) + "."
	if !strings.HasPrefix(clean, expectedPrefix) {
		return "", false
	}
	ext := strings.ToLower(strings.TrimPrefix(clean, expectedPrefix))
	switch ext {
	case "mp4", "mov":
		return clean, true
	default:
		return "", false
	}
}

// ValidStagingSubtitlePath ensures an MPS SmartErase subtitle path (OriginSubtitlePath /
// TranslateSubtitlePath) resides strictly inside the transient staging prefix and ends
// with .srt or .vtt.
func ValidStagingSubtitlePath(rawPath string) (clean string, format string, ok bool) {
	clean = strings.TrimPrefix(strings.TrimSpace(rawPath), "/")
	if clean == "" || strings.Contains(clean, "..") || strings.ContainsAny(clean, "\\\x00\r\n") || !strings.HasPrefix(clean, StagingPrefix) {
		return "", "", false
	}
	rel := strings.TrimPrefix(clean, StagingPrefix)
	if len(rel) < 5 {
		return "", "", false
	}
	lower := strings.ToLower(rel)
	switch {
	case strings.HasSuffix(lower, ".srt") && len(rel) > len(".srt"):
		return clean, "srt", true
	case strings.HasSuffix(lower, ".vtt") && len(rel) > len(".vtt"):
		return clean, "vtt", true
	default:
		return "", "", false
	}
}

// ReadCOSStagingSubtitle fetches a bounded .srt/.vtt subtitle file from COS staging.
func ReadCOSStagingSubtitle(ctx context.Context, client *http.Client, region, bucket, objectKey, secretID, secretKey string, now time.Time) (string, string, error) {
	cleanKey, format, ok := ValidStagingSubtitlePath(objectKey)
	if !ok {
		return "", "", errors.New("invalid MPS staging subtitle path")
	}
	resp, err := GetCOSStagingObject(ctx, client, region, bucket, cleanKey, secretID, secretKey, "", now)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, MaxStagingSubtitleBytes+1))
	if readErr != nil {
		return "", "", readErr
	}
	if len(data) > MaxStagingSubtitleBytes {
		return "", "", errors.New("MPS subtitle file exceeds maximum size")
	}
	return string(data), format, nil
}

// PresignCOSGetURL builds an AWS SigV4 presigned GET URL against Tencent COS's S3 endpoint.
func PresignCOSGetURL(region, bucket, objectKey, secretID, secretKey string, now time.Time, ttl time.Duration) (string, error) {
	if !ValidDNSLabel(region) || !ValidDNSLabel(bucket) || strings.TrimSpace(secretID) == "" || strings.TrimSpace(secretKey) == "" {
		return "", errors.New("invalid MPS COS configuration")
	}
	cleanKey := strings.TrimPrefix(strings.TrimSpace(objectKey), "/")
	if cleanKey == "" || strings.Contains(cleanKey, "..") || !strings.HasPrefix(cleanKey, StagingPrefix) {
		return "", errors.New("invalid MPS COS staging object key")
	}
	sec := int(ttl.Seconds())
	if sec < 1 {
		sec = 60
	}
	if sec > 3600 {
		sec = 3600
	}
	utc := now.UTC()
	amzDate := utc.Format("20060102T150405Z")
	dateStamp := utc.Format("20060102")
	host := bucket + ".cos." + region + ".myqcloud.com"
	credScope := dateStamp + "/" + region + "/s3/aws4_request"

	escapedPath := "/" + escapeS3Key(cleanKey)
	params := map[string]string{
		"X-Amz-Algorithm":     "AWS4-HMAC-SHA256",
		"X-Amz-Credential":    secretID + "/" + credScope,
		"X-Amz-Date":          amzDate,
		"X-Amz-Expires":       strconv.Itoa(sec),
		"X-Amz-SignedHeaders": "host",
	}
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	qParts := make([]string, 0, len(keys))
	for _, k := range keys {
		qParts = append(qParts, s3Escape(k)+"="+s3Escape(params[k]))
	}
	canonicalQuery := strings.Join(qParts, "&")
	canonicalReq := "GET\n" + escapedPath + "\n" + canonicalQuery + "\nhost:" + host + "\n\nhost\nUNSIGNED-PAYLOAD"
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + credScope + "\n" + sha256Hex([]byte(canonicalReq))
	signingKey := s3DerivedKey(secretKey, dateStamp, region)
	sig := hex.EncodeToString(hmacSHA256(signingKey, []byte(stringToSign)))
	return "https://" + host + escapedPath + "?" + canonicalQuery + "&X-Amz-Signature=" + sig, nil
}

// PresignCOSPutStagingURL builds a short-lived AWS SigV4 presigned PUT URL against
// Tencent COS's S3 endpoint restricted to an mps-transient/v1/*-in.(mp4|mov) key with
// x-cos-forbid-overwrite=true signed into the request capability.
func PresignCOSPutStagingURL(region, bucket, objectKey, secretID, secretKey string, now time.Time, ttl time.Duration) (string, error) {
	if !ValidDNSLabel(region) || !ValidDNSLabel(bucket) || strings.TrimSpace(secretID) == "" || strings.TrimSpace(secretKey) == "" {
		return "", errors.New("invalid MPS COS configuration")
	}
	cleanKey := strings.TrimPrefix(strings.TrimSpace(objectKey), "/")
	if cleanKey == "" || strings.Contains(cleanKey, "..") || !strings.HasPrefix(cleanKey, StagingPrefix) ||
		(!strings.HasSuffix(cleanKey, "-in.mp4") && !strings.HasSuffix(cleanKey, "-in.mov")) {
		return "", errors.New("invalid MPS COS staging input key")
	}
	sec := int(ttl.Seconds())
	if sec < 300 {
		sec = 300
	}
	if sec > 1200 {
		sec = 1200
	}
	utc := now.UTC()
	amzDate := utc.Format("20060102T150405Z")
	dateStamp := utc.Format("20060102")
	host := bucket + ".cos." + region + ".myqcloud.com"
	credScope := dateStamp + "/" + region + "/s3/aws4_request"
	const signedHeaders = "host;x-cos-forbid-overwrite"

	escapedPath := "/" + escapeS3Key(cleanKey)
	params := map[string]string{
		"X-Amz-Algorithm":     "AWS4-HMAC-SHA256",
		"X-Amz-Credential":    secretID + "/" + credScope,
		"X-Amz-Date":          amzDate,
		"X-Amz-Expires":       strconv.Itoa(sec),
		"X-Amz-SignedHeaders": signedHeaders,
	}
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	qParts := make([]string, 0, len(keys))
	for _, k := range keys {
		qParts = append(qParts, s3Escape(k)+"="+s3Escape(params[k]))
	}
	canonicalQuery := strings.Join(qParts, "&")
	canonicalHeaders := "host:" + host + "\nx-cos-forbid-overwrite:true\n"
	canonicalReq := "PUT\n" + escapedPath + "\n" + canonicalQuery + "\n" + canonicalHeaders + "\n" + signedHeaders + "\nUNSIGNED-PAYLOAD"
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + credScope + "\n" + sha256Hex([]byte(canonicalReq))
	signingKey := s3DerivedKey(secretKey, dateStamp, region)
	sig := hex.EncodeToString(hmacSHA256(signingKey, []byte(stringToSign)))
	return "https://" + host + escapedPath + "?" + canonicalQuery + "&X-Amz-Signature=" + sig, nil
}

// SignCOSS3Request signs a HEAD or DELETE request against Tencent COS's S3 endpoint.
func SignCOSS3Request(req *http.Request, region, secretID, secretKey string, now time.Time) error {
	if req == nil || req.URL == nil || req.URL.Host == "" {
		return errors.New("invalid COS S3 request")
	}
	utc := now.UTC()
	amzDate := utc.Format("20060102T150405Z")
	dateStamp := utc.Format("20060102")
	payloadHash := sha256Hex(nil)
	req.Header.Set("Host", req.URL.Host)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)

	credScope := dateStamp + "/" + region + "/s3/aws4_request"
	canonicalHeaders := "host:" + req.URL.Host + "\nx-amz-content-sha256:" + payloadHash + "\nx-amz-date:" + amzDate + "\n"
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	escapedPath := req.URL.EscapedPath()
	if escapedPath == "" {
		escapedPath = "/"
	}
	canonicalReq := req.Method + "\n" + escapedPath + "\n\n" + canonicalHeaders + "\n" + signedHeaders + "\n" + payloadHash
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + credScope + "\n" + sha256Hex([]byte(canonicalReq))
	signingKey := s3DerivedKey(secretKey, dateStamp, region)
	sig := hex.EncodeToString(hmacSHA256(signingKey, []byte(stringToSign)))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+secretID+"/"+credScope+", SignedHeaders="+signedHeaders+", Signature="+sig)
	return nil
}

// SignCOSS3PutStreamRequest signs a bounded streaming PUT request over HTTPS
// against Tencent COS's S3 endpoint using UNSIGNED-PAYLOAD.
func SignCOSS3PutStreamRequest(req *http.Request, region, secretID, secretKey string, now time.Time) error {
	if req == nil || req.URL == nil || req.URL.Host == "" || req.URL.Scheme != "https" || req.ContentLength <= 0 {
		return errors.New("invalid COS S3 streaming PUT request")
	}
	utc := now.UTC()
	amzDate := utc.Format("20060102T150405Z")
	dateStamp := utc.Format("20060102")
	const payloadHash = "UNSIGNED-PAYLOAD"
	req.Header.Set("Host", req.URL.Host)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)

	credScope := dateStamp + "/" + region + "/s3/aws4_request"
	canonicalHeaders := "host:" + req.URL.Host + "\nx-amz-content-sha256:" + payloadHash + "\nx-amz-date:" + amzDate + "\n"
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	escapedPath := req.URL.EscapedPath()
	if escapedPath == "" {
		escapedPath = "/"
	}
	canonicalReq := req.Method + "\n" + escapedPath + "\n\n" + canonicalHeaders + "\n" + signedHeaders + "\n" + payloadHash
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + credScope + "\n" + sha256Hex([]byte(canonicalReq))
	signingKey := s3DerivedKey(secretKey, dateStamp, region)
	sig := hex.EncodeToString(hmacSHA256(signingKey, []byte(stringToSign)))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+secretID+"/"+credScope+", SignedHeaders="+signedHeaders+", Signature="+sig)
	return nil
}

// PutCOSStagingObject uploads a bounded video stream to the transient MPS COS prefix.
func PutCOSStagingObject(ctx context.Context, client *http.Client, region, bucket, objectKey, contentType string, body io.Reader, contentLength int64, secretID, secretKey string, now time.Time) error {
	cleanKey := strings.TrimPrefix(strings.TrimSpace(objectKey), "/")
	if !ValidDNSLabel(region) || !ValidDNSLabel(bucket) || !strings.HasPrefix(cleanKey, StagingPrefix) || strings.Contains(cleanKey, "..") || body == nil || contentLength <= 0 {
		return errors.New("invalid MPS staging upload")
	}
	target := "https://" + bucket + ".cos." + region + ".myqcloud.com/" + escapeS3Key(cleanKey)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, target, io.LimitReader(body, contentLength))
	if err != nil {
		return err
	}
	req.ContentLength = contentLength
	if strings.TrimSpace(contentType) == "" {
		contentType = "video/mp4"
	}
	req.Header.Set("Content-Type", contentType)
	if err := SignCOSS3PutStreamRequest(req, region, secretID, secretKey, now); err != nil {
		return err
	}
	hc := client
	if hc == nil {
		hc = &http.Client{Timeout: 3 * time.Minute}
	}
	copyClient := *hc
	copyClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := copyClient.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("MPS staging object PUT HTTP %d", resp.StatusCode)
	}
	return nil
}

// HeadCOSStagingObject checks that the COS staging object exists and returns its byte size.
func HeadCOSStagingObject(ctx context.Context, client *http.Client, region, bucket, objectKey, secretID, secretKey string, now time.Time) (int64, string, error) {
	cleanKey := strings.TrimPrefix(strings.TrimSpace(objectKey), "/")
	if !ValidDNSLabel(region) || !ValidDNSLabel(bucket) || !strings.HasPrefix(cleanKey, StagingPrefix) || strings.Contains(cleanKey, "..") {
		return 0, "", errors.New("invalid MPS staging object")
	}
	target := "https://" + bucket + ".cos." + region + ".myqcloud.com/" + escapeS3Key(cleanKey)
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, target, nil)
	if err != nil {
		return 0, "", err
	}
	if err := SignCOSS3Request(req, region, secretID, secretKey, now); err != nil {
		return 0, "", err
	}
	hc := client
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	copyClient := *hc
	copyClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := copyClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, "", fmt.Errorf("MPS staging object HEAD HTTP %d", resp.StatusCode)
	}
	return resp.ContentLength, resp.Header.Get("Content-Type"), nil
}

// GetCOSStagingObject opens a signed GET stream against a validated MPS staging object
// so standalone endpoints can proxy bytes without exposing COS bucket or SecretId URLs.
func GetCOSStagingObject(ctx context.Context, client *http.Client, region, bucket, objectKey, secretID, secretKey, rangeHeader string, now time.Time) (*http.Response, error) {
	cleanKey := strings.TrimPrefix(strings.TrimSpace(objectKey), "/")
	if !ValidDNSLabel(region) || !ValidDNSLabel(bucket) || !strings.HasPrefix(cleanKey, StagingPrefix) || strings.Contains(cleanKey, "..") {
		return nil, errors.New("invalid MPS staging object")
	}
	target := "https://" + bucket + ".cos." + region + ".myqcloud.com/" + escapeS3Key(cleanKey)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	if trimmedRange := strings.TrimSpace(rangeHeader); trimmedRange != "" && len(trimmedRange) <= 128 {
		req.Header.Set("Range", trimmedRange)
	}
	if err := SignCOSS3Request(req, region, secretID, secretKey, now); err != nil {
		return nil, err
	}
	hc := client
	if hc == nil {
		hc = &http.Client{Timeout: 6 * time.Minute}
	}
	copyClient := *hc
	copyClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := copyClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("MPS staging object GET HTTP %d", resp.StatusCode)
	}
	return resp, nil
}

// DeleteCOSStagingObject performs best-effort deletion of a transient staging object in COS.
func DeleteCOSStagingObject(ctx context.Context, client *http.Client, region, bucket, objectKey, secretID, secretKey string, now time.Time) error {
	cleanKey := strings.TrimPrefix(strings.TrimSpace(objectKey), "/")
	if !ValidDNSLabel(region) || !ValidDNSLabel(bucket) || !strings.HasPrefix(cleanKey, StagingPrefix) || strings.Contains(cleanKey, "..") {
		return errors.New("invalid MPS staging object")
	}
	target := "https://" + bucket + ".cos." + region + ".myqcloud.com/" + escapeS3Key(cleanKey)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, target, nil)
	if err != nil {
		return err
	}
	if err := SignCOSS3Request(req, region, secretID, secretKey, now); err != nil {
		return err
	}
	hc := client
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	copyClient := *hc
	copyClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := copyClient.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusNotFound {
		return fmt.Errorf("MPS staging object DELETE HTTP %d", resp.StatusCode)
	}
	return nil
}

func escapeS3Key(cleanKey string) string {
	segs := strings.Split(cleanKey, "/")
	for i, seg := range segs {
		segs[i] = s3Escape(seg)
	}
	return strings.Join(segs, "/")
}

func s3Escape(s string) string {
	escaped := url.QueryEscape(s)
	escaped = strings.ReplaceAll(escaped, "+", "%20")
	escaped = strings.ReplaceAll(escaped, "%7E", "~")
	return escaped
}

func s3DerivedKey(secretKey, dateStamp, region string) []byte {
	kDate := hmacSHA256([]byte("AWS4"+secretKey), []byte(dateStamp))
	kRegion := hmacSHA256(kDate, []byte(region))
	kService := hmacSHA256(kRegion, []byte("s3"))
	return hmacSHA256(kService, []byte("aws4_request"))
}

func hmacSHA256(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(data)
	return mac.Sum(nil)
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
