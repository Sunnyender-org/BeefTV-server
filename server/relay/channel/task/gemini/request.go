package gemini

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// ValidateVeoRequest shares the effective parameters between both Google
// transports and their billing. Image/last-frame references belong to instances,
// never parameters; rebuilding a narrow instance used to silently drop them.
func ValidateVeoRequest(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	var raw map[string]any
	if err := relaycommon.UnmarshalVideoRequest(c, &raw); err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", 400)
	}
	// Native Google objects are consumed below, not by the legacy URL alias parser.
	delete(raw, "lastFrame")
	data, err := common.Marshal(raw)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", 400)
	}
	var decoded relaycommon.TaskSubmitReq
	if err := common.Unmarshal(data, &decoded); err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", 400)
	}
	if err := relaycommon.ValidateDecodedTaskRequest(c, info, constant.TaskActionTextGenerate, decoded); err != nil {
		return err
	}
	body, err := BuildVeoRequest(c, info)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", 400)
	}
	req, _ := relaycommon.GetTaskRequest(c)
	if req.Metadata == nil {
		req.Metadata = map[string]any{}
	}
	req.Metadata["durationSeconds"] = body.Parameters.DurationSeconds
	req.Metadata["resolution"] = body.Parameters.Resolution
	c.Set("task_request", req)
	return nil
}

func BuildVeoRequest(c *gin.Context, info *relaycommon.RelayInfo) (*VeoRequestPayload, error) {
	req, err := relaycommon.GetTaskRequest(c)
	if err != nil {
		return nil, err
	}
	var raw map[string]any
	if err := relaycommon.UnmarshalVideoRequest(c, &raw); err != nil {
		return nil, err
	}
	meta := map[string]any{}
	for k, v := range req.Metadata {
		meta[k] = v
	}
	for _, pair := range [][2]string{
		{"aspect_ratio", "aspectRatio"}, {"ratio", "aspectRatio"}, {"negative_prompt", "negativePrompt"},
		{"generate_audio", "generateAudio"}, {"resolution", "resolution"}, {"seed", "seed"},
		{"person_generation", "personGeneration"}, {"duration", "durationSeconds"}, {"seconds", "durationSeconds"}, {"durationSeconds", "durationSeconds"},
		{"aspectRatio", "aspectRatio"}, {"negativePrompt", "negativePrompt"}, {"generateAudio", "generateAudio"},
	} {
		if v, ok := meta[pair[0]]; ok && pair[0] != pair[1] {
			if _, exists := meta[pair[1]]; !exists {
				meta[pair[1]] = v
			}
			delete(meta, pair[0])
		}
		if v, ok := raw[pair[0]]; ok {
			meta[pair[1]] = v
		}
	}
	for _, key := range []string{"durationSeconds", "sampleCount", "seed"} {
		if value, exists := meta[key]; exists && value != nil {
			n, err := relaycommon.ParseVideoInt(value)
			if err != nil {
				return nil, fmt.Errorf("%s must be an integer", key)
			}
			meta[key] = n
		}
	}
	for _, key := range []string{"generateAudio"} {
		if value, ok := meta[key].(string); ok {
			switch strings.ToLower(strings.TrimSpace(value)) {
			case "true":
				meta[key] = true
			case "false":
				meta[key] = false
			default:
				return nil, fmt.Errorf("%s must be a boolean", key)
			}
		}
	}

	params := &VeoParameters{}
	if err := taskcommon.UnmarshalMetadata(meta, params); err != nil {
		return nil, err
	}
	// The public endpoint promises one result here. Never send an unpriced native batch.
	if params.SampleCount != 0 && params.SampleCount != 1 {
		return nil, fmt.Errorf("sampleCount must be 1; use top-level n for batch requests")
	}
	if v, ok := raw["sampleCount"]; ok {
		n, e := relaycommon.ParseVideoInt(v)
		if e != nil || n != 1 {
			return nil, fmt.Errorf("sampleCount must be 1; use top-level n for batch requests")
		}
	}
	if _, explicit := meta["durationSeconds"]; explicit && params.DurationSeconds <= 0 {
		return nil, fmt.Errorf("durationSeconds must be positive")
	}
	if params.DurationSeconds < 0 || params.DurationSeconds > relaycommon.MaxTaskDurationSeconds {
		return nil, fmt.Errorf("invalid durationSeconds")
	}
	params.DurationSeconds = ResolveVeoDuration(meta, req.Duration, req.Seconds)
	params.Resolution = ResolveVeoResolution(meta, req.Size)
	if params.AspectRatio == "" && req.Size != "" {
		params.AspectRatio = SizeToVeoAspectRatio(req.Size)
	}
	params.SampleCount = 1
	instance := VeoInstance{Prompt: req.Prompt}
	image, err := ExtractMultipartImage(c, info)
	if err != nil {
		return nil, err
	}
	if image != nil {
		instance.Image = image
	} else if len(req.Images) > 0 {
		if len(req.Images) > 1 && req.Metadata["last_frame_image"] == nil {
			return nil, fmt.Errorf("use referenceImages for multiple Veo reference images")
		}
		instance.Image = ParseImageInput(req.Images[0])
		if instance.Image == nil {
			return nil, fmt.Errorf("Veo image must be base64 or a data URI")
		}
	}
	for _, key := range []string{"referenceImages", "lastFrame"} {
		value, ok := raw[key]
		if !ok {
			value, ok = meta[key]
		}
		if !ok {
			continue
		}
		encoded, err := common.Marshal(value)
		if err != nil {
			return nil, err
		}
		if key == "referenceImages" {
			if err := common.Unmarshal(encoded, &instance.ReferenceImages); err != nil {
				return nil, fmt.Errorf("invalid referenceImages")
			}
			for _, ref := range instance.ReferenceImages {
				if ref.Image == nil || !validVeoImage(ref.Image) {
					return nil, fmt.Errorf("referenceImages requires image data or gcsUri")
				}
			}
		} else {
			if err := common.Unmarshal(encoded, &instance.LastFrame); err != nil || !validVeoImage(instance.LastFrame) {
				return nil, fmt.Errorf("lastFrame requires image data or gcsUri")
			}
		}
	}
	// Common canvas first/last-frame inputs are already decoded by TaskSubmitReq.
	if instance.LastFrame == nil {
		if value, ok := req.Metadata["last_frame_image"].(string); ok && value != "" {
			instance.LastFrame = ParseImageInput(value)
			if instance.LastFrame == nil {
				return nil, fmt.Errorf("Veo last frame must be base64 or a data URI")
			}
		}
	}
	if instance.Image != nil || len(instance.ReferenceImages) > 0 || instance.LastFrame != nil {
		info.Action = constant.TaskActionGenerate
	}
	return &VeoRequestPayload{Instances: []VeoInstance{instance}, Parameters: params}, nil
}

func validVeoImage(image *VeoImageInput) bool {
	return image != nil && (strings.TrimSpace(image.BytesBase64Encoded) != "" || strings.HasPrefix(image.GCSURI, "gs://"))
}
