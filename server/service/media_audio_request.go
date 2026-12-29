package service

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

func decodeManagedAudioRequest(req dto.MediaTaskRequest) (dto.MediaTaskRequest, []byte, string, error) {
	fail := func(message string) (dto.MediaTaskRequest, []byte, string, error) {
		return req, nil, "", errors.New(message)
	}
	seedSpec, isSeedAudio15 := ratio_setting.SeedAudioForModel(req.Model)
	if isSeedAudio15 {
		if seedSpec.MediaType != "audio" || req.Operation != seedSpec.Operation {
			return fail("requested operation is not supported by this model")
		}
	} else {
		switch req.Operation {
		case "generate", "synthesize":
		default:
			return fail("unsupported audio operation")
		}
	}
	out := map[string]json.RawMessage{}
	metadata := map[string]json.RawMessage{}
	if len(req.Input.References) != 0 {
		switch req.Operation {
		case "synthesize":
			seedRefs := make([]map[string]string, 0, len(req.Input.References))
			imageCount, audioCount := 0, 0
			maxAudios := 3
			if isSeedAudio15 {
				maxAudios = ratio_setting.SeedAudioMaxRefAudios
			}
			for _, ref := range req.Input.References {
				if (ref.Kind != "image" && ref.Kind != "audio") || !IsDirectMediaOrPrivateRefHTTPS(ref.URL, ref.Kind) {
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
			if audioCount > maxAudios {
				return fail(fmt.Sprintf("audio synthesis accepts at most %d audio references", maxAudios))
			}
			metadata["references"], _ = common.Marshal(seedRefs)
		case "generate":
			if len(req.Input.References) > 1 {
				return fail("music generate accepts at most 1 reference")
			}
			ref := req.Input.References[0]
			if (ref.Kind != "audio" && ref.Kind != "image" && ref.Kind != "video") || !IsDirectMediaOrPrivateRefHTTPS(ref.URL, ref.Kind) {
				return fail("music generate references require a public HTTPS audio, image, or video URL")
			}
			if ref.Role != "" && ref.Role != "reference" && ref.Role != "source" {
				return fail("unsupported audio reference role")
			}
			key := ref.Kind + "_url"
			metadata["references"], _ = common.Marshal([]map[string]string{{key: ref.URL}})
		case "stem_separation":
			if len(req.Input.References) != 1 {
				return fail("stem_separation requires exactly 1 audio reference")
			}
			ref := req.Input.References[0]
			if ref.Kind != "audio" || !IsDirectMediaOrPrivateRefHTTPS(ref.URL, "audio") {
				return fail("stem_separation requires a public HTTPS audio reference")
			}
			if ref.Role != "" && ref.Role != "source" && ref.Role != "reference" {
				return fail("unsupported audio reference role")
			}
			out["audio_url"], _ = common.Marshal(ref.URL)
		case "video_dubbing":
			videoURL := ""
			audioURLs := make([]string, 0)
			for _, ref := range req.Input.References {
				if !IsDirectMediaOrPrivateRefHTTPS(ref.URL, ref.Kind) {
					return fail("video_dubbing references require public HTTPS URLs")
				}
				switch ref.Kind {
				case "video":
					if ref.Role != "" && ref.Role != "source" && ref.Role != "reference" && ref.Role != "reference_video" {
						return fail("unsupported video reference role")
					}
					if videoURL != "" {
						return fail("video_dubbing accepts exactly 1 video reference")
					}
					videoURL = ref.URL
				case "audio":
					if ref.Role != "" && ref.Role != "reference" && ref.Role != "reference_audio" {
						return fail("unsupported audio reference role")
					}
					audioURLs = append(audioURLs, ref.URL)
				default:
					return fail("video_dubbing only accepts video and audio references")
				}
			}
			if videoURL == "" {
				return fail("video_dubbing requires a source video reference")
			}
			if len(audioURLs) > ratio_setting.SeedAudioMaxRefAudios {
				return fail(fmt.Sprintf("video_dubbing accepts at most %d audio references", ratio_setting.SeedAudioMaxRefAudios))
			}
			out["video_url"], _ = common.Marshal(videoURL)
			if len(audioURLs) > 0 {
				out["audio_urls"], _ = common.Marshal(audioURLs)
			}
		default:
			return fail("this audio operation does not accept references")
		}
	} else if req.Operation == "stem_separation" || req.Operation == "video_dubbing" {
		return fail(req.Operation + " requires source media reference")
	}
	for key, value := range req.Options {
		switch key {
		case "voice":
			if req.Operation != "synthesize" || isSeedAudio15 {
				return fail("unsupported audio option voice")
			}
			out[key] = value
		case "instructions":
			if req.Operation != "synthesize" {
				return fail("speech controls require synthesize")
			}
			var instructions string
			if common.Unmarshal(value, &instructions) != nil {
				return fail("invalid audio instructions")
			}
			out[key] = value
		case "speed", "pitch", "volume":
			if req.Operation != "synthesize" && req.Operation != "video_dubbing" {
				return fail("speech controls require synthesize or video_dubbing")
			}
			out[key] = value
		case "emotion":
			if req.Operation != "synthesize" || isSeedAudio15 {
				return fail("speech controls require synthesize")
			}
			var emotion string
			if common.Unmarshal(value, &emotion) != nil {
				return fail("invalid audio emotion")
			}
			metadata[key] = value
		case "ref_text", "language":
			if req.Operation != "synthesize" || isSeedAudio15 {
				return fail("speech controls require synthesize")
			}
			var textVal string
			if common.Unmarshal(value, &textVal) != nil {
				return fail(fmt.Sprintf("invalid audio %s", key))
			}
			out[key] = value
			metadata[key] = value
		case "output_format":
			if !isSeedAudio15 {
				return fail(fmt.Sprintf("unsupported audio option %s", key))
			}
			out[key] = value
		case "sample_rate":
			if req.Operation == "generate" {
				metadata[key] = value
			} else if isSeedAudio15 {
				out[key] = value
			} else {
				return fail("music controls require generate")
			}
		case "lyrics", "is_instrumental", "lyrics_optimizer", "bitrate", "gender", "styles", "duration", "audio_start", "audio_end":
			if req.Operation != "generate" {
				return fail("music controls require generate")
			}
			metadata[key] = value
		case "delivery":
			var delivery string
			if common.Unmarshal(value, &delivery) != nil {
				return fail("invalid audio delivery option")
			}
			if _, err := NormalizeVideoDeliveryOption(delivery); err != nil {
				return fail(err.Error())
			}
			// Gateway-only delivery preference; never forwarded to upstream payload.
		default:
			return fail(fmt.Sprintf("unsupported audio option %s", key))
		}
	}
	out["model"], _ = common.Marshal(req.Model)
	out["input"], _ = common.Marshal(req.Input.Prompt)
	out["operation"], _ = common.Marshal(req.Operation)
	if len(metadata) > 0 {
		out["metadata"], _ = common.Marshal(metadata)
	}
	body, err := common.Marshal(out)
	return req, body, "/v1/audio/speech", err
}
