package doubao

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const doubaoPrivacyFallbackPeekLimit = 64 << 10

type arkCachedRef struct {
	identityKey string
	assetID     string
}

func (a *TaskAdaptor) resolveArkAssetMode(info *relaycommon.RelayInfo) string {
	mode := strings.TrimSpace(a.arkAssetMode)
	if mode == "" && info != nil && info.ChannelMeta != nil {
		mode = info.ChannelSetting.SeedanceArkAssetMode
	}
	return (dto.ChannelSettings{SeedanceArkAssetMode: mode}).ResolveSeedanceArkAssetMode()
}

func doubaoPublicTaskID(info *relaycommon.RelayInfo) string {
	if info != nil && info.TaskRelayInfo != nil {
		return info.PublicTaskID
	}
	return ""
}

func wrapArkAssetPrepError(c *gin.Context, info *relaycommon.RelayInfo, err error) error {
	if c != nil {
		c.Set(service.VideoProviderDiagnosticKey, err.Error())
	}
	common.SysError(fmt.Sprintf("doubao asset preparation failed owner=%s: %v", doubaoPublicTaskID(info), err))
	return &service.VideoSubmitPreSendError{Err: errors.New(relaycommon.FormatReferenceAssetPrepError(c, info, err))}
}

func (a *TaskAdaptor) doAlwaysArkAssetTaskRequest(c *gin.Context, info *relaycommon.RelayInfo, cfg arkAssetClientConfig, requestBody io.Reader) (*http.Response, error) {
	body, fallbackBody, err := a.prepareArkAssets(c, info, cfg, requestBody)
	if err != nil {
		if len(fallbackBody) > 0 && isArkDirectURLFallbackError(err) && (c == nil || c.Request == nil || c.Request.Context().Err() == nil) {
			common.SysLog(fmt.Sprintf("doubao asset preparation throttled owner=%s, falling back to direct reference URLs: %v", doubaoPublicTaskID(info), err))
			return a.doDirectOverseasTaskRequest(c, info, bytes.NewReader(fallbackBody))
		}
		return nil, wrapArkAssetPrepError(c, info, err)
	}
	return channel.DoTaskApiRequest(a, c, info, body)
}

