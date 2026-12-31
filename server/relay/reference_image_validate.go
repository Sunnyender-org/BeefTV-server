package relay

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const videoSubmitDeferredDispatchKey = "video_submit_deferred_dispatch"

func isVideoReferenceAttributionPlatform(platform constant.TaskPlatform) bool {
	switch platform {
	case constant.TaskPlatformFalUpscale, constant.TaskPlatformArkSeedAudio, constant.TaskPlatformManagedAudio,
		constant.TaskPlatformTokenHub3D, constant.TaskPlatformArkSeed3D,
		constant.TaskPlatformSuno, constant.TaskPlatformMidjourney,
		constant.TaskPlatformGptImage, constant.TaskPlatformPresentation,
		constant.TaskPlatformOnlineImage, constant.TaskPlatformSyncImage:
		return false
	default:
		return true
	}
}

// Reject sources that a cloud provider cannot read before media probes or quota
// reservation. This is a literal-address check, not a DNS or download policy.
func validateSeedanceReferenceURLs(c *gin.Context, info *relaycommon.RelayInfo) error {
	spec, ok := relaycommon.RequestVideoCapability(c, info)
	if !ok || spec.Payload != "seedance" {
		return nil
	}
	var raw map[string]any
	if err := relaycommon.UnmarshalVideoRequest(c, &raw); err != nil {
		return err
	}
	eff, err := relaycommon.ParseSeedanceEffective(raw)
	if err != nil {
		return err
	}
	labels := map[string]string{"image_url": "图片", "video_url": "视频", "audio_url": "音频"}
	counts := map[string]int{}
	for _, item := range eff.Items {
		kind, _ := item["type"].(string)
		label, mediaItem := labels[kind]
		if !mediaItem {
			continue
		}
		counts[kind]++
		media, _ := item[kind].(map[string]any)
		rawURL, _ := media["url"].(string)
		if seedanceReferenceHasLocalHost(rawURL) {
			return fmt.Errorf("第 %d 个参考%s使用了本机或内网地址，云端服务无法读取；请先上传素材或提供公网链接", counts[kind], label)
		}
	}
	return nil
}

func seedanceReferenceHasLocalHost(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false // Inline data and opaque provider assets retain their contract.
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "localhost" || host == "localhost.localdomain" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	host, _, _ = strings.Cut(host, "%") // IPv6 literals may include an interface zone.
	ip := common.ParseIP(host)
	if ip == nil {
		return false // Never resolve a domain as part of admission.
	}
	// Reuse the download policy's private/reserved address classification without
	// its operator-configured allowlists or DNS resolution.
	if !(&common.SSRFProtection{}).IsIPAccessAllowed(ip) {
		return true
	}
	// Shared address space (including Tailscale peers) is not public Internet.
	v4 := ip.To4()
	return v4 != nil && v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127
}

func orderedRequestReferenceImages(c *gin.Context, info *relaycommon.RelayInfo) []relaycommon.VideoContentItem {
	if c == nil || c.Request == nil {
		return nil
	}
	var raw map[string]any
	if err := relaycommon.UnmarshalVideoRequest(c, &raw); err != nil {
		return nil
	}
	if spec, hasSpec := relaycommon.RequestVideoCapability(c, info); hasSpec && spec.Payload == "seedance" {
		return relaycommon.OrderedSeedanceReferenceImages(raw)
	}
	return relaycommon.OrderedVideoReferenceImages(raw)
}

// validateInlineVideoReferenceImageDimensions inspects already-in-memory inline
// data:image/*;base64,... headers only (zero outbound network I/O) before quota
// reservation. Remote HTTP(S) URLs pass straight to upstream; if upstream
// rejects them for dimensions, attributeVideoReferenceImageDimensionRejection
// performs reactive slot attribution on the failure path only.
func validateInlineVideoReferenceImageDimensions(c *gin.Context, info *relaycommon.RelayInfo) error {
	spec, hasSpec := relaycommon.RequestVideoCapability(c, info)
	if !hasSpec {
		return nil
	}
	bounds, hasBounds := relaycommon.ReferenceImageBoundsForSpec(spec)
	if !hasBounds {
		return nil
	}
	items := orderedRequestReferenceImages(c, info)
	for slotIndex, item := range items {
		trimmed := strings.TrimSpace(item.URL)
		if !strings.HasPrefix(trimmed, "data:image/") {
			continue
		}
		cfg, ok := relaycommon.DecodeReferenceImageConfigWithClient(context.Background(), trimmed, nil, nil)
		if !ok {
			continue
		}
		if reason := relaycommon.CheckReferenceImageDimensions(cfg, bounds); reason != "" {
			return &relaycommon.ReferenceAssetPrepError{
				Kind:    "image",
				Ordinal: slotIndex + 1,
				Role:    item.Role,
				Err:     errors.New(reason),
			}
		}
	}
	return nil
}

