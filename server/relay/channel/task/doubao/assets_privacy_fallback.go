package doubao

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const doubaoPrivacyFallbackPeekLimit = 64 << 10

var arkPrivacyContentIndexPattern = regexp.MustCompile(`\bcontent\[(\d+)\]`)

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
	if isArkPortraitModel(bodyModel, originModel, upstreamModel) {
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
	registered := make([]bool, len(refs))
	warmCached := make([]bool, len(refs))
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
			registered[i] = true
			warmCached[i] = true
		}
	}

	attemptBytes := rawBytes
	if len(usedCachedAssets) > 0 {
		if updated, marshalErr := common.Marshal(body); marshalErr == nil {
			attemptBytes = updated
		} else {
			for i := range refs {
				refs[i].mediaMap["url"] = refs[i].sourceURL
				registered[i] = false
				warmCached[i] = false
			}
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

	reqCtx := context.Background()
	if c != nil && c.Request != nil {
		reqCtx = c.Request.Context()
	}
	prepCtx, prepCancel := context.WithTimeout(reqCtx, arkAssetPrepTimeout)
	defer prepCancel()

	publicTaskID := doubaoPublicTaskID(info)
	contentItems, _ := body["content"].([]any)
	contentLen := len(contentItems)
	staleEvicted := false

	// Targeted recovery loop:
	// 1. Stale warm-cache safety (at most once): if a previously cached asset://
	//    was evicted remotely (400 or 404 ResourceNotFound.Asset), drop only
	//    those warm-cached entries and revert their slots to direct URLs.
	// 2. Targeted privacy fallback: register only the offending content[i]
	//    ref(s) named by Ark's 400 PrivacyInformation error (falling back to
	//    all remaining unregistered refs once only if upstream omits a content
	//    index), keeping scenery/object refs on direct HTTPS so Entry-tier
	//    CreateAsset QPM is only spent on real-person assets.
	maxAttempts := len(refs) + 2
	for attempt := 0; attempt < maxAttempts; attempt++ {
		canCheckStale := !staleEvicted && len(usedCachedAssets) > 0
		if resp.StatusCode != http.StatusBadRequest && !(canCheckStale && resp.StatusCode == http.StatusNotFound) {
			return resp, nil
		}
		peeked, peekErr := peekAndRestoreResponseBody(resp, doubaoPrivacyFallbackPeekLimit)
		if peekErr != nil {
			if c != nil {
				c.Set("video_submission_rejected", true)
				c.Set(service.VideoProviderStatusKey, resp.StatusCode)
			}
			return nil, peekErr
		}

		if canCheckStale && isStaleArkAssetRejection(peeked, usedCachedAssets) {
			staleEvicted = true
			for _, used := range usedCachedAssets {
				globalArkAssetRegistry.deleteAsset(scopeKey, used.identityKey, used.assetID)
			}
			for i := range refs {
				if warmCached[i] {
					refs[i].mediaMap["url"] = refs[i].sourceURL
					registered[i] = false
					warmCached[i] = false
				}
			}
			if reqCtx.Err() != nil {
				return resp, nil
			}
			retryBytes, marshalErr := common.Marshal(body)
			if marshalErr != nil {
				return resp, nil
			}
			common.SysLog(fmt.Sprintf("doubao direct task rejected stale cached Ark asset(s) owner=%s count=%d, evicted cache and retrying with direct URLs", publicTaskID, len(usedCachedAssets)))
			_ = resp.Body.Close()
			resp, err = a.doDirectOverseasTaskRequest(c, info, bytes.NewReader(retryBytes))
			if err != nil || resp == nil {
				return resp, err
			}
			continue
		}

		if resp.StatusCode != http.StatusBadRequest {
			return resp, nil
		}
		faceCode := service.SeedanceFaceRestrictionCode(peeked)
		if faceCode == "" || reqCtx.Err() != nil {
			return resp, nil
		}

		targetIndices := selectPrivacyFallbackRefIndices(refs, registered, contentLen, peeked)
		if len(targetIndices) == 0 {
			return resp, nil
		}

		common.SysLog(fmt.Sprintf("doubao direct task hit %s owner=%s, falling back to Ark asset library targets=%d/%d", faceCode, publicTaskID, len(targetIndices), len(refs)))

		targetRefs := make([]doubaoContentRef, len(targetIndices))
		origSources := make([]string, len(targetIndices))
		for i, idx := range targetIndices {
			targetRefs[i] = refs[idx]
			origSources[i] = refs[idx].sourceURL
		}
		if _, hostErr := hostInlineDoubaoContentRefs(prepCtx, targetRefs); hostErr != nil {
			common.SysError(fmt.Sprintf("doubao privacy fallback Ark asset preparation failed owner=%s code=%s: %v", publicTaskID, faceCode, hostErr))
			return resp, nil
		}
		assetIDs, regErr := registerDoubaoContentAssetRefs(prepCtx, c, info, cfg, targetRefs, false)
		if regErr != nil {
			common.SysError(fmt.Sprintf("doubao privacy fallback Ark asset preparation failed owner=%s code=%s: %v", publicTaskID, faceCode, regErr))
			return resp, nil
		}

		registeredByKey := make(map[string]string, len(targetIndices))
		registeredByRaw := make(map[string]string, len(targetIndices))
		for i, idx := range targetIndices {
			refs[idx].sourceURL = targetRefs[i].sourceURL
			refs[idx].mediaMap["url"] = "asset://" + assetIDs[i]
			registered[idx] = true
			registeredByKey[arkAssetIdentityKey(refs[idx].assetType, refs[idx].sourceURL)] = assetIDs[i]
			registeredByRaw[refs[idx].assetType+"\x00"+origSources[i]] = assetIDs[i]
		}
		for i := range refs {
			if registered[i] {
				continue
			}
			if dupID, ok := registeredByRaw[refs[i].assetType+"\x00"+refs[i].sourceURL]; ok {
				refs[i].mediaMap["url"] = "asset://" + dupID
				registered[i] = true
				continue
			}
			if !strings.HasPrefix(refs[i].sourceURL, "data:") {
				if dupID, ok := registeredByKey[arkAssetIdentityKey(refs[i].assetType, refs[i].sourceURL)]; ok {
					refs[i].mediaMap["url"] = "asset://" + dupID
					registered[i] = true
				}
			}
		}

		updatedBytes, marshalErr := common.Marshal(body)
		if marshalErr != nil {
			return resp, nil
		}
		_ = resp.Body.Close()

		resp, err = a.doDirectOverseasTaskRequest(c, info, bytes.NewReader(updatedBytes))
		if err != nil || resp == nil {
			return resp, err
		}
	}
	return resp, nil
}

func parseArkPrivacyOffendingContentIndices(body []byte) []int {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	var parsed struct {
		Param   string `json:"param"`
		Message string `json:"message"`
		Error   struct {
			Param   string `json:"param"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if common.Unmarshal(body, &parsed) != nil {
		return nil
	}
	extract := func(text string) []int {
		if strings.TrimSpace(text) == "" {
			return nil
		}
		matches := arkPrivacyContentIndexPattern.FindAllStringSubmatch(text, -1)
		if len(matches) == 0 {
			return nil
		}
		seen := make(map[int]struct{}, len(matches))
		out := make([]int, 0, len(matches))
		for _, m := range matches {
			if len(m) < 2 {
				continue
			}
			idx, err := strconv.Atoi(m[1])
			if err != nil || idx < 0 {
				continue
			}
			if _, dup := seen[idx]; dup {
				continue
			}
			seen[idx] = struct{}{}
			out = append(out, idx)
		}
		return out
	}
	for _, candidate := range []string{parsed.Error.Param, parsed.Param, parsed.Error.Message, parsed.Message} {
		if indices := extract(candidate); len(indices) > 0 {
			return indices
		}
	}
	return nil
}

func selectPrivacyFallbackRefIndices(refs []doubaoContentRef, registered []bool, contentLen int, body []byte) []int {
	if indices := parseArkPrivacyOffendingContentIndices(body); len(indices) > 0 {
		matchedKnownSlot := false
		selected := make([]int, 0, len(indices))
		selectedSet := make(map[int]struct{}, len(indices))
		for _, contentIdx := range indices {
			if contentIdx >= 0 && contentIdx < contentLen {
				matchedKnownSlot = true
			}
			for i := range refs {
				if refs[i].contentIndex != contentIdx {
					continue
				}
				matchedKnownSlot = true
				if !registered[i] {
					if _, dup := selectedSet[i]; !dup {
						selectedSet[i] = struct{}{}
						selected = append(selected, i)
					}
				}
			}
		}
		if len(selected) > 0 {
			return selected
		}
		// Upstream explicitly named in-range content slot(s) that are either
		// already asset:// or non-media (e.g. text prompt); registering other
		// unrelated media refs cannot resolve the rejection.
		if matchedKnownSlot {
			return nil
		}
	}
	remaining := make([]int, 0, len(refs))
	for i := range refs {
		if !registered[i] {
			remaining = append(remaining, i)
		}
	}
	return remaining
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
