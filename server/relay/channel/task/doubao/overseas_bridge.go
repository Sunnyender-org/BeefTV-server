package doubao

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const doubaoOverseasInspectBodyLimit = 1 << 20

var (
	doubaoIsOverseasEndpoint     = service.IsOverseasUpstreamEndpoint
	doubaoProactiveBridgeTimeout = 20 * time.Second
)

type doubaoContentRef struct {
	mediaMap     map[string]any
	kind         string
	assetType    string
	sourceURL    string
	ordinal      int
	contentIndex int
}

func collectDoubaoContentRefs(body map[string]any) []doubaoContentRef {
	items, _ := body["content"].([]any)
	if len(items) == 0 {
		return nil
	}
	kindCounts := make(map[string]int)
	var refs []doubaoContentRef
	for contentIdx, rawItem := range items {
		itemMap, _ := rawItem.(map[string]any)
		if itemMap == nil {
			continue
		}
		itemType, _ := itemMap["type"].(string)
		kind, assetType := "", ""
		switch itemType {
		case "image_url":
			kind, assetType = "image", "Image"
		case "video_url":
			kind, assetType = "video", "Video"
		case "audio_url":
			kind, assetType = "audio", "Audio"
		default:
			continue
		}
		mediaMap, _ := itemMap[itemType].(map[string]any)
		if mediaMap == nil {
			continue
		}
		sourceURL, _ := mediaMap["url"].(string)
		sourceURL = strings.TrimSpace(sourceURL)
		if sourceURL == "" {
			continue
		}
		kindCounts[kind]++
		refs = append(refs, doubaoContentRef{
			mediaMap:     mediaMap,
			kind:         kind,
			assetType:    assetType,
			sourceURL:    sourceURL,
			ordinal:      kindCounts[kind],
			contentIndex: contentIdx,
		})
	}
	if dubbing, _ := body["dubbing_config"].(map[string]any); dubbing != nil {
		if sub, _ := dubbing["custom_subtitle"].(map[string]any); sub != nil {
			if sourceURL, _ := sub["url"].(string); strings.TrimSpace(sourceURL) != "" {
				kindCounts["subtitle"]++
				refs = append(refs, doubaoContentRef{
					mediaMap:     sub,
					kind:         "subtitle",
					assetType:    "Subtitle",
					sourceURL:    strings.TrimSpace(sourceURL),
					ordinal:      kindCounts["subtitle"],
					contentIndex: -1,
				})
			}
		}
	}
	return refs
}

// Only deterministic pre-generation input rejections (400 / 422) may retry with
// an R2-bridged URL. Ambiguous transport/timeout statuses such as 408 or 424
// must never trigger a second create attempt because upstream may already have
// accepted the task.
func isDoubaoPreGenerationBridgeStatus(statusCode int) bool {
	return statusCode == http.StatusBadRequest || statusCode == http.StatusUnprocessableEntity
}

type restoredReadCloser struct {
	io.Reader
	io.Closer
}

func isProactiveOverseasBridgeKind(kind string) bool {
	return kind == "video" || kind == "audio" || kind == "subtitle"
}

func hasUnbridgedSignedCOSRef(refs []doubaoContentRef) bool {
	for _, ref := range refs {
		if service.IsSignedCOSTransientReferenceURL(ref.sourceURL) {
			return true
		}
	}
	return false
}

func allDoubaoRefsBridged(refs []doubaoContentRef, replacements []service.OverseasReferenceReplacement) bool {
	if len(refs) == 0 || len(replacements) == 0 {
		return false
	}
	bridged := make(map[string]struct{}, len(replacements))
	for _, rep := range replacements {
		if u := strings.TrimSpace(rep.BridgedURL); u != "" {
			bridged[u] = struct{}{}
		}
	}
	for _, ref := range refs {
		if _, ok := bridged[strings.TrimSpace(ref.sourceURL)]; !ok {
			return false
		}
	}
	return true
}

func proactiveBridgeDoubaoMediaRefs(
	reqCtx context.Context,
	refs []doubaoContentRef,
	logPrefix string,
) []service.OverseasReferenceReplacement {
	if arkAssetOverseasBridgeURL == nil || len(refs) == 0 {
		return nil
	}
	unique := make([]string, 0, len(refs))
	seen := make(map[string]struct{}, len(refs))
	for _, ref := range refs {
		if !isProactiveOverseasBridgeKind(ref.kind) {
			continue
		}
		u := strings.TrimSpace(ref.sourceURL)
		if !service.IsSignedCOSTransientReferenceURL(u) {
			continue
		}
		if _, ok := seen[u]; ok {
			continue
		}
		seen[u] = struct{}{}
		unique = append(unique, u)
	}
	if len(unique) == 0 {
		return nil
	}

	bridgeCtx, cancel := context.WithTimeout(reqCtx, doubaoProactiveBridgeTimeout)
	defer cancel()

	resolved := make(map[string]string, len(unique))
	if len(unique) == 1 {
		bridged, bridgeErr := arkAssetOverseasBridgeURL(bridgeCtx, unique[0])
		if bridgeErr != nil {
			common.SysLog(fmt.Sprintf("%s proactive r2 bridge failed, continuing with cos: %v", logPrefix, bridgeErr))
		} else {
			resolved[unique[0]] = strings.TrimSpace(bridged)
		}
	} else {
		var mu sync.Mutex
		var wg sync.WaitGroup
		for _, rawURL := range unique {
			wg.Add(1)
			go func(src string) {
				defer wg.Done()
				bridged, bridgeErr := arkAssetOverseasBridgeURL(bridgeCtx, src)
				if bridgeErr != nil {
					common.SysLog(fmt.Sprintf("%s proactive r2 bridge failed, continuing with cos: %v", logPrefix, bridgeErr))
					return
				}
				mu.Lock()
				resolved[src] = strings.TrimSpace(bridged)
				mu.Unlock()
			}(rawURL)
		}
		wg.Wait()
	}

	return rewriteDoubaoSignedCOSRefsMatchingInPlace(refs, func(ref doubaoContentRef) bool {
		return isProactiveOverseasBridgeKind(ref.kind)
	}, func(rawURL string) string {
		return resolved[rawURL]
	})
}

