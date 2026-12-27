package controller

import (
	"strings"

	"github.com/QuantumNous/new-api/dto"
)

var dedicatedAudioToolOps = map[string]struct{}{
	"stem_separation": {},
	"video_dubbing":   {},
}

var dedicatedVideoToolOps = map[string]struct{}{
	"subtitle_erase":    {},
	"watermark_erase":   {},
	"privacy_protect":   {},
	"video_translation": {},
	"depth_capture":     {},
}

func allOpsInSet(ops []string, allowed map[string]struct{}) bool {
	if len(ops) == 0 {
		return false
	}
	for _, op := range ops {
		if _, ok := allowed[strings.TrimSpace(strings.ToLower(op))]; !ok {
			return false
		}
	}
	return true
}

// resolveDeclaredModelType computes the canonical top-level model_type from
// the model's declared capabilities and supported_endpoint_types so desktop,
// web, and docs clients share one server-authoritative classification.
func resolveDeclaredModelType(entry *dto.OpenAIModels) string {
	if entry == nil {
		return ""
	}
	endpoints := make([]string, 0, len(entry.SupportedEndpointTypes))
	for _, ep := range entry.SupportedEndpointTypes {
		if normalized := strings.TrimSpace(strings.ToLower(string(ep))); normalized != "" {
			endpoints = append(endpoints, normalized)
		}
	}
	hasEndpoint := func(targets ...string) bool {
		for _, ep := range endpoints {
			for _, t := range targets {
				if ep == t {
					return true
				}
			}
		}
		return false
	}

	if hasEndpoint("3d", "tokenhub-3d", "3d-generation", "model-3d") {
		return "3d"
	}
	if entry.VideoCapabilities != nil {
		if ep, ok := entry.VideoCapabilities["endpoint"].(string); ok && strings.TrimSpace(ep) == "/v1/3d/tasks" {
			return "3d"
		}
		if entry.VideoCapabilities["previs"] != nil {
			return "3d"
		}
	}

	if len(entry.MediaCapabilities) > 0 {
		if _, ok := entry.MediaCapabilities["upscale"]; ok {
			return "tool"
		}
		if vid, ok := entry.MediaCapabilities["video"]; ok && allOpsInSet(vid.Operations, dedicatedVideoToolOps) {
			return "tool"
		}
		if aud, ok := entry.MediaCapabilities["audio"]; ok {
			if allOpsInSet(aud.Operations, dedicatedAudioToolOps) {
				return "tool"
			}
			return "audio"
		}
		if _, ok := entry.MediaCapabilities["image"]; ok {
			return "image"
		}
	}

	if entry.ImageCapabilities != nil || hasEndpoint("image-generation", "images.generations") {
		return "image"
	}
	if len(entry.VideoCapabilities) > 0 || hasEndpoint("openai-video", "openai-videos", "videos", "video") {
		return "video"
	}
	if hasEndpoint("audio.speech", "audio-speech", "audio.transcriptions", "audio-transcriptions", "transcriptions", "audio") {
		return "audio"
	}
	if hasEndpoint("openai", "openai-response", "openai-response-compact", "openai-responses", "responses", "anthropic", "claude-api", "gemini", "chat-completion") {
		return "text"
	}
	return ""
}

func applyDeclaredModelType(entry *dto.OpenAIModels) {
	if entry == nil {
		return
	}
	if modelType := resolveDeclaredModelType(entry); modelType != "" {
		entry.ModelType = modelType
	}
}
