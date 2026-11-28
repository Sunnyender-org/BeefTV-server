package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/require"
)

func TestGetOnlineStorageReturnsOwnerScopedUsageWithoutSecrets(t *testing.T) {
	setupArtifactControllerTestDB(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 2, Username: "other", AffCode: "stor2", Quota: 100000}).Error)
	operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes = 20

	_, err := model.CreateArtifact(&model.Artifact{
		PublicID:   "art_owner_ready",
		UserId:     1,
		Type:       model.ArtifactTypeImage,
		Filename:   "ready.png",
		StorageKey: "1/art_owner_ready/ready.png",
		SizeBytes:  6,
		Status:     model.ArtifactStatusReady,
	})
	require.NoError(t, err)
	_, err = service.CreateGeneratedArtifactReservation(&model.Artifact{
		PublicID: "art_owner_reserved",
		UserId:   1,
		Type:     model.ArtifactTypeImage,
		Filename: "pending.png",
		Status:   model.ArtifactStatusUploading,
	}, 10)
	require.NoError(t, err)
	_, err = model.CreateArtifact(&model.Artifact{
		PublicID:   "art_external",
		UserId:     1,
		Type:       model.ArtifactTypeExternal,
		Filename:   "wb.bin",
		StorageKey: "external:r2:wb/key",
		SizeBytes:  4096,
		Status:     model.ArtifactStatusReady,
	})
	require.NoError(t, err)
	_, err = model.CreateArtifact(&model.Artifact{
		PublicID:   "art_other_ready",
		UserId:     2,
		Type:       model.ArtifactTypeImage,
		Filename:   "other.png",
		StorageKey: "2/art_other_ready/other.png",
		SizeBytes:  9,
		Status:     model.ArtifactStatusReady,
	})
	require.NoError(t, err)

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/online/storage", nil, 1)
	GetOnlineStorage(ctx)
	response := decodeChatAPIResponse(t, recorder.Body.Bytes())
	require.True(t, response.Success)
	require.NotContains(t, recorder.Body.String(), "storage_key")
	require.NotContains(t, recorder.Body.String(), "password")
	usage := decodeOnlineStorageUsage(t, response.Data)
	require.EqualValues(t, 20, usage.LimitBytes)
	require.EqualValues(t, 6, usage.UsedBytes)
	require.EqualValues(t, 10, usage.ReservedBytes)
	require.EqualValues(t, 4, usage.AvailableBytes)
	require.NotContains(t, response.Data, "user_id")

	otherCtx, otherRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/online/storage", nil, 2)
	GetOnlineStorage(otherCtx)
	other := decodeChatAPIResponse(t, otherRecorder.Body.Bytes())
	require.True(t, other.Success)
	otherUsage := decodeOnlineStorageUsage(t, other.Data)
	require.EqualValues(t, 9, otherUsage.UsedBytes)
	require.Zero(t, otherUsage.ReservedBytes)
	require.EqualValues(t, 11, otherUsage.AvailableBytes)
}

func decodeOnlineStorageUsage(t *testing.T, data map[string]any) service.OnlineArtifactStorageUsage {
	t.Helper()
	raw, err := common.Marshal(data)
	require.NoError(t, err)
	var usage service.OnlineArtifactStorageUsage
	require.NoError(t, common.Unmarshal(raw, &usage))
	return usage
}
