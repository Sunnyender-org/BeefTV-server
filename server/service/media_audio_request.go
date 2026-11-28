package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
)

func decodeManagedAudioRequest(req dto.MediaTaskRequest) (dto.MediaTaskRequest, []byte, string, error) {
	fail := func(message string) (dto.MediaTaskRequest, []byte, string, error) {
		return req, nil, "", errors.New(message)
	}
	if req.Operation != "generate" && req.Operation != "synthesize" {
		return fail("unsupported audio operation")
	}
	out := map[string]json.RawMessage{}
	metadata := map[string]json.RawMessage{}
	if len(req.Input.References) != 0 {
		if req.Operation != "synthesize" {
			return fail("this audio operation does not accept references")
		}
		seedRefs := make([]map[string]string, 0, len(req.Input.References))
		imageCount, audioCount := 0, 0
		for _, ref := range req.Input.References {
			if (ref.Kind != "image" && ref.Kind != "audio") || !IsDirectImageHTTPS(ref.URL) {
				return fail("audio references require public HTTPS image or audio URLs")
			}
			if ref.Role != "" && ref.Role != "reference" {
				return fail("unsupported audio reference role")
			}
			if ref.Kind == "image" {
				imageCount++
				seedRefs = append(seedRefs, map[string]string{"image_url": ref.URL})
			} else {
				audioCount++
				seedRefs = append(seedRefs, map[string]string{"audio_url": ref.URL})
			}
		}
		if imageCount > 0 && audioCount > 0 {
			return fail("audio synthesis does not support mixing image and audio references")
		}
		if imageCount > 1 {
			return fail("audio synthesis accepts at most 1 image reference")
		}
		if audioCount > 3 {
			return fail("audio synthesis accepts at most 3 audio references")
		}
		metadata["references"], _ = common.Marshal(seedRefs)
	}
	for key, value := range req.Options {
		switch key {
		case "voice", "speed", "pitch", "volume", "instructions":
			if req.Operation != "synthesize" {
				return fail("speech controls require synthesize")
			}
			if key == "instructions" {
				var instructions string
				if common.Unmarshal(value, &instructions) != nil {
					return fail("invalid audio instructions")
				}
			}
			out[key] = value
		case "emotion":
			if req.Operation != "synthesize" {
				return fail("speech controls require synthesize")
			}
			var emotion string
			if common.Unmarshal(value, &emotion) != nil {
				return fail("invalid audio emotion")
			}
			metadata[key] = value
		case "lyrics", "is_instrumental", "lyrics_optimizer", "sample_rate", "bitrate":
			if req.Operation != "generate" {
				return fail("music controls require generate")
			}
			metadata[key] = value
		default:
			return fail(fmt.Sprintf("unsupported audio option %s", key))
		}
	}
	out["model"], _ = common.Marshal(req.Model)
	out["input"], _ = common.Marshal(req.Input.Prompt)
	if len(metadata) > 0 {
		out["metadata"], _ = common.Marshal(metadata)
	}
	body, err := common.Marshal(out)
	return req, body, "/v1/audio/speech", err
}
