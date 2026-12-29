package service

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

// Supplier mappings never grant access across the server-validated market.
// Unsupported options remain eligible on the existing routes, before priority
// selection or any billable submission occurs.
func wandVideoAllowsRequest(c *gin.Context, name string, ch *model.Channel) (handled, allowed bool) {
	if ch.Type != constant.ChannelTypeTencent {
		return false, false
	}
	upstream, ok := rc.ResolveModelMappingChain(name, ch.GetModelMapping())
	if !ok || !rc.IsVODVegaUpstream(upstream) {
		return false, false
	}
	version := rc.WandVideoVersion(name, upstream)
	if version == "" || c == nil || c.Request == nil {
		return true, false
	}
	if scope := c.GetString("token_site_scope"); scope != model.WalletMarketEnterprise && scope != model.WalletMarketGlobal {
		return true, false
	}
	var raw map[string]any
	if rc.UnmarshalVideoRequest(c, &raw) != nil {
		return true, false
	}
	meta, _ := raw["metadata"].(map[string]any)
	if rc.IsWandSeedanceVersion(version) || rc.IsWandVega15LiteVersion(version) {
		if rc.IsWandVega15LiteVersion(version) {
			if op, err := rc.VideoOperation(raw); err != nil || op == "draft_to_final" {
				return true, false
			}
		} else if !rc.IsWandSeedance25Version(version) {
			if op, err := rc.VideoOperation(raw); err != nil || op == "edit" || op == "inpaint" || op == "replace_element" || op == "style_transfer" || op == "extend" || op == "draft_to_final" {
				return true, false
			}
		} else if rc.IsWandSeedance25FlashVersion(version) {
			if op, err := rc.VideoOperation(raw); err != nil || op == "draft_to_final" {
				return true, false
			}
		}
		if spec, ok := rc.RequestVideoCapability(c, &rc.RelayInfo{OriginModelName: name, UsingGroup: "企业", WalletMarket: model.WalletMarketEnterprise}); ok {
			_ = rc.NormalizeSeedanceOperation(spec, raw)
		}
		eff, err := rc.ParseSeedanceEffective(raw)
		if err != nil || rc.ValidateWandProOptions(version, eff) != nil {
			return true, false
		}
		if eff.HasDraftTask() {
			draftID := strings.ToLower(strings.TrimSpace(*eff.DraftTaskID))
			if strings.HasPrefix(draftID, "cgt-") {
				return true, false
			}
			return true, true
		}
		for _, item := range eff.Items {
			kind, _ := item["type"].(string)
			if kind == "text" {
				continue
			}
			media, _ := item[kind].(map[string]any)
			source, _ := media["url"].(string)
			if !wandReferenceSource(kind, source) {
				return true, false
			}
		}
		refs := wandSeedanceReferences(eff)
		if eff.OmniReferenceTaskType != nil && *eff.OmniReferenceTaskType == "edit" {
			if _, err := WandEditVideoReferenceBilling(c, version, refs); err != nil {
				return true, false
			}
			return true, true
		}
		if _, err := WandVideoReferenceBilling(c, version, refs); err != nil {
			return true, false
		}
		return true, true
	}
	// Lite mappings use only controls documented in the supplier guide. Raw
	// references stay on the original route when their semantics differ.
	for _, obj := range []map[string]any{raw, meta} {
		for _, key := range []string{"seed", "middle_image_url", "middle_frame_time", "target_audio_url", "callback_url"} {
			if v, exists := obj[key]; exists && v != nil {
				return true, false
			}
		}
		// BeefTV sends these explicitly. They match VOD's moderated,
		// asynchronous task contract; non-default values require another route.
		for key, supported := range map[string]bool{"enable_safety_checker": true, "sync_mode": false} {
			if value, exists := obj[key]; exists && value != nil {
				if actual, ok := value.(bool); !ok || actual != supported {
					return true, false
				}
			}
		}
	}
	if version == "1.0-lite" {
		for _, obj := range []map[string]any{raw, meta} {
			for _, key := range []string{"image", "image_url", "input_image", "input_reference", "first_frame_url", "last_frame_url", "end_image_url"} {
				if source, ok := obj[key].(string); ok && strings.HasPrefix(source, "data:") && !strings.HasPrefix(source, "data:image/") {
					return true, false
				}
			}
		}
		// No local prompt ceiling: VOD documents no length for this call and has
		// accepted long prompts, so the supplier stays the judge of its own limit.
		// A rejected create is reported to the caller instead of being guessed here.
		for _, obj := range []map[string]any{raw, meta} {
			for _, key := range []string{"reference_conditions", "target_audio", "audio_url"} {
				if v, exists := obj[key]; exists && v != nil {
					return true, false
				}
			}
		}
		// prompt_expansion_mode is a fal dial, not a supplier capability: VOD
		// only has EnhancePrompt on/off, so every accepted mode keeps the
		// mapping. It must never decide the supplier by itself.
		refs, err := wandH3References(raw, meta)
		if err != nil {
			return true, false
		}
		if len(refs) > 0 {
			if _, err := WandVideoReferenceBilling(c, version, refs); err != nil {
				return true, false
			}
		}
	}
	return true, wandReferencesCompatible(raw, version) && wandReferencesCompatible(meta, version)
}

