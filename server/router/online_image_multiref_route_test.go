package router

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

func TestOnlineImageMultiReferenceQuoteAndSubmit(t *testing.T) {
	fixture := setupOnlineTaskRouteFixture(t)
	service.InitTokenEncoders()
	previousCountToken := constant.CountToken
	constant.CountToken = true
	t.Cleanup(func() { constant.CountToken = previousCountToken })
	enableOnlineTaskRouteV3(t)
	first := fixture.readyImage(onlineTaskRouteUserID, "one.png", 12)
	second := fixture.readyImage(onlineTaskRouteUserID, "two.png", 16)
	quotaBefore := fixture.userQuota(onlineTaskRouteUserID)

	twoRefs := onlineTaskRequestBody(t, "edit with two references", map[string]any{
		"operation":           "edit",
		"source_artifact_id":  first.PublicID,
		"source_artifact_ids": []string{second.PublicID},
	})
	quoted := fixture.request(http.MethodPost, "/api/online/image/quote", onlineTaskRouteUserID, "", twoRefs)
	require.Equal(t, http.StatusOK, quoted.Code, quoted.Body.String())
	var quote struct {
		Data dto.OnlineExperienceImageQuoteResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(quoted.Body.Bytes(), &quote))
	require.Positive(t, quote.Data.EstimatedQuota)

	accepted := requireOnlineTaskAccepted(t, fixture.request(http.MethodPost, "/api/online/tasks", onlineTaskRouteUserID, "image-two-refs-0000001", twoRefs))
	lifecycle := fixture.loadLifecycle(accepted.TaskID)
	require.Equal(t, quote.Data.EstimatedQuota, lifecycle.Ledger.ReservedQuota)
	require.Equal(t, first.PublicID, lifecycle.Artifact.ParentPublicID)
	require.Equal(t, first.PublicID, lifecycle.Payload.SourceArtifactPublicID)
	require.Contains(t, lifecycle.Payload.PayloadJSON, second.PublicID)
	require.Equal(t, uint(1), mustOnlineTaskN(t, lifecycle.Payload.PayloadJSON))
	require.Equal(t, int64(1), fixture.countRows(&model.OnlineTaskOperation{}))
	require.Equal(t, quotaBefore-int(quote.Data.EstimatedQuota), fixture.userQuota(onlineTaskRouteUserID))

	replayed := requireOnlineTaskAccepted(t, fixture.request(http.MethodPost, "/api/online/tasks", onlineTaskRouteUserID, "image-two-refs-0000001", twoRefs))
	require.True(t, replayed.Replayed)
	require.Equal(t, accepted.TaskID, replayed.TaskID)
	require.Equal(t, int64(1), fixture.countRows(&model.OnlineTaskOperation{}))
	require.Zero(t, fixture.upstreamHit.Load())
}

func TestOnlineImageSingularReferenceRemainsBackwardCompatible(t *testing.T) {
	fixture := setupOnlineTaskRouteFixture(t)
	service.InitTokenEncoders()
	previousCountToken := constant.CountToken
	constant.CountToken = true
	t.Cleanup(func() { constant.CountToken = previousCountToken })
	enableOnlineTaskRouteV3(t)
	source := fixture.readyImage(onlineTaskRouteUserID, "single.png", 10)
	body := onlineTaskRequestBody(t, "edit one image", map[string]any{
		"operation":          "edit",
		"source_artifact_id": source.PublicID,
	})
	quoted := fixture.request(http.MethodPost, "/api/online/image/quote", onlineTaskRouteUserID, "", body)
	require.Equal(t, http.StatusOK, quoted.Code, quoted.Body.String())
	accepted := requireOnlineTaskAccepted(t, fixture.request(http.MethodPost, "/api/online/tasks", onlineTaskRouteUserID, "image-one-ref-00000001", body))
	lifecycle := fixture.loadLifecycle(accepted.TaskID)
	require.Equal(t, source.PublicID, lifecycle.Payload.SourceArtifactPublicID)
	require.NotContains(t, lifecycle.Payload.PayloadJSON, `"source_artifact_ids"`)
}