func (a *TaskAdaptor) doPrivacyFallbackTaskRequest(c *gin.Context, info *relaycommon.RelayInfo, cfg arkAssetClientConfig, requestBody io.Reader) (*http.Response, error) {
	rawBytes, err := io.ReadAll(requestBody)
	if err != nil {
		return nil, service.WrapVideoSubmitPreSendError(c, err)
	}
	if len(bytes.TrimSpace(rawBytes)) == 0 {
		return a.doDirectOverseasTaskRequest(c, info, bytes.NewReader(rawBytes))
	}

	var body map[string]any
	if err := common.Unmarshal(rawBytes, &body); err != nil {
		return a.doDirectOverseasTaskRequest(c, info, bytes.NewReader(rawBytes))
	}

	bodyModel, _ := body["model"].(string)
	originModel, upstreamModel := "", ""
	if info != nil {
		originModel = info.OriginModelName
		upstreamModel = info.UpstreamModelName
	}
	if !supportsArkAssetLibrary(bodyModel, originModel, upstreamModel) {
		return a.doDirectOverseasTaskRequest(c, info, bytes.NewReader(rawBytes))
	}

	refs := collectDoubaoContentRefs(body)
	if len(refs) == 0 {
		return a.doDirectOverseasTaskRequest(c, info, bytes.NewReader(rawBytes))
	}
	if err := validateNoClientArkAssetRefs(refs); err != nil {
		return nil, wrapArkAssetPrepError(c, info, err)
	}
	if requiresArkAssetLibrary(c, bodyModel, originModel, upstreamModel) {
		return a.doAlwaysArkAssetTaskRequest(c, info, cfg, bytes.NewReader(rawBytes))
	}

	// Zero-RPC warm-cache substitution: if a reference media URL was already
	// registered in this account's in-memory LRU, send asset:// directly to
	// avoid a guaranteed 400 round-trip. Memoize per identityKey within this
	// request so duplicate URLs resolve consistently with one lock acquisition.
	scopeKey := cfg.accountScopeKey()
	now := arkAssetNow()
	resolved := make(map[string]string, len(refs))
	var usedCachedAssets []arkCachedRef
	cachedRefCount := 0
	for i := range refs {
		if strings.HasPrefix(refs[i].sourceURL, "data:") {
			continue
		}
		identityKey := arkAssetIdentityKey(refs[i].assetType, refs[i].sourceURL)
		cachedID, seen := resolved[identityKey]
		if !seen {
			if id, ok := globalArkAssetRegistry.getAsset(scopeKey, identityKey, now); ok {
				cachedID = id
				usedCachedAssets = append(usedCachedAssets, arkCachedRef{
					identityKey: identityKey,
					assetID:     cachedID,
				})
			}
			resolved[identityKey] = cachedID
		}
		if cachedID != "" {
			refs[i].mediaMap["url"] = "asset://" + cachedID
			cachedRefCount++
		}
	}

	attemptBytes := rawBytes
	allRefsFromCache := false
	if len(usedCachedAssets) > 0 {
		if updated, marshalErr := common.Marshal(body); marshalErr == nil {
			attemptBytes = updated
			allRefsFromCache = cachedRefCount == len(refs)
		} else {
			usedCachedAssets = nil
		}
	}

	resp, err := a.doDirectOverseasTaskRequest(c, info, bytes.NewReader(attemptBytes))
	if err != nil || resp == nil {
		return resp, err
	}
	if resp.StatusCode != http.StatusBadRequest && !(len(usedCachedAssets) > 0 && resp.StatusCode == http.StatusNotFound) {
		return resp, nil
	}

	peeked, err := peekAndRestoreResponseBody(resp, doubaoPrivacyFallbackPeekLimit)
	if err != nil {
		if c != nil {
			c.Set("video_submission_rejected", true)
			c.Set(service.VideoProviderStatusKey, resp.StatusCode)
		}
		return nil, err
	}

	publicTaskID := doubaoPublicTaskID(info)

	// Stale warm-cache safety: if a previously cached asset:// was evicted or
	// expired remotely (HTTP 400 or 404 ResourceNotFound.Asset), drop only those
	// entries and retry once with raw HTTPS URLs.
	if len(usedCachedAssets) > 0 && isStaleArkAssetRejection(peeked, usedCachedAssets) {
		for _, used := range usedCachedAssets {
			globalArkAssetRegistry.deleteAsset(scopeKey, used.identityKey, used.assetID)
		}
		if c != nil && c.Request != nil && c.Request.Context().Err() != nil {
			return resp, nil
		}
		common.SysLog(fmt.Sprintf("doubao direct task rejected stale cached Ark asset(s) owner=%s count=%d, evicted cache and retrying with direct URLs", publicTaskID, len(usedCachedAssets)))
		_ = resp.Body.Close()
		resp, err = a.doDirectOverseasTaskRequest(c, info, bytes.NewReader(rawBytes))
		if err != nil || resp == nil {
			return resp, err
		}
		if resp.StatusCode != http.StatusBadRequest {
			return resp, nil
		}
		peeked, err = peekAndRestoreResponseBody(resp, doubaoPrivacyFallbackPeekLimit)
		if err != nil {
			if c != nil {
				c.Set("video_submission_rejected", true)
				c.Set(service.VideoProviderStatusKey, resp.StatusCode)
			}
			return nil, err
		}
		allRefsFromCache = false
	}

	if resp.StatusCode != http.StatusBadRequest {
		return resp, nil
	}

	faceCode := service.SeedanceFaceRestrictionCode(peeked)
	if faceCode == "" || allRefsFromCache {
		return resp, nil
	}
	if c != nil && c.Request != nil && c.Request.Context().Err() != nil {
		return resp, nil
	}

	common.SysLog(fmt.Sprintf("doubao direct task hit %s owner=%s, falling back to Ark asset library", faceCode, publicTaskID))
	assetBody, _, prepErr := a.prepareArkAssetsWithOptions(c, info, cfg, bytes.NewReader(rawBytes), true)
	if prepErr != nil {
		common.SysError(fmt.Sprintf("doubao privacy fallback Ark asset preparation failed owner=%s code=%s: %v", publicTaskID, faceCode, prepErr))
		return resp, nil
	}
	_ = resp.Body.Close()
	return channel.DoTaskApiRequest(a, c, info, assetBody)
}

