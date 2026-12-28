package dto

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
)

// Token accounting includes assistant and tool history, not just user media.
// Keep this separate from ParseInput: that method also feeds provider adapters.
func responsesTokenInput(raw json.RawMessage) []MediaInput {
	var result []MediaInput
	var visit func(json.RawMessage, int)
	text := func(value json.RawMessage) {
		if len(value) == 0 || string(value) == "null" {
			return
		}
		var s string
		if common.Unmarshal(value, &s) != nil {
			s = string(value)
		}
		result = append(result, MediaInput{Type: "input_text", Text: s})
	}
	visit = func(value json.RawMessage, depth int) {
		if depth > 64 {
			return
		}
		switch common.GetJsonType(value) {
		case "string":
			text(value)
		case "array":
			var items []json.RawMessage
			if common.Unmarshal(value, &items) == nil {
				for _, item := range items {
					visit(item, depth+1)
				}
			}
		case "object":
			var item struct {
				Type      string          `json:"type"`
				Text      string          `json:"text"`
				Name      string          `json:"name"`
				Detail    string          `json:"detail"`
				FileURL   string          `json:"file_url"`
				FileData  string          `json:"file_data"`
				FileID    string          `json:"file_id"`
				ImageURL  json.RawMessage `json:"image_url"`
				VideoURL  json.RawMessage `json:"video_url"`
				AudioURL  json.RawMessage `json:"audio_url"`
				Content   json.RawMessage `json:"content"`
				Arguments json.RawMessage `json:"arguments"`
				Input     json.RawMessage `json:"input"`
				Output    json.RawMessage `json:"output"`
				Summary   json.RawMessage `json:"summary"`
				Refusal   string          `json:"refusal"`
			}
			if common.Unmarshal(value, &item) != nil {
				return
			}
			switch item.Type {
			case "input_text", "output_text", "text", "summary_text":
				result = append(result, MediaInput{Type: "input_text", Text: item.Text})
			case "refusal":
				result = append(result, MediaInput{Type: "input_text", Text: item.Refusal})
			case "input_image":
				var url string
				if common.Unmarshal(item.ImageURL, &url) != nil {
					var image struct {
						URL string `json:"url"`
					}
					_ = common.Unmarshal(item.ImageURL, &image)
					url = image.URL
				}
				result = append(result, MediaInput{Type: "input_image", ImageUrl: url, Detail: item.Detail})
			case "input_video":
				var url string
				if common.Unmarshal(item.VideoURL, &url) != nil {
					var media struct {
						URL string `json:"url"`
					}
					_ = common.Unmarshal(item.VideoURL, &media)
					url = media.URL
				}
				if url == "" {
					url = item.FileID
				}
				result = append(result, MediaInput{Type: "input_video", FileUrl: url})
			case "input_audio":
				var url string
				if common.Unmarshal(item.AudioURL, &url) != nil {
					var media struct {
						URL string `json:"url"`
					}
					_ = common.Unmarshal(item.AudioURL, &media)
					url = media.URL
				}
				if url == "" {
					url = item.FileID
				}
				result = append(result, MediaInput{Type: "input_audio", FileUrl: url})
			case "input_file":
				url := item.FileURL
				if url == "" {
					url = item.FileData
				}
				result = append(result, MediaInput{Type: "input_file", FileUrl: url})
			case "function_call":
				result = append(result, MediaInput{Type: "input_text", Text: item.Name})
				text(item.Arguments)
			case "custom_tool_call":
				result = append(result, MediaInput{Type: "input_text", Text: item.Name})
				text(item.Input)
			case "function_call_output", "custom_tool_call_output":
				visit(item.Output, depth+1)
			case "reasoning":
				// Only visible summaries are countable. Opaque ciphertext is not text.
				visit(item.Summary, depth+1)
			case "", "message":
				visit(item.Content, depth+1)
			}
		}
	}
	visit(raw, 0)
	return result
}
