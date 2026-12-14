package common

import (
	"fmt"
	"strings"

	core "github.com/QuantumNous/new-api/common"
)

// SeedanceEffective is the single owner of Seedance field precedence:
// top-level beats metadata; 0/false are kept; JSON null falls through;
// empty strings do not fall through. Content key presence (including null/[])
// replaces metadata.content and legacy images.
type SeedanceEffective struct {
	Duration              *int
	Resolution            *string
	Ratio                 *string
	OmniReferenceTaskType *string
	OutputFormat          *string
	CallbackURL           *string
	SafetyIdentifier      *string
	ServiceTier           *string
	GenerateAudio         *bool
	ReturnLastFrame       *bool
	Watermark             *bool
	CameraFixed           *bool
	Draft                 *bool
	DraftTaskID           *string
	Priority              *int
	ExecutionExpiresAfter *int
	Seed                  *int
	Frames                *int
	Tools                 []string
	Items                 []map[string]any
	MetadataModel         bool
	imageLabels           []string
}

func ParseSeedanceEffective(raw map[string]any) (SeedanceEffective, error) {
	var eff SeedanceEffective
	if raw == nil {
		return eff, nil
	}
	meta := seedanceMetadata(raw)
	if meta != nil {
		if _, ok := meta["model"]; ok {
			eff.MetadataModel = true
		}
	}
	if v, ok := firstPresent(raw, nil, "seconds"); ok {
		n, err := ParseVideoInt(v)
		if err != nil {
			return eff, err
		}
		eff.Duration = &n
	} else if v, ok := FirstVideoField(raw, nil, "duration"); ok {
		n, err := ParseVideoInt(v)
		if err != nil {
			return eff, err
		}
		eff.Duration = &n
	} else if meta != nil {
		for _, key := range []string{"duration", "duration_seconds", "seconds"} {
			v, exists := meta[key]
			if !exists || v == nil {
				continue
			}
			n, err := ParseVideoInt(v)
			if err != nil {
				return eff, err
			}
			if eff.Duration != nil && *eff.Duration != n {
				return eff, fmt.Errorf("conflicting duration fields in metadata")
			}
			val := n
			eff.Duration = &val
		}
	}
	eff.Resolution = optionalString(firstPresent(raw, meta, "resolution"))
	eff.Ratio = optionalString(FirstVideoField(raw, meta, "ratio"))
	if eff.Ratio == nil {
		if rawSize := optionalString(firstPresent(raw, meta, "size")); rawSize != nil {
			if derived := AspectRatioFromVideoSize(*rawSize); derived != "" {
				eff.Ratio = &derived
			}
		}
	}
	eff.OmniReferenceTaskType = optionalString(firstPresent(raw, meta, "omni_reference_task_type"))
	eff.OutputFormat = optionalString(firstPresent(raw, meta, "output_format"))
	eff.CallbackURL = optionalString(firstPresent(raw, meta, "callback_url"))
	eff.SafetyIdentifier = optionalString(firstPresent(raw, meta, "safety_identifier"))
	eff.ServiceTier = optionalString(firstPresent(raw, meta, "service_tier"))
	if v, ok := firstPresent(raw, meta, "generate_audio"); ok {
		b, err := parseVideoBool(v)
		if err != nil {
			return eff, err
		}
		eff.GenerateAudio = &b
	}
	if v, ok := firstPresent(raw, meta, "return_last_frame"); ok {
		b, err := parseVideoBool(v)
		if err != nil {
			return eff, err
		}
		eff.ReturnLastFrame = &b
	}
	if v, ok := firstPresent(raw, meta, "watermark"); ok {
		b, err := parseVideoBool(v)
		if err != nil {
			return eff, err
		}
		eff.Watermark = &b
	}
	if v, ok := firstPresent(raw, meta, "camera_fixed"); ok {
		b, err := parseVideoBool(v)
		if err != nil {
			return eff, err
		}
		eff.CameraFixed = &b
	}
	if v, ok := firstPresent(raw, meta, "draft"); ok {
		b, err := parseVideoBool(v)
		if err != nil {
			return eff, err
		}
		eff.Draft = &b
	}
	if v, ok := firstPresent(raw, meta, "draft_task_id"); ok {
		s, ok := v.(string)
		if !ok || strings.TrimSpace(s) == "" {
			return eff, fmt.Errorf("draft_task_id must be a non-empty string")
		}
		trimmed := strings.TrimSpace(s)
		eff.DraftTaskID = &trimmed
	}
	if v, ok := firstPresent(raw, meta, "priority"); ok {
		n, err := ParseVideoInt(v)
		if err != nil {
			return eff, err
		}
		eff.Priority = &n
	}
	if v, ok := firstPresent(raw, meta, "execution_expires_after"); ok {
		n, err := ParseVideoInt(v)
		if err != nil {
			return eff, err
		}
		eff.ExecutionExpiresAfter = &n
	}
	if v, ok := firstPresent(raw, meta, "seed"); ok {
		n, err := ParseVideoInt(v)
		if err != nil {
			return eff, err
		}
		eff.Seed = &n
	}
	if v, ok := firstPresent(raw, meta, "frames"); ok {
		n, err := ParseVideoInt(v)
		if err != nil {
			return eff, err
		}
		eff.Frames = &n
	}
	if v, ok := firstPresent(raw, meta, "tools"); ok {
		tools, err := parseToolTypes(v)
		if err != nil {
			return eff, err
		}
		eff.Tools = tools
	}
	items, err := seedanceContentItems(raw, meta)
	if err != nil {
		return eff, err
	}
	eff.Items, eff.imageLabels, err = normalizeSeedanceImageRoles(items)
	if err != nil {
		return eff, err
	}
	for _, item := range eff.Items {
		if item["type"] != "draft_task" {
			continue
		}
		dt, ok := item["draft_task"].(map[string]any)
		if !ok {
			return eff, fmt.Errorf("draft_task content item requires draft_task object")
		}
		id, ok := dt["id"].(string)
		trimmed := strings.TrimSpace(id)
		if !ok || trimmed == "" {
			return eff, fmt.Errorf("draft_task.id must be a non-empty string")
		}
		if eff.DraftTaskID != nil && *eff.DraftTaskID != trimmed {
			return eff, fmt.Errorf("conflicting draft_task_id")
		}
		eff.DraftTaskID = &trimmed
	}
	return eff, nil
}

