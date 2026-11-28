package common

import (
	"fmt"
	"strings"
)

// Normalize before provider selection, so capability checks and every adapter
// see the same roles. Never mutate the raw request: it can be parsed repeatedly
// during routing, estimation and construction of the frozen submit plan.
func normalizeSeedanceImageRoles(items []map[string]any) ([]map[string]any, []string, error) {
	out := append([]map[string]any(nil), items...)
	var labels []string
	imageNumber := 0
	for i, item := range items {
		if item["type"] != "image_url" {
			continue
		}
		imageNumber++
		value, exists := item["role"]
		if !exists || value == nil {
			continue
		}
		role, ok := value.(string)
		if !ok {
			return nil, nil, fmt.Errorf("content[%d].role must be a string", i)
		}
		trimmed := strings.TrimSpace(role)
		switch trimmed {
		case "", "first_frame", "last_frame", "reference_image":
			if role != trimmed {
				return nil, nil, fmt.Errorf("content[%d].role must not contain surrounding whitespace", i)
			}
			continue
		case "reference_video", "reference_audio":
			return nil, nil, fmt.Errorf("content[%d].role does not match image_url; use first_frame, last_frame or reference_image", i)
		case "reference":
			// Laoli's generic reference role is an image reference at ingress.
		default:
			labels = append(labels, fmt.Sprintf("参考图%d对应：%q。", imageNumber, trimmed))
		}
		copy := make(map[string]any, len(item))
		for key, value := range item {
			copy[key] = value
		}
		copy["role"] = "reference_image"
		out[i] = copy
	}
	return out, labels, nil
}

// AppendImageLabels keeps legacy character names out of protocol role fields
// without losing their bindings to images. Adapters call this after resolving
// prompt precedence and before applying their own prompt-length limits.
func (e SeedanceEffective) AppendImageLabels(prompt string) string {
	if len(e.imageLabels) == 0 {
		return prompt
	}
	if prompt != "" {
		prompt += "\n"
	}
	return prompt + strings.Join(e.imageLabels, "\n")
}
