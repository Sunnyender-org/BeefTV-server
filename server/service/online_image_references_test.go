package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestOnlineExperienceImageSourceIDsMergeDedupAndCanonicalize(t *testing.T) {
	first := "art_one"
	request := dto.OnlineExperienceTaskSubmitRequest{
		Operation:         constant.GptImageActionEdit,
		Model:             "gpt-image-2",
		Prompt:            "edit",
		SourceArtifactID:  &first,
		SourceArtifactIDs: []string{" art_one ", "art_two", "art_two", ""},
	}
	normalized, err := NormalizeOnlineExperienceTaskRequest(request)
	require.NoError(t, err)
	require.Equal(t, "art_one", optionalOnlineTaskStringValue(normalized.SourceArtifactID))
	require.Equal(t, []string{"art_two"}, normalized.SourceArtifactIDs)
	require.Equal(t, []string{"art_one", "art_two"}, OnlineExperienceSourceArtifactIDs(normalized))

	onlyPlural := dto.OnlineExperienceTaskSubmitRequest{
		Operation:         constant.GptImageActionEdit,
		Model:             "gpt-image-2",
		Prompt:            "edit",
		SourceArtifactIDs: []string{"art_one", "art_two"},
	}
	canonical, err := NormalizeOnlineExperienceTaskRequest(onlyPlural)
	require.NoError(t, err)
	require.Equal(t, normalized.SourceArtifactID, canonical.SourceArtifactID)
	require.Equal(t, normalized.SourceArtifactIDs, canonical.SourceArtifactIDs)

	key := "idempotent-image-refs-01"
	_, hashA, _, err := onlineExperienceTaskDigests(key, normalized)
	require.NoError(t, err)
	_, hashB, _, err := onlineExperienceTaskDigests(key, canonical)
	require.NoError(t, err)
	require.Equal(t, hashA, hashB)
}

func TestOnlineExperienceImageOutputCountStaysOne(t *testing.T) {
	two := uint(2)
	_, err := NormalizeOnlineExperienceTaskRequest(dto.OnlineExperienceTaskSubmitRequest{
		Operation: constant.GptImageActionEdit,
		Model:     "gpt-image-2",
		Prompt:    "edit",
		N:         &two,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "n must be 1")
}

func TestOnlineImageMaxReferenceImagesUsesVerifiedProtocol(t *testing.T) {
	require.Equal(t, 16, onlineImageMaxReferenceImages(constant.ChannelTypeGptImage, "gpt-image-2.5-sunburst"))
	require.Equal(t, 16, onlineImageMaxReferenceImages(constant.ChannelTypeOpenAI, "gpt-image-2"))
	require.Equal(t, 16, onlineImageMaxReferenceImages(constant.ChannelTypeOpenAI, "gpt-image-2.5-flare"))
	require.Equal(t, 4, onlineImageMaxReferenceImages(constant.ChannelTypeChatGPTWeb, "gpt-image-2"))
	require.Equal(t, 1, onlineImageMaxReferenceImages(constant.ChannelTypeOpenAI, "nano-banana-2"))
	require.Equal(t, 1, onlineImageMaxReferenceImages(constant.ChannelTypeOpenAI, "dall-e-3"))
}

func TestValidateOnlineExperienceImageSourcesCoversOwnerTypeLimitAndSize(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "owner", AffCode: "owner-aff", Password: "x", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Group: "member"}).Error)
	require.NoError(t, db.Create(&model.User{Id: 2, Username: "other", AffCode: "other-aff", Password: "x", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Group: "member"}).Error)
	own := &model.Artifact{
		UserId: 1, Type: model.ArtifactTypeImage, MimeType: "image/png", Filename: "own.png",
		StorageKey: "own.png", SizeBytes: 12, Status: model.ArtifactStatusReady,
	}
	foreign := &model.Artifact{
		UserId: 2, Type: model.ArtifactTypeImage, MimeType: "image/png", Filename: "foreign.png",
		StorageKey: "foreign.png", SizeBytes: 12, Status: model.ArtifactStatusReady,
	}
	video := &model.Artifact{
		UserId: 1, Type: model.ArtifactTypeVideo, MimeType: "video/mp4", Filename: "clip.mp4",
		StorageKey: "clip.mp4", SizeBytes: 12, Status: model.ArtifactStatusReady,
	}
	huge := &model.Artifact{
		UserId: 1, Type: model.ArtifactTypeImage, MimeType: "image/png", Filename: "huge.png",
		StorageKey: "huge.png", SizeBytes: MaxArtifactUploadFileSize + 1, Status: model.ArtifactStatusReady,
	}
	uploading := &model.Artifact{
		UserId: 1, Type: model.ArtifactTypeImage, MimeType: "image/png", Filename: "up.png",
		StorageKey: "up.png", SizeBytes: 12, Status: model.ArtifactStatusUploading,
	}
	for _, artifact := range []*model.Artifact{own, foreign, video, huge, uploading} {
		created, err := model.CreateArtifact(artifact)
		require.NoError(t, err)
		*artifact = *created
	}

	edit := dto.OnlineExperienceTaskSubmitRequest{Operation: constant.GptImageActionEdit, Model: "gpt-image-2", Prompt: "x"}
	require.ErrorIs(t, ValidateOnlineExperienceImageSources(1, edit, 16), ErrOnlineExperienceImageSourceRequired)

	edit.SourceArtifactID = &own.PublicID
	require.NoError(t, ValidateOnlineExperienceImageSources(1, edit, 16))

	edit.SourceArtifactIDs = []string{foreign.PublicID}
	require.ErrorIs(t, ValidateOnlineExperienceImageSources(1, edit, 16), ErrOnlineExperienceImageSourceUnavailable)

	edit.SourceArtifactIDs = []string{video.PublicID}
	require.ErrorIs(t, ValidateOnlineExperienceImageSources(1, edit, 16), ErrOnlineExperienceImageSourceInvalid)

	edit.SourceArtifactIDs = []string{huge.PublicID}
	require.ErrorIs(t, ValidateOnlineExperienceImageSources(1, edit, 16), ErrOnlineExperienceImageSourceInvalid)

	edit.SourceArtifactIDs = []string{uploading.PublicID}
	require.ErrorIs(t, ValidateOnlineExperienceImageSources(1, edit, 16), ErrOnlineExperienceImageSourceInvalid)

	edit.SourceArtifactIDs = []string{own.PublicID, "art_second"}
	require.ErrorIs(t, ValidateOnlineExperienceImageSources(1, edit, 1), ErrOnlineExperienceImageSourceLimit)
}

func TestGenerateAcceptsOnlyOneLineageParent(t *testing.T) {
	request := dto.OnlineExperienceTaskSubmitRequest{Operation: constant.GptImageActionGenerate, SourceArtifactIDs: []string{"parent-one", "parent-two"}}
	require.ErrorIs(t, ValidateOnlineExperienceImageSources(1, request, 16), ErrOnlineExperienceImageSourceLimit)
}
