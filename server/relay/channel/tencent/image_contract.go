package tencent

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

func validatePricedImageRequest(info *relaycommon.RelayInfo, request dto.ImageRequest, family string) error {
	p := info.PriceData.ImagePricing
	if p == nil {
		return nil
	}
	pricedModel := p.Model
	if alias := constant.TencentImageFallbackModel(pricedModel); alias != "" {
		pricedModel = alias
	}
	if family == "" || family != dto.TencentImageFamily(pricedModel) || request.Quality != p.Quality || request.Size != p.Size {
		return errors.New("Tencent channel must preserve the priced image model, quality and size")
	}
	copy := request
	copy.Model = pricedModel
	_, refs, err := copy.NormalizeTencentImageAs(p.Model)
	if err != nil {
		return err
	}
	n := 1
	if request.N != nil {
		n = int(*request.N)
	}
	if refs != p.ReferenceCount || n != p.OutputCount {
		return errors.New("Tencent channel must preserve the priced image and reference counts")
	}
	return nil
}

// Freeze billable fields and the validated VOD output format so overrides cannot
// discard transparency. Prompt overrides remain allowed. Never retain image
// bytes or URLs in pricing snapshots.
func imageContractHash(body []byte, vod bool) ([32]byte, error) {
	var fields map[string]json.RawMessage
	if err := common.Unmarshal(body, &fields); err != nil {
		return [32]byte{}, err
	}
	if vod && string(fields["ModelName"]) == `"MJ"` {
		// MJ prompt flags can change the version, quality and paid work. Freeze
		// the whole request so an admin override cannot bypass admission.
		canonical, err := common.Marshal(fields)
		return sha256.Sum256(canonical), err
	}
	keys := []string{"model", "quality", "size", "n", "images", "mask", "output_format", "frame_count", "frame_duration_ms", "complexity", "svg"}
	if vod {
		keys = []string{"SubAppId", "ModelName", "ModelVersion", "ExtInfo", "FileInfos"}
	}
	contract := make(map[string]json.RawMessage)
	for _, key := range keys {
		if value, ok := fields[key]; ok {
			contract[key] = value
		}
	}
	if vod {
		var output map[string]json.RawMessage
		if err := common.Unmarshal(fields["OutputConfig"], &output); err != nil {
			return [32]byte{}, err
		}
		for _, key := range []string{"Resolution", "AspectRatio", "OutputImageCount", "StorageMode", "OutputFormat"} {
			if value, ok := output[key]; ok {
				contract[key] = value
			}
		}
	}
	canonical, err := common.Marshal(contract)
	return sha256.Sum256(canonical), err
}

type tencentImage26Options struct {
	OutputFormat    string
	Complexity      string
	FrameCount      *int
	FrameDurationMs *int
	SVG             map[string]any
}

func parseTencentImage26Options(request dto.ImageRequest, is26 bool, defaultVODSVG bool) (tencentImage26Options, error) {
	var opts tencentImage26Options
	if len(request.OutputFormat) > 0 && string(request.OutputFormat) != "null" {
		if common.Unmarshal(request.OutputFormat, &opts.OutputFormat) != nil {
			return opts, errors.New("output_format must be a string")
		}
		switch opts.OutputFormat {
		case "png", "jpeg":
		case "gif", "svg":
			if !is26 {
				return opts, errors.New("output_format must be png or jpeg")
			}
		default:
			if is26 {
				return opts, errors.New("output_format must be png, jpeg, gif or svg")
			}
			return opts, errors.New("output_format must be png or jpeg")
		}
	}
	if len(request.Complexity) > 0 && string(request.Complexity) != "null" {
		if !is26 {
			return opts, errors.New("complexity requires OG image 2.6")
		}
		if common.Unmarshal(request.Complexity, &opts.Complexity) != nil || (opts.Complexity != "low" && opts.Complexity != "medium" && opts.Complexity != "high") {
			return opts, errors.New("complexity must be low, medium or high")
		}
	}
	if len(request.FrameCount) > 0 && string(request.FrameCount) != "null" {
		if opts.OutputFormat != "gif" {
			return opts, errors.New("frame_count requires output_format gif")
		}
		var count int
		if common.Unmarshal(request.FrameCount, &count) != nil || count < 2 || count > 16 {
			return opts, errors.New("frame_count must be an integer between 2 and 16")
		}
		opts.FrameCount = &count
	}
	if len(request.FrameDurationMs) > 0 && string(request.FrameDurationMs) != "null" {
		if opts.OutputFormat != "gif" {
			return opts, errors.New("frame_duration_ms requires output_format gif")
		}
		var duration int
		if common.Unmarshal(request.FrameDurationMs, &duration) != nil || duration < 10 || duration > 10000 || duration%10 != 0 {
			return opts, errors.New("frame_duration_ms must be a multiple of 10 between 10 and 10000")
		}
		opts.FrameDurationMs = &duration
	}
	if len(request.SVG) > 0 && string(request.SVG) != "null" {
		if opts.OutputFormat != "svg" {
			return opts, errors.New("svg configuration requires output_format svg")
		}
		svgCfg, err := normalizeTencentSVGConfig(request.SVG, defaultVODSVG)
		if err != nil {
			return opts, err
		}
		opts.SVG = svgCfg
	} else if opts.OutputFormat == "svg" && defaultVODSVG {
		opts.SVG = map[string]any{
			"model":     "gpt-6.1-terra",
			"reasoning": map[string]any{"effort": "medium"},
		}
	}
	return opts, nil
}

func normalizeTencentSVGConfig(raw json.RawMessage, applyDefaults bool) (map[string]any, error) {
	var top map[string]json.RawMessage
	if common.Unmarshal(raw, &top) != nil || top == nil {
		return nil, errors.New("svg must be a JSON object")
	}
	for k := range top {
		if k != "model" && k != "reasoning" {
			return nil, errors.New("svg supports model and reasoning only")
		}
	}
	out := map[string]any{}
	if rawModel, ok := top["model"]; ok && len(rawModel) > 0 && string(rawModel) != "null" {
		var model string
		if common.Unmarshal(rawModel, &model) != nil || strings.TrimSpace(model) == "" {
			return nil, errors.New("svg.model must be a non-empty string")
		}
		out["model"] = strings.TrimSpace(model)
	} else if applyDefaults {
		out["model"] = "gpt-6.1-terra"
	}
	if rawReasoning, ok := top["reasoning"]; ok && len(rawReasoning) > 0 && string(rawReasoning) != "null" {
		var rMap map[string]json.RawMessage
		if common.Unmarshal(rawReasoning, &rMap) != nil || rMap == nil {
			return nil, errors.New("svg.reasoning must be a JSON object")
		}
		for k := range rMap {
			if k != "effort" {
				return nil, errors.New("svg.reasoning supports effort only")
			}
		}
		if rawEffort, ok := rMap["effort"]; ok && len(rawEffort) > 0 && string(rawEffort) != "null" {
			var effort string
			if common.Unmarshal(rawEffort, &effort) != nil || (effort != "low" && effort != "medium" && effort != "high") {
				return nil, errors.New("svg.reasoning.effort must be low, medium or high")
			}
			out["reasoning"] = map[string]any{"effort": effort}
		} else if applyDefaults {
			out["reasoning"] = map[string]any{"effort": "medium"}
		}
	} else if applyDefaults {
		out["reasoning"] = map[string]any{"effort": "medium"}
	}
	return out, nil
}
