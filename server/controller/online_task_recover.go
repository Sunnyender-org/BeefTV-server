package controller

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// RecoverOnlineExperienceTask is lookup-only. A response lost after submission
// must remain recoverable even if the model, references, quote or rollout changed.
func RecoverOnlineExperienceTask(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, onlineExperienceTaskSubmitMaxBodyBytes)
	var request dto.OnlineExperienceTaskSubmitRequest
	if err := common.UnmarshalBodyReusable(c, &request); err != nil {
		respondOnlineExperienceTaskError(c, http.StatusBadRequest, "INVALID_REQUEST", "请求参数不正确。")
		return
	}
	result, err := service.ReplayOnlineExperienceTask(c.GetInt("id"), c.GetHeader("Idempotency-Key"), request)
	if err != nil {
		if errors.Is(err, service.ErrOnlineExperienceTaskNotFound) {
			respondOnlineExperienceTaskError(c, http.StatusNotFound, "TASK_NOT_FOUND", "尚未查到已提交的任务，请稍后重试。")
			return
		}
		respondOnlineExperienceTaskSubmitFailure(c, err)
		return
	}
	if !service.OnlineExperienceImageTaskMarketMatches(result.Task, service.ResolveSiteContext(c.Request.Host).Market) {
		respondOnlineExperienceTaskError(c, http.StatusNotFound, "TASK_NOT_FOUND", "任务不存在。")
		return
	}
	respondOnlineExperienceTaskAccepted(c, result)
}