func (e SeedanceEffective) HasDraftTask() bool {
	return e.DraftTaskID != nil && strings.TrimSpace(*e.DraftTaskID) != ""
}

func (e SeedanceEffective) MediaCounts() (images, videos, audios int, firstFrame, lastFrame bool) {
	for _, item := range e.Items {
		switch item["type"] {
		case "image_url":
			images++
			if item["role"] == "first_frame" {
				firstFrame = true
			}
			if item["role"] == "last_frame" {
				lastFrame = true
			}
		case "video_url":
			videos++
		case "audio_url":
			audios++
		}
	}
	return images, videos, audios, firstFrame, lastFrame
}

func (e SeedanceEffective) HasMedia() bool {
	images, videos, audios, _, _ := e.MediaCounts()
	return images > 0 || videos > 0 || audios > 0
}

func SeedanceRawFromSubmit(req TaskSubmitReq) map[string]any {
	raw := map[string]any{}
	if req.Model != "" {
		raw["model"] = req.Model
	}
	if req.Prompt != "" {
		raw["prompt"] = req.Prompt
	}
	if req.Seconds != "" {
		raw["seconds"] = req.Seconds
	}
	if req.durationProvided {
		raw["duration"] = req.Duration
	}
	if req.Resolution != nil {
		raw["resolution"] = *req.Resolution
	}
	if req.Ratio != nil {
		raw["ratio"] = *req.Ratio
	}
	if req.AspectRatio != nil {
		raw["aspect_ratio"] = *req.AspectRatio
	}
	if req.Size != "" {
		raw["size"] = req.Size
	}
	if req.DraftTaskID != "" {
		raw["draft_task_id"] = req.DraftTaskID
	}
	if req.Image != "" {
		raw["image"] = req.Image
	}
	if len(req.Images) > 0 {
		images := make([]any, len(req.Images))
		for i, url := range req.Images {
			images[i] = url
		}
		raw["images"] = images
	}
	if req.Metadata != nil {
		raw["metadata"] = req.Metadata
	}
	if req.Content != nil {
		var content any
		_ = core.Unmarshal(req.Content, &content)
		raw["content"] = content
	}
	return raw
}