func doOverseasBridgeRequest(
	reqCtx context.Context,
	targetURL string,
	rawBytes []byte,
	logPrefix string,
	send func(wireBytes []byte) (*http.Response, error),
) (*http.Response, error) {
	if doubaoIsOverseasEndpoint == nil || !doubaoIsOverseasEndpoint(targetURL) || len(bytes.TrimSpace(rawBytes)) == 0 {
		return send(rawBytes)
	}
	var body map[string]any
	if err := common.Unmarshal(rawBytes, &body); err != nil {
		return send(rawBytes)
	}
	refs := collectDoubaoContentRefs(body)
	if len(refs) == 0 {
		return send(rawBytes)
	}

	slots := make([]relaycommon.ReferenceMediaSlot, 0, len(refs))
	for _, ref := range refs {
		slots = append(slots, relaycommon.ReferenceMediaSlot{
			Kind:    ref.kind,
			Ordinal: ref.ordinal,
			URLs:    []string{ref.sourceURL},
		})
	}

	wireBytes := rawBytes
	var preBridgedReplacements []service.OverseasReferenceReplacement
	if arkAssetLookupCachedOverseasURL != nil {
		if warm := rewriteDoubaoSignedCOSRefsInPlace(refs, func(rawURL string) string {
			if bridged, ok := arkAssetLookupCachedOverseasURL(reqCtx, rawURL); ok {
				return strings.TrimSpace(bridged)
			}
			return ""
		}); len(warm) > 0 {
			preBridgedReplacements = append(preBridgedReplacements, warm...)
		}
	}
	if proactive := proactiveBridgeDoubaoMediaRefs(reqCtx, refs, logPrefix); len(proactive) > 0 {
		preBridgedReplacements = append(preBridgedReplacements, proactive...)
		common.SysLog(fmt.Sprintf("%s proactively bridged %d media reference(s) to r2 edge", logPrefix, len(proactive)))
	}
	if len(preBridgedReplacements) > 0 {
		if updated, marshalErr := common.Marshal(body); marshalErr == nil {
			wireBytes = updated
			for _, rep := range preBridgedReplacements {
				relaycommon.AddReferenceSlotAlias(slots, rep.OriginalURL, rep.BridgedURL)
			}
		} else {
			preBridgedReplacements = nil
		}
	}

	resp, err := send(wireBytes)
	if err != nil || resp == nil || !isDoubaoPreGenerationBridgeStatus(resp.StatusCode) {
		return resp, err
	}

	peeked, readErr := io.ReadAll(io.LimitReader(resp.Body, doubaoOverseasInspectBodyLimit))
	if readErr != nil {
		_ = resp.Body.Close()
		return nil, readErr
	}

	apiErr := types.NewErrorWithStatusCode(errors.New(string(peeked)), types.ErrorCodeBadResponseStatusCode, resp.StatusCode)

	// 1. If upstream explicitly blames a bridged R2 URL, evict cache and fall back to COS immediately.
	if len(preBridgedReplacements) > 0 && service.ShouldInvalidateExplicitOverseasBridgeFailure(apiErr, preBridgedReplacements) {
		service.InvalidateOverseasReferenceReplacements(preBridgedReplacements)
		_ = resp.Body.Close()
		common.SysLog(fmt.Sprintf("%s download failed on r2 bridge, evicted cache and falling back to cos refs=%d", logPrefix, len(preBridgedReplacements)))
		return send(rawBytes)
	}

	// 2. If un-bridged COS references remain (e.g. cold image alongside bridged video, or degraded proactive bridge),
	// bridge the remaining COS inputs to R2 and retry once without reverting healthy R2 URLs back to COS.
	shouldRetryBridge := hasUnbridgedSignedCOSRef(refs) &&
		(service.ShouldBridgeOverseasReferenceTimeout(apiErr, slots) || service.IsUpstreamUnreadableMediaFetch(apiErr, slots))
	if arkAssetOverseasBridgeURL != nil && shouldRetryBridge {
		if replacements := rewriteDoubaoSignedCOSRefsInPlace(refs, func(rawURL string) string {
			bridged, bridgeErr := arkAssetOverseasBridgeURL(reqCtx, rawURL)
			if bridgeErr != nil {
				common.SysLog(fmt.Sprintf("%s r2 bridge failed: %v", logPrefix, bridgeErr))
				return ""
			}
			return strings.TrimSpace(bridged)
		}); len(replacements) > 0 {
			if bridgedBytes, marshalErr := common.Marshal(body); marshalErr == nil {
				_ = resp.Body.Close()
				common.SysLog(fmt.Sprintf("%s download timed out on cos, bridged %d reference(s) to r2 edge", logPrefix, len(replacements)))
				retryResp, retryErr := send(bridgedBytes)
				if retryErr != nil || retryResp == nil || !isDoubaoPreGenerationBridgeStatus(retryResp.StatusCode) {
					return retryResp, retryErr
				}
				retryPeeked, retryReadErr := io.ReadAll(io.LimitReader(retryResp.Body, doubaoOverseasInspectBodyLimit))
				if retryReadErr != nil {
					_ = retryResp.Body.Close()
					return nil, retryReadErr
				}
				retryAPIErr := types.NewErrorWithStatusCode(errors.New(string(retryPeeked)), types.ErrorCodeBadResponseStatusCode, retryResp.StatusCode)
				allBridged := append(append([]service.OverseasReferenceReplacement(nil), preBridgedReplacements...), replacements...)
				if service.ShouldInvalidateOverseasBridgeFailure(retryAPIErr, allBridged) {
					service.InvalidateOverseasReferenceReplacements(allBridged)
				}
				retryResp.Body = restoredReadCloser{
					Reader: io.MultiReader(bytes.NewReader(retryPeeked), retryResp.Body),
					Closer: retryResp.Body,
				}
				return retryResp, nil
			}
		}
	}

	// 3. Only when every reference in the request was pre-bridged (no external or un-bridged COS
	// refs remain) can a URL-less fetch/unreadable-media 400 safely blame R2 and fall back to COS once.
	if allDoubaoRefsBridged(refs, preBridgedReplacements) && service.ShouldInvalidateOverseasBridgeFailure(apiErr, preBridgedReplacements) {
		service.InvalidateOverseasReferenceReplacements(preBridgedReplacements)
		_ = resp.Body.Close()
		common.SysLog(fmt.Sprintf("%s media fetch failed on r2 bridge, evicted cache and falling back to cos refs=%d", logPrefix, len(preBridgedReplacements)))
		return send(rawBytes)
	}

	resp.Body = restoredReadCloser{
		Reader: io.MultiReader(bytes.NewReader(peeked), resp.Body),
		Closer: resp.Body,
	}
	return resp, nil
}

