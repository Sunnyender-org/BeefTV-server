package controller

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

func QuoteOnlineExperienceVideo(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("Vary", "Cookie, New-Api-User")
	userID := c.GetInt("id")
	surface, _ := service.ResolveOnlineExperienceSurface(userID)
	if surface != service.OnlineExperienceSurfaceV3 {
		respondOnlineExperienceTaskError(c, http.StatusNotFound, "ONLINE_EXPERIENCE_NOT_AVAILABLE", "在线体验暂未开放。")
		return
	}

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, onlineExperienceTaskSubmitMaxBodyBytes)
	var request dto.OnlineExperienceVideoQuoteRequest
	if err := common.UnmarshalBodyReusable(c, &request); err != nil {
		respondOnlineExperienceTaskError(c, http.StatusBadRequest, "INVALID_REQUEST", "请求参数不正确。")
		return
	}
	normalized, spec, err := service.PrepareOnlineExperienceVideoQuoteRequest(userID, request, service.ResolveSiteContext(c.Request.Host).Market)
	if err != nil {
		respondOnlineExperienceVideoFailure(c, err)
		return
	}
	result, err := prepareOnlineVideoQuote(c, userID, normalized, spec)
	if err != nil {
		respondOnlineExperienceVideoFailure(c, err)
		return
	}
	currency, amount, amountErr := service.OnlineMediaQuoteAmount(result.EstimatedQuota, "CNY", c.Request.Host)
	if amountErr != nil {
		respondOnlineExperienceVideoFailure(c, service.ErrOnlineExperienceVideoEstimateUnavailable)
		return
	}
	var assumptions []string
	if result.Approximate {
		assumptions = []string{"video_geometry_16_9_24fps", "final_charge_uses_actual_usage"}
	}
	common.ApiSuccess(c, dto.OnlineExperienceVideoQuoteResponse{
		Currency: currency, EstimatedAmount: amount, EstimateAssumptions: assumptions,
		EstimatedQuota: result.EstimatedQuota,
		Approximate:    result.Approximate,
		Breakdown:      result.Breakdown,
	})
}

func submitOnlineExperienceVideoTask(c *gin.Context, userID int, normalized dto.OnlineExperienceTaskSubmitRequest, idempotencyRequest dto.OnlineExperienceTaskSubmitRequest) {
	requestedGroup := optionalOnlineExperienceTaskValue(normalized.Group)
	routingGroup, err := service.ResolveOnlineExperienceTaskGroupForMarket(userID, normalized.Model, requestedGroup, normalized.Operation, service.ResolveSiteContext(c.Request.Host).Market)
	if err != nil {
		if errors.Is(err, service.ErrOnlineExperienceCapabilityUnavailable) {
			respondOnlineExperienceTaskError(c, http.StatusUnprocessableEntity, "ONLINE_CAPABILITY_UNAVAILABLE", "当前模型不支持该操作，请选择可用模型后重试。")
			return
		}
		common.SysError("resolve online video capability failed")
		respondOnlineExperienceTaskError(c, http.StatusInternalServerError, "ONLINE_TASK_SUBMIT_FAILED", "任务提交失败")
		return
	}
	normalized.Group = &routingGroup

	spec, err := service.ResolveOnlineExperienceVideoSpec(normalized.Model, routingGroup)
	if err != nil {
		respondOnlineExperienceTaskError(c, http.StatusUnprocessableEntity, "ONLINE_CAPABILITY_UNAVAILABLE", "当前模型不支持该操作，请选择可用模型后重试。")
		return
	}
	if err := service.ValidateOnlineExperienceVideoSources(userID, normalized, spec); err != nil {
		respondOnlineExperienceVideoFailure(c, err)
		return
	}
	if err := validateOnlineExperienceSessionReferences(userID, normalized); err != nil {
		respondOnlineExperienceVideoFailure(c, err)
		return
	}
	if _, err := prepareOnlineVideoQuote(c, userID, normalized, spec); err != nil {
		respondOnlineExperienceVideoFailure(c, err)
		return
	}

	result, err := service.SubmitOnlineExperienceVideoTask(service.OnlineExperienceVideoSubmitCommand{
		UserID:             userID,
		WalletMarket:       service.ResolveSiteContext(c.Request.Host).Market,
		IdempotencyKey:     c.GetHeader("Idempotency-Key"),
		Request:            normalized,
		IdempotencyRequest: &idempotencyRequest,
	})
	if err != nil {
		respondOnlineExperienceTaskSubmitFailure(c, err)
		return
	}
	respondOnlineExperienceTaskAccepted(c, result)
}

