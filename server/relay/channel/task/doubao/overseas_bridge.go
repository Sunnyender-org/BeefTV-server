package doubao

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const doubaoOverseasInspectBodyLimit = 1 << 20

var doubaoIsOverseasEndpoint = service.IsOverseasUpstreamEndpoint

type doubaoContentRef struct {
	mediaMap  map[string]any
	kind      string
	assetType string
	sourceURL string
	ordinal   int
}

func collectDoubaoContentRefs(body map[string]any) []doubaoContentRef {
	items, _ := body["content"].([]any)
	if len(items) == 0 {
		return nil
	}
	kindCounts := make(map[string]int)
	var refs []doubaoContentRef
	for _, rawItem := range items {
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
			mediaMap:  mediaMap,
			kind:      kind,
			assetType: assetType,
			sourceURL: sourceURL,
			ordinal:   kindCounts[kind],
		})
	}
	if dubbing, _ := body["dubbing_config"].(map[string]any); dubbing != nil {
		if sub, _ := dubbing["custom_subtitle"].(map[string]any); sub != nil {
			if sourceURL, _ := sub["url"].(string); strings.TrimSpace(sourceURL) != "" {
				kindCounts["subtitle"]++
				refs = append(refs, doubaoContentRef{
					mediaMap:  sub,
					kind:      "subtitle",
					assetType: "Subtitle",
					sourceURL: strings.TrimSpace(sourceURL),
					ordinal:   kindCounts["subtitle"],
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
	var warmReplacements []service.OverseasReferenceReplacement
	if arkAssetLookupCachedOverseasURL != nil {
		if replacements := rewriteDoubaoSignedCOSRefsInPlace(refs, func(rawURL string) string {
			if bridged, ok := arkAssetLookupCachedOverseasURL(reqCtx, rawURL); ok {
				return strings.TrimSpace(bridged)
			}
			return ""
		}); len(replacements) > 0 {
			if updated, marshalErr := common.Marshal(body); marshalErr == nil {
				wireBytes = updated
				warmReplacements = replacements
				for _, rep := range replacements {
					relaycommon.AddReferenceSlotAlias(slots, rep.OriginalURL, rep.BridgedURL)
				}
			}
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
	if len(warmReplacements) > 0 && service.ShouldInvalidateOverseasBridgeFailure(apiErr, warmReplacements) {
		service.InvalidateOverseasReferenceReplacements(warmReplacements)
		_ = resp.Body.Close()
		common.SysLog(fmt.Sprintf("%s download failed on cached r2 bridge, evicted cache and falling back to cos refs=%d", logPrefix, len(warmReplacements)))
		return send(rawBytes)
	}

	if arkAssetOverseasBridgeURL != nil && service.ShouldBridgeOverseasReferenceTimeout(apiErr, slots) {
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
				allBridged := append(append([]service.OverseasReferenceReplacement(nil), warmReplacements...), replacements...)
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
	if len(refs) == 0 || resolver == nil {
		return nil
	}
	resolved := make(map[string]string)
	var replacements []service.OverseasReferenceReplacement
	for i := range refs {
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