func (a *TaskAdaptor) doDirectOverseasTaskRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	targetURL, urlErr := a.BuildRequestURL(info)
	if urlErr != nil || requestBody == nil || doubaoIsOverseasEndpoint == nil || !doubaoIsOverseasEndpoint(targetURL) {
		return channel.DoTaskApiRequest(a, c, info, requestBody)
	}
	rawBytes, err := io.ReadAll(requestBody)
	if err != nil {
		return nil, err
	}
	reqCtx := context.Background()
	if c != nil && c.Request != nil {
		reqCtx = c.Request.Context()
	}
	return doOverseasBridgeRequest(reqCtx, targetURL, rawBytes, "doubao direct task", func(wireBytes []byte) (*http.Response, error) {
		return channel.DoTaskApiRequest(a, c, info, bytes.NewReader(wireBytes))
	})
}

func rewriteDoubaoSignedCOSRefsInPlace(refs []doubaoContentRef, resolver func(rawURL string) string) []service.OverseasReferenceReplacement {
	return rewriteDoubaoSignedCOSRefsMatchingInPlace(refs, nil, resolver)
}

func rewriteDoubaoSignedCOSRefsMatchingInPlace(refs []doubaoContentRef, match func(doubaoContentRef) bool, resolver func(rawURL string) string) []service.OverseasReferenceReplacement {
	if len(refs) == 0 || resolver == nil {
		return nil
	}
	resolved := make(map[string]string)
	var replacements []service.OverseasReferenceReplacement
	for i := range refs {
		if match != nil && !match(refs[i]) {
			continue
		}
		sourceURL := strings.TrimSpace(refs[i].sourceURL)
		if !service.IsSignedCOSTransientReferenceURL(sourceURL) {
			continue
		}
		bridged, seen := resolved[sourceURL]
		if !seen {
			bridged = strings.TrimSpace(resolver(sourceURL))
			resolved[sourceURL] = bridged
		}
		if bridged != "" && bridged != sourceURL {
			refs[i].mediaMap["url"] = bridged
			refs[i].sourceURL = bridged
			replacements = append(replacements, service.OverseasReferenceReplacement{
				OriginalURL: sourceURL,
				BridgedURL:  bridged,
			})
		}
	}
	return replacements
}
