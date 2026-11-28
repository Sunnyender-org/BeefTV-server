package controller

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupArtifactControllerTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	prevDB := model.DB
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.ChatSession{}, &model.ChatMessage{}, &model.Artifact{}, &model.Task{}, &model.OnlineTaskOperation{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}))
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "demo", Quota: 100000}).Error)
	restoreStore := service.SetArtifactObjectStoreForTest(service.NewLocalObjectStore(t.TempDir()))
	prevLimit := operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes
	operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes = 1 << 30
	t.Cleanup(func() {
		operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes = prevLimit
		restoreStore()
		model.DB = prevDB
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func TestOnlineExperienceUploadingArtifactCannotDownloadOrDelete(t *testing.T) {
	db := setupArtifactControllerTestDB(t)
	now := common.GetTimestamp()
	taskID := "task_artifact_publish_fence"
	artifactID := "art_publish_fence"
	storageKey := "1/" + artifactID + "/result.png"
	require.NoError(t, db.Create(&model.Task{
		TaskID:     taskID,
		Platform:   constant.TaskPlatformOnlineImage,
		UserId:     1,
		Status:     model.TaskStatusQueued,
		Progress:   "0%",
		SubmitTime: now,
		CreatedAt:  now,
		UpdatedAt:  now,
	}).Error)
	require.NoError(t, db.Create(&model.OnlineTaskOperation{
		UserId:             1,
		TaskID:             taskID,
		ArtifactPublicID:   artifactID,
		IdempotencyKeyHash: strings.Repeat("a", 64),
		RequestHash:        strings.Repeat("b", 64),
		DispatchPhase:      model.OnlineTaskDispatchPhaseExecuting,
	}).Error)
	_, err := model.CreateArtifact(&model.Artifact{
		PublicID:   artifactID,
		UserId:     1,
		TaskID:     taskID,
		Type:       model.ArtifactTypeImage,
		MimeType:   "image/png",
		Filename:   "result.png",
		StorageKey: storageKey,
		SizeBytes:  15,
		Status:     model.ArtifactStatusUploading,
	})
	require.NoError(t, err)
	_, err = service.GetArtifactObjectStore().Put(t.Context(), storageKey, bytes.NewBufferString("provider-result"), "image/png")
	require.NoError(t, err)

	downloadCtx, downloadRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/artifacts/"+artifactID+"/download", nil, 1)
	downloadCtx.Params = gin.Params{{Key: "artifact_id", Value: artifactID}}
	DownloadArtifact(downloadCtx)
	rejectedDownload := decodeChatAPIResponse(t, downloadRecorder.Body.Bytes())
	require.False(t, rejectedDownload.Success)
	require.Contains(t, rejectedDownload.Message, "尚未就绪")
	require.NotContains(t, downloadRecorder.Body.String(), "provider-result")

	deleteCtx, deleteRecorder := newAuthenticatedContext(t, http.MethodDelete, "/api/artifacts/"+artifactID, nil, 1)
	deleteCtx.Params = gin.Params{{Key: "artifact_id", Value: artifactID}}
	DeleteArtifact(deleteCtx)
	rejectedDelete := decodeChatAPIResponse(t, deleteRecorder.Body.Bytes())
	require.False(t, rejectedDelete.Success)
	require.Contains(t, rejectedDelete.Message, "先取消任务")

	var stillUploading model.Artifact
	require.NoError(t, db.Where("public_id = ?", artifactID).First(&stillUploading).Error)
	require.Equal(t, model.ArtifactStatusUploading, stillUploading.Status)

	require.NoError(t, db.Model(&model.Artifact{}).Where("public_id = ?", artifactID).Update("status", model.ArtifactStatusReady).Error)
	downloadCtx, downloadRecorder = newAuthenticatedContext(t, http.MethodGet, "/api/artifacts/"+artifactID+"/download", nil, 1)
	downloadCtx.Params = gin.Params{{Key: "artifact_id", Value: artifactID}}
	DownloadArtifact(downloadCtx)
	require.Equal(t, http.StatusOK, downloadRecorder.Code)
	require.Equal(t, "provider-result", downloadRecorder.Body.String())
}

func newMultipartAuthenticatedContext(t *testing.T, target string, fields map[string]string, fileName string, fileContent []byte, userID int) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for key, value := range fields {
		require.NoError(t, writer.WriteField(key, value))
	}
	part, err := writer.CreateFormFile("file", fileName)
	require.NoError(t, err)
	_, err = part.Write(fileContent)
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, target, &body)
	ctx.Request.Header.Set("Content-Type", writer.FormDataContentType())
	ctx.Set("id", userID)
	return ctx, recorder
}