func peekAndRestoreResponseBody(resp *http.Response, limit int64) ([]byte, error) {
	if resp == nil || resp.Body == nil {
		return nil, nil
	}
	peeked, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		_ = resp.Body.Close()
		return nil, err
	}
	if int64(len(peeked)) < limit {
		_ = resp.Body.Close()
		resp.Body = io.NopCloser(bytes.NewReader(peeked))
		return peeked, nil
	}
	resp.Body = restoredReadCloser{
		Reader: io.MultiReader(bytes.NewReader(peeked), resp.Body),
		Closer: resp.Body,
	}
	return peeked, nil
}

func containsStaleArkAssetMarker(s string) bool {
	for _, marker := range []string{
		"not found",
		"notfound",
		"not_found",
		"does not exist",
		"doesn't exist",
		"not exist",
		"expired",
		"deleted",
		"not active",
		"unavailable",
	} {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}

func containsExplicitInvalidAssetPhrase(msg string) bool {
	for _, phrase := range []string{
		"invalid asset",
		"asset is invalid",
		"asset_id is invalid",
		"invalid asset_id",
	} {
		if strings.Contains(msg, phrase) {
			return true
		}
	}
	return false
}

func isStaleArkAssetRejection(body []byte, usedCachedAssets []arkCachedRef) bool {
	if len(usedCachedAssets) == 0 || len(bytes.TrimSpace(body)) == 0 {
		return false
	}
	if service.SeedanceFaceRestrictionCode(body) != "" {
		return false
	}
	var parsed struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Error   struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := common.Unmarshal(body, &parsed); err != nil {
		return false
	}
	code := strings.ToLower(strings.TrimSpace(parsed.Error.Code))
	if code == "" {
		code = strings.ToLower(strings.TrimSpace(parsed.Code))
	}
	msg := strings.ToLower(strings.TrimSpace(parsed.Error.Message))
	if msg == "" {
		msg = strings.ToLower(strings.TrimSpace(parsed.Message))
	}
	if code == "" && msg == "" {
		return false
	}
	combined := code + " " + msg
	for _, exclude := range []string{"sensitive", "privacy", "moderation", "safety", "policy", "nsfw"} {
		if strings.Contains(combined, exclude) {
			return false
		}
	}
	if strings.Contains(code, "asset") && (containsStaleArkAssetMarker(code) || strings.Contains(code, "invalid")) {
		return true
	}
	if containsExplicitInvalidAssetPhrase(msg) {
		return true
	}
	mentionsAssetInMsg := strings.Contains(msg, "asset")
	if !mentionsAssetInMsg {
		for _, used := range usedCachedAssets {
			if used.assetID != "" && strings.Contains(msg, strings.ToLower(used.assetID)) {
				mentionsAssetInMsg = true
				break
			}
		}
	}
	if mentionsAssetInMsg && containsStaleArkAssetMarker(msg) {
		return true
	}
	if mentionsAssetInMsg && (strings.Contains(code, "notfound") || strings.Contains(code, "not_found")) {
		return true
	}
	return false
}
