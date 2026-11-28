package controller

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

const onlineExperienceTaskSubmitMaxBodyBytes = 128 << 10

func SubmitOnlineExperienceTask(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("Vary", "Cookie, New-Api-User")
	userID := c.GetInt("id")
	surface, _ := service.ResolveOnlineExperienceSurface(userID)
	if surface != service.OnlineExperienceSurfaceV3 {
		respondOnlineExperienceTaskError(c, http.StatusNotFound, "ONLINE_EXPERIENCE_NOT_AVAILABLE", "在线体验暂未开放。")
		return
	}

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, onlineExperienceTaskSubmitMaxBodyBytes)
	var request dto.OnlineExperienceTaskSubmitRequest
	body, err := io.ReadAll(c.Request.Body)
	if err != nil || common.Unmarshal(body, &request) != nil {
		respondOnlineExperienceTaskError(c, http.StatusBadRequest, "INVALID_REQUEST", "请求参数不正确。")
		return
	}
	normalized, err := service.NormalizeOnlineExperienceTaskRequest(request)
	if err != nil {
		respondOnlineExperienceTaskError(c, http.StatusBadRequest, "INVALID_REQUEST", "请求参数不正确。")
		return
	}
	walletMarket := service.ResolveSiteContext(c.Request.Host).Market
	if !service.IsOnlineExperienceVideoOperation(normalized.Operation) && walletMarket == model.WalletMarketEnterprise {
		respondOnlineExperienceTaskError(c, http.StatusUnprocessableEntity, "ONLINE_CAPABILITY_UNAVAILABLE", "当前站点暂不支持图片任务。")
		return
	}
	if err := service.ValidateOnlineExperienceIdempotencyKey(c.GetHeader("Idempotency-Key")); err != nil {
		respondOnlineExperienceTaskError(c, http.StatusBadRequest, "IDEMPOTENCY_KEY_INVALID", "请使用有效的幂等键后重试。")
		return
	}
	idempotencyRequest := normalized
	if replay, replayErr := service.ReplayOnlineExperienceTask(
		userID,
		c.GetHeader("Idempotency-Key"),
		idempotencyRequest,
	); replayErr == nil {
		if !service.OnlineExperienceImageTaskMarketMatches(replay.Task, walletMarket) {
			respondOnlineExperienceTaskSubmitFailure(c, service.ErrOnlineExperienceIdempotencyConflict)
			return
		}
		respondOnlineExperienceTaskAccepted(c, replay)
		return
	} else if !errors.Is(replayErr, service.ErrOnlineExperienceTaskNotFound) {
		respondOnlineExperienceTaskSubmitFailure(c, replayErr)
		return
	}

	if setting.ShouldCheckPromptSensitive() {
		if contains, _ := service.CheckSensitiveTextForRole(normalized.Prompt, c.GetInt("role")); contains {
			respondOnlineExperienceTaskError(c, http.StatusBadRequest, "PROMPT_REJECTED", "输入内容不符合使用要求，请调整后重试。")
			return
		}
	}

	if service.IsOnlineExperienceVideoOperation(normalized.Operation) {
		submitOnlineExperienceVideoTask(c, userID, normalized, idempotencyRequest)
		return
	}

	requestedGroup := optionalOnlineExperienceTaskValue(normalized.Group)
	routingGroup, err := service.ResolveOnlineExperienceTaskGroupForMarket(userID, normalized.Model, requestedGroup, normalized.Operation, walletMarket)
	if err != nil {
		if errors.Is(err, service.ErrOnlineExperienceCapabilityUnavailable) {
			respondOnlineExperienceTaskError(c, http.StatusUnprocessableEntity, "ONLINE_CAPABILITY_UNAVAILABLE", "当前模型不支持该操作，请选择可用模型后重试。")
			return
		}
		common.SysError("resolve online task capability failed")
		respondOnlineExperienceTaskError(c, http.StatusInternalServerError, "ONLINE_TASK_SUBMIT_FAILED", "任务提交失败，请稍后重试。")
		return
	}
	normalized.Group = &routingGroup

	maxRefs, err := service.ResolveOnlineExperienceImageMaxReferenceImages(userID, normalized.Model, routingGroup, normalized.Operation, walletMarket)
	if err != nil {
		if errors.Is(err, service.ErrOnlineExperienceCapabilityUnavailable) {
			respondOnlineExperienceTaskError(c, http.StatusUnprocessableEntity, "ONLINE_CAPABILITY_UNAVAILABLE", "当前模型不支持该操作，请选择可用模型后重试。")
			return
		}
		common.SysError("resolve online image reference limit failed")
		respondOnlineExperienceTaskError(c, http.StatusInternalServerError, "ONLINE_TASK_SUBMIT_FAILED", "任务提交失败，请稍后重试。")
		return
	}
	if err := validateOnlineExperienceTaskReferences(userID, normalized, maxRefs); err != nil {
		respondOnlineExperienceImageSourceError(c, err)
		return
	}

	user, err := model.GetUserById(userID, false)
	if err != nil {
		common.SysError("load online task user failed")
		respondOnlineExperienceTaskError(c, http.StatusInternalServerError, "ONLINE_TASK_SUBMIT_FAILED", "任务提交失败，请稍后重试。")
		return
	}
	priceData, err := quoteOnlineExperienceImageTask(c, user, normalized, routingGroup)
	if err != nil {
		respondOnlineExperienceTaskError(c, http.StatusUnprocessableEntity, "MODEL_PRICE_UNAVAILABLE", "当前模型暂不可用，请稍后重试。")
		return
	}
	if !matchesTencentImageQuote(normalized, priceData) {
		respondOnlineExperienceTaskError(c, http.StatusConflict, "IMAGE_QUOTE_CHANGED", "价格已更新，请确认最新报价后重试。")
		return
	}

	result, err := service.SubmitOnlineExperienceTask(service.OnlineExperienceTaskSubmitCommand{
		UserID:             userID,
		WalletMarket:       walletMarket,
		IdempotencyKey:     c.GetHeader("Idempotency-Key"),
		Request:            normalized,
		IdempotencyRequest: &idempotencyRequest,
		EstimatedQuota:     priceData.QuotaToPreConsume,
		Pricing:            service.NewOnlineExperienceTaskPricingSnapshot(priceData),
	})
	if err != nil {
		respondOnlineExperienceTaskSubmitFailure(c, err)
		return
	}

	respondOnlineExperienceTaskAccepted(c, result)
}

