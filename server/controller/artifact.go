package controller

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type imageEditArtifactRequest struct {
	SessionID string `json:"session_id"`
	MessageID string `json:"message_id"`
	Prompt    string `json:"prompt"`
	Model     string `json:"model"`
	Size      string `json:"size"`
	Quality   string `json:"quality"`
}

type artifactResponse struct {
	ID              string `json:"id"`
	UserId          int    `json:"user_id"`
	SessionPublicID string `json:"session_id,omitempty"`
	MessagePublicID string `json:"message_id,omitempty"`
	TaskID          string `json:"task_id,omitempty"`
	ParentPublicID  string `json:"parent_id,omitempty"`
	Type            string `json:"type"`
	MimeType        string `json:"mime_type,omitempty"`
	Filename        string `json:"filename"`
	SizeBytes       int64  `json:"size_bytes"`
	Status          string `json:"status"`
	CreatedAt       int64  `json:"created_at"`
	UpdatedAt       int64  `json:"updated_at"`
}

const (
	maxArtifactUploadFileSize int64 = service.MaxArtifactUploadFileSize
	// The request cap must admit the largest per-type upload, otherwise a video the
	// type rules accept is rejected earlier by the multipart reader.
	maxArtifactUploadRequestSize int64 = service.MaxUserVideoUploadBytes + (1 << 20)
)

func newArtifactResponse(artifact *model.Artifact) artifactResponse {
	if artifact == nil {
		return artifactResponse{}
	}
	return artifactResponse{
		ID:              artifact.PublicID,
		UserId:          artifact.UserId,
		SessionPublicID: artifact.SessionPublicID,
		MessagePublicID: artifact.MessagePublicID,
		TaskID:          artifact.TaskID,
		ParentPublicID:  artifact.ParentPublicID,
		Type:            artifact.Type,
		MimeType:        artifact.MimeType,
		Filename:        artifact.Filename,
		SizeBytes:       artifact.SizeBytes,
		Status:          artifact.Status,
		CreatedAt:       artifact.CreatedAt,
		UpdatedAt:       artifact.UpdatedAt,
	}
}

func newArtifactResponses(artifacts []*model.Artifact) []artifactResponse {
	responses := make([]artifactResponse, 0, len(artifacts))
	for _, artifact := range artifacts {
		if artifact != nil {
			responses = append(responses, newArtifactResponse(artifact))
		}
	}
	return responses
}

func handleArtifactNotFound(c *gin.Context, err error) bool {
	if err == nil {
		return false
	}
	if err == gorm.ErrRecordNotFound {
		common.ApiErrorMsg(c, "产物不存在")
		return true
	}
	common.ApiError(c, err)
	return true
}

