package relay

import (
	"encoding/json"
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func selfHostedUtilityImageModelForRoute(info *relaycommon.RelayInfo, adaptor channel.Adaptor) string {
	if info == nil || info.ChannelMeta == nil || info.ChannelType != constant.ChannelTypeOpenAI {
		return ""
	}
	if _, ok := adaptor.(*openai.Adaptor); !ok {
		return ""
	}
	resolved := service.ResolveSelfHostedUtilityOpenAIModel(info.OriginModelName, info.UpstreamModelName)
	if service.IsSelfHostedUtilityImageModel(resolved) {
		return resolved
	}
	return ""
}

func isSelfHostedBiRefNetRoute(info *relaycommon.RelayInfo, adaptor channel.Adaptor) bool {
	return selfHostedUtilityImageModelForRoute(info, adaptor) != ""
}

// Called after model mapping and adapter initialization on every attempt. A
// channel declaration cannot opt a Base64-native adapter into this protocol.
func prepareDirectImageRoute(c *gin.Context, info *relaycommon.RelayInfo, adaptor channel.Adaptor, request *dto.ImageRequest) *types.NewAPIError {
	if err := service.ValidateImageMediaProtocol(c); err != nil {
		return directImageRequestError(err)
	}
	if err := service.ValidateImageDeliveryPreference(c); err != nil {
		return directImageRequestError(err)
	}
	selfHostedUtilityModel := selfHostedUtilityImageModelForRoute(info, adaptor)
	selfHostedBiRefNet := selfHostedUtilityModel != ""
	if selfHostedBiRefNet {
		if err := service.ValidateSelfHostedOpenAIBaseURL(info.ChannelBaseUrl); err != nil {
			return types.NewErrorWithStatusCode(&service.OnlineExperienceSafeChannelRetryError{Cause: err}, types.ErrorCodeConvertRequestFailed, http.StatusServiceUnavailable)
		}
		isMultipart := strings.Contains(strings.ToLower(c.GetHeader("Content-Type")), "multipart/form-data")
		var valErr error
		if selfHostedUtilityModel == service.SelfHostedScene3DModel {
			valErr = service.ValidateSelfHostedScene3DRequest(info.RelayMode == relayconstant.RelayModeImagesEdits, isMultipart, request)
		} else {
			valErr = service.ValidateSelfHostedBiRefNetRequest(info.RelayMode == relayconstant.RelayModeImagesEdits, isMultipart, request)
		}
		if valErr != nil {
			return directImageRequestError(valErr)
		}
	}
	info.ImageMediaProtocol = c.GetHeader(service.MediaProtocolHeader)
	if info.ImageMediaProtocol == "" {
		return nil
	}
	if err := service.ValidateDirectImageRequest(c, request); err != nil {
		return directImageRequestError(err)
	}
	if c.GetString(service.MediaTaskRefContextKey) != "" && !service.ManagedMediaImageStorageReady() {
		return types.NewErrorWithStatusCode(&service.OnlineExperienceSafeChannelRetryError{Cause: errors.New("direct-media image recovery storage is unavailable; no generation was submitted")}, types.ErrorCodeConvertRequestFailed, http.StatusServiceUnavailable)
	}
	supported := false
	if native, ok := adaptor.(interface {
		SupportsDirectImageMedia(*relaycommon.RelayInfo) bool
	}); ok {
		supported = native.SupportsDirectImageMedia(info)
	} else if _, ok := adaptor.(*openai.Adaptor); ok {
		protocol := info.ChannelSetting.ImageMediaProtocol[info.UpstreamModelName]
		if protocol == "" {
			protocol = info.ChannelSetting.ImageMediaProtocol["default"]
		}
		supported = protocol == service.ManagedMediaProtocolV1 || selfHostedBiRefNet
	}
	if !supported {
		return types.NewErrorWithStatusCode(&service.OnlineExperienceSafeChannelRetryError{Cause: errors.New("selected image route does not support managed-media-v1; no generation was submitted")}, types.ErrorCodeConvertRequestFailed, http.StatusServiceUnavailable)
	}
	if native, ok := adaptor.(interface {
		ValidateDirectImageMedia(*relaycommon.RelayInfo, *dto.ImageRequest) error
	}); ok {
		if err := native.ValidateDirectImageMedia(info, request); err != nil {
			return directImageRequestError(err)
		}
	}
	return nil
}
func directImageRequestError(err error) *types.NewAPIError {
	return types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
}

var managedImageExtraKeys = [...]string{"seed", "revise", "footnote", "aspect_ratio", "resolution", "result_type", "series_amount"}
var managedKlingExtraKeys = [...]string{"skill", "length", "style_refer_image", "subject_refer_image", "elements"}
var managedNanoBanana3ExtraKeys = [...]string{"aspect_ratio", "resolution", "thinking_level", "task"}
var managedAliAsyncImageExtraKeys = [...]string{"prompt_extend", "prompt_extend_mode", "enable_thinking", "consistent_edit", "negative_prompt", "force_rgba"}

// ImageRequest's legacy marshal intentionally drops arbitrary Extra fields.
// Keep only supported managed controls while cloning; never enable a blanket
// legacy merge or let unknown transport fields enter the supplier request.
func copyImageRequestForRoute(c *gin.Context, original *dto.ImageRequest) (*dto.ImageRequest, error) {
	request, err := common.DeepCopy(original)
	if err != nil {
		return request, err
	}
	copyManagedKeys := func(keys ...string) {
		if len(original.Extra) == 0 {
			return
		}
		if request.Extra == nil {
			request.Extra = map[string]json.RawMessage{}
		}
		for _, key := range keys {
			if value, exists := original.Extra[key]; exists {
				request.Extra[key] = append(json.RawMessage(nil), value...)
			}
		}
	}
	if !service.DirectImageMedia(c) {
		if constant.IsKlingV4ImageModel(original.Model) && len(original.Extra) > 0 {
			request.Extra = map[string]json.RawMessage{}
			copyManagedKeys(managedImageExtraKeys[:]...)
			copyManagedKeys(managedKlingExtraKeys[:]...)
		} else if constant.IsNanoBanana3Model(original.Model) && len(original.Extra) > 0 {
			request.Extra = map[string]json.RawMessage{}
			copyManagedKeys(managedNanoBanana3ExtraKeys[:]...)
		}
		return request, nil
	}
	request.Extra = map[string]json.RawMessage{}
	copyManagedKeys(managedImageExtraKeys[:]...)
	copyManagedKeys(managedAliAsyncImageExtraKeys[:]...)
	if constant.IsKlingV4ImageModel(original.Model) {
		copyManagedKeys(managedKlingExtraKeys[:]...)
	}
	if constant.IsNanoBanana3Model(original.Model) {
		copyManagedKeys(managedNanoBanana3ExtraKeys[:]...)
	}
	return request, nil
}

func convertImageForRoute(c *gin.Context, info *relaycommon.RelayInfo, adaptor channel.Adaptor, request dto.ImageRequest) (any, error) {
	if constant.ResolveSeedreamFamily(info.OriginModelName, request.Model) != "" && request.Watermark == nil {
		watermark := false
		request.Watermark = &watermark
	}
	isMultipart := strings.Contains(strings.ToLower(c.GetHeader("Content-Type")), "multipart/form-data")
	selfHostedUtilityModel := selfHostedUtilityImageModelForRoute(info, adaptor)
	selfHostedJSONEdit := selfHostedUtilityModel != "" && info.RelayMode == relayconstant.RelayModeImagesEdits && !isMultipart
	if selfHostedJSONEdit {
		editDesc := "image edit/matting"
		if selfHostedUtilityModel == service.SelfHostedScene3DModel {
			editDesc = "single-image 3D reconstruction"
		}
		validatedURL, err := service.ExtractSelfHostedSingleImageEditRef(selfHostedUtilityModel, editDesc, true, false, &request)
		if err != nil {
			return nil, err
		}
		// Rebuild a strict allowlisted JSON wire payload so dual-key objects or extra fields cannot bypass SSRF checks.
		modelRaw, err := common.Marshal(request.Model)
		if err != nil {
			return nil, err
		}
		imageRaw, err := common.Marshal([]string{validatedURL})
		if err != nil {
			return nil, err
		}
		promptRaw, err := common.Marshal(request.Prompt)
		if err != nil {
			return nil, err
		}
		fields := map[string]json.RawMessage{
			"model":  modelRaw,
			"image":  imageRaw,
			"prompt": promptRaw,
			"n":      json.RawMessage(`1`),
		}
		if rf := strings.TrimSpace(request.ResponseFormat); rf != "" {
			if rfRaw, rfErr := common.Marshal(rf); rfErr == nil {
				fields["response_format"] = rfRaw
			}
		}
		return fields, nil
	}
	if info.ImageMediaProtocol == service.ManagedMediaProtocolV1 {
		// Verified ordinary OpenAI JSON edits must not enter the legacy converter,
		// which downloads URL references and constructs multipart media in the API.
		if _, ok := adaptor.(*openai.Adaptor); ok {
			encoded, err := common.Marshal(request)
			if err != nil {
				return nil, err
			}
			var fields map[string]json.RawMessage
			if err := common.Unmarshal(encoded, &fields); err != nil {
				return nil, err
			}
			for _, key := range managedImageExtraKeys {
				if value, exists := request.Extra[key]; exists {
					fields[key] = value
				}
			}
			return fields, nil
		}
	}
	return adaptor.ConvertImageRequest(c, info, request)
}