func TestArtifactControllerUploadListDownloadAndDelete(t *testing.T) {
	setupArtifactControllerTestDB(t)
	session, err := model.CreateChatSession(1, "Demo", "gpt-5.5")
	require.NoError(t, err)

	createCtx, createRecorder := newMultipartAuthenticatedContext(t, "/api/artifacts", map[string]string{
		"session_id": session.PublicID,
		"type":       "text",
	}, "notes.txt", []byte("hello artifact"), 1)
	CreateArtifact(createCtx)
	require.Equal(t, http.StatusOK, createRecorder.Code)
	created := decodeChatAPIResponse(t, createRecorder.Body.Bytes())
	require.True(t, created.Success)
	artifactID, _ := created.Data["id"].(string)
	require.True(t, strings.HasPrefix(artifactID, "art_"))
	require.NotContains(t, created.Data, "storage_key")
	require.NotContains(t, created.Data, "metadata_json")

	listCtx, listRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/artifacts", nil, 1)
	ListArtifacts(listCtx)
	listed := decodeChatAPIResponse(t, listRecorder.Body.Bytes())
	require.True(t, listed.Success)
	require.EqualValues(t, 1, listed.Data["total"])
	items, ok := listed.Data["items"].([]any)
	require.True(t, ok)
	require.Len(t, items, 1)
	listedArtifact, ok := items[0].(map[string]any)
	require.True(t, ok)
	require.NotContains(t, listedArtifact, "storage_key")
	require.NotContains(t, listedArtifact, "metadata_json")

	getCtx, getRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/artifacts/"+artifactID, nil, 1)
	getCtx.Params = gin.Params{{Key: "artifact_id", Value: artifactID}}
	GetArtifact(getCtx)
	got := decodeChatAPIResponse(t, getRecorder.Body.Bytes())
	require.True(t, got.Success)
	require.NotContains(t, got.Data, "storage_key")
	require.NotContains(t, got.Data, "metadata_json")

	downloadCtx, downloadRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/artifacts/"+artifactID+"/download", nil, 1)
	downloadCtx.Params = gin.Params{{Key: "artifact_id", Value: artifactID}}
	DownloadArtifact(downloadCtx)
	require.Equal(t, http.StatusOK, downloadRecorder.Code)
	require.Equal(t, "hello artifact", downloadRecorder.Body.String())
	require.Contains(t, downloadRecorder.Header().Get("Content-Disposition"), "notes.txt")

	otherCtx, otherRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/artifacts/"+artifactID, nil, 2)
	otherCtx.Params = gin.Params{{Key: "artifact_id", Value: artifactID}}
	GetArtifact(otherCtx)
	other := decodeChatAPIResponse(t, otherRecorder.Body.Bytes())
	require.False(t, other.Success)

	deleteCtx, deleteRecorder := newAuthenticatedContext(t, http.MethodDelete, "/api/artifacts/"+artifactID, nil, 1)
	deleteCtx.Params = gin.Params{{Key: "artifact_id", Value: artifactID}}
	DeleteArtifact(deleteCtx)
	deleted := decodeChatAPIResponse(t, deleteRecorder.Body.Bytes())
	require.True(t, deleted.Success)

	getCtx, getRecorder = newAuthenticatedContext(t, http.MethodGet, "/api/artifacts/"+artifactID, nil, 1)
	getCtx.Params = gin.Params{{Key: "artifact_id", Value: artifactID}}
	GetArtifact(getCtx)
	var response chatAPIResponse
	require.NoError(t, common.Unmarshal(getRecorder.Body.Bytes(), &response))
	require.False(t, response.Success)
}

func TestArtifactControllerRejectsOversizedUpload(t *testing.T) {
	setupArtifactControllerTestDB(t)
	oversized := bytes.Repeat([]byte("x"), int(maxArtifactUploadFileSize)+1)
	createCtx, createRecorder := newMultipartAuthenticatedContext(t, "/api/artifacts", map[string]string{
		"type": "document",
	}, "huge.txt", oversized, 1)
	CreateArtifact(createCtx)
	require.Equal(t, http.StatusOK, createRecorder.Code)
	response := decodeChatAPIResponse(t, createRecorder.Body.Bytes())
	require.False(t, response.Success)

	var total int64
	require.NoError(t, model.DB.Model(&model.Artifact{}).Count(&total).Error)
	require.EqualValues(t, 0, total)
}

