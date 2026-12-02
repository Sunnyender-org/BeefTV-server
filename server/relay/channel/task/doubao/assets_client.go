package doubao

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
)

const (
	defaultArkAssetRPCTimeout = 45 * time.Second
	arkAssetRPCTimeoutErrText = "ark asset API request timed out"
)

var arkAssetRPCTimeout = defaultArkAssetRPCTimeout

type arkAssetClientConfig struct {
	endpoint        string
	region          string
	accessKeyID     string
	secretAccessKey string
	proxyURL        string
	projectName     string
}

func (c arkAssetClientConfig) accountScopeKey() string {
	return c.endpoint + "\x00" + c.accessKeyID + "\x00" + c.projectName
}

func (a *TaskAdaptor) resolveArkAssetConfig(info *relaycommon.RelayInfo) (arkAssetClientConfig, bool) {
	baseURL := strings.TrimSpace(a.baseURL)
	proxyURL := strings.TrimSpace(a.proxyURL)
	accessKeyID := strings.TrimSpace(a.accessKeyID)
	secretAccessKey := strings.TrimSpace(a.secretAccessKey)
	channelID := a.channelID
	apiKey := strings.TrimSpace(a.apiKey)

	if info != nil && info.ChannelMeta != nil {
		if baseURL == "" {
			baseURL = strings.TrimSpace(info.ChannelBaseUrl)
		}
		if proxyURL == "" {
			proxyURL = strings.TrimSpace(info.ChannelSetting.Proxy)
		}
		if accessKeyID == "" {
			accessKeyID = strings.TrimSpace(info.ChannelOtherSettings.VolcengineAccessKeyID)
		}
		if secretAccessKey == "" {
			secretAccessKey = strings.TrimSpace(info.ChannelOtherSettings.VolcengineSecretAccessKey)
		}
		if channelID == 0 {
			channelID = info.ChannelId
		}
		if apiKey == "" {
			apiKey = strings.TrimSpace(info.ApiKey)
		}
	}
	if (accessKeyID == "" || secretAccessKey == "") && model.DB != nil {
		accessKeyID, secretAccessKey = lookupChannelArkCredentials(channelID, apiKey)
	}
	if accessKeyID == "" || secretAccessKey == "" {
		return arkAssetClientConfig{}, false
	}
	endpoint, region, ok := resolveArkAssetEndpoint(baseURL)
	if !ok {
		return arkAssetClientConfig{}, false
	}
	return arkAssetClientConfig{
		endpoint:        endpoint,
		region:          region,
		accessKeyID:     accessKeyID,
		secretAccessKey: secretAccessKey,
		proxyURL:        proxyURL,
		projectName:     arkAssetDefaultProjectName,
	}, true
}

func lookupChannelArkCredentials(channelID int, apiKey string) (string, string) {
	if model.DB == nil {
		return "", ""
	}
	var rows []struct {
		OtherSettings string `gorm:"column:settings"`
	}
	if channelID > 0 {
		_ = model.DB.Model(&model.Channel{}).
			Select("settings").
			Where("id = ?", channelID).
			Find(&rows).Error
		for _, row := range rows {
			if ak, sk := parseArkCredentialsFromSettings(row.OtherSettings); ak != "" && sk != "" {
				return ak, sk
			}
		}
	}
	if apiKey != "" {
		rows = nil
		_ = model.DB.Model(&model.Channel{}).
			Select("settings").
			Where("type = ? AND key = ?", constant.ChannelTypeDoubaoVideo, apiKey).
			Find(&rows).Error
		for _, row := range rows {
			if ak, sk := parseArkCredentialsFromSettings(row.OtherSettings); ak != "" && sk != "" {
				return ak, sk
			}
		}
	}
	return "", ""
}

func parseArkCredentialsFromSettings(raw string) (string, string) {
	if strings.TrimSpace(raw) == "" {
		return "", ""
	}
	var s dto.ChannelOtherSettings
	if common.UnmarshalJsonStr(raw, &s) != nil {
		return "", ""
	}
	return strings.TrimSpace(s.VolcengineAccessKeyID), strings.TrimSpace(s.VolcengineSecretAccessKey)
}

func resolveArkAssetEndpoint(baseURL string) (string, string, bool) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Host == "" {
		return "", "", false
	}
	switch strings.ToLower(u.Hostname()) {
	case "ark.ap-southeast.bytepluses.com", "ark.ap-southeast-1.byteplusapi.com":
		return "https://ark.ap-southeast-1.byteplusapi.com/", "ap-southeast-1", true
	case "ark.cn-beijing.volces.com", "ark.cn-beijing.volcengineapi.com":
		return "https://ark.cn-beijing.volcengineapi.com/", "cn-beijing", true
	case "ark.cn-shanghai.volces.com", "ark.cn-shanghai.volcengineapi.com":
		return "https://ark.cn-shanghai.volcengineapi.com/", "cn-shanghai", true
	case "127.0.0.1", "localhost", "::1":
		if u.Scheme != "http" && u.Scheme != "https" {
			return "", "", false
		}
		return strings.TrimRight(baseURL, "/") + "/", "ap-southeast-1", true
	default:
		return "", "", false
	}
}