func TestOnlineImageDuplicateReferencesAreIdempotent(t *testing.T) {
	fixture := setupOnlineTaskRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	source := fixture.readyImage(onlineTaskRouteUserID, "dup.png", 10)
	body := onlineTaskRequestBody(t, "duplicate refs", map[string]any{
		"operation":           "edit",
		"source_artifact_id":  source.PublicID,
		"source_artifact_ids": []string{source.PublicID, source.PublicID},
	})
	accepted := requireOnlineTaskAccepted(t, fixture.request(http.MethodPost, "/api/online/tasks", onlineTaskRouteUserID, "image-dup-refs-00000001", body))
	lifecycle := fixture.loadLifecycle(accepted.TaskID)
	require.Equal(t, source.PublicID, lifecycle.Payload.SourceArtifactPublicID)
	require.NotContains(t, lifecycle.Payload.PayloadJSON, `"source_artifact_ids"`)
}

func TestOnlineImageRejectsWrongOwnerSecondReferenceBeforeMoney(t *testing.T) {
	fixture := setupOnlineTaskRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	own := fixture.readyImage(onlineTaskRouteUserID, "own.png", 10)
	foreign := fixture.readyImage(onlineTaskRouteOtherUserID, "foreign.png", 10)
	quotaBefore := fixture.userQuota(onlineTaskRouteUserID)
	body := onlineTaskRequestBody(t, "cross user second ref", map[string]any{
		"operation":           "edit",
		"source_artifact_id":  own.PublicID,
		"source_artifact_ids": []string{foreign.PublicID},
	})
	for _, path := range []string{"/api/online/image/quote", "/api/online/tasks"} {
		recorder := fixture.request(http.MethodPost, path, onlineTaskRouteUserID, "image-foreign-second-001", body)
		require.Equal(t, http.StatusUnprocessableEntity, recorder.Code, recorder.Body.String())
		require.Equal(t, "SOURCE_ARTIFACT_UNAVAILABLE", onlineTaskErrorCode(t, recorder.Body.Bytes()))
	}
	require.Zero(t, fixture.countRows(&model.Task{}))
	require.Equal(t, quotaBefore, fixture.userQuota(onlineTaskRouteUserID))
}

func TestOnlineImageRejectsOversizeAndExcessReferencesBeforeMoney(t *testing.T) {
	fixture := setupOnlineTaskRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	own := fixture.readyImage(onlineTaskRouteUserID, "ok.png", 10)
	huge := fixture.readyImage(onlineTaskRouteUserID, "huge.png", service.MaxArtifactUploadFileSize+1)
	quotaBefore := fixture.userQuota(onlineTaskRouteUserID)

	oversize := onlineTaskRequestBody(t, "oversize second ref", map[string]any{
		"operation":           "edit",
		"source_artifact_id":  own.PublicID,
		"source_artifact_ids": []string{huge.PublicID},
	})
	excessIDs := make([]string, 16)
	for i := range excessIDs {
		excessIDs[i] = "art_excess_" + string(rune('a'+i))
	}
	excess := onlineTaskRequestBody(t, "too many refs", map[string]any{
		"operation":           "edit",
		"source_artifact_id":  own.PublicID,
		"source_artifact_ids": excessIDs,
	})
	nTwo := onlineTaskRequestBody(t, "two outputs", map[string]any{"n": 2})

	for _, body := range [][]byte{oversize, excess, nTwo} {
		for _, path := range []string{"/api/online/image/quote", "/api/online/tasks"} {
			recorder := fixture.request(http.MethodPost, path, onlineTaskRouteUserID, "image-limit-case-000001", body)
			require.GreaterOrEqual(t, recorder.Code, 400, recorder.Body.String())
		}
	}
	require.Zero(t, fixture.countRows(&model.Task{}))
	require.Equal(t, quotaBefore, fixture.userQuota(onlineTaskRouteUserID))
	require.Zero(t, fixture.upstreamHit.Load())
}

func (fixture *onlineTaskRouteFixture) readyImage(userID int, filename string, size int64) *model.Artifact {
	fixture.t.Helper()
	artifact, err := model.CreateArtifact(&model.Artifact{
		UserId:     userID,
		Type:       model.ArtifactTypeImage,
		MimeType:   "image/png",
		Filename:   filename,
		StorageKey: filename,
		SizeBytes:  size,
		Status:     model.ArtifactStatusReady,
	})
	require.NoError(fixture.t, err)
	return artifact
}

func mustOnlineTaskN(t *testing.T, payloadJSON string) uint {
	t.Helper()
	var request dto.OnlineExperienceTaskSubmitRequest
	require.NoError(t, common.UnmarshalJsonStr(payloadJSON, &request))
	require.NotNil(t, request.N)
	return *request.N
}