func ListArtifacts(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	userId := c.GetInt("id")
	artifacts, total, err := model.ListArtifacts(userId, pageInfo.GetStartIdx(), pageInfo.GetPageSize(), c.Query("type"), c.Query("q"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(newArtifactResponses(artifacts))
	common.ApiSuccess(c, pageInfo)
}

func CreateArtifact(c *gin.Context) {
	userId := c.GetInt("id")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxArtifactUploadRequestSize)
	file, header, err := c.Request.FormFile("file")
	if err != nil {
		if strings.Contains(err.Error(), "http: request body too large") {
			common.ApiErrorMsg(c, "上传文件过大")
			return
		}
		common.ApiErrorMsg(c, "未找到上传文件")
		return
	}
	defer file.Close()

	sessionID := strings.TrimSpace(c.PostForm("session_id"))
	if sessionID != "" {
		if _, err := model.GetChatSessionByPublicID(userId, sessionID); handleChatNotFound(c, err) {
			return
		}
	}
	messageID := strings.TrimSpace(c.PostForm("message_id"))
	if messageID != "" {
		if _, err := model.GetChatMessageByPublicID(userId, messageID); handleChatNotFound(c, err) {
			return
		}
	}
	metadataJSON := strings.TrimSpace(c.PostForm("metadata_json"))
	if metadataJSON != "" {
		var metadata any
		if err := common.UnmarshalJsonStr(metadataJSON, &metadata); err != nil {
			common.ApiError(c, fmt.Errorf("invalid metadata_json: %w", err))
			return
		}
	}

	filename := service.SanitizeArtifactFilename(header.Filename)
	sniff := make([]byte, 512)
	n, readErr := file.Read(sniff)
	if readErr != nil && readErr != io.EOF {
		common.ApiError(c, readErr)
		return
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		common.ApiError(c, err)
		return
	}
	// The media type decides the ceiling, so it is resolved before the size check:
	// video has its own cap, and every other type keeps the 20 MB document limit.
	mimeType := service.DetectArtifactContentType(filename, sniff[:n])
	artifactType := service.InferArtifactType("", mimeType, filename)
	uploadLimit := service.ArtifactUploadLimitForType(artifactType)
	if header.Size > uploadLimit {
		common.ApiErrorMsg(c, "上传文件过大")
		return
	}
	artifactID := model.GenerateArtifactID()
	storageKey, err := service.BuildArtifactStorageKey(userId, artifactID, filename)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	stored, err := service.GetArtifactObjectStore().Put(
		c.Request.Context(),
		storageKey,
		io.LimitReader(file, uploadLimit+1),
		mimeType,
	)
	if err != nil {
		common.ApiError(c, fmt.Errorf("storage_failed: %w", err))
		return
	}
	if stored.SizeBytes > uploadLimit {
		service.DeleteArtifactObjectBestEffort(c.Request.Context(), stored.Key, "artifact upload size limit")
		common.ApiErrorMsg(c, "上传文件过大")
		return
	}

	artifact, err := service.CreateArtifactWithStorageLimit(&model.Artifact{
		PublicID:        artifactID,
		UserId:          userId,
		SessionPublicID: sessionID,
		MessagePublicID: messageID,
		TaskID:          strings.TrimSpace(c.PostForm("task_id")),
		ParentPublicID:  strings.TrimSpace(c.PostForm("parent_id")),
		Type:            artifactType,
		MimeType:        mimeType,
		Filename:        filename,
		StorageKey:      stored.Key,
		SizeBytes:       stored.SizeBytes,
		Status:          model.ArtifactStatusReady,
		MetadataJSON:    metadataJSON,
	})
	if err != nil {
		service.DeleteArtifactObjectBestEffort(c.Request.Context(), stored.Key, "artifact metadata create failure")
		if errors.Is(err, service.ErrArtifactStorageCapExceeded) {
			common.ApiErrorMsg(c, "产物存储空间不足")
			return
		}
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, newArtifactResponse(artifact))
}

func GetArtifact(c *gin.Context) {
	artifact, err := model.GetArtifactByPublicID(c.GetInt("id"), c.Param("artifact_id"))
	if handleArtifactNotFound(c, err) {
		return
	}
	common.ApiSuccess(c, newArtifactResponse(artifact))
}

// resolveDownloadableArtifact keeps artifact reads owner-scoped, with one
// deliberate exception: a dashboard administrator session may open any user's
// artifact so the admin task log can preview the result a user actually
// received. API keys never qualify, even when their owner is an administrator,
// so a leaked key cannot enumerate other users' media. The public id is not a
// secret, and the readiness check in DownloadArtifact still decides what may be
// served, so this widens reach without publishing unpublished results.
func resolveDownloadableArtifact(c *gin.Context) (*model.Artifact, error) {
	publicID := c.Param("artifact_id")
	if !common.IsDashboardAdminSession(c) {
		return model.GetArtifactByPublicID(c.GetInt("id"), publicID)
	}
	artifact, err := model.GetArtifactByPublicIDAnyOwner(publicID)
	if err != nil {
		return nil, err
	}
	if ownerID := artifact.UserId; ownerID != c.GetInt("id") {
		logger.LogInfo(c.Request.Context(), fmt.Sprintf(
			"admin artifact preview: viewer_user_id=%d owner_user_id=%d artifact=%s",
			c.GetInt("id"), ownerID, artifact.PublicID))
	}
	return artifact, nil
}

func DownloadArtifact(c *gin.Context) {
	artifact, err := resolveDownloadableArtifact(c)
	if handleArtifactNotFound(c, err) {
		return
	}
	// The placeholder id is intentionally visible while an online task is
	// running, but its object key may already contain provider bytes before the
	// task/billing terminal transaction commits. Only a ready Artifact is a
	// published result; serving uploading/failed rows would allow a caller to
	// download the image and then win a cancellation/refund race.
	if artifact.Status != model.ArtifactStatusReady || strings.TrimSpace(artifact.StorageKey) == "" {
		common.ApiErrorMsg(c, "产物尚未就绪，请等待任务完成后重试。")
		return
	}
	if location, redirect, err := service.MaybeRedirectArtifactDownload(artifact, service.WorkerDispositionAttachment); redirect {
		if err != nil {
			common.ApiError(c, fmt.Errorf("storage_failed"))
			return
		}
		c.Redirect(http.StatusFound, location)
		return
	}
	reader, meta, err := service.GetArtifactObjectStore().Get(c.Request.Context(), artifact.StorageKey)
	if err != nil {
		common.ApiError(c, fmt.Errorf("storage_failed: %w", err))
		return
	}
	defer reader.Close()

	contentType := artifact.MimeType
	if contentType == "" {
		contentType = meta.ContentType
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{
		"filename": artifact.Filename,
	}))
	c.DataFromReader(http.StatusOK, meta.SizeBytes, contentType, reader, nil)
}