func newOnlineExperienceVideoRelayContext(parent *gin.Context, routingGroup string, modelName string, body []byte) (*gin.Context, func()) {
	recorder := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if parent != nil && parent.Request != nil {
		req = req.WithContext(parent.Request.Context())
		req.Host = parent.Request.Host
		req.RemoteAddr = parent.Request.RemoteAddr
	}
	relayCtx, _ := gin.CreateTestContext(recorder)
	relayCtx.Request = req
	if parent != nil && parent.Keys != nil {
		for key, value := range parent.Keys {
			if key == common.KeyBodyStorage || key == common.KeyRequestBody {
				continue
			}
			relayCtx.Set(key, value)
		}
	}
	common.SetContextKey(relayCtx, constant.ContextKeyOriginalModel, modelName)
	common.SetContextKey(relayCtx, constant.ContextKeyUsingGroup, routingGroup)
	common.SetContextKey(relayCtx, constant.ContextKeyRequestStartTime, time.Now())
	if userCache, err := model.GetUserCache(parent.GetInt("id")); err == nil {
		userCache.WriteContext(relayCtx)
	}
	tempToken := &model.Token{
		UserId: userIDFromContext(parent),
		Name:   "playground-" + routingGroup,
		Group:  routingGroup,
	}
	_ = middleware.SetupContextForToken(relayCtx, tempToken)
	common.SetContextKey(relayCtx, constant.ContextKeyUsingGroup, routingGroup)
	common.SetContextKey(relayCtx, constant.ContextKeyTokenGroup, routingGroup)
	host := ""
	if parent != nil && parent.Request != nil {
		host = parent.Request.Host
	}
	market := service.ResolveSiteContext(host).Market
	relayCtx.Set("token_site_scope", market)
	relayCtx.Set("market", market)
	return relayCtx, func() {
		common.CleanupBodyStorage(relayCtx)
	}
}

func userIDFromContext(c *gin.Context) int {
	if c == nil {
		return 0
	}
	return c.GetInt("id")
}

func init() { service.RegisterOnlineVideoDispatcher(executeOnlineVideoDispatch) }