// Admission measures the same grouped arrays or content used by the H3 builder.
// Keep its top-level precedence and reject ambiguous aliases before any IO.
func wandH3References(raw, meta map[string]any) ([]map[string]string, error) {
	var refs []map[string]string
	value := func(key string) any {
		if v, exists := raw[key]; exists {
			return v
		}
		return meta[key]
	}
	for _, field := range []struct {
		category string
		keys     []string
	}{
		{"Image", []string{"reference_image_urls", "reference_images", "image_urls", "images"}},
		{"Video", []string{"reference_video_urls", "reference_videos", "video_urls"}},
		{"Audio", []string{"reference_audio_urls", "audio_urls"}},
	} {
		seen := false
		for _, key := range field.keys {
			v := value(key)
			if v == nil {
				continue
			}
			if seen {
				return nil, fmt.Errorf("reference aliases cannot be combined")
			}
			seen = true
			items, ok := v.([]any)
			if !ok {
				return nil, fmt.Errorf("reference arrays are required")
			}
			for _, item := range items {
				source, ok := item.(string)
				if !ok {
					obj, _ := item.(map[string]any)
					source, _ = obj["url"].(string)
				}
				if source == "" {
					return nil, fmt.Errorf("reference URL is required")
				}
				refs = append(refs, map[string]string{"Category": field.category, "Url": source})
			}
		}
	}
	if v := value("content"); v != nil {
		if len(refs) > 0 {
			return nil, fmt.Errorf("content and reference arrays cannot be combined")
		}
		items, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("content must be an array")
		}
		for _, v := range items {
			item, ok := v.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("invalid reference item")
			}
			kind, _ := item["type"].(string)
			if kind == "text" {
				continue
			}
			category := map[string]string{"image_url": "Image", "video_url": "Video", "audio_url": "Audio"}[kind]
			if category == "" || item["role"] == "first_frame" || item["role"] == "last_frame" {
				return nil, fmt.Errorf("unsupported H3 reference item")
			}
			source, _ := item[kind].(string)
			if obj, ok := item[kind].(map[string]any); ok {
				source, _ = obj["url"].(string)
			}
			if source == "" {
				return nil, fmt.Errorf("reference URL is required")
			}
			refs = append(refs, map[string]string{"Category": category, "Url": source})
		}
	}
	return refs, nil
}

func wandReferencesCompatible(value any, version string) bool {
	switch v := value.(type) {
	case map[string]any:
		kind, _ := v["type"].(string)
		if kind == "file" || kind == "link" {
			return false
		}
		for key, item := range v {
			if key == "prompt" || key == "text" {
				continue
			}
			if !wandReferencesCompatible(item, version) {
				return false
			}
		}
	case []any:
		for _, item := range v {
			if !wandReferencesCompatible(item, version) {
				return false
			}
		}
	case string:
		if strings.HasPrefix(v, "data:image/") || strings.HasPrefix(v, "data:video/mp4;base64,") || strings.HasPrefix(v, "data:audio/") {
			return true
		}
		if strings.HasPrefix(v, "data:") || strings.HasPrefix(v, "asset://") {
			return false
		}
	}
	return true
}

func wandReferenceSource(kind, source string) bool {
	if strings.HasPrefix(source, "https://") || strings.HasPrefix(source, "http://") {
		return true
	}
	prefix := map[string]string{"image_url": "data:image/", "video_url": "data:video/", "audio_url": "data:audio/"}[kind]
	return prefix != "" && strings.HasPrefix(source, prefix)
}

func wandSeedanceReferences(eff rc.SeedanceEffective) []map[string]string {
	var refs []map[string]string
	for _, item := range eff.Items {
		kind, _ := item["type"].(string)
		category := map[string]string{"image_url": "Image", "video_url": "Video", "audio_url": "Audio"}[kind]
		if category == "" {
			continue
		}
		media, _ := item[kind].(map[string]any)
		source, _ := media["url"].(string)
		refs = append(refs, map[string]string{"Category": category, "Url": source})
	}
	return refs
}
