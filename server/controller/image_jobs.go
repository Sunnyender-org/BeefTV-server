package controller

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	gptimage "github.com/QuantumNous/new-api/relay/channel/gpt_image"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

type imageJobData struct {
	ProxyToken       string `json:"proxy_token"`
	Model            string `json:"model"`
	Size             string `json:"size,omitempty"`
	SourceArtifactID string `json:"source_artifact_id,omitempty"`
	SessionID        string `json:"session_id,omitempty"`
	MessageID        string `json:"message_id,omitempty"`
}

func SubmitImageEditJob(c *gin.Context) {
	submitImageJob(c, constant.GptImageActionEdit, relayconstant.RelayModeImagesEdits)
}

func SubmitImageGenerationJob(c *gin.Context) {
	submitImageJob(c, constant.GptImageActionGenerate, relayconstant.RelayModeImagesGenerations)
}

func submitImageJob(c *gin.Context, _ string, _ int) {
	respondImageJobError(c, http.StatusNotImplemented, "async gpt_image jobs are disabled in this build")
}

func GetImageJob(c *gin.Context) {
	task, ok := getOwnedImageJob(c)
	if !ok {
		return
	}
	resp := gin.H{
		"job_id":     task.TaskID,
		"status":     imageJobStatus(task.Status),
		"progress":   task.Progress,
		"created_at": task.SubmitTime,
	}
	if task.PrivateData.ImageRecovery != nil {
		resp["result_url"] = "/v1/images/jobs/" + task.TaskID + "/result"
		resp["billing_state"] = task.PrivateData.BillingState
	}
	if task.FinishTime > 0 {
		resp["completed_at"] = task.FinishTime
	}
	switch task.Status {
	case model.TaskStatusSuccess:
		if data, err := parseImageJobData(task); err == nil && data.ProxyToken != "" {
			resp["result"] = gin.H{"url": imageProxyURL(c, data.ProxyToken)}
		}
	case model.TaskStatusFailure:
		resp["error"] = gin.H{"message": service.PublicProjectedTaskFailReason(task), "code": "image_job_failed"}
	}
	c.JSON(http.StatusOK, resp)
}

func GetImageJobResult(c *gin.Context) {
	task, ok := getOwnedImageJob(c)
	if !ok {
		return
	}
	if task.Status != model.TaskStatusSuccess {
		respondImageJobError(c, http.StatusConflict, "image job is not completed")
		return
	}
	if task.PrivateData.ImageRecovery != nil {
		format := strings.ToLower(strings.TrimSpace(c.Query("response_format")))
		if format == "" {
			format = task.PrivateData.ImageRecovery.ResultFormat
		}
		body, err := service.ReadDurableImageResult(c.Request.Context(), task, format)
		if err != nil {
			if errors.Is(err, service.ErrRecoveredImageExpired) {
				respondImageJobError(c, 410, "original image result expired")
				return
			}
			respondImageJobError(c, 503, "original image result unavailable")
			return
		}
		c.Data(200, "application/json", body)
		return
	}
	data, err := parseImageJobData(task)
	if err != nil || data.ProxyToken == "" {
		respondImageJobError(c, http.StatusNotFound, "image result not found")
		return
	}
	if strings.EqualFold(strings.TrimSpace(c.Query("response_format")), "b64_json") {
		// LookupImage returns raw decoded image bytes (worker stores them
		// post-base64-decode to match the sync path). Re-encode for the
		// OpenAI-compat b64_json field.
		body, _, err := gptimage.LookupImage(data.ProxyToken)
		if err != nil {
			respondImageJobError(c, http.StatusNotFound, err.Error())
			return
		}
		c.JSON(http.StatusOK, dto.ImageResponse{
			Created: task.FinishTime,
			Data:    []dto.ImageData{{B64Json: base64.StdEncoding.EncodeToString(body)}},
		})
		return
	}
	c.JSON(http.StatusOK, dto.ImageResponse{
		Created: task.FinishTime,
		Data:    []dto.ImageData{{Url: imageProxyURL(c, data.ProxyToken)}},
	})
}

func getOwnedImageJob(c *gin.Context) (*model.Task, bool) {
	taskID := strings.TrimSpace(c.Param("job_id"))
	userID := common.GetContextKeyInt(c, constant.ContextKeyUserId)
	task, exists, err := model.GetByTaskId(userID, taskID)
	if err != nil {
		respondImageJobError(c, http.StatusInternalServerError, err.Error())
		return nil, false
	}
	if !exists || (task.Platform != constant.TaskPlatformGptImage && !(task.Platform == constant.TaskPlatformSyncImage && task.PrivateData.ImageRecovery != nil && task.PrivateData.WalletMarket == c.GetString("token_site_scope"))) {
		respondImageJobError(c, http.StatusNotFound, "image job not found")
		return nil, false
	}
	return task, true
}

func parseImageJobData(task *model.Task) (imageJobData, error) {
	var data imageJobData
	if len(task.Data) == 0 {
		return data, errors.New("empty task data")
	}
	if err := common.Unmarshal(task.Data, &data); err != nil {
		return data, err
	}
	return data, nil
}

func imageJobStatus(status model.TaskStatus) string {
	switch status {
	case model.TaskStatusQueued, model.TaskStatusSubmitted, model.TaskStatusNotStart:
		return "queued"
	case model.TaskStatusInProgress:
		return "in_progress"
	case model.TaskStatusSuccess:
		return "completed"
	case model.TaskStatusFailure:
		return "failed"
	default:
		return "queued"
	}
}

func imageProxyURL(c *gin.Context, token string) string {
	scheme := "http"
	if c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := c.Request.Host
	return fmt.Sprintf("%s://%s/v1/images/proxy?t=%s", scheme, host, token)
}

func respondImageJobError(c *gin.Context, status int, message string) {
	if status == 0 {
		status = http.StatusInternalServerError
	}
	c.JSON(status, gin.H{
		"error": gin.H{
			"message": service.MessageWithRequestIDForSite(c, message, c.GetString(common.RequestIdKey)),
			"type":    "invalid_request_error",
		},
	})

	// Mirror controller/relay.go's RecordErrorLog flow so failed image-job
	// submissions also show up in the "使用记录" page. Without this, errors
	// like the type-59-only async rejection silently disappear from the
	// audit trail and users have no idea where their requests went.
	if !constant.ErrorLogEnabled {
		return
	}
	userId := c.GetInt("id")
	if userId == 0 {
		// Pre-auth failure path — no point logging.
		return
	}
	modelName := c.GetString("original_model")
	if modelName == "" {
		modelName = c.GetString("model_name")
	}
	tokenName := c.GetString("token_name")
	tokenId := c.GetInt("token_id")
	userGroup := c.GetString("group")
	channelId := c.GetInt("channel_id")

	other := make(map[string]interface{})
	if c.Request != nil && c.Request.URL != nil {
		other["request_path"] = c.Request.URL.Path
	}
	other["error_type"] = "invalid_request_error"
	other["status_code"] = status
	other["channel_id"] = channelId
	other["channel_name"] = c.GetString("channel_name")
	other["channel_type"] = c.GetInt("channel_type")
	other["error_source"] = "image_job_submit"

	startTime := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime)
	if startTime.IsZero() {
		startTime = time.Now()
	}
	useTimeSeconds := int(time.Since(startTime).Seconds())
	model.RecordErrorLog(c, userId, channelId, modelName, tokenName,
		service.MessageWithRequestIDForSite(c, message, c.GetString(common.RequestIdKey)),
		tokenId, useTimeSeconds, false, userGroup, other)
}
