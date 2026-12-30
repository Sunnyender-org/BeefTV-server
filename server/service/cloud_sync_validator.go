package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	_ "golang.org/x/image/webp"
)

const (
	cloudSyncInspectRequestDomain = "cloud-sync-inspect-request-v1"
	cloudSyncInspectReceiptDomain = "cloud-sync-inspect-receipt-v1"
	cloudSyncImportRequestDomain  = "cloud-sync-import-request-v1"
	cloudSyncImportReceiptDomain  = "cloud-sync-import-receipt-v1"

	cloudSyncImportHeaderSniffBytes = 128 << 10
	cloudSyncImportChunkedMaxBytes  = 32 << 20
	cloudSyncImportStreamTimeout    = 5 * time.Minute
	cloudSyncImportStallTimeout     = 30 * time.Second
)

type cloudSyncValidatorJob struct {
	ObjectKey string `json:"object_key"`
	SourceURL string `json:"source_url"`
	TargetURL string `json:"target_url,omitempty"`
	MaxBytes  int64  `json:"max_bytes"`
	MediaType string `json:"media_type,omitempty"`
	FileName  string `json:"file_name,omitempty"`
	Nonce     string `json:"nonce"`
	ExpiresAt int64  `json:"expires_at"`
}

type cloudSyncValidatorReceipt struct {
	RequestSHA256 string `json:"request_sha256"`
	Nonce         string `json:"nonce"`
	ExpiresAt     int64  `json:"expires_at"`
	SHA256        string `json:"sha256,omitempty"`
	SizeBytes     int64  `json:"size_bytes,omitempty"`
	MimeType      string `json:"mime_type,omitempty"`
	Width         int    `json:"width,omitempty"`
	Height        int    `json:"height,omitempty"`
	DurationMs    int64  `json:"duration_ms,omitempty"`
	Error         string `json:"error,omitempty"`
	SourceStatus  int    `json:"source_status,omitempty"`
}

func isSameAppIDGuangzhouCOSURL(rawURL, allowedHost string) bool {
	if len(rawURL) > 16384 || rawURL != strings.TrimSpace(rawURL) {
		return false
	}
	u, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return false
	}
	if u.Port() != "" && u.Port() != "443" {
		return false
	}
	return validValidatorTransferTargetHost(strings.TrimSuffix(strings.ToLower(u.Hostname()), "."), allowedHost, true)
}

func isRegionalCOSHostURL(rawURL, region string) bool {
	reg := strings.TrimSpace(strings.ToLower(region))
	if !isSupportedCOSRegion(reg) || len(rawURL) > 16384 || rawURL != strings.TrimSpace(rawURL) {
		return false
	}
	u, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return false
	}
	if u.Port() != "" && u.Port() != "443" {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	for _, domain := range []string{".cos." + reg + ".myqcloud.com", ".cos." + reg + ".tencentcos.cn"} {
		if strings.HasSuffix(host, domain) {
			return cosVideoBucket.MatchString(strings.TrimSuffix(host, domain))
		}
	}
	return false
}

func isGuangzhouCOSHostURL(rawURL string) bool {
	return isRegionalCOSHostURL(rawURL, "ap-guangzhou")
}

func isAllowedPublicUnicastIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	v4 := ip.To4()
	publicOnly := common.SSRFProtection{}
	return ip.IsGlobalUnicast() && publicOnly.IsIPAccessAllowed(ip) &&
		!(v4 != nil && (v4[0] == 0 || (v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127)))
}

func isSameAppIDCrossRegionGuangzhouCOSURL(rawURL, allowedHost string) bool {
	if len(rawURL) > 16384 || rawURL != strings.TrimSpace(rawURL) {
		return false
	}
	u, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return false
	}
	if u.Port() != "" && u.Port() != "443" {
		return false
	}
	srcHost := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	srcBucket, srcRegion, srcOK := extractCOSHostBucketRegion(srcHost)
	allowedBucket, allowedRegion, allowedOK := extractCOSHostBucketRegion(allowedHost)
	if !srcOK || !allowedOK || !cosGlobalRegion.MatchString(allowedRegion) || srcRegion != "ap-guangzhou" {
		return false
	}
	idxAllowed := strings.LastIndex(allowedBucket, "-")
	idxSrc := strings.LastIndex(srcBucket, "-")
	if idxAllowed <= 0 || idxSrc <= 0 || allowedBucket[idxAllowed:] != srcBucket[idxSrc:] {
		return false
	}
	q := u.Query()
	return q.Get("X-Amz-Algorithm") == "AWS4-HMAC-SHA256" && q.Get("X-Amz-Signature") != ""
}

func isAllowedCloudSyncImportSourceURL(rawURL, allowedHost string) bool {
	if isSameAppIDGuangzhouCOSURL(rawURL, allowedHost) {
		return true
	}
	if _, region, ok := extractCOSHostBucketRegion(allowedHost); ok && cosGlobalRegion.MatchString(region) {
		return isRegionalCOSHostURL(rawURL, region) || isSameAppIDCrossRegionGuangzhouCOSURL(rawURL, allowedHost)
	}
	return isGuangzhouCOSHostURL(rawURL)
}