func matchesTencentImageQuote(request dto.OnlineExperienceTaskSubmitRequest, price types.PriceData) bool {
	if price.ImagePricing == nil {
		return true
	}
	return request.ExpectedPriceVersion != nil && request.ExpectedQuota != nil &&
		*request.ExpectedPriceVersion == price.ImagePricing.PricingVersion && *request.ExpectedQuota == int64(price.QuotaToPreConsume)
}

func respondOnlineExperienceTaskAccepted(c *gin.Context, result *service.OnlineExperienceTaskSubmitResult) {
	status := mapOnlineTaskStatus(result.Task.Status)
	if status == "unknown" {
		status = "queued"
	}
	c.JSON(http.StatusAccepted, dto.OnlineExperienceTaskSubmitResponse{
		TaskID:     result.Task.TaskID,
		Status:     status,
		PollURL:    "/api/online/tasks/" + result.Task.TaskID,
		ArtifactID: result.Artifact.PublicID,
		Replayed:   result.Replayed,
	})
}

func validateOnlineExperienceTaskReferences(userID int, request dto.OnlineExperienceTaskSubmitRequest, maxRefs int) error {
	if err := service.ValidateOnlineExperienceImageSources(userID, request, maxRefs); err != nil {
		return err
	}
	if err := validateOnlineExperienceSessionReferences(userID, request); err != nil {
		return service.ErrOnlineExperienceImageSourceUnavailable
	}
	return nil
}

func validateOnlineExperienceSessionReferences(userID int, request dto.OnlineExperienceTaskSubmitRequest) error {
	sessionID := optionalOnlineExperienceTaskValue(request.SessionID)
	if sessionID != "" {
		if _, err := model.GetChatSessionByPublicID(userID, sessionID); err != nil {
			return err
		}
	}
	if messageID := optionalOnlineExperienceTaskValue(request.MessageID); messageID != "" {
		message, err := model.GetChatMessageByPublicID(userID, messageID)
		if err != nil {
			return err
		}
		if sessionID != "" && message.SessionPublicID != sessionID {
			return errors.New("message does not belong to session")
		}
	}
	return nil
}

func respondOnlineExperienceImageSourceError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrOnlineExperienceImageSourceLimit):
		respondOnlineExperienceTaskError(c, http.StatusUnprocessableEntity, "SOURCE_ARTIFACT_UNAVAILABLE", "参考图数量超出限制，请减少后重试。")
	case errors.Is(err, service.ErrOnlineExperienceImageSourceRequired),
		errors.Is(err, service.ErrOnlineExperienceImageSourceUnavailable),
		errors.Is(err, service.ErrOnlineExperienceImageSourceInvalid):
		respondOnlineExperienceTaskError(c, http.StatusUnprocessableEntity, "SOURCE_ARTIFACT_UNAVAILABLE", "源图片或会话不可用，请重新选择后重试。")
	default:
		respondOnlineExperienceTaskError(c, http.StatusUnprocessableEntity, "SOURCE_ARTIFACT_UNAVAILABLE", "源图片或会话不可用，请重新选择后重试。")
	}
}

