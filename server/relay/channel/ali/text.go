package ali

import (
	"maps"
	"strings"

	"github.com/QuantumNous/new-api/dto"
	"github.com/samber/lo"
)

// https://help.aliyun.com/document_detail/613695.html?spm=a2c4g.2399480.0.0.1adb778fAdzP9w#341800c0f8w0r

const EnableSearchModelSuffix = "-internet"

func requestOpenAI2Ali(request dto.GeneralOpenAIRequest) *dto.GeneralOpenAIRequest {
	// DashScope Chat Completions built-in web search incurs separate per-search
	// upstream charges that text_quota.go does not bill; strip it so callers use
	// billed Responses web_search tools or managed /v1/tools/search instead.
	request.EnableSearch = nil
	if request.TopP != nil {
		topP := *request.TopP
		if topP >= 1 {
			request.TopP = lo.ToPtr(0.999)
		} else if topP <= 0 {
			request.TopP = lo.ToPtr(0.001)
		}
	}
	request.Messages = normalizeAliMessages(request.Messages)
	return &request
}

func aliInputAudioMIME(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "wav":
		return "audio/wav"
	case "mp3", "mpeg":
		return "audio/mpeg"
	case "ogg":
		return "audio/ogg"
	case "flac":
		return "audio/flac"
	case "m4a", "mp4":
		return "audio/mp4"
	case "aac":
		return "audio/aac"
	case "opus":
		return "audio/opus"
	case "webm":
		return "audio/webm"
	case "amr":
		return "audio/amr"
	default:
		return ""
	}
}

// normalizeAliInputAudioData converts OpenAI-style raw base64 input_audio.data
// (and url-only input_audio payloads) into the URL or data URI form DashScope
// expects (e.g. "data:audio/wav;base64,<b64>").
func normalizeAliInputAudioData(data, url, format string) (normalized string, changed bool) {
	trimmed := strings.TrimSpace(data)
	if trimmed == "" {
		if trimmedURL := strings.TrimSpace(url); trimmedURL != "" {
			return trimmedURL, true
		}
		return data, false
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "data:") {
		if trimmed != data {
			return trimmed, true
		}
		return data, false
	}
	mime := aliInputAudioMIME(format)
	return "data:" + mime + ";base64," + trimmed, true
}

func normalizeAliInputAudioValue(raw any) (any, bool) {
	switch audio := raw.(type) {
	case map[string]any:
		data, _ := audio["data"].(string)
		url, _ := audio["url"].(string)
		format, _ := audio["format"].(string)
		normalized, changed := normalizeAliInputAudioData(data, url, format)
		_, hasURL := audio["url"]
		if !changed && !hasURL {
			return raw, false
		}
		cloned := maps.Clone(audio)
		if changed {
			cloned["data"] = normalized
		}
		if hasURL {
			delete(cloned, "url")
		}
		return cloned, true
	case *dto.MessageInputAudio:
		if audio == nil {
			return raw, false
		}
		normalized, changed := normalizeAliInputAudioData(audio.Data, audio.URL, audio.Format)
		if !changed && audio.URL == "" {
			return raw, false
		}
		cloned := *audio
		if changed {
			cloned.Data = normalized
		}
		cloned.URL = ""
		return &cloned, true
	case dto.MessageInputAudio:
		normalized, changed := normalizeAliInputAudioData(audio.Data, audio.URL, audio.Format)
		if !changed && audio.URL == "" {
			return raw, false
		}
		if changed {
			audio.Data = normalized
		}
		audio.URL = ""
		return audio, true
	default:
		return raw, false
	}
}

func normalizeAliMessageContent(content any) (any, bool) {
	switch parts := content.(type) {
	case []any:
		var cloned []any
		for idx, item := range parts {
			switch part := item.(type) {
			case map[string]any:
				if part["type"] != dto.ContentTypeInputAudio {
					continue
				}
				nextAudio, changed := normalizeAliInputAudioValue(part["input_audio"])
				if !changed {
					continue
				}
				if cloned == nil {
					cloned = append([]any(nil), parts...)
				}
				nextPart := maps.Clone(part)
				nextPart["input_audio"] = nextAudio
				cloned[idx] = nextPart
			case dto.MediaContent:
				if part.Type != dto.ContentTypeInputAudio {
					continue
				}
				nextAudio, changed := normalizeAliInputAudioValue(part.InputAudio)
				if !changed {
					continue
				}
				if cloned == nil {
					cloned = append([]any(nil), parts...)
				}
				part.InputAudio = nextAudio
				cloned[idx] = part
			}
		}
		if cloned != nil {
			return cloned, true
		}
	case []dto.MediaContent:
		var cloned []dto.MediaContent
		for idx, part := range parts {
			if part.Type != dto.ContentTypeInputAudio {
				continue
			}
			nextAudio, changed := normalizeAliInputAudioValue(part.InputAudio)
			if !changed {
				continue
			}
			if cloned == nil {
				cloned = append([]dto.MediaContent(nil), parts...)
			}
			part.InputAudio = nextAudio
			cloned[idx] = part
		}
		if cloned != nil {
			return cloned, true
		}
	}
	return content, false
}

func normalizeAliMessages(messages []dto.Message) []dto.Message {
	var cloned []dto.Message
	for idx, msg := range messages {
		nextContent, changed := normalizeAliMessageContent(msg.Content)
		if !changed {
			continue
		}
		if cloned == nil {
			cloned = append([]dto.Message(nil), messages...)
		}
		cloned[idx].Content = nextContent
	}
	if cloned != nil {
		return cloned
	}
	return messages
}