func DeleteArtifact(c *gin.Context) {
	userID := c.GetInt("id")
	artifact, err := model.GetArtifactByPublicID(userID, c.Param("artifact_id"))
	if handleArtifactNotFound(c, err) {
		return
	}
	// Durable online tasks publish the placeholder ID at submit time. Deleting
	// that uploading row would make every worker/cancel/recovery CAS fail while
	// leaving the billing reservation locked. Users cancel the Task instead;
	// terminal ready/failed Artifacts remain normally deletable.
	if artifact.Status == model.ArtifactStatusUploading && artifact.TaskID != "" {
		if task, exists, taskErr := model.GetByTaskId(userID, artifact.TaskID); taskErr != nil {
			common.ApiError(c, taskErr)
			return
		} else if exists && task.Platform == constant.TaskPlatformOnlineImage {
			common.ApiErrorMsg(c, "任务仍在处理中，请先取消任务。")
			return
		}
	}
	if artifact.Type == model.ArtifactTypeExternal {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "external artifacts are managed by their source service"})
		return
	}
	if err := model.DeleteArtifact(userID, artifact.PublicID); handleArtifactNotFound(c, err) {
		return
	}
	common.ApiSuccess(c, gin.H{"id": artifact.PublicID})
}

func CreateArtifactImageEdit(c *gin.Context) {
	userId := c.GetInt("id")
	source, err := model.GetArtifactByPublicID(userId, c.Param("artifact_id"))
	if handleArtifactNotFound(c, err) {
		return
	}
	if source.Type != model.ArtifactTypeImage {
		common.ApiErrorMsg(c, "源产物不是图片")
		return
	}

	var req imageEditArtifactRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiError(c, err)
		return
	}
	req.Prompt = strings.TrimSpace(req.Prompt)
	req.Model = strings.TrimSpace(req.Model)
	req.Size = strings.TrimSpace(req.Size)
	if req.Prompt == "" {
		common.ApiErrorMsg(c, "prompt 不能为空")
		return
	}
	if req.Model == "" {
		req.Model = "gpt-image-2.5"
	}
	if req.SessionID != "" {
		if _, err := model.GetChatSessionByPublicID(userId, req.SessionID); handleChatNotFound(c, err) {
			return
		}
	}
	if req.MessageID != "" {
		if _, err := model.GetChatMessageByPublicID(userId, req.MessageID); handleChatNotFound(c, err) {
			return
		}
	}

	reader, _, err := service.GetArtifactObjectStore().Get(c.Request.Context(), source.StorageKey)
	if err != nil {
		common.ApiError(c, fmt.Errorf("storage_failed: %w", err))
		return
	}
	defer reader.Close()

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	fields := map[string]string{
		"model":  req.Model,
		"prompt": req.Prompt,
	}
	if req.Size != "" {
		fields["size"] = req.Size
	}
	if req.Quality != "" {
		fields["quality"] = req.Quality
	}
	for key, value := range fields {
		if err := writer.WriteField(key, value); err != nil {
			common.ApiError(c, err)
			return
		}
	}
	part, err := writer.CreateFormFile("image", source.Filename)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if _, err := io.Copy(part, reader); err != nil {
		common.ApiError(c, err)
		return
	}
	if err := writer.Close(); err != nil {
		common.ApiError(c, err)
		return
	}

	c.Request.Body = io.NopCloser(bytes.NewReader(body.Bytes()))
	c.Request.ContentLength = int64(body.Len())
	c.Request.Header.Set("Content-Type", writer.FormDataContentType())
	c.Request.PostForm = nil
	c.Request.MultipartForm = nil
	c.Set("online_image_edit_response", true)
	c.Set("online_source_artifact_id", source.PublicID)
	c.Set("online_session_id", strings.TrimSpace(req.SessionID))
	c.Set("online_message_id", strings.TrimSpace(req.MessageID))
	submitImageJob(c, "image_edit", relayconstant.RelayModeImagesEdits)
}