func quoteOnlineExperienceImageTask(
	c *gin.Context,
	user *model.User,
	request dto.OnlineExperienceTaskSubmitRequest,
	routingGroup string,
) (types.PriceData, error) {
	imageRequest := &dto.ImageRequest{
		Model:     request.Model,
		Prompt:    request.Prompt,
		N:         request.N,
		Size:      optionalOnlineExperienceTaskValue(request.Size),
		Quality:   optionalOnlineExperienceTaskValue(request.Quality),
		Watermark: request.Watermark,
	}
	if request.Operation == constant.GptImageActionEdit {
		// These are already validated artifact IDs. Only edits send their bytes;
		// generation parents are lineage and must not become billable inputs.
		count := len(service.OnlineExperienceSourceArtifactIDs(request))
		imageRequest.PriceReferenceCount = &count
	}
	if err := setOnlineExperienceImageRawOption(&imageRequest.Background, request.Background); err != nil {
		return types.PriceData{}, err
	}
	if err := setOnlineExperienceImageRawOption(&imageRequest.OutputFormat, request.OutputFormat); err != nil {
		return types.PriceData{}, err
	}
	if request.OutputCompression != nil {
		value, err := common.Marshal(*request.OutputCompression)
		if err != nil {
			return types.PriceData{}, err
		}
		imageRequest.OutputCompression = value
	}
	if err := setOnlineExperienceImageRawOption(&imageRequest.InputFidelity, request.InputFidelity); err != nil {
		return types.PriceData{}, err
	}

	relayMode := relayconstant.RelayModeImagesGenerations
	if request.Operation == constant.GptImageActionEdit {
		relayMode = relayconstant.RelayModeImagesEdits
	}
	common.SetContextKey(c, constant.ContextKeyOriginalModel, request.Model)
	relayInfo := &relaycommon.RelayInfo{
		UserId:          user.Id,
		WalletMarket:    service.ResolveSiteContext(c.Request.Host).Market,
		UserGroup:       user.Group,
		UsingGroup:      routingGroup,
		OriginModelName: request.Model,
		UserSetting:     user.GetSetting(),
		RelayFormat:     types.RelayFormatOpenAIImage,
		RelayMode:       relayMode,
		Request:         imageRequest,
		ForcePreConsume: true,
		IsPlayground:    true,
	}
	// Artifact IDs are not media file sources. Do not inject empty FileMetas:
	// production token counting requires actual image bytes/URLs. Keep the
	// existing precharge estimate; final usage comes from the image provider.
	meta := imageRequest.GetTokenCountMeta()
	tokens, err := service.EstimateRequestToken(c, meta, relayInfo)
	if err != nil {
		return types.PriceData{}, err
	}
	relayInfo.SetEstimatePromptTokens(tokens)
	return helper.ModelPriceHelper(c, relayInfo, tokens, meta)
}

func setOnlineExperienceImageRawOption(target *json.RawMessage, value *string) error {
	if value == nil {
		return nil
	}
	encoded, err := common.Marshal(*value)
	if err != nil {
		return err
	}
	*target = encoded
	return nil
}

func optionalOnlineExperienceTaskValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func respondOnlineExperienceTaskSubmitFailure(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrOnlineExperienceInvalidIdempotency):
		respondOnlineExperienceTaskError(c, http.StatusBadRequest, "IDEMPOTENCY_KEY_INVALID", "请使用有效的幂等键后重试。")
	case errors.Is(err, service.ErrOnlineExperienceIdempotencyConflict):
		respondOnlineExperienceTaskError(c, http.StatusConflict, "IDEMPOTENCY_CONFLICT", "该幂等键已用于其他请求，请更换后重试。")
	case errors.Is(err, service.ErrOnlineExperienceCapabilityUnavailable):
		respondOnlineExperienceTaskError(c, http.StatusUnprocessableEntity, "ONLINE_CAPABILITY_UNAVAILABLE", "当前模型不支持该操作，请选择可用模型后重试。")
	case errors.Is(err, model.ErrInsufficientWalletQuota),
		errors.Is(err, model.ErrNoActiveSubscription),
		errors.Is(err, model.ErrSubscriptionQuotaInsufficient):
		respondOnlineExperienceTaskError(c, http.StatusForbidden, "INSUFFICIENT_QUOTA", "账户额度不足，请充值或检查订阅后重试。")
	case errors.Is(err, service.ErrArtifactStorageCapExceeded):
		respondOnlineExperienceTaskError(c, http.StatusForbidden, "STORAGE_QUOTA_EXCEEDED", "在线文件空间已满，请删除不需要的文件后重试。")
	default:
		common.SysError("online task durable submit failed")
		respondOnlineExperienceTaskError(c, http.StatusInternalServerError, "ONLINE_TASK_SUBMIT_FAILED", "任务提交失败，请稍后重试。")
	}
}

func respondOnlineExperienceTaskError(c *gin.Context, status int, code string, message string) {
	c.JSON(status, dto.OnlineExperienceTaskErrorResponse{
		Success: false,
		Error: dto.OnlineExperienceTaskError{
			Code:    code,
			Message: message,
		},
		RequestID: c.GetString(common.RequestIdKey),
	})
}
