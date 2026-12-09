package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
)

// Keep provider controls in the existing upscale adapter. The envelope only
// turns the single public reference into its legacy transport field.
func decodeManagedUpscaleRequest(req dto.MediaTaskRequest, input map[string]json.RawMessage) (dto.MediaTaskRequest, []byte, string, error) {
	fail := func(message string) (dto.MediaTaskRequest, []byte, string, error) {
		return req, nil, "", errors.New(message)
	}
	if req.Operation != "upscale" || req.Input.Prompt != "" || len(req.Input.References) != 1 {
		return fail("upscale requires one source reference and no prompt")
	}
	var items []map[string]json.RawMessage
	if common.Unmarshal(input["references"], &items) != nil {
		return fail("invalid upscale references")
	}
	for _, item := range items {
		for key := range item {
			if key != "kind" && key != "role" && key != "url" {
				return fail("unsupported media reference field")
			}
		}
	}
	ref := req.Input.References[0]
	if (ref.Kind != "image" && ref.Kind != "video") || ref.Role != "source" || !IsDirectMediaOrPrivateRefHTTPS(ref.URL, ref.Kind) {
		return fail("upscale requires a public HTTPS image or video source")
	}
	out := map[string]json.RawMessage{}
	for key, value := range req.Options {
		switch key {
		case "upscale_factor", "output_format", "face_enhancement", "enhancement_strength", "H264_output":
		default:
			return fail(fmt.Sprintf("unsupported upscale option %s", key))
		}
		out[key] = value
	}
	out["model"], _ = common.Marshal(req.Model)
	out[ref.Kind+"_url"], _ = common.Marshal(ref.URL)
	body, err := common.Marshal(out)
	return req, body, "/v1/media-upscale/tasks", err
}
