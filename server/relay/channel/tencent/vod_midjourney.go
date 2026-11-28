package tencent

import (
	"encoding/base64"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/gin-gonic/gin"
)

const (
	midjourneyDashClass  = `[-\x{2010}-\x{2015}\x{2212}\x{ff0d}]`
	midjourneySpaceClass = `[\s\x{000B}\p{Zs}\x{0085}\x{2028}\x{2029}]`
	midjourneyNonSpace   = `[^\s\x{000B}\p{Zs}\x{0085}\x{2028}\x{2029}]`
	midjourneyHorizSpace = `[ \t\x{000B}\p{Zs}]`
)

var midjourneyPriceFlags = regexp.MustCompile(`(?i)--(q|quality|hd|draft|turbo|fast|relax|repeat|r|v|version|niji)(?:\s|=|$)`)
var midjourneyAspectFlag = regexp.MustCompile(`(?i)` + midjourneyDashClass + `{2}(?:ar|aspect)(?:(?:` + midjourneySpaceClass + `+|=)(` + midjourneyNonSpace + `+)|` + midjourneySpaceClass + `*$)`)
var midjourneyAspectSpan = regexp.MustCompile(`(?i)` + midjourneyHorizSpace + `*` + midjourneyDashClass + `{2}(?:ar|aspect)(?:(?:` + midjourneySpaceClass + `+|=)` + midjourneyNonSpace + `+|` + midjourneySpaceClass + `*$)`)
var midjourneyValidRatio = regexp.MustCompile(`^[1-9]\d*:[1-9]\d*$`)

func isMidjourneyDash(r rune) bool {
	return r == '-' || (r >= '\u2010' && r <= '\u2015') || r == '\u2212' || r == '\uff0d'
}

func midjourneyHasPriceFlags(prompt string) bool {
	prompt = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if isMidjourneyDash(r) {
			return '-'
		}
		return r
	}, prompt)
	return midjourneyPriceFlags.MatchString(prompt)
}

func midjourneyRequestedRatio(size string) (string, error) {
	trimmed := strings.TrimSpace(size)
	if trimmed == "" || strings.EqualFold(trimmed, "auto") {
		return "", nil
	}
	if preset, ok := dto.MidjourneyV82PresetForSize(trimmed); ok {
		return preset.Ratio, nil
	}
	return "", errors.New("Midjourney supports 1:1, 16:9, 9:16, 4:3, 3:4, 3:2 and 2:3 1K presets or --ar in the prompt")
}

func normalizeMidjourneyPrompt(prompt, size string) (string, error) {
	selectedRatio, err := midjourneyRequestedRatio(size)
	if err != nil {
		return "", err
	}
	promptRatio := ""
	hasNonASCIIDashOrSpaceInFlag := false
	for _, match := range midjourneyAspectFlag.FindAllStringSubmatch(prompt, -1) {
		for _, r := range match[0] {
			if r > unicode.MaxASCII {
				hasNonASCIIDashOrSpaceInFlag = true
				break
			}
		}
		ratio := match[1]
		if !midjourneyValidRatio.MatchString(ratio) {
			return "", errors.New("Midjourney --ar must specify a positive width:height ratio")
		}
		if selectedRatio != "" && ratio != selectedRatio {
			return "", errors.New("Midjourney size conflicts with the prompt aspect ratio")
		}
		if promptRatio != "" && ratio != promptRatio {
			return "", errors.New("Midjourney prompt contains conflicting --ar flags")
		}
		promptRatio = ratio
	}
	subject := strings.TrimSpace(midjourneyAspectSpan.ReplaceAllString(prompt, ""))
	if subject == "" {
		return "", errors.New("Midjourney prompt is required")
	}
	if selectedRatio == "" {
		if hasNonASCIIDashOrSpaceInFlag && promptRatio != "" {
			return subject + " --ar " + promptRatio, nil
		}
		return prompt, nil
	}
	if selectedRatio != "1:1" {
		return subject + " --ar " + selectedRatio, nil
	}
	return subject, nil
}