func executeOnlineVideoDispatch(ctx context.Context, snapshot *service.OnlineExperienceTaskSnapshot, request dto.OnlineExperienceTaskSubmitRequest) error {
	user, err := model.GetUserById(snapshot.Task.UserId, false)
	if err != nil {
		return err
	}
	if user.Status != common.UserStatusEnabled {
		return errors.New("online video user disabled")
	}
	// Admission chose and persisted the route before this worker runs. Public
	// menu/default changes must not retarget an accepted job. Keep checking
	// current permissions/channel eligibility and the original market boundary.
	if snapshot.Task.PrivateData.WalletMarket == model.WalletMarketGlobal && snapshot.Operation.RoutingGroup != service.GlobalUserGroup {
		return service.ErrOnlineExperienceCapabilityUnavailable
	}
	if _, err := service.ResolveOnlineExperienceTaskGroup(user.Id, request.Model, snapshot.Operation.RoutingGroup, request.Operation); err != nil {
		return err
	}
	spec, err := service.ResolveOnlineExperienceVideoSpec(request.Model, snapshot.Operation.RoutingGroup)
	if err != nil {
		return err
	}
	if err := service.ValidateOnlineExperienceVideoSources(user.Id, request, spec); err != nil {
		return err
	}
	body, err := service.BuildOnlineExperienceVideoUpstreamBody(ctx, user.Id, request, spec)
	if err != nil {
		return err
	}
	parent, _ := gin.CreateTestContext(httptest.NewRecorder())
	parent.Request, _ = http.NewRequestWithContext(ctx, http.MethodPost, "/api/online/tasks", nil)
	parent.Set("id", user.Id)
	relayCtx, cleanup := newOnlineExperienceVideoRelayContext(parent, snapshot.Operation.RoutingGroup, request.Model, body)
	defer cleanup()
	market := snapshot.Task.PrivateData.WalletMarket
	relayCtx.Set("token_site_scope", market)
	relayCtx.Set("market", market)
	var submission model.VideoSubmission
	if err := model.DB.WithContext(ctx).First(&submission, "id = ? AND user_id = ?", snapshot.Task.TaskID, user.Id).Error; err != nil {
		return err
	}
	relayCtx.Set(service.VideoSubmissionContextKey, &submission)
	relayCtx.Set(service.OnlineVideoExistingTaskKey, snapshot.Task.ID)
	channel, _, channelErr := service.CacheGetRandomSatisfiedChannel(&service.RetryParam{Ctx: relayCtx, TokenGroup: snapshot.Operation.RoutingGroup, ModelName: request.Model, Retry: common.GetPointer(0)})
	if channelErr != nil || channel == nil {
		return errors.New("online video channel unavailable")
	}
	if setupErr := middleware.SetupContextForSelectedChannel(relayCtx, channel, request.Model); setupErr != nil {
		return errors.New("online video channel unavailable")
	}
	if _, _, configured := service.SeedanceChannelRoute(channel, request.Model); configured {
		relayCtx.Set(service.VideoSubmitDeferKey, true)
	}
	relayInfo, err := relaycommon.GenRelayInfo(relayCtx, types.RelayFormatTask, nil, nil)
	if err != nil {
		return err
	}
	relayInfo.IsPlayground = true
	relayInfo.PublicTaskID = snapshot.Task.TaskID
	relayInfo.OriginModelName = request.Model
	result, taskErr := relay.RelayTaskSubmit(relayCtx, relayInfo)
	if taskErr != nil {
		service.FinishFailedVideoSubmit(relayCtx, taskErr.Message)
		return errors.New("online video submission could not be confirmed")
	}
	if result.Deferred {
		// The online placeholder and send plan were reserved together. The
		// shared dispatcher owns creation, fallback and restart recovery.
		relay.EnqueueReservedVideoSubmit(result.ReservedTaskID)
		return nil
	}
	if reserved := service.ReservedVideoTask(relayCtx); reserved != nil {
		reserved.PrivateData.ResultObjectKey = result.ResultObjectKey
		reserved.PrivateData.ExternalVideoOutput = result.ExternalVideoOutput
	}
	if err := service.AcceptVideoTask(relayCtx, relayInfo, result.UpstreamTaskID, result.TaskData, result.Quota); err != nil {
		service.FinishFailedVideoSubmit(relayCtx, "video_acceptance_unknown")
		return err
	}
	return model.CompleteVideoSubmission(ctx, &submission, "accepted", http.StatusAccepted, "", "application/json", "")
}