func requestHasNonImageReferenceMedia(raw map[string]any, isSeedance bool) bool {
	if len(raw) == 0 {
		return false
	}
	if isSeedance {
		if eff, err := relaycommon.ParseSeedanceEffective(raw); err == nil {
			for _, item := range eff.Items {
				kind, _ := item["type"].(string)
				if kind == "video_url" || kind == "audio_url" {
					return true
				}
			}
		}
		return false
	}
	if items, present, err := relaycommon.ParseVideoContent(raw); present && err == nil {
		for _, item := range items {
			if item.Kind == "video_url" || item.Kind == "audio_url" {
				return true
			}
		}
		return false
	}
	meta, _ := raw["metadata"].(map[string]any)
	for _, container := range []map[string]any{raw, meta} {
		for _, key := range []string{"reference_video_urls", "reference_videos", "video_urls", "video_url", "reference_audio_urls", "reference_audios", "audio_urls", "audio_url"} {
			if v, ok := container[key]; ok && v != nil {
				switch typed := v.(type) {
				case string:
					if strings.TrimSpace(typed) != "" {
						return true
					}
				case []any:
					if len(typed) > 0 {
						return true
					}
				}
			}
		}
		if conds, ok := container["reference_conditions"].([]any); ok {
			for _, entry := range conds {
				item, ok := entry.(map[string]any)
				if !ok {
					continue
				}
				kind, _ := item["type"].(string)
				if kind == "video" || kind == "audio" || kind == "video_url" || kind == "audio_url" {
					return true
				}
			}
		}
	}
	return false
}

func hasNonEmptyFieldValue(v any) bool {
	if v == nil {
		return false
	}
	switch typed := v.(type) {
	case string:
		return strings.TrimSpace(typed) != ""
	case []any:
		return len(typed) > 0
	case map[string]any:
		return len(typed) > 0
	default:
		return true
	}
}

// isSingleCanonicalImageArrayRequest positively verifies that raw supplies
// images solely via the single plain array key arrayField (with matching length
// and zero competing/role image keys that could reorder canonical slots).
func isSingleCanonicalImageArrayRequest(raw map[string]any, arrayField string, expectedLen int) bool {
	if len(raw) == 0 || arrayField == "" || expectedLen <= 0 {
		return false
	}
	meta, _ := raw["metadata"].(map[string]any)
	// Reject any canonical content or role/auxiliary image field that reorders indices.
	for _, container := range []map[string]any{raw, meta} {
		if len(container) == 0 {
			continue
		}
		for _, otherKey := range []string{
			"content", "frame_images", "image_list", "image_with_roles", "images_list", "prompt_image",
			"reference_conditions", "image", "image_url", "first_frame", "first_frame_url", "first_frame_image",
			"last_frame", "last_frame_url", "last_frame_image", "middle_image_url", "input_reference",
		} {
			if v, ok := container[otherKey]; ok && hasNonEmptyFieldValue(v) {
				return false
			}
		}
	}
	matchedArrLen := -1
	for _, container := range []map[string]any{raw, meta} {
		if len(container) == 0 {
			continue
		}
		for _, arrKey := range []string{"reference_image_urls", "reference_images", "image_urls", "images"} {
			v, ok := container[arrKey]
			if !ok || !hasNonEmptyFieldValue(v) {
				continue
			}
			if arrKey != arrayField || matchedArrLen >= 0 {
				return false
			}
			arr, ok := v.([]any)
			if !ok {
				return false
			}
			matchedArrLen = len(arr)
		}
	}
	return matchedArrLen == expectedLen
}

func isUniformCanonicalImageOrder(raw map[string]any, isSeedance bool, expectedLen int) bool {
	if expectedLen <= 1 || isSeedance {
		return expectedLen > 0
	}
	for _, arrKey := range []string{"reference_image_urls", "reference_images", "image_urls", "images"} {
		if isSingleCanonicalImageArrayRequest(raw, arrKey, expectedLen) {
			return true
		}
	}
	return false
}

