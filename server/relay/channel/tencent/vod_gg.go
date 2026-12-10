package tencent

import (
	"encoding/base64"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/gin-gonic/gin"
)

func (a *VODImageAdaptor) convertGGImage(c *gin.Context, info *relaycommon.RelayInfo, request dto.ImageRequest) (any, error) {
	if tokenHubEffectiveModel(info) != "vod/GG/4.0" {
		return nil, errors.New("VOD GG mapping must be vod/GG/4.0")
	}
	if !info.PriceData.UsePrice || info.PriceData.ModelPrice <= 0 || info.PriceData.ImagePricing == nil {
		return nil, errors.New("VOD GG images require an explicit per-image price snapshot for each resolution")
	}
	normalizedReq := request
	if info.OriginModelName != "" {
		normalizedReq.Model = info.OriginModelName
	}
	selection, err := normalizedReq.NormalizeNanoBanana3Image()
	if err != nil {
		return nil, err
	}
	priced := info.PriceData.ImagePricing
	if !constant.IsNanoBanana3Model(priced.Model) || priced.Resolution != selection.Tier || priced.OutputCount != selection.MaxOutputs() {
		return nil, errors.New("Tencent VOD GG channel must preserve the priced resolution tier and output count")
	}

	files := []map[string]any{}
	base64Bytes := 0
	hasBase64 := false
	for _, raw := range [][]byte{request.Image, request.Images, request.ReferenceImages, request.RefAssets} {
		refs, err := tokenHubOGReferences(raw)
		if err != nil {
			return nil, err
		}
		for _, ref := range refs {
			file := map[string]any{}
			if strings.HasPrefix(ref.ImageURL, "data:") {
				split := strings.Index(ref.ImageURL, ",")
				if split < 0 || !strings.Contains(ref.ImageURL[:split], ";base64") {
					return nil, errors.New("VOD reference must be a base64 data URL or HTTP URL")
				}
				data := ref.ImageURL[split+1:]
				decoded, err := base64.StdEncoding.DecodeString(data)
				if err != nil {
					return nil, errors.New("invalid reference base64")
				}
				base64Bytes += len(decoded)
				hasBase64 = true
				if base64Bytes > vodGatewayBodyBytes {
					return nil, errors.New("VOD base64 inputs must total at most 70 MB")
				}
				file["Type"] = "Base64"
				file["Base64"] = data
			} else {
				u, err := url.Parse(ref.ImageURL)
				if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
					return nil, errors.New("VOD reference must be an HTTP URL or base64 data URL")
				}
				file["Type"] = "Url"
				file["Url"] = ref.ImageURL
			}
			files = append(files, file)
		}
	}
	if len(files) > dto.NanoBanana3MaxReferences {
		return nil, errors.New("VOD GG supports at most 14 reference images")
	}
	if len(files) != priced.ReferenceCount {
		return nil, errors.New("Tencent VOD GG channel must preserve the priced reference image count")
	}
	if info.RelayMode == relayconstant.RelayModeImagesEdits && len(files) == 0 {
		return nil, errors.New("image edits require reference images")
	}

	out := map[string]any{
		"StorageMode": "Temporary",
		"Resolution":  selection.Tier,
	}
	if selection.AspectRatio != "" {
		out["AspectRatio"] = selection.AspectRatio
	}
	if selection.SVGLayering {
		out["OutputFormat"] = "png"
	} else if selection.OutputFormat != "" {
		out["OutputFormat"] = selection.OutputFormat
	}

	parameters := map[string]any{}
	if selection.Background != "" {
		parameters["background"] = selection.Background
	}
	if selection.ThinkingLevel != "" {
		parameters["thinkingLevel"] = selection.ThinkingLevel
	}
	if selection.SVGLayering {
		parameters["task"] = "svg_layering"
	}

	body := map[string]any{
		"SubAppId":     a.subAppID,
		"ModelName":    "GG",
		"ModelVersion": "4.0",
		"Prompt":       request.Prompt,
		"OutputConfig": out,
	}
	if len(parameters) > 0 {
		encodedParameters, err := common.Marshal(parameters)
		if err != nil {
			return nil, err
		}
		extInfo, err := common.Marshal(map[string]string{"AdditionalParameters": string(encodedParameters)})
		if err != nil {
			return nil, err
		}
		body["ExtInfo"] = string(extInfo)
	}
	if len(files) > 0 {
		body["FileInfos"] = files
	}

	encoded, err := common.Marshal(body)
	if err != nil {
		return nil, err
	}
	if hasBase64 {
		useCOS, routeErr := vodImageRequiresCOS(info.ChannelBaseUrl, base64Bytes, len(encoded))
		if routeErr != nil {
			return nil, routeErr
		}
		if useCOS {
			for _, file := range files {
				if file["Type"] != "Base64" {
					continue
				}
				data, decodeErr := base64.StdEncoding.DecodeString(file["Base64"].(string))
				if decodeErr != nil {
					return nil, errors.New("invalid reference base64")
				}
				if a.uploadReference == nil {
					return nil, errors.New("COS reference uploader unavailable")
				}
				uploadedURL, uploadErr := a.uploadReference(c.Request.Context(), data)
				if uploadErr != nil {
					return nil, uploadErr
				}
				delete(file, "Base64")
				file["Type"], file["Url"] = "Url", uploadedURL
			}
			info.ChannelBaseUrl = vodImageBaseURL
			encoded, err = common.Marshal(body)
			if err != nil {
				return nil, err
			}
		}
	}

	a.modelName = "GG"
	a.modelVersion = "4.0"
	a.resolution = selection.Tier
	a.aspectRatio = selection.AspectRatio
	a.customSize = ""
	a.outputCount = selection.MaxOutputs()
	a.outputFormat = selection.OutputFormat
	a.resultFormat = selection.ResponseFormat
	if a.pollTimeout < 5*time.Minute {
		a.pollTimeout = 5 * time.Minute
	}
	a.pricedContract, err = imageContractHash(encoded, true)
	if err != nil {
		return nil, err
	}
	return body, nil
}
