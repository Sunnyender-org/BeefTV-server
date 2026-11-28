package service

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// Verified adapter/protocol limits. Do not invent a global 16 for unknown
// routes. Sources:
//   - gpt_image.MaxReferenceImages = 16 (official images/edits contract)
//   - chatgpt_web.maxRefImages = 4
//   - OpenAI images/edits for the gpt-image-2 / gpt-image-2.5 family = 16
//     (same official contract; the type-1 adaptor already forwards image[])
const (
	onlineImageMaxReferenceImagesGPTImage             = 16
	onlineImageMaxReferenceImagesChatGPTWeb           = 4
	onlineImageMaxReferenceImagesOpenAIGptImageFamily = 16
	onlineImageMaxReferenceImagesConservative         = 1
)

var (
	ErrOnlineExperienceImageSourceRequired    = errors.New("online experience image source is required")
	ErrOnlineExperienceImageSourceUnavailable = errors.New("online experience image source is unavailable")
	ErrOnlineExperienceImageSourceInvalid     = errors.New("online experience image source is invalid")
	ErrOnlineExperienceImageSourceLimit       = errors.New("online experience image source limit exceeded")
)

// OnlineExperienceSourceArtifactIDs merges source_artifact_id then
// source_artifact_ids, preserving first-seen order. Empty values are dropped.
func OnlineExperienceSourceArtifactIDs(request dto.OnlineExperienceTaskSubmitRequest) []string {
	return onlineExperienceSourceArtifactIDs(request)
}

func onlineExperienceSourceArtifactIDs(request dto.OnlineExperienceTaskSubmitRequest) []string {
	ids := make([]string, 0, 1+len(request.SourceArtifactIDs))
	seen := make(map[string]struct{})
	primary := optionalOnlineTaskStringValue(request.SourceArtifactID)
	if primary != "" {
		ids = append(ids, primary)
		seen[primary] = struct{}{}
	}
	for _, extra := range request.SourceArtifactIDs {
		if extra == "" {
			continue
		}
		if _, exists := seen[extra]; exists {
			continue
		}
		seen[extra] = struct{}{}
		ids = append(ids, extra)
	}
	return ids
}

func canonicalizeOnlineExperienceImageSourceIDs(request *dto.OnlineExperienceTaskSubmitRequest) {
	if request == nil {
		return
	}
	ids := onlineExperienceSourceArtifactIDs(*request)
	if len(ids) == 0 {
		request.SourceArtifactID = nil
		request.SourceArtifactIDs = nil
		return
	}
	first := ids[0]
	request.SourceArtifactID = &first
	if len(ids) > 1 {
		request.SourceArtifactIDs = append([]string(nil), ids[1:]...)
		return
	}
	request.SourceArtifactIDs = nil
}

// onlineImageMaxReferenceImages is the verified per-channel protocol cap.
// Unknown models and undeclared OpenAI aliases stay at 1.
func onlineImageMaxReferenceImages(channelType int, finalModel string) int {
	switch channelType {
	case constant.ChannelTypeTencent:
		if onlineImageModelSupportedByChannel(channelType, finalModel) {
			return 16
		}
		return onlineImageMaxReferenceImagesConservative
	case constant.ChannelTypeGptImage:
		if constant.IsGptImageToolModel(finalModel) {
			return onlineImageMaxReferenceImagesGPTImage
		}
		return onlineImageMaxReferenceImagesConservative
	case constant.ChannelTypeChatGPTWeb:
		return onlineImageMaxReferenceImagesChatGPTWeb
	case constant.ChannelTypeOpenAI:
		if onlineImageOpenAIFamilySupportsMultiReference(finalModel) {
			return onlineImageMaxReferenceImagesOpenAIGptImageFamily
		}
		return onlineImageMaxReferenceImagesConservative
	default:
		return onlineImageMaxReferenceImagesConservative
	}
}

func onlineImageOpenAIFamilySupportsMultiReference(finalModel string) bool {
	normalized := strings.ToLower(strings.TrimSpace(finalModel))
	if normalized == "gpt-image-2" || strings.HasPrefix(normalized, "gpt-image-2-") {
		return true
	}
	if normalized == "gpt-image-2.5" || strings.HasPrefix(normalized, "gpt-image-2.5-") {
		return true
	}
	if normalized == "gpt-image-2.6" || strings.HasPrefix(normalized, "gpt-image-2.6-") {
		return true
	}
	return false
}

func mergeOnlineImageMaxReferenceImages(current int, hasCurrent bool, candidate int) (int, bool) {
	if candidate <= 0 {
		candidate = onlineImageMaxReferenceImagesConservative
	}
	if !hasCurrent || candidate > current {
		return candidate, true
	}
	return current, true
}

// ResolveOnlineExperienceImageMaxReferenceImages returns the advertised
// protocol cap for one already-resolved image model/group/operation.
func ResolveOnlineExperienceImageMaxReferenceImages(userID int, modelName, group, operation, walletMarket string) (int, error) {
	modelName = strings.TrimSpace(modelName)
	group = strings.TrimSpace(group)
	operation = strings.ToLower(strings.TrimSpace(operation))
	capabilities, err := ResolveOnlineMediaCapabilities(userID, walletMarket)
	if err != nil {
		return 0, err
	}
	for _, capability := range capabilities {
		if capability.MediaType != "image" || capability.Model != modelName || capability.Group != group {
			continue
		}
		for _, supported := range capability.Operations {
			if supported != operation {
				continue
			}
			if capability.MaxReferenceImages != nil && *capability.MaxReferenceImages > 0 {
				return *capability.MaxReferenceImages, nil
			}
			return onlineImageMaxReferenceImagesConservative, nil
		}
	}
	return 0, ErrOnlineExperienceCapabilityUnavailable
}

// ValidateOnlineExperienceImageSources checks every merged reference before
// quote or submit may reserve funds. Generate may carry an optional parent
// image for lineage; only edit dispatches those bytes upstream.
func ValidateOnlineExperienceImageSources(userID int, request dto.OnlineExperienceTaskSubmitRequest, maxRefs int) error {
	ids := onlineExperienceSourceArtifactIDs(request)
	if maxRefs <= 0 || request.Operation != constant.GptImageActionEdit {
		maxRefs = onlineImageMaxReferenceImagesConservative
	}
	if request.Operation == constant.GptImageActionEdit && len(ids) == 0 {
		return ErrOnlineExperienceImageSourceRequired
	}
	if len(ids) > maxRefs {
		return ErrOnlineExperienceImageSourceLimit
	}
	for _, id := range ids {
		artifact, err := model.GetArtifactByPublicID(userID, id)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrOnlineExperienceImageSourceUnavailable
			}
			return err
		}
		if artifact.Status != model.ArtifactStatusReady || artifact.Type != model.ArtifactTypeImage || !strings.HasPrefix(strings.ToLower(artifact.MimeType), "image/") {
			return ErrOnlineExperienceImageSourceInvalid
		}
		if artifact.SizeBytes > MaxArtifactUploadFileSize {
			return ErrOnlineExperienceImageSourceInvalid
		}
	}
	return nil
}