// attributeVideoReferenceImageDimensionRejection runs ONLY after upstream
// rejects a submission with a reference-image dimension/resolution error. It
// bounds-checks the submitted reference images reactively to identify the exact
// 1-based slot (@图片N) with zero overhead on the happy path.
// Deferred and batch dispatchers carry a frozen provider-native payload whose
// image order can differ from client slots; they skip probing and localize the
// ceiling without guessing a slot number.
func attributeVideoReferenceImageDimensionRejection(c *gin.Context, info *relaycommon.RelayInfo, responseBody []byte) (string, bool) {
	dimErr, matched := relaycommon.ParseReferenceImageDimensionError(string(responseBody))
	if !matched || c == nil || c.Request == nil {
		return "", false
	}
	var raw map[string]any
	if err := relaycommon.UnmarshalVideoRequest(c, &raw); err != nil {
		return "", false
	}
	spec, hasSpec := relaycommon.RequestVideoCapability(c, info)
	isSeedance := hasSpec && spec.Payload == "seedance"
	var items []relaycommon.VideoContentItem
	if isSeedance {
		items = relaycommon.OrderedSeedanceReferenceImages(raw)
	} else {
		items = relaycommon.OrderedVideoReferenceImages(raw)
	}
	if len(items) == 0 {
		return "", false
	}
	// Deferred / batch senders hold the frozen outbound provider body rather than
	// the original client request, so slot ordinals may be reordered by adapters.
	if c.GetBool(videoSubmitDeferredDispatchKey) || c.GetBool(service.VideoBatchDispatchContextKey) {
		if !dimErr.HasImageContext {
			return "", false
		}
		return relaycommon.FormatReferenceAssetPrepError(c, info, &relaycommon.ReferenceAssetPrepError{
			Kind:    "image",
			Ordinal: 0,
			Err:     errors.New(dimErr.Message),
		}), true
	}
	// Already attributed by upstream anchored label ("reference image #4: ...")
	// within submitted image bounds: localize with zero outbound HTTP probing
	// when the request uses a single uniform canonical image order.
	if dimErr.SlotOrdinal > 0 && !dimErr.SlotFromArray && dimErr.SlotOrdinal <= len(items) && isUniformCanonicalImageOrder(raw, isSeedance, len(items)) {
		return relaycommon.FormatReferenceAssetPrepError(c, info, &relaycommon.ReferenceAssetPrepError{
			Kind:    "image",
			Ordinal: dimErr.SlotOrdinal,
			Role:    items[dimErr.SlotOrdinal-1].Role,
			Err:     errors.New(dimErr.Message),
		}), true
	}
	if !dimErr.HasImageContext && requestHasNonImageReferenceMedia(raw, isSeedance) {
		return "", false
	}
	// FastAPI array loc (e.g. ["body","reference_image_urls",3]) names the exact
	// 1-based slot directly when verified to be the sole canonical image array.
	if dimErr.SlotOrdinal > 0 && dimErr.SlotFromArray && dimErr.SlotOrdinal <= len(items) && isSingleCanonicalImageArrayRequest(raw, dimErr.SlotArrayField, len(items)) {
		return relaycommon.FormatReferenceAssetPrepError(c, info, &relaycommon.ReferenceAssetPrepError{
			Kind:    "image",
			Ordinal: dimErr.SlotOrdinal,
			Role:    items[dimErr.SlotOrdinal-1].Role,
			Err:     errors.New(dimErr.Message),
		}), true
	}

	uniqueSources := make([]string, 0, len(items))
	uniqueIdx := make(map[string]int, len(items))
	for _, item := range items {
		if _, exists := uniqueIdx[item.URL]; !exists {
			uniqueIdx[item.URL] = len(uniqueSources)
			uniqueSources = append(uniqueSources, item.URL)
		}
	}
	reasons := make([]string, len(uniqueSources))
	decoded := make([]bool, len(uniqueSources))
	if client, policy, cleanup, err := relaycommon.NewSafeReferenceImageProbeClient(); err == nil {
		defer cleanup()
		overallCtx, cancel := context.WithTimeout(c.Request.Context(), 2500*time.Millisecond)
		defer cancel()

		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup
		for i, src := range uniqueSources {
			select {
			case sem <- struct{}{}:
			case <-overallCtx.Done():
				break
			}
			if overallCtx.Err() != nil {
				break
			}
			wg.Add(1)
			go func(idx int, source string) {
				defer wg.Done()
				defer func() { <-sem }()
				if cfg, ok := relaycommon.DecodeReferenceImageConfigWithClient(overallCtx, source, client, policy); ok {
					decoded[idx] = true
					reasons[idx] = relaycommon.CheckReferenceImageDimensions(cfg, dimErr.Bounds)
				}
			}(i, src)
		}
		wg.Wait()
	}
	for slotIndex, item := range items {
		if reason := reasons[uniqueIdx[item.URL]]; reason != "" {
			return relaycommon.FormatReferenceAssetPrepError(c, info, &relaycommon.ReferenceAssetPrepError{
				Kind:    "image",
				Ordinal: slotIndex + 1,
				Role:    item.Role,
				Err:     errors.New(reason),
			}), true
		}
	}
	// If every submitted reference image decoded cleanly and satisfied the parsed
	// bounds, do not blame reference images for an unrelated upstream rejection.
	anyUndecoded := false
	for _, ok := range decoded {
		if !ok {
			anyUndecoded = true
			break
		}
	}
	if !dimErr.HasImageContext || !anyUndecoded {
		return "", false
	}
	return relaycommon.FormatReferenceAssetPrepError(c, info, &relaycommon.ReferenceAssetPrepError{
		Kind:    "image",
		Ordinal: 0,
		Err:     errors.New(dimErr.Message),
	}), true
}
