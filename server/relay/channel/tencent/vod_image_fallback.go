package tencent

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/imagefetch"
	"github.com/QuantumNous/new-api/service"
)

// Only the provider copy is normalized. The original public model, request and
// frozen flat retail price remain unchanged across primary and fallback routes.
func legacyVODImageSelection(request dto.ImageRequest, publicModel, family string) (dto.ImageRequest, string, error) {
	alias := constant.TencentImageFallbackModel(publicModel)
	if alias == "" || dto.TencentImageFamily(alias) != family {
		return request, "", errors.New("dynamic VOD mappings require a priced Tencent model or a matching GPT image fallback alias")
	}
	originalModel := request.Model
	request.Model = alias
	if strings.EqualFold(strings.TrimSpace(request.Quality), "auto") {
		request.Quality = ""
	}
	if strings.EqualFold(strings.TrimSpace(request.Size), "auto") && !dto.TencentImageSupportsAdaptiveSize(alias) {
		request.Size = ""
	}
	resolution, _, err := request.NormalizeTencentImageAs(publicModel)
	request.Model = originalModel
	if err != nil {
		return request, "", err
	}
	return request, resolution, nil
}

func legacyVODImageBase64(ctx context.Context, rawURL string) (string, error) {
	body, _, handled, err := service.FetchStableOpenAIImageURL(ctx, rawURL)
	if !handled {
		body, _, err = imagefetch.Download(ctx, rawURL, service.MaxStableOpenAIImageBytes)
		if err == nil {
			_, err = imagefetch.ValidateGenerated(body)
		}
	}
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(body), nil
}