func TestArtifactControllerSniffsMimeInsteadOfTrustingRequestedType(t *testing.T) {
	setupArtifactControllerTestDB(t)
	createCtx, createRecorder := newMultipartAuthenticatedContext(t, "/api/artifacts", map[string]string{
		"type": "image",
	}, "notes.txt", []byte("hello artifact"), 1)
	CreateArtifact(createCtx)
	require.Equal(t, http.StatusOK, createRecorder.Code)
	created := decodeChatAPIResponse(t, createRecorder.Body.Bytes())
	require.True(t, created.Success)
	require.Equal(t, "text", created.Data["type"])
	require.Contains(t, created.Data["mime_type"], "text/plain")
}

func TestArtifactControllerRejectsStorageCapExceeded(t *testing.T) {
	setupArtifactControllerTestDB(t)
	operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes = 8
	_, err := model.CreateArtifact(&model.Artifact{
		PublicID:   "art_existing",
		UserId:     1,
		Type:       model.ArtifactTypeText,
		Filename:   "existing.txt",
		StorageKey: "1/art_existing/existing.txt",
		SizeBytes:  6,
		Status:     model.ArtifactStatusReady,
	})
	require.NoError(t, err)

	createCtx, createRecorder := newMultipartAuthenticatedContext(t, "/api/artifacts", nil, "notes.txt", []byte("hello"), 1)
	CreateArtifact(createCtx)
	require.Equal(t, http.StatusOK, createRecorder.Code)
	response := decodeChatAPIResponse(t, createRecorder.Body.Bytes())
	require.False(t, response.Success)
	require.Contains(t, response.Message, "产物存储空间不足")

	var total int64
	require.NoError(t, model.DB.Model(&model.Artifact{}).Count(&total).Error)
	require.EqualValues(t, 1, total)
}

type failPutObjectStore struct{}

func (failPutObjectStore) Put(context.Context, string, io.Reader, string) (service.StoredObject, error) {
	return service.StoredObject{}, errors.New("r2 unavailable")
}
func (failPutObjectStore) Get(context.Context, string) (io.ReadCloser, service.ObjectMeta, error) {
	return nil, service.ObjectMeta{}, errors.New("not found")
}
func (failPutObjectStore) Delete(context.Context, string) error { return nil }
func (failPutObjectStore) SignedURL(context.Context, string, time.Duration) (string, error) {
	return "", errors.New("unsupported")
}

func TestArtifactDownloadRejectsForeignUserAndRedirectsR2Owner(t *testing.T) {
	setupArtifactControllerTestDB(t)
	createCtx, createRecorder := newMultipartAuthenticatedContext(t, "/api/artifacts", map[string]string{
		"type": "text",
	}, "notes.txt", []byte("hello artifact"), 1)
	CreateArtifact(createCtx)
	created := decodeChatAPIResponse(t, createRecorder.Body.Bytes())
	require.True(t, created.Success)
	artifactID, _ := created.Data["id"].(string)

	otherCtx, otherRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/artifacts/"+artifactID+"/download", nil, 2)
	otherCtx.Params = gin.Params{{Key: "artifact_id", Value: artifactID}}
	DownloadArtifact(otherCtx)
	other := decodeChatAPIResponse(t, otherRecorder.Body.Bytes())
	require.False(t, other.Success)
	require.Empty(t, otherRecorder.Header().Get("Location"))
	require.NotContains(t, otherRecorder.Body.String(), "hello artifact")

	keyring, err := service.NewDeliveryKeyringForTest(bytes.Repeat([]byte{0x1b}, 32), nil)
	require.NoError(t, err)
	objectID := bytes.Repeat([]byte{0x77}, 16)
	storageKey, err := service.BuildOpaqueObjectKey(service.ObjectKindArtifactImage, objectID)
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.Artifact{}).Where("public_id = ?", artifactID).Update("storage_key", storageKey).Error)
	restore := service.SetImageDeliveryForTest(service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{
		ArtifactRedirect: true,
		Keyring:          keyring,
		DeliveryBaseURL:  "https://images.example.invalid",
		Now:              func() time.Time { return time.Unix(1_900_000_000, 0).UTC() },
		WorkerTTL:        time.Minute,
	}))
	t.Cleanup(restore)

	ownerCtx, ownerRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/artifacts/"+artifactID+"/download", nil, 1)
	ownerCtx.Params = gin.Params{{Key: "artifact_id", Value: artifactID}}
	DownloadArtifact(ownerCtx)
	require.Equal(t, http.StatusFound, ownerRecorder.Code)
	location := ownerRecorder.Header().Get("Location")
	require.True(t, strings.HasPrefix(location, "https://images.example.invalid/o/"))
	require.NotContains(t, location, storageKey)
	require.NotContains(t, location, artifactID)
	require.NotContains(t, ownerRecorder.Body.String(), "hello artifact")
}

