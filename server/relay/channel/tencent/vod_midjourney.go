package tencent

import (
	"encoding/base64"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/gin-gonic/gin"
)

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
	selection, err := dto.NormalizeMidjourneyV82(request.Prompt, request.Size, request.Quality)
	if err != nil {
		return nil, err
	}
	if p := info.PriceData.ImagePricing; p != nil && p.Resolution != "" {
		if selection.Tier != p.Resolution {
			return nil, errors.New("Midjourney channel must preserve the priced resolution tier")
		}
	} else if selection.HD {
		return nil, errors.New("Midjourney 2K (--hd) requires a frozen 2K price tier")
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
		// CreateAigcImageTask (AigcImageTaskInputFileInfo) accepts Type/Url only;
		// Category and Usage belong to CreateAigcVideoTask and fail with UnknownParameter here.
		file := map[string]any{}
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
	if selection.HD {
		a.pollTimeout = 12 * time.Minute
	}
	body := map[string]any{"SubAppId": a.subAppID, "ModelName": "MJ", "ModelVersion": "v8.2", "Prompt": selection.Prompt, "OutputConfig": map[string]any{"StorageMode": "Temporary"}}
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