func isAllowedGlobalCOSIP(host string, ip net.IP) bool {
	if ip == nil {
		return false
	}
	normalized := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	_, region, ok := extractCOSHostBucketRegion(normalized)
	if !ok || !cosGlobalRegion.MatchString(region) {
		return false
	}
	// Accept Tencent Cloud intra-region COS VIP (169.254.0.47) or strictly public unicast IPs;
	// block RFC1918, loopback, link-local (including IMDS 169.254.169.254), and multicast.
	if ip.Equal(net.ParseIP("169.254.0.47")) {
		return true
	}
	return isAllowedPublicUnicastIP(ip)
}

func isAllowedGlobalCOSImportSourceIP(host string, ip net.IP) bool {
	if ip == nil {
		return false
	}
	normalized := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	_, region, ok := extractCOSHostBucketRegion(normalized)
	if !ok {
		return false
	}
	if cosGlobalRegion.MatchString(region) {
		return isAllowedGlobalCOSIP(normalized, ip)
	}
	if region == "ap-guangzhou" {
		// Cross-region Guangzhou COS MUST dial strictly public unicast IPs (never 169.254.0.47).
		return isAllowedPublicUnicastIP(ip)
	}
	return false
}

func validCloudSyncGlobalCOSDNS(ctx context.Context, rawURL, expectedRegion string) bool {
	if !isRegionalCOSHostURL(rawURL, expectedRegion) {
		return false
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
	if host == "" {
		return false
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addresses, err := validatorTransferLookupIP(lookupCtx, host)
	if err != nil || len(addresses) == 0 || lookupCtx.Err() != nil {
		return false
	}
	for _, address := range addresses {
		if !isAllowedGlobalCOSIP(host, address.IP) {
			return false
		}
	}
	return true
}

func dialCloudSyncGlobalCOS(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("cloud sync global COS: invalid address %q: %w", addr, err)
	}
	normalizedHost := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ips, err := validatorTransferLookupIP(lookupCtx, normalizedHost)
	if err != nil || len(ips) == 0 || lookupCtx.Err() != nil {
		return nil, fmt.Errorf("cloud sync global COS: dns lookup failed for %s", normalizedHost)
	}
	for _, entry := range ips {
		if !isAllowedGlobalCOSImportSourceIP(normalizedHost, entry.IP) {
			return nil, fmt.Errorf("cloud sync global COS: disallowed IP %s rejected for %s", entry.IP.String(), normalizedHost)
		}
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	var lastErr error
	for _, entry := range ips {
		conn, dialErr := dialer.DialContext(ctx, "tcp4", net.JoinHostPort(entry.IP.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	return nil, lastErr
}

var cloudSyncGlobalCOSTransport http.RoundTripper = &http.Transport{
	Proxy:                 nil,
	DisableCompression:    true,
	ForceAttemptHTTP2:     true,
	DialContext:           dialCloudSyncGlobalCOS,
	TLSHandshakeTimeout:   10 * time.Second,
	ResponseHeaderTimeout: 15 * time.Second,
	IdleConnTimeout:       60 * time.Second,
	MaxIdleConns:          8,
}

func validCloudSyncDNSForAllowedHost(ctx context.Context, rawURL, allowedHost string) bool {
	if _, region, ok := extractCOSHostBucketRegion(allowedHost); ok && cosGlobalRegion.MatchString(region) {
		if isRegionalCOSHostURL(rawURL, region) {
			return validCloudSyncGlobalCOSDNS(ctx, rawURL, region)
		}
		if isSameAppIDCrossRegionGuangzhouCOSURL(rawURL, allowedHost) {
			u, err := url.Parse(rawURL)
			if err != nil {
				return false
			}
			host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
			if host == "" {
				return false
			}
			lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			addresses, err := validatorTransferLookupIP(lookupCtx, host)
			if err != nil || len(addresses) == 0 || lookupCtx.Err() != nil {
				return false
			}
			for _, address := range addresses {
				if !isAllowedPublicUnicastIP(address.IP) {
					return false
				}
			}
			return true
		}
		return false
	}
	return validCloudSyncInternalCOSDNS(ctx, rawURL)
}

func validCloudSyncInternalCOSDNS(ctx context.Context, rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
	if host == "" {
		return false
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addresses, err := validatorTransferLookupIP(lookupCtx, host)
	if err != nil || len(addresses) == 0 || lookupCtx.Err() != nil {
		return false
	}
	for _, address := range addresses {
		if !common.IsAllowedGuangzhouInternalCOS(host, address.IP) {
			return false
		}
	}
	return true
}

func dialCloudSyncInternalCOS(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("cloud sync internal COS: invalid address %q: %w", addr, err)
	}
	normalizedHost := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ips, err := validatorTransferLookupIP(lookupCtx, normalizedHost)
	if err != nil || len(ips) == 0 || lookupCtx.Err() != nil {
		return nil, fmt.Errorf("cloud sync internal COS: dns lookup failed for %s", normalizedHost)
	}
	for _, entry := range ips {
		if !common.IsAllowedGuangzhouInternalCOS(normalizedHost, entry.IP) {
			return nil, fmt.Errorf("cloud sync internal COS: non-internal IP %s rejected for %s", entry.IP.String(), normalizedHost)
		}
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	var lastErr error
	for _, entry := range ips {
		conn, dialErr := dialer.DialContext(ctx, "tcp4", net.JoinHostPort(entry.IP.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	return nil, lastErr
}

// cloudSyncInternalCOSTransport pins every cloud-sync import source dial strictly
// to Tencent Cloud Guangzhou's internal COS VIP (169.254.0.47), failing closed
// if DNS resolves to any public IP so large media never uses the 5Mbps pipe.
var cloudSyncInternalCOSTransport http.RoundTripper = &http.Transport{
	Proxy:                 nil,
	DisableCompression:    true,
	ForceAttemptHTTP2:     true,
	DialContext:           dialCloudSyncInternalCOS,
	TLSHandshakeTimeout:   10 * time.Second,
	ResponseHeaderTimeout: 15 * time.Second,
	IdleConnTimeout:       60 * time.Second,
	MaxIdleConns:          8,
}

var cloudSyncImportSourceTransport http.RoundTripper = cloudSyncInternalCOSTransport

func validCloudSyncSignedCOSURL(rawURL, allowedHost, objectKey string, checkForbidOverwrite bool, minTTL, maxTTL int64) bool {
	u, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return false
	}
	if u.Port() != "" && u.Port() != "443" {
		return false
	}
	if !validValidatorTransferTargetHost(strings.TrimSuffix(strings.ToLower(u.Hostname()), "."), allowedHost, true) {
		return false
	}
	if u.EscapedPath() != "/"+objectKey {
		return false
	}
	q := u.Query()
	if q.Get("X-Amz-Algorithm") != "AWS4-HMAC-SHA256" || q.Get("X-Amz-Signature") == "" {
		return false
	}
	expSec, expErr := strconv.ParseInt(q.Get("X-Amz-Expires"), 10, 64)
	if expErr != nil || expSec < minTTL || expSec > maxTTL {
		return false
	}
	if checkForbidOverwrite {
		signedHeaders := ";" + strings.ToLower(q.Get("X-Amz-SignedHeaders")) + ";"
		if !strings.Contains(signedHeaders, ";x-cos-forbid-overwrite;") {
			return false
		}
	}
	return true
}

func validCloudSyncValidatorNonce(nonce string) bool {
	raw, err := hex.DecodeString(nonce)
	return err == nil && len(raw) == 16 && nonce == hex.EncodeToString(raw)
}

func writeSignedCloudSyncReceipt(w http.ResponseWriter, key []byte, domain string, receipt cloudSyncValidatorReceipt) {
	body, err := common.Marshal(receipt)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Validator-Signature", base64.RawURLEncoding.EncodeToString(referenceValidationMAC(key, domain, body)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func isAllowedCloudSyncImportMime(mimeType string) bool {
	if _, forbidden := cloudSyncDisallowedMimeTypes[mimeType]; forbidden {
		return false
	}
	if strings.HasPrefix(mimeType, "image/") || strings.HasPrefix(mimeType, "video/") || strings.HasPrefix(mimeType, "audio/") {
		return true
	}
	switch mimeType {
	case "application/octet-stream", "text/plain", "text/vtt", "application/x-subrip", "application/srt", "application/json":
		return true
	default:
		return false
	}
}

func mimeFromExtensionHint(fileName string) string {
	ext := strings.ToLower(strings.TrimSpace(filepath.Ext(strings.TrimSpace(fileName))))
	switch ext {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".mov":
		return "video/quicktime"
	case ".webm":
		return "video/webm"
	case ".mp3":
		return "audio/mpeg"
	case ".wav":
		return "audio/wav"
	case ".m4a":
		return "audio/mp4"
	case ".aac":
		return "audio/aac"
	case ".ogg":
		return "audio/ogg"
	case ".flac":
		return "audio/flac"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".bmp":
		return "image/bmp"
	case ".srt":
		return "application/x-subrip"
	case ".vtt":
		return "text/vtt"
	case ".txt":
		return "text/plain"
	case ".json":
		return "application/json"
	default:
		return ""
	}
}

func normalizeCloudSyncImportMime(headerCT string, head []byte, fileName, mediaTypeHint string) (string, bool) {
	parseCT := func(raw string) string {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return ""
		}
		mt, _, err := mime.ParseMediaType(trimmed)
		if err != nil {
			mt = strings.TrimSpace(strings.Split(trimmed, ";")[0])
		}
		return strings.ToLower(strings.TrimSpace(mt))
	}

	declared := parseCT(headerCT)
	if declared != "" {
		if _, forbidden := cloudSyncDisallowedMimeTypes[declared]; forbidden {
			return "", false
		}
		if strings.HasPrefix(declared, "text/") && declared != "text/plain" && declared != "text/vtt" {
			return "", false
		}
	}

	sniffed := ""
	if len(head) > 0 {
		sniffed = parseCT(http.DetectContentType(head))
		if _, forbidden := cloudSyncDisallowedMimeTypes[sniffed]; forbidden {
			return "", false
		}
	}

	// Pick canonical MIME preferring explicit non-generic declared type, then sniffed bytes, then filename hint.
	chosen := declared
	if chosen == "" || chosen == "application/octet-stream" || chosen == "binary/octet-stream" || chosen == "text/plain" {
		if sniffed != "" && sniffed != "application/octet-stream" && sniffed != "text/plain; charset=utf-8" && sniffed != "text/plain" {
			chosen = sniffed
		} else if extMime := mimeFromExtensionHint(fileName); extMime != "" {
			chosen = extMime
		} else if strings.EqualFold(strings.TrimSpace(mediaTypeHint), "video") {
			chosen = "video/mp4"
		} else if strings.EqualFold(strings.TrimSpace(mediaTypeHint), "audio") {
			chosen = "audio/mpeg"
		} else if chosen == "" || chosen == "binary/octet-stream" {
			chosen = "application/octet-stream"
		}
	}
	if !isAllowedCloudSyncImportMime(chosen) {
		return "", false
	}
	return chosen, true
}

func probeCloudSyncImageDimensions(head []byte) (int, int) {
	if len(head) == 0 {
		return 0, 0
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(head))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

func probeCloudSyncVideoMetadataByRange(ctx context.Context, client *http.Client, rawURL string, size int64) (int, int, int64) {
	if client == nil || size <= 0 || rawURL == "" {
		return 0, 0, 0
	}
	probeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	reader := newByteRangeReader(probeCtx, func(rCtx context.Context, offset, length, _ int64) ([]byte, error) {
		if offset < 0 || length <= 0 || offset > size-length {
			return nil, errors.New("range out of bounds")
		}
		req, err := http.NewRequestWithContext(rCtx, http.MethodGet, rawURL, nil) // #nosec G704 -- rawURL passed exact COS/domestic allowlist validation before probing.
		if err != nil {
			return nil, err
		}
		req.Header.Set("Range", byteRangeHeader(offset, length))
		req.Header.Set("Accept-Encoding", "identity")
		resp, err := client.Do(req) // #nosec G704 -- client uses pinned dialer and disables redirects.
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusPartialContent {
			return nil, fmt.Errorf("unexpected range status %d", resp.StatusCode)
		}
		if resp.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", offset, offset+length-1, size) {
			return nil, errors.New("invalid content-range")
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, length+1))
		if err != nil || int64(len(data)) != length {
			return nil, errors.New("short range read")
		}
		return data, nil
	}, size, MediaDurationBudgetBytes)
	meta, err := measureSeedanceVideoMetadata(reader, size)
	if err != nil {
		return 0, 0, 0
	}
	var durMs int64
	if meta.DurationSeconds > 0 {
		durMs = int64(meta.DurationSeconds*1000 + 0.5)
	}
	return meta.Width, meta.Height, durMs
}

func readHeadBuffer(r io.Reader, max int) ([]byte, bool, error) {
	buf := make([]byte, max)
	n, err := io.ReadFull(r, buf)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return buf[:n], true, nil
	}
	if err != nil {
		return nil, false, err
	}
	return buf[:n], false, nil
}

func verifyCloudSyncValidatorRequest(w http.ResponseWriter, r *http.Request, keyring *DeliveryKeyring, requestDomain string) ([]byte, []byte, cloudSyncValidatorJob, string, bool) {
	var emptyJob cloudSyncValidatorJob
	if r.Method != http.MethodPost {
		writeValidatorTransferJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		return nil, nil, emptyJob, "", false
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 16385))
	if err != nil || len(raw) == 0 {
		writeValidatorTransferJSON(w, http.StatusBadRequest, map[string]any{"error": "body_required"})
		return nil, nil, emptyJob, "", false
	}
	if len(raw) > 16384 {
		writeValidatorTransferJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "body_too_large"})
		return nil, nil, emptyJob, "", false
	}
	keyID := r.Header.Get("X-Validator-Key-Id")
	key, ok := keyring.lookup(keyID)
	sig, sigErr := base64.RawURLEncoding.DecodeString(r.Header.Get("X-Validator-Signature"))
	if !ok || sigErr != nil || !hmac.Equal(sig, referenceValidationMAC(key, requestDomain, raw)) {
		writeValidatorTransferJSON(w, http.StatusForbidden, map[string]any{"error": "invalid_authorization"})
		return nil, nil, emptyJob, "", false
	}
	var job cloudSyncValidatorJob
	if common.Unmarshal(raw, &job) != nil {
		writeValidatorTransferJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_body"})
		return nil, nil, emptyJob, "", false
	}
	sum := sha256.Sum256(raw)
	return key, raw, job, hex.EncodeToString(sum[:]), true
}

func handleValidatorCloudSyncInspect(w http.ResponseWriter, r *http.Request, keyring *DeliveryKeyring, allowedHost string, slots chan struct{}) {
	key, _, job, reqHash, ok := verifyCloudSyncValidatorRequest(w, r, keyring, cloudSyncInspectRequestDomain)
	if !ok {
		return
	}
	now := time.Now().Unix()
	if job.ExpiresAt <= now || job.ExpiresAt > now+600 ||
		!validCloudSyncValidatorNonce(job.Nonce) ||
		job.MaxBytes <= 0 || job.MaxBytes > CloudSyncHardMaxBlobBytes ||
		!isValidBeefTVMediaOutputKey(job.ObjectKey) ||
		!validCloudSyncSignedCOSURL(job.SourceURL, allowedHost, job.ObjectKey, false, 1, 900) {
		writeValidatorTransferJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_transfer"})
		return
	}
	queueCtx, cancelQueue := context.WithDeadline(r.Context(), time.Unix(job.ExpiresAt, 0))
	defer cancelQueue()
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-queueCtx.Done():
		writeValidatorTransferJSON(w, http.StatusRequestTimeout, map[string]any{"error": "validator_busy"})
		return
	}
	if queueCtx.Err() != nil {
		writeValidatorTransferJSON(w, http.StatusRequestTimeout, map[string]any{"error": "validator_busy"})
		return
	}
	receipt := cloudSyncValidatorReceipt{
		RequestSHA256: reqHash,
		Nonce:         job.Nonce,
		ExpiresAt:     job.ExpiresAt,
	}
	streamCtx, cancelStream := context.WithTimeout(r.Context(), cloudSyncImportStreamTimeout)
	defer cancelStream()
	inspectTransport := referenceValidatorTransport
	if isGlobalCOSValidatorHost(allowedHost) {
		inspectTransport = cloudSyncGlobalCOSTransport
	}
	client := &http.Client{
		Transport:     inspectTransport,
		Timeout:       cloudSyncImportStreamTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, job.SourceURL, nil) // #nosec G704 -- verified HMAC + same-AppID COS object URL above.
	if err != nil {
		receipt.Error = "source_fetch_failed"
		writeSignedCloudSyncReceipt(w, key, cloudSyncInspectReceiptDomain, receipt)
		return
	}
	if !validCloudSyncDNSForAllowedHost(streamCtx, job.SourceURL, allowedHost) {
		receipt.Error = "source_fetch_failed"
		writeSignedCloudSyncReceipt(w, key, cloudSyncInspectReceiptDomain, receipt)
		return
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := client.Do(req) // #nosec G704 -- redirects disabled and exact COS host verified above.
	if err != nil {
		receipt.Error = "source_fetch_failed"
		writeSignedCloudSyncReceipt(w, key, cloudSyncInspectReceiptDomain, receipt)
		return
	}
	defer resp.Body.Close()
	encoding := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	if resp.StatusCode == http.StatusOK && (encoding == "" || encoding == "identity") && resp.ContentLength > job.MaxBytes {
		receipt.Error = "source_too_large"
		receipt.SourceStatus = resp.StatusCode
		writeSignedCloudSyncReceipt(w, key, cloudSyncInspectReceiptDomain, receipt)
		return
	}
	if resp.StatusCode != http.StatusOK || resp.ContentLength <= 0 || (encoding != "" && encoding != "identity") {
		receipt.Error = "source_invalid"
		receipt.SourceStatus = resp.StatusCode
		writeSignedCloudSyncReceipt(w, key, cloudSyncInspectReceiptDomain, receipt)
		return
	}
	stallReader := newStallTimeoutReader(resp.Body, cloudSyncImportStallTimeout, cancelStream)
	defer stallReader.Stop()
	hasher := sha256.New()
	limited := io.LimitReader(stallReader, job.MaxBytes+1)
	head, eof, headErr := readHeadBuffer(limited, cloudSyncImportHeaderSniffBytes)
	if headErr != nil || len(head) == 0 {
		receipt.Error = "source_read_failed"
		if stallReader.TimedOut() {
			receipt.Error = "source_read_timeout"
		}
		writeSignedCloudSyncReceipt(w, key, cloudSyncInspectReceiptDomain, receipt)
		return
	}
	_, _ = hasher.Write(head)
	total := int64(len(head))
	if !eof {
		rest, copyErr := io.Copy(hasher, limited)
		if copyErr != nil {
			receipt.Error = "source_read_failed"
			if stallReader.TimedOut() {
				receipt.Error = "source_read_timeout"
			}
			writeSignedCloudSyncReceipt(w, key, cloudSyncInspectReceiptDomain, receipt)
			return
		}
		total += rest
	}
	if total <= 0 || total > job.MaxBytes || total != resp.ContentLength {
		receipt.Error = "source_size_mismatch"
		writeSignedCloudSyncReceipt(w, key, cloudSyncInspectReceiptDomain, receipt)
		return
	}
	mimeType, mimeOK := normalizeCloudSyncImportMime(resp.Header.Get("Content-Type"), head, job.FileName, job.MediaType)
	if !mimeOK {
		receipt.Error = "source_mime_invalid"
		writeSignedCloudSyncReceipt(w, key, cloudSyncInspectReceiptDomain, receipt)
		return
	}
	var width, height int
	var durMs int64
	if strings.HasPrefix(mimeType, "image/") {
		width, height = probeCloudSyncImageDimensions(head)
	} else if mimeType == "video/mp4" || mimeType == "video/quicktime" {
		width, height, durMs = probeCloudSyncVideoMetadataByRange(streamCtx, client, job.SourceURL, total)
	}
	receipt.SHA256 = hex.EncodeToString(hasher.Sum(nil))
	receipt.SizeBytes = total
	receipt.MimeType = mimeType
	receipt.Width = width
	receipt.Height = height
	receipt.DurationMs = durMs
	writeSignedCloudSyncReceipt(w, key, cloudSyncInspectReceiptDomain, receipt)
}

func handleValidatorCloudSyncImport(w http.ResponseWriter, r *http.Request, keyring *DeliveryKeyring, allowedHost string, slots chan struct{}) {
	key, _, job, reqHash, ok := verifyCloudSyncValidatorRequest(w, r, keyring, cloudSyncImportRequestDomain)
	if !ok {
		return
	}
	now := time.Now().Unix()
	if job.ExpiresAt <= now || job.ExpiresAt > now+120 ||
		!validCloudSyncValidatorNonce(job.Nonce) ||
		job.MaxBytes <= 0 || job.MaxBytes > CloudSyncHardMaxBlobBytes ||
		!IsValidCloudSyncImportTempKey(job.ObjectKey) ||
		!isAllowedCloudSyncImportSourceURL(job.SourceURL, allowedHost) ||
		!validCloudSyncSignedCOSURL(job.TargetURL, allowedHost, job.ObjectKey, true, 60, 900) {
		writeValidatorTransferJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_transfer"})
		return
	}
	queueCtx, cancelQueue := context.WithDeadline(r.Context(), time.Unix(job.ExpiresAt, 0))
	defer cancelQueue()
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-queueCtx.Done():
		writeValidatorTransferJSON(w, http.StatusRequestTimeout, map[string]any{"error": "validator_busy"})
		return
	}
	if queueCtx.Err() != nil {
		writeValidatorTransferJSON(w, http.StatusRequestTimeout, map[string]any{"error": "validator_busy"})
		return
	}
	receipt := cloudSyncValidatorReceipt{
		RequestSHA256: reqHash,
		Nonce:         job.Nonce,
		ExpiresAt:     job.ExpiresAt,
	}
	streamCtx, cancelStream := context.WithTimeout(r.Context(), cloudSyncImportStreamTimeout)
	defer cancelStream()
	cosTransport := referenceValidatorTransport
	if isGlobalCOSValidatorHost(allowedHost) {
		cosTransport = cloudSyncGlobalCOSTransport
	}
	cosClient := &http.Client{
		Transport:     cosTransport,
		Timeout:       cloudSyncImportStreamTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	srcTransport := cloudSyncImportSourceTransport
	if srcTransport == nil || srcTransport == cloudSyncInternalCOSTransport {
		if isGlobalCOSValidatorHost(allowedHost) {
			srcTransport = cloudSyncGlobalCOSTransport
		} else {
			srcTransport = cloudSyncInternalCOSTransport
		}
	}
	srcClient := &http.Client{
		Transport:     srcTransport,
		Timeout:       cloudSyncImportStreamTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	startedAsInternalCOS := isSameAppIDGuangzhouCOSURL(job.SourceURL, allowedHost) || isSameAppIDCrossRegionGuangzhouCOSURL(job.SourceURL, allowedHost)
	sourceURL := job.SourceURL
	visited := make(map[string]bool)
	var srcResp *http.Response
	for redirects := 0; ; redirects++ {
		if !isAllowedCloudSyncImportSourceURL(sourceURL, allowedHost) || visited[sourceURL] || redirects > 10 {
			receipt.Error = "source_redirect_invalid"
			writeSignedCloudSyncReceipt(w, key, cloudSyncImportReceiptDomain, receipt)
			return
		}
		if !startedAsInternalCOS && redirects > 0 && (isSameAppIDGuangzhouCOSURL(sourceURL, allowedHost) || isSameAppIDCrossRegionGuangzhouCOSURL(sourceURL, allowedHost)) {
			receipt.Error = "source_redirect_invalid"
			writeSignedCloudSyncReceipt(w, key, cloudSyncImportReceiptDomain, receipt)
			return
		}
		if !validCloudSyncDNSForAllowedHost(streamCtx, sourceURL, allowedHost) {
			receipt.Error = "source_fetch_failed"
			writeSignedCloudSyncReceipt(w, key, cloudSyncImportReceiptDomain, receipt)
			return
		}
		visited[sourceURL] = true
		srcReq, reqErr := http.NewRequestWithContext(streamCtx, http.MethodGet, sourceURL, nil) // #nosec G704 -- sourceURL passed HMAC + COS/domestic allowlist + public DNS checks above.
		if reqErr != nil {
			receipt.Error = "source_fetch_failed"
			writeSignedCloudSyncReceipt(w, key, cloudSyncImportReceiptDomain, receipt)
			return
		}
		srcReq.Header.Set("Accept-Encoding", "identity")
		resp, doErr := srcClient.Do(srcReq) // #nosec G704 -- IP-pinned dialer, redirects disabled.
		if doErr != nil {
			receipt.Error = "source_fetch_failed"
			writeSignedCloudSyncReceipt(w, key, cloudSyncImportReceiptDomain, receipt)
			return
		}
		if resp.StatusCode == 301 || resp.StatusCode == 302 || resp.StatusCode == 303 || resp.StatusCode == 307 || resp.StatusCode == 308 {
			if startedAsInternalCOS {
				_ = resp.Body.Close()
				receipt.Error = "source_redirect_invalid"
				receipt.SourceStatus = resp.StatusCode
				writeSignedCloudSyncReceipt(w, key, cloudSyncImportReceiptDomain, receipt)
				return
			}
			loc := resp.Header.Get("Location")
			_ = resp.Body.Close()
			base, baseErr := url.Parse(sourceURL)
			next, nextErr := url.Parse(loc)
			if loc == "" || baseErr != nil || nextErr != nil {
				receipt.Error = "source_redirect_invalid"
				receipt.SourceStatus = resp.StatusCode
				writeSignedCloudSyncReceipt(w, key, cloudSyncImportReceiptDomain, receipt)
				return
			}
			sourceURL = base.ResolveReference(next).String()
			continue
		}
		srcResp = resp
		break
	}
	defer srcResp.Body.Close()

	encoding := strings.ToLower(strings.TrimSpace(srcResp.Header.Get("Content-Encoding")))
	size := srcResp.ContentLength
	if srcResp.StatusCode == http.StatusOK && (encoding == "" || encoding == "identity") && size > job.MaxBytes {
		receipt.Error = "source_too_large"
		receipt.SourceStatus = srcResp.StatusCode
		writeSignedCloudSyncReceipt(w, key, cloudSyncImportReceiptDomain, receipt)
		return
	}
	if srcResp.StatusCode != http.StatusOK || size == 0 || (encoding != "" && encoding != "identity") {
		receipt.Error = "source_invalid"
		receipt.SourceStatus = srcResp.StatusCode
		writeSignedCloudSyncReceipt(w, key, cloudSyncImportReceiptDomain, receipt)
		return
	}

	stallReader := newStallTimeoutReader(srcResp.Body, cloudSyncImportStallTimeout, cancelStream)
	defer stallReader.Stop()
	head, eof, headErr := readHeadBuffer(io.LimitReader(stallReader, job.MaxBytes+1), cloudSyncImportHeaderSniffBytes)
	if headErr != nil || len(head) == 0 {
		receipt.Error = "source_read_failed"
		if stallReader.TimedOut() {
			receipt.Error = "source_read_timeout"
		}
		writeSignedCloudSyncReceipt(w, key, cloudSyncImportReceiptDomain, receipt)
		return
	}
	mimeType, mimeOK := normalizeCloudSyncImportMime(srcResp.Header.Get("Content-Type"), head, job.FileName, job.MediaType)
	if !mimeOK {
		receipt.Error = "source_mime_invalid"
		writeSignedCloudSyncReceipt(w, key, cloudSyncImportReceiptDomain, receipt)
		return
	}

	hasher := sha256.New()
	var bodyReader io.Reader
	if size > 0 {
		if int64(len(head)) > size || (eof && int64(len(head)) != size) {
			receipt.Error = "source_size_mismatch"
			writeSignedCloudSyncReceipt(w, key, cloudSyncImportReceiptDomain, receipt)
			return
		}
		combined := io.MultiReader(bytes.NewReader(head), io.LimitReader(stallReader, size-int64(len(head))+1))
		if eof {
			combined = bytes.NewReader(head)
		}
		bodyReader = &exactTransferBody{
			r:          io.TeeReader(combined, hasher),
			expected:   size,
			onComplete: stallReader.Stop,
		}
	} else {
		bufLimit := min(job.MaxBytes, cloudSyncImportChunkedMaxBytes)
		var buf bytes.Buffer
		buf.Write(head)
		if !eof {
			remaining := bufLimit - int64(len(head))
			if remaining < 0 {
				if bufLimit == job.MaxBytes {
					receipt.Error = "source_too_large"
				} else {
					receipt.Error = "source_length_required"
				}
				writeSignedCloudSyncReceipt(w, key, cloudSyncImportReceiptDomain, receipt)
				return
			}
			_, copyErr := io.Copy(&buf, io.LimitReader(stallReader, remaining+1))
			if copyErr != nil {
				receipt.Error = "source_read_failed"
				if stallReader.TimedOut() {
					receipt.Error = "source_read_timeout"
				}
				writeSignedCloudSyncReceipt(w, key, cloudSyncImportReceiptDomain, receipt)
				return
			}
		}
		if int64(buf.Len()) > bufLimit {
			if bufLimit == job.MaxBytes {
				receipt.Error = "source_too_large"
			} else {
				receipt.Error = "source_length_required"
			}
			writeSignedCloudSyncReceipt(w, key, cloudSyncImportReceiptDomain, receipt)
			return
		}
		size = int64(buf.Len())
		_, _ = hasher.Write(buf.Bytes())
		bodyReader = bytes.NewReader(buf.Bytes())
		stallReader.Stop()
	}

	putReq, err := http.NewRequestWithContext(streamCtx, http.MethodPut, job.TargetURL, bodyReader) // #nosec G704 -- TargetURL passed HMAC + exact COS temp object host/path/signature checks above.
	if err != nil {
		receipt.Error = "cos_stream_failed"
		writeSignedCloudSyncReceipt(w, key, cloudSyncImportReceiptDomain, receipt)
		return
	}
	putReq.ContentLength = size
	putReq.Header.Set("Content-Type", mimeType)
	putReq.Header.Set("x-cos-forbid-overwrite", "true")
	putResp, err := cosClient.Do(putReq) // #nosec G704 -- redirects disabled.
	if err != nil {
		receipt.Error = "cos_stream_failed"
		if stallReader.TimedOut() {
			receipt.Error = "source_read_timeout"
		}
		writeSignedCloudSyncReceipt(w, key, cloudSyncImportReceiptDomain, receipt)
		return
	}
	defer putResp.Body.Close()
	if putResp.StatusCode < 200 || putResp.StatusCode >= 300 {
		receipt.Error = "cos_put_failed"
		receipt.SourceStatus = putResp.StatusCode
		writeSignedCloudSyncReceipt(w, key, cloudSyncImportReceiptDomain, receipt)
		return
	}

	var width, height int
	var durMs int64
	if strings.HasPrefix(mimeType, "image/") {
		width, height = probeCloudSyncImageDimensions(head)
	} else if (mimeType == "video/mp4" || mimeType == "video/quicktime") &&
		(isSameAppIDGuangzhouCOSURL(sourceURL, allowedHost) || strings.EqualFold(strings.TrimSpace(srcResp.Header.Get("Accept-Ranges")), "bytes")) {
		probeClient := srcClient
		if isSameAppIDGuangzhouCOSURL(sourceURL, allowedHost) {
			probeClient = cosClient
		}
		width, height, durMs = probeCloudSyncVideoMetadataByRange(streamCtx, probeClient, sourceURL, size)
	}
	receipt.SHA256 = hex.EncodeToString(hasher.Sum(nil))
	receipt.SizeBytes = size
	receipt.MimeType = mimeType
	receipt.Width = width
	receipt.Height = height
	receipt.DurationMs = durMs
	writeSignedCloudSyncReceipt(w, key, cloudSyncImportReceiptDomain, receipt)
}

func cloudSyncValidatorEndpointURL(baseEndpoint, path string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(baseEndpoint))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
		return "", errors.New("invalid reference validator endpoint")
	}
	u.Path = path
	u.RawPath = ""
	return u.String(), nil
}

func callCloudSyncValidator(ctx context.Context, baseEndpoint, path, reqDomain, receiptDomain string, job cloudSyncValidatorJob) (cloudSyncValidatorReceipt, error) {
	var receipt cloudSyncValidatorReceipt
	delivery := getImageDelivery()
	if delivery == nil || delivery.keyring == nil {
		return receipt, errors.New("validator keyring unconfigured")
	}
	keys := delivery.keyring
	targetURL, err := cloudSyncValidatorEndpointURL(baseEndpoint, path)
	if err != nil {
		return receipt, err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return receipt, err
	}
	job.Nonce = hex.EncodeToString(nonce[:])
	body, err := common.Marshal(job)
	if err != nil {
		return receipt, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body)) // #nosec G704 -- operator-owned REFERENCE_VALIDATOR_URL validated above.
	if err != nil {
		return receipt, err
	}
	id := keys.currentID
	keyMaterial := referenceValidationMAC(keys.keys[id], referenceValidatorKeyDomain, nil)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Validator-Key-Id", id)
	req.Header.Set("X-Validator-Signature", base64.RawURLEncoding.EncodeToString(referenceValidationMAC(keyMaterial, reqDomain, body)))

	client := &http.Client{
		Transport:     referenceValidatorTransport,
		Timeout:       0, // Caller context owns stream budget.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	startedAt := time.Now().Unix()
	resp, err := client.Do(req) // #nosec G704 -- operator-owned validator URL, redirects disabled.
	if err != nil {
		return receipt, fmt.Errorf("validator transport failed: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if resp.StatusCode != http.StatusOK || err != nil || len(raw) > 4096 {
		return receipt, fmt.Errorf("validator HTTP %d", resp.StatusCode)
	}
	sig, err := base64.RawURLEncoding.DecodeString(resp.Header.Get("X-Validator-Signature"))
	if err != nil || !hmac.Equal(sig, referenceValidationMAC(keyMaterial, receiptDomain, raw)) {
		return receipt, errors.New("validator receipt signature invalid")
	}
	reqSum := sha256.Sum256(body)
	if common.Unmarshal(raw, &receipt) != nil ||
		receipt.RequestSHA256 != hex.EncodeToString(reqSum[:]) ||
		receipt.Nonce != job.Nonce ||
		receipt.ExpiresAt != job.ExpiresAt ||
		startedAt >= receipt.ExpiresAt {
		return receipt, errors.New("validator receipt claims invalid")
	}
	if receipt.Error != "" {
		return receipt, &videoTransferError{Code: receipt.Error, SourceStatus: receipt.SourceStatus}
	}
	if !cloudSyncSHA256Regex.MatchString(receipt.SHA256) || receipt.SizeBytes <= 0 {
		return receipt, errors.New("validator receipt missing digest or size")
	}
	return receipt, nil
}