func TestCreateArtifactDoesNotMarkReadyWhenObjectStorePutFails(t *testing.T) {
	setupArtifactControllerTestDB(t)
	restore := service.SetArtifactObjectStoreForTest(failPutObjectStore{})
	t.Cleanup(restore)

	createCtx, createRecorder := newMultipartAuthenticatedContext(t, "/api/artifacts", nil, "notes.txt", []byte("hello"), 1)
	CreateArtifact(createCtx)
	response := decodeChatAPIResponse(t, createRecorder.Body.Bytes())
	require.False(t, response.Success)

	var total int64
	require.NoError(t, model.DB.Model(&model.Artifact{}).Count(&total).Error)
	require.EqualValues(t, 0, total)
}

// The admin task log previews results across users, so a dashboard
// administrator session may download any ready artifact. API keys keep owner
// isolation even when their owner is an administrator, and non-admins gain
// nothing.
func TestArtifactDownloadGrantsDashboardAdminOnly(t *testing.T) {
	setupArtifactControllerTestDB(t)
	createCtx, createRecorder := newMultipartAuthenticatedContext(t, "/api/artifacts", map[string]string{
		"type": "text",
	}, "notes.txt", []byte("hello artifact"), 1)
	CreateArtifact(createCtx)
	created := decodeChatAPIResponse(t, createRecorder.Body.Bytes())
	require.True(t, created.Success)
	artifactID, _ := created.Data["id"].(string)

	adminCtx, adminRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/artifacts/"+artifactID+"/download", nil, 2)
	adminCtx.Params = gin.Params{{Key: "artifact_id", Value: artifactID}}
	adminCtx.Set("role", common.RoleAdminUser)
	DownloadArtifact(adminCtx)
	require.Equal(t, http.StatusOK, adminRecorder.Code)
	require.Equal(t, "hello artifact", adminRecorder.Body.String())

	adminKeyCtx, adminKeyRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/artifacts/"+artifactID+"/download", nil, 2)
	adminKeyCtx.Params = gin.Params{{Key: "artifact_id", Value: artifactID}}
	adminKeyCtx.Set("role", common.RoleAdminUser)
	adminKeyCtx.Set("token_id", 42)
	DownloadArtifact(adminKeyCtx)
	adminKey := decodeChatAPIResponse(t, adminKeyRecorder.Body.Bytes())
	require.False(t, adminKey.Success, "an API key must not inherit the operator's reach")
	require.NotContains(t, adminKeyRecorder.Body.String(), "hello artifact")

	userCtx, userRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/artifacts/"+artifactID+"/download", nil, 3)
	userCtx.Params = gin.Params{{Key: "artifact_id", Value: artifactID}}
	userCtx.Set("role", common.RoleCommonUser)
	DownloadArtifact(userCtx)
	user := decodeChatAPIResponse(t, userRecorder.Body.Bytes())
	require.False(t, user.Success)
	require.NotContains(t, userRecorder.Body.String(), "hello artifact")
}

// A video upload may exceed the document cap, but the same size in a non-video
// type must still be refused. This is the boundary the online experience relies on.
func TestArtifactControllerUploadAdmitsVideoAboveTheDocumentCap(t *testing.T) {
	setupArtifactControllerTestDB(t)
	video := make([]byte, 25<<20)
	copy(video, []byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'})
	createCtx, createRecorder := newMultipartAuthenticatedContext(t, "/api/artifacts", nil, "clip.mp4", video, 1)
	CreateArtifact(createCtx)
	response := decodeChatAPIResponse(t, createRecorder.Body.Bytes())
	require.True(t, response.Success, "a 25 MB video must pass the type-aware admission: %s", response.Message)

	oversized := bytes.Repeat([]byte("x"), 25<<20)
	textCtx, textRecorder := newMultipartAuthenticatedContext(t, "/api/artifacts", nil, "huge.txt", oversized, 1)
	CreateArtifact(textCtx)
	textResponse := decodeChatAPIResponse(t, textRecorder.Body.Bytes())
	require.False(t, textResponse.Success, "the same size as text must stay refused")
}
