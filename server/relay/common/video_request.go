package common

import (
	"fmt"
	"strings"

	core "github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

// UnmarshalVideoRequest decodes compatibility envelopes without changing the
// original body (multipart files and the idempotency fingerprint still own it).
// Cache bytes, not a mutable map: provider preparation must not alter a retry.
func UnmarshalVideoRequest(c *gin.Context, target any) error {
	const key = "normalized_video_request"
	if cached, ok := c.Get(key); ok {
		return core.Unmarshal(cached.([]byte), target)
	}
	var raw map[string]any
	if err := core.UnmarshalBodyReusable(c, &raw); err != nil {
		return err
	}
	normalized, err := NormalizeVideoRequest(raw)
	if err != nil {
		return err
	}
	data, err := core.Marshal(normalized)
	if err != nil {
		return err
	}
	c.Set(key, data)
	return core.Unmarshal(data, target)
}

// NormalizeVideoRequest accepts the input/parameters envelope used by media
// clients. Explicit top-level values win, including false and zero. Nested
// model identities may never bypass the model authorized by the distributor.
func NormalizeVideoRequest(raw map[string]any) (map[string]any, error) {
	if raw == nil {
		return nil, fmt.Errorf("video request must be an object")
	}
	out := make(map[string]any, len(raw))
	for k, v := range raw {
		out[k] = v
	}
	for _, key := range []string{"parameters", "input"} {
		value, exists := raw[key]
		if !exists {
			continue
		}
		nested, ok := value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s must be an object", key)
		}
		for k, v := range nested {
			if k == "model" {
				return nil, fmt.Errorf("%s.model is not supported; use top-level model", key)
			}
			if k == "input" || k == "parameters" {
				return nil, fmt.Errorf("nested video envelopes are not supported")
			}
			if _, exists := out[k]; !exists {
				out[k] = v
			}
		}
		delete(out, key)
	}
	normalizeVideoAliases(out)
	if value, exists := out["metadata"]; exists && value != nil {
		meta, ok := value.(map[string]any)
		if !ok {
			if s, stringOK := value.(string); stringOK {
				if err := core.UnmarshalJsonStr(s, &meta); err != nil {
					return nil, fmt.Errorf("metadata must be an object")
				}
			} else {
				return nil, fmt.Errorf("metadata must be an object")
			}
		}
		copyMeta := make(map[string]any, len(meta))
		for k, v := range meta {
			copyMeta[k] = v
		}
		normalizeVideoAliases(copyMeta)
		out["metadata"] = copyMeta
	}
	// A native content text item and the flat prompt represent the same input.
	content, contentExists := out["content"]
	if !contentExists {
		if m, ok := out["metadata"].(map[string]any); ok {
			content = m["content"]
		}
	}
	if contentMap, ok := content.(map[string]any); ok {
		if dt, ok := contentMap["draft_task"].(map[string]any); ok {
			normalizedItem := map[string]any{"type": "draft_task", "draft_task": dt}
			content = []any{normalizedItem}
			out["content"] = content
		}
	}
	if _, exists := out["prompt"]; !exists {
		if items, ok := content.([]any); ok {
			var texts []string
			for _, v := range items {
				if m, ok := v.(map[string]any); ok && m["type"] == "text" {
					if s, ok := m["text"].(string); ok {
						texts = append(texts, s)
					}
				}
			}
			if len(texts) > 0 {
				out["prompt"] = strings.Join(texts, "\n")
			}
		}
	}
	if _, exists := out["draft_task_id"]; !exists {
		if m, ok := out["metadata"].(map[string]any); ok {
			if id, ok := m["draft_task_id"].(string); ok && strings.TrimSpace(id) != "" {
				out["draft_task_id"] = strings.TrimSpace(id)
			}
		}
	}
	if _, exists := out["draft_task_id"]; !exists {
		if items, ok := content.([]any); ok {
			for _, v := range items {
				if m, ok := v.(map[string]any); ok && m["type"] == "draft_task" {
					if dt, ok := m["draft_task"].(map[string]any); ok {
						if id, ok := dt["id"].(string); ok && strings.TrimSpace(id) != "" {
							out["draft_task_id"] = strings.TrimSpace(id)
							break
						}
					}
				}
			}
		}
	}
	return out, nil
}

func normalizeVideoAliases(raw map[string]any) {
	for _, pair := range [][2]string{{"duration_seconds", "duration"}, {"resolution_name", "resolution"}, {"videoDraftTaskId", "draft_task_id"}, {"draftTaskId", "draft_task_id"}, {"draft_id", "draft_task_id"}} {
		if v, ok := raw[pair[0]]; ok {
			if _, exists := raw[pair[1]]; !exists {
				raw[pair[1]] = v
			}
			delete(raw, pair[0])
		}
	}
	if s, ok := raw["resolution"].(string); ok {
		raw["resolution"] = strings.ToLower(strings.TrimSpace(s))
	}
}
