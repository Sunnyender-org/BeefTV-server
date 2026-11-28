package controller

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

func Playground(c *gin.Context) {
	var newAPIError *types.NewAPIError

	defer func() {
		if newAPIError != nil {
			service.PresentRelayErrorForUser(c, newAPIError)
			c.JSON(newAPIError.StatusCode, gin.H{
				"error": newAPIError.ToOpenAIError(),
			})
		}
	}()

	useAccessToken := c.GetBool("use_access_token")
	if useAccessToken {
		newAPIError = types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgRelayPlaygroundAccessTokenUnsupported)), types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		return
	}

	relayFormat := types.RelayFormatOpenAI
	if strings.Contains(c.Request.URL.Path, "/images/") {
		relayFormat = types.RelayFormatOpenAIImage
	}

	relayInfo, err := relaycommon.GenRelayInfo(c, relayFormat, nil, nil)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
		return
	}

	userId := c.GetInt("id")

	// Phase 3 Beefclaw 免费化 (owner 2026-05-21): support 请求 (widget /
	// coach mode, 前端带 X-Beefclaw-Support: 1) 每日限流真实用户, 扣费换成
	// system 账户 — 不动 relay 计费核心, 只在 GetUserCache 前替换 userId。
	// distributor.go 配套放行 Beefclaw 请求的 group 校验 (固定 gpt-plus)。
	if c.GetHeader("X-Beefclaw-Support") == "1" {
		// Codex BLOCK#2 fix: 后端硬校验 model 白名单 —— **不信任前端传的
		// model 字段**。防伪造 X-Beefclaw-Support header 把 system 账户
		// 246 当任意 model 的免费 playground。distributor.go 已硬锁 group。
		var pgReq dto.PlayGroundRequest
		if err := common.UnmarshalBodyReusable(c, &pgReq); err != nil {
			newAPIError = types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
			return
		}
		if !service.IsBeefclawAllowedModel(pgReq.Model) {
			newAPIError = types.NewErrorWithStatusCode(
				fmt.Errorf("接入助手仅支持 %s 模型", service.BeefclawModel),
				types.ErrorCodeAccessDenied,
				http.StatusForbidden,
				types.ErrOptionWithSkipRetry(),
			)
			return
		}
		allowed, used := service.CheckAndIncrBeefclawDaily(userId)
		if !allowed {
			// used 仅 Redis 路径有真实值; in-memory 降级路径返 0 —— 此时不显
			// 误导性的 "0/30", 只报每日上限。
			quotaMsg := fmt.Sprintf("今日接入助手免费额度已用完 (每日 %d 条)，明天再来，或进 QQ 群 912022855 找群主", service.BeefclawDailyLimit)
			if used > 0 {
				quotaMsg = fmt.Sprintf("今日接入助手免费额度已用完 (%d/%d 条)，明天再来，或进 QQ 群 912022855 找群主", used, service.BeefclawDailyLimit)
			}
			newAPIError = types.NewErrorWithStatusCode(
				fmt.Errorf("%s", quotaMsg),
				types.ErrorCodeAccessDenied,
				http.StatusTooManyRequests,
				types.ErrOptionWithSkipRetry(),
			)
			return
		}
		if service.BeefclawSystemUserID > 0 {
			userId = service.BeefclawSystemUserID
		}
	}

	// Write user context to ensure acceptUnsetRatio is available
	userCache, err := model.GetUserCache(userId)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		return
	}
	userCache.WriteContext(c)

	tempToken := &model.Token{
		UserId: userId,
		Name:   fmt.Sprintf("playground-%s", relayInfo.UsingGroup),
		Group:  relayInfo.UsingGroup,
	}
	_ = middleware.SetupContextForToken(c, tempToken)

	Relay(c, relayFormat)
}