type arkControlError struct {
	Code    string
	Message string
}

func (e *arkControlError) Error() string {
	if e.Message != "" {
		return e.Code + ": " + e.Message
	}
	return e.Code
}

func isArkModerationSkipError(err error) bool {
	var ctrlErr *arkControlError
	if !errors.As(err, &ctrlErr) {
		return false
	}
	code := strings.ToLower(strings.TrimSpace(ctrlErr.Code))
	if strings.Contains(code, "downloadfailed") {
		return false
	}
	cls := relaycommon.ClassifyUpstreamReferenceDownload(ctrlErr.Code, ctrlErr.Message, nil)
	if cls.IsDownloadTimeout || cls.IsDownloadFailure {
		return false
	}
	combined := strings.ToLower(ctrlErr.Code + " " + ctrlErr.Message)
	return strings.Contains(combined, "moderation")
}

func isArkRateLimitError(err error) bool {
	if err == nil {
		return false
	}
	var ctrlErr *arkControlError
	if errors.As(err, &ctrlErr) {
		code := strings.ToLower(strings.TrimSpace(ctrlErr.Code))
		if strings.Contains(code, "downloadfailed") {
			return false
		}
		msg := strings.ToLower(strings.TrimSpace(ctrlErr.Message))
		for _, codeMarker := range []string{
			"ratelimit",
			"rate_limit",
			"throttl",
			"concurrencylimit",
			"concurrency_limit",
			"requestlimit",
			"toomanyrequests",
			"qps",
			"qpm",
			"rpm",
		} {
			if strings.Contains(code, codeMarker) {
				return true
			}
		}
		return strings.Contains(msg, "rate limit") ||
			strings.Contains(msg, "too many requests") ||
			strings.Contains(msg, "throttl")
	}
	return strings.Contains(strings.ToLower(err.Error()), "ark asset api status 429")
}

func isArkQuotaExceededError(err error) bool {
	if isArkRateLimitError(err) {
		return false
	}
	var ctrlErr *arkControlError
	if !errors.As(err, &ctrlErr) {
		return false
	}
	code := strings.ToLower(strings.TrimSpace(ctrlErr.Code))
	combined := strings.ToLower(ctrlErr.Code + " " + ctrlErr.Message)
	for _, nonQuota := range []string{
		"downloadfailed",
		"timeout",
		"deadline",
		"internal",
		"unavailable",
		"busy",
		"overloaded",
	} {
		if strings.Contains(code, nonQuota) || strings.Contains(combined, nonQuota) {
			return false
		}
	}
	return strings.Contains(combined, "quota") ||
		strings.Contains(combined, "limitexceeded") ||
		strings.Contains(combined, "limit_exceeded")
}

func isArkRPCTimeoutError(err error) bool {
	if err == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(err.Error()), arkAssetRPCTimeoutErrText)
}

func isArkTransientDownloadError(err error) bool {
	if err == nil || isArkModerationSkipError(err) || isArkRateLimitError(err) || isArkQuotaExceededError(err) {
		return false
	}
	var ctrlErr *arkControlError
	if errors.As(err, &ctrlErr) {
		if strings.Contains(strings.ToLower(strings.TrimSpace(ctrlErr.Code)), "downloadfailed") && isArkTransientCreateError(err) {
			return true
		}
		return relaycommon.ClassifyUpstreamReferenceDownload(ctrlErr.Code, ctrlErr.Message, nil).IsDownloadTimeout
	}
	return relaycommon.ClassifyUpstreamReferenceDownload("", err.Error(), nil).IsDownloadTimeout
}

func isArkDownloadFailureError(err error) bool {
	if err == nil || isArkModerationSkipError(err) || isArkRateLimitError(err) || isArkQuotaExceededError(err) {
		return false
	}
	if isArkTransientDownloadError(err) {
		return true
	}
	var ctrlErr *arkControlError
	if errors.As(err, &ctrlErr) {
		cls := relaycommon.ClassifyUpstreamReferenceDownload(ctrlErr.Code, ctrlErr.Message, nil)
		return cls.IsDownloadTimeout || cls.IsDownloadFailure
	}
	cls := relaycommon.ClassifyUpstreamReferenceDownload("", err.Error(), nil)
	return cls.IsDownloadTimeout || cls.IsDownloadFailure
}