func (a *VODImageAdaptor) convertMidjourneyImage(c *gin.Context, info *relaycommon.RelayInfo, request dto.ImageRequest) (any, error) {
	if tokenHubEffectiveModel(info) != "vod/MJ/v8.2" {
		return nil, errors.New("Midjourney mapping must be vod/MJ/v8.2")
	}
	if !info.PriceData.UsePrice || info.PriceData.ModelPrice <= 0 {
		return nil, errors.New("Midjourney requires an explicit per-image price")
	}
	if request.N != nil && *request.N != 4 {
		return nil, errors.New("Midjourney generates four images; n must be 4 or omitted")
	}
	if request.Quality != "" && request.Quality != "standard" && request.Quality != "auto" {
		return nil, errors.New("Midjourney currently supports standard quality only")
	}
	if midjourneyHasPriceFlags(request.Prompt) {
		return nil, errors.New("Midjourney version, quality, speed and repeat flags require separately priced models")
	}
	prompt, err := normalizeMidjourneyPrompt(request.Prompt, request.Size)
	if err != nil {
		return nil, err
	}
	if request.ResponseFormat != "" && request.ResponseFormat != "url" && request.ResponseFormat != "b64_json" {
		return nil, errors.New("Midjourney response_format must be url or b64_json")
	}
	if len(request.OutputFormat) > 0 {
		var format string
		if common.Unmarshal(request.OutputFormat, &format) != nil || format != "png" {
			return nil, errors.New("Midjourney currently returns PNG images only")
		}
	}
	if len(request.Style) > 0 || len(request.Mask) > 0 || len(request.MaskImageURL) > 0 || len(request.Background) > 0 || len(request.Moderation) > 0 || len(request.OutputCompression) > 0 || len(request.PartialImages) > 0 || len(request.InputFidelity) > 0 || len(request.Extra) > 0 || len(request.ExtraFields) > 0 || request.LogoAdd != nil || request.Watermark != nil {
		return nil, errors.New("unsupported Midjourney parameter")
	}
	references := []tokenHubOGImageRef{}
	for _, raw := range [][]byte{request.Image, request.Images, request.ReferenceImages, request.RefAssets} {
		refs, err := tokenHubOGReferences(raw)
		if err != nil {
			return nil, err
		}
		references = append(references, refs...)
	}
	if len(references) > 1 {
		return nil, errors.New("Midjourney currently accepts one reference image")
	}
	files := []map[string]any{}
	for _, ref := range references {
		file := map[string]any{"Category": "Image", "Usage": "Reference"}
		if strings.HasPrefix(ref.ImageURL, "data:") {
			comma := strings.Index(ref.ImageURL, ",")
			if comma < 0 || !strings.Contains(ref.ImageURL[:comma], ";base64") {
				return nil, errors.New("invalid Midjourney image data URL")
			}
			data, err := base64.StdEncoding.DecodeString(ref.ImageURL[comma+1:])
			if err != nil || len(data) == 0 || len(data) > 10<<20 {
				return nil, errors.New("Midjourney reference image must be valid base64 and at most 10 MB")
			}
			// Reuse the private COS reference uploader. The large-body VOD
			// gateway is not required and task creation still happens once.
			if a.uploadReference == nil {
				return nil, errors.New("COS reference uploader unavailable")
			}
			u, err := a.uploadReference(c.Request.Context(), data)
			if err != nil {
				return nil, err
			}
			file["Type"], file["Url"] = "Url", u
		} else {
			u, err := url.Parse(ref.ImageURL)
			if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
				return nil, errors.New("Midjourney reference must use an HTTP URL")
			}
			file["Type"], file["Url"] = "Url", ref.ImageURL
		}
		files = append(files, file)
	}
	if info.RelayMode == relayconstant.RelayModeImagesEdits && len(files) == 0 {
		return nil, errors.New("Midjourney reference edits require an input image")
	}
	a.modelName, a.modelVersion, a.resolution = "MJ", "v8.2", ""
	a.outputCount = 4
	a.resultFormat = request.ResponseFormat
	a.pollTimeout = 10 * time.Minute
	body := map[string]any{"SubAppId": a.subAppID, "ModelName": "MJ", "ModelVersion": "v8.2", "Prompt": prompt, "OutputConfig": map[string]any{"StorageMode": "Temporary"}}
	if len(files) > 0 {
		body["FileInfos"] = files
	}
	data, err := common.Marshal(body)
	if err != nil {
		return nil, err
	}
	a.pricedContract, err = imageContractHash(data, true)
	return body, err
}