func respondOnlineExperienceVideoFailure(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrOnlineExperienceVideoSourceNotFound):
		respondOnlineExperienceTaskError(c, http.StatusNotFound, "TASK_NOT_FOUND", "任务不存在")
	case errors.Is(err, service.ErrOnlineExperienceVideoRequiredImageMissing),
		errors.Is(err, service.ErrOnlineExperienceVideoParamsUnsupported):
		respondOnlineExperienceTaskError(c, http.StatusUnprocessableEntity, "VIDEO_PARAMS_UNSUPPORTED", "参数不支持")
	case errors.Is(err, service.ErrOnlineExperienceVideoEstimateUnavailable):
		respondOnlineExperienceTaskError(c, http.StatusUnprocessableEntity, "VIDEO_ESTIMATE_UNAVAILABLE", "暂无法预估费用。")
	case errors.Is(err, service.ErrOnlineExperienceCapabilityUnavailable):
		respondOnlineExperienceTaskError(c, http.StatusUnprocessableEntity, "ONLINE_CAPABILITY_UNAVAILABLE", "当前模型不支持该操作，请选择可用模型后重试。")
	default:
		respondOnlineExperienceTaskSubmitFailure(c, err)
	}
}

func respondOnlineExperienceVideoRelayFailure(c *gin.Context, taskErr *dto.TaskError) {
	if taskErr == nil {
		respondOnlineExperienceTaskError(c, http.StatusInternalServerError, "ONLINE_TASK_SUBMIT_FAILED", "任务提交失败")
		return
	}
	combined := strings.ToLower(taskErr.Code + " " + taskErr.Message)
	if taskErr.StatusCode == http.StatusPaymentRequired ||
		strings.Contains(combined, "quota") ||
		strings.Contains(combined, "insufficient") {
		respondOnlineExperienceTaskError(c, http.StatusForbidden, "INSUFFICIENT_QUOTA", "余额不足")
		return
	}
	if taskErr.StatusCode == http.StatusBadRequest || taskErr.Code == "invalid_video_parameters" {
		respondOnlineExperienceTaskError(c, http.StatusUnprocessableEntity, "VIDEO_PARAMS_UNSUPPORTED", "参数不支持")
		return
	}
	respondOnlineExperienceTaskError(c, http.StatusInternalServerError, "ONLINE_TASK_SUBMIT_FAILED", "任务提交失败")
}

// Resolve a legacy Mini estimate through the same price helper as /v1/videos.
// The derived rates are local to this quote; they never modify the pricebook.
func prepareOnlineVideoQuote(c *gin.Context, userID int, request dto.OnlineExperienceTaskSubmitRequest, spec ratio_setting.VideoModelSpec) (*service.OnlineExperienceVideoQuoteResult, error) {
	if request.Model == ratio_setting.WhatsTokenSeedanceMiniModel {
		if _, stored := ratio_setting.ConfiguredVideoModel(request.Model); !stored {
			user, err := model.GetUserById(userID, false)
			if err != nil {
				return nil, err
			}
			priceCtx, _ := gin.CreateTestContext(nil)
			priceCtx.Request = c.Request
			info := &relaycommon.RelayInfo{UserId: userID, UserGroup: user.Group, UsingGroup: optionalOnlineExperienceTaskValue(request.Group), OriginModelName: request.Model, WalletMarket: service.ResolveSiteContext(c.Request.Host).Market, UserSetting: user.GetSetting(), ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeDoubaoVideo}}
			price, err := helper.ModelPriceHelperPerCall(priceCtx, info)
			if err != nil {
				return nil, err
			}
			if price.UsePrice || price.ModelRatio <= 0 {
				return nil, service.ErrOnlineExperienceVideoEstimateUnavailable
			}
			if priced, ok := relaycommon.RequestVideoModel(priceCtx, info); ok {
				spec.Pricing = priced.Pricing
			} else {
				rates := make(map[string]ratio_setting.VideoRate)
				base := price.ModelRatio * 2 * price.GroupRatioInfo.GroupRatio
				for _, tier := range ratio_setting.SeedancePriceTiers(request.Model) {
					rates[tier.Resolution] = ratio_setting.VideoRate{Output: base * tier.TextRatio, Input: base * tier.VideoRatio}
				}
				spec.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: rates}
			}
		}
	}
	return service.PrepareOnlineExperienceVideoQuote(request, spec)
}