func isArkTransientCreateError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errArkCreateQueueSaturated) {
		return false
	}
	if isArkModerationSkipError(err) || isArkQuotaExceededError(err) {
		return false
	}
	if isArkRateLimitError(err) || isArkRPCTimeoutError(err) {
		return true
	}
	var ctrlErr *arkControlError
	if errors.As(err, &ctrlErr) {
		code := strings.ToLower(strings.TrimSpace(ctrlErr.Code))
		msg := strings.ToLower(strings.TrimSpace(ctrlErr.Message))
		if strings.Contains(code, "downloadfailed") {
			return strings.Contains(msg, "context deadline exceeded") ||
				strings.Contains(msg, "deadline") ||
				strings.Contains(msg, "timeout") ||
				strings.Contains(msg, "connection reset") ||
				strings.Contains(msg, "eof")
		}
		if strings.Contains(code, "internal") ||
			strings.Contains(code, "unavailable") ||
			strings.Contains(code, "timeout") ||
			strings.Contains(code, "deadline") ||
			strings.Contains(code, "busy") ||
			strings.Contains(code, "overloaded") {
			return true
		}
		return strings.Contains(msg, "context deadline exceeded") ||
			strings.Contains(msg, "timeout") ||
			strings.Contains(msg, "connection reset") ||
			strings.Contains(msg, "unexpected eof")
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "ark asset api status 502") ||
		strings.Contains(msg, "ark asset api status 503") ||
		strings.Contains(msg, "ark asset api status 504")
}

func callArkAssetControlAPI(ctx context.Context, cfg arkAssetClientConfig, action string, params map[string]any) (map[string]any, error) {
	payload, err := common.Marshal(params)
	if err != nil {
		return nil, err
	}
	endpointURL, err := url.Parse(cfg.endpoint)
	if err != nil {
		return nil, err
	}
	q := endpointURL.Query()
	q.Set("Action", action)
	q.Set("Version", arkAssetAPIVersion)
	endpointURL.RawQuery = q.Encode()

	callCtx := ctx
	var cancel context.CancelFunc
	if arkAssetRPCTimeout > 0 {
		callCtx, cancel = context.WithTimeout(ctx, arkAssetRPCTimeout)
		defer cancel()
	}

	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, endpointURL.String(), bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if err := signArkControlRequest(req, payload, cfg.accessKeyID, cfg.secretAccessKey, arkAssetService, cfg.region, arkAssetNow().UTC()); err != nil {
		return nil, err
	}
	client, err := service.GetHttpClientWithProxy(cfg.proxyURL)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		if callCtx.Err() != nil && ctx.Err() == nil {
			return nil, errors.New(arkAssetRPCTimeoutErrText)
		}
		return nil, errors.New("ark asset API transport failed")
	}
	defer resp.Body.Close()

	var result map[string]any
	if err := common.DecodeJson(io.LimitReader(resp.Body, 1<<20), &result); err != nil {
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("ark asset API status %d", resp.StatusCode)
		}
		return nil, errors.New("invalid ark asset API response")
	}
	if meta, ok := result["ResponseMetadata"].(map[string]any); ok {
		if errObj, ok := meta["Error"].(map[string]any); ok && errObj != nil {
			code := strings.TrimSpace(fmt.Sprint(errObj["Code"]))
			msg := strings.TrimSpace(fmt.Sprint(errObj["Message"]))
			if code == "" || code == "<nil>" {
				code = "ArkControlError"
			}
			if msg == "<nil>" {
				msg = ""
			}
			return nil, &arkControlError{Code: code, Message: msg}
		}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ark asset API status %d", resp.StatusCode)
	}
	return result, nil
}

func signArkControlRequest(req *http.Request, payload []byte, accessKeyID, secretAccessKey, serviceName, region string, now time.Time) error {
	if req == nil || req.URL == nil {
		return errors.New("ark control request is nil")
	}
	xDate := now.UTC().Format("20060102T150405Z")
	shortDate := now.UTC().Format("20060102")
	payloadSum := sha256.Sum256(payload)
	hexPayloadHash := hex.EncodeToString(payloadSum[:])
	host := req.URL.Host
	req.Host = host
	contentType := req.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/json"
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("X-Date", xDate)
	req.Header.Set("X-Content-Sha256", hexPayloadHash)

	canonicalHeaders := "content-type:" + contentType + "\n" +
		"host:" + host + "\n" +
		"x-content-sha256:" + hexPayloadHash + "\n" +
		"x-date:" + xDate + "\n"
	signedHeaders := "content-type;host;x-content-sha256;x-date"
	canonicalPath := req.URL.Path
	if canonicalPath == "" {
		canonicalPath = "/"
	}
	canonicalRequest := strings.Join([]string{
		req.Method,
		canonicalPath,
		canonicalArkQuery(req.URL.Query()),
		canonicalHeaders,
		signedHeaders,
		hexPayloadHash,
	}, "\n")
	canonicalReqSum := sha256.Sum256([]byte(canonicalRequest))
	credentialScope := fmt.Sprintf("%s/%s/%s/request", shortDate, region, serviceName)
	stringToSign := fmt.Sprintf("HMAC-SHA256\n%s\n%s\n%s", xDate, credentialScope, hex.EncodeToString(canonicalReqSum[:]))

	kDate := arkHMACSHA256([]byte(secretAccessKey), shortDate)
	kRegion := arkHMACSHA256(kDate, region)
	kService := arkHMACSHA256(kRegion, serviceName)
	kSigning := arkHMACSHA256(kService, "request")
	signature := hex.EncodeToString(arkHMACSHA256(kSigning, stringToSign))
	req.Header.Set("Authorization", fmt.Sprintf(
		"HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		accessKeyID,
		credentialScope,
		signedHeaders,
		signature,
	))
	return nil
}