func seedanceMetadata(raw map[string]any) map[string]any {
	switch meta := raw["metadata"].(type) {
	case map[string]any:
		return meta
	case string:
		if strings.TrimSpace(meta) == "" {
			return nil
		}
		var obj map[string]any
		if err := core.UnmarshalJsonStr(meta, &obj); err == nil {
			return obj
		}
	}
	return nil
}

func firstPresent(raw, meta map[string]any, key string) (any, bool) {
	if raw != nil {
		if value, ok := raw[key]; ok && value != nil {
			return value, true
		}
	}
	if meta != nil {
		if value, ok := meta[key]; ok && value != nil {
			return value, true
		}
	}
	return nil, false
}

func optionalString(value any, ok bool) *string {
	if !ok {
		return nil
	}
	s, _ := value.(string)
	return &s
}

func parseVideoBool(v any) (bool, error) {
	switch b := v.(type) {
	case bool:
		return b, nil
	case string:
		switch strings.ToLower(strings.TrimSpace(b)) {
		case "true":
			return true, nil
		case "false":
			return false, nil
		}
	}
	return false, fmt.Errorf("invalid boolean")
}

func parseToolTypes(v any) ([]string, error) {
	items, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("invalid tools")
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		obj, _ := item.(map[string]any)
		typ, _ := obj["type"].(string)
		out = append(out, typ)
	}
	return out, nil
}

func seedanceContentItems(raw, meta map[string]any) ([]map[string]any, error) {
	if raw != nil {
		if value, ok := raw["content"]; ok {
			return decodeContentItems(value)
		}
	}
	if meta != nil {
		if value, ok := meta["content"]; ok {
			return decodeContentItems(value)
		}
	}
	items, _, _, err := collectLegacySeedanceItems(raw)
	if err != nil {
		return nil, err
	}
	for _, kind := range []string{"video", "audio"} {
		canonical, alias := "reference_"+kind+"s", kind+"_urls"
		var value any
		for _, obj := range []map[string]any{raw, meta} {
			if obj[canonical] != nil && obj[alias] != nil {
				return nil, fmt.Errorf("%s and %s cannot be combined", canonical, alias)
			}
			if v, ok := FirstVideoField(obj, nil, canonical); ok {
				value = v
				break
			}
		}
		urls, err := mediaURLsFromAny(value)
		if err != nil {
			return nil, err
		}
		for _, source := range urls {
			items = append(items, map[string]any{"type": kind + "_url", "role": "reference_" + kind, kind + "_url": map[string]any{"url": source}})
		}
	}
	return items, nil
}

func decodeContentItems(v any) ([]map[string]any, error) {
	if v == nil {
		return []map[string]any{}, nil
	}
	if obj, ok := v.(map[string]any); ok {
		if dt, hasDraft := obj["draft_task"]; hasDraft {
			return []map[string]any{{"type": "draft_task", "draft_task": dt}}, nil
		}
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("invalid content")
	}
	items := make([]map[string]any, 0, len(arr))
	for _, value := range arr {
		item, ok := value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("invalid content")
		}
		items = append(items, item)
	}
	return items, nil
}

func imageItem(url string) map[string]any {
	return map[string]any{"type": "image_url", "image_url": map[string]any{"url": url}}
}