func canonicalArkQuery(values url.Values) string {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		items := append([]string(nil), values[k]...)
		sort.Strings(items)
		for _, v := range items {
			parts = append(parts, arkQueryEscape(k)+"="+arkQueryEscape(v))
		}
	}
	return strings.Join(parts, "&")
}

func arkQueryEscape(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

func arkHMACSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(data))
	return mac.Sum(nil)
}

func extractArkResultString(resp map[string]any, keys ...string) string {
	var maps []map[string]any
	if resp != nil {
		maps = append(maps, resp)
		for _, top := range []string{"Result", "Asset", "Group", "Data"} {
			if sub, ok := resp[top].(map[string]any); ok && sub != nil {
				maps = append(maps, sub)
				for _, nested := range []string{"Asset", "Group", "Data"} {
					if n, ok := sub[nested].(map[string]any); ok && n != nil {
						maps = append(maps, n)
					}
				}
			}
		}
	}
	for _, m := range maps {
		for _, k := range keys {
			if raw, exists := m[k]; exists && raw != nil {
				val := strings.TrimSpace(fmt.Sprint(raw))
				if val != "" && val != "<nil>" {
					return val
				}
			}
		}
	}
	return ""
}

func extractArkAssetFailureDetail(resp map[string]any) string {
	if resp == nil {
		return ""
	}
	if detail := extractArkResultString(
		resp,
		"StatusMessage", "FailReason", "FailureReason", "ErrorMessage", "Reason", "Message",
		"status_message", "fail_reason", "failure_reason", "error_message", "reason", "message",
	); detail != "" {
		return detail
	}
	for _, top := range []string{"Result", "Asset", "Data"} {
		sub, _ := resp[top].(map[string]any)
		if sub == nil {
			continue
		}
		for _, errKey := range []string{"Error", "StatusReason", "FailureDetail", "error", "status_reason"} {
			if errObj, ok := sub[errKey].(map[string]any); ok && errObj != nil {
				msg := strings.TrimSpace(fmt.Sprint(errObj["Message"]))
				if msg == "" || msg == "<nil>" {
					msg = strings.TrimSpace(fmt.Sprint(errObj["message"]))
				}
				code := strings.TrimSpace(fmt.Sprint(errObj["Code"]))
				if code == "" || code == "<nil>" {
					code = strings.TrimSpace(fmt.Sprint(errObj["code"]))
				}
				if msg != "" && msg != "<nil>" {
					if code != "" && code != "<nil>" {
						return code + ": " + msg
					}
					return msg
				}
				if code != "" && code != "<nil>" {
					return code
				}
			}
		}
	}
	return extractArkResultString(resp, "ErrorCode", "Code", "error_code", "code")
}

func normalizeArkAssetSourceURL(rawURL string) string {
	if cosObj, ok := relaycommon.NormalizedManagedCOSObjectIdentity(rawURL); ok {
		return "https://" + cosObj
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return strings.TrimSpace(rawURL)
	}
	if u.RawQuery == "" {
		return u.String()
	}
	q := u.Query()
	changed := false
	for k := range q {
		lower := strings.ToLower(k)
		if strings.HasPrefix(lower, "q-sign-") ||
			lower == "q-ak" ||
			lower == "q-key-time" ||
			lower == "q-header-list" ||
			lower == "q-url-param-list" ||
			lower == "q-signature" ||
			strings.HasPrefix(lower, "x-amz-") ||
			strings.HasPrefix(lower, "x-tos-") ||
			strings.HasPrefix(lower, "x-oss-") ||
			lower == "ossaccesskeyid" ||
			lower == "signature" ||
			lower == "expires" {
			q.Del(k)
			changed = true
		}
	}
	if changed {
		u.RawQuery = q.Encode()
	}
	return u.String()
}

func arkAssetName(assetType, identityKey string) string {
	sum := sha256.Sum256([]byte(identityKey))
	return fmt.Sprintf("beefapi-%s-%x", strings.ToLower(assetType), sum[:8])
}
