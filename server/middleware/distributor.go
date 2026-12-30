package middleware

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

type ModelRequest struct {
	Model      string             `json:"model"`
	Group      string             `json:"group,omitempty"`
	Tools      []ModelRequestTool `json:"tools,omitempty"`
	ToolChoice json.RawMessage    `json:"tool_choice,omitempty"`
}

type ModelRequestTool struct {
	Type string `json:"type"`
}

func requiredChannelCapability(modelRequest *ModelRequest) string {
	if modelRequest == nil {
		return ""
	}
	encodedTools, err := common.Marshal(modelRequest.Tools)
	if err != nil {
		return ""
	}
	return service.RequiredChannelCapabilityFromRawToolsAndChoice(encodedTools, modelRequest.ToolChoice)
}

func distributorMessageForSite(c *gin.Context, key string, args ...map[string]any) string {
	original := i18n.T(c, key, args...)
	message := i18n.TForSite(c, key, args...)
	if message != original {
		logger.LogError(c, original)
	}
	return message
}

func channelCapabilityUnavailableMessage(c *gin.Context, capability, group, modelName string) string {
	return distributorMessageForSite(c, i18n.MsgDistributorCapabilityUnavailable, map[string]any{
		"Group": group, "Capability": service.PublicChannelCapabilityName(capability), "Model": modelName,
	})
}

func abortExternalAPIBlocked(c *gin.Context, globalDisabled bool) {
	c.Set(service.VideoSubmissionReleaseClaimKey, true)
	abortWithOpenAiMessage(c, http.StatusForbidden, service.ExternalAPIBlockedMessage(c, globalDisabled), types.ErrorCodeAccessDenied)
}

// enforceWebTokenEntitlement prevents Free or downgraded beeftv-web tokens from
// invoking paid generation or write-side endpoints while keeping read-only
// locked-workspace metadata and membership/topup upgrade routes accessible.
func enforceWebTokenEntitlement(c *gin.Context) bool {
	if c == nil || !common.GetContextKeyBool(c, constant.ContextKeyTokenWebManaged) {
		return true
	}
	isWebSocket := strings.EqualFold(c.GetHeader("Upgrade"), "websocket")
	if !isWebSocket && c.Request != nil {
		switch c.Request.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			return true
		}
		path := c.Request.URL.Path
		if strings.HasPrefix(path, "/v1/beeftv/membership") || strings.HasPrefix(path, "/v1/beeftv/topup") {
			return true
		}
	}
	userID := c.GetInt("id")
	teamID := common.GetContextKeyInt(c, constant.ContextKeyTeamId)
	allowed, err := model.HasWebTokenSpaceAccess(c.Request.Context(), userID, teamID)
	if err != nil {
		common.SysError("enforceWebTokenEntitlement failed: " + err.Error())
		c.Set(service.VideoSubmissionReleaseClaimKey, true)
		msg := "网页版权限校验暂时不可用，请稍后重试"
		if i18n.GetLangFromContext(c) == i18n.LangEn {
			msg = "Web edition entitlement check is temporarily unavailable. Please try again later."
		}
		abortWithOpenAiMessage(c, http.StatusServiceUnavailable, msg, types.ErrorCodeQueryDataError)
		return false
	}
	if !allowed {
		c.Set(service.VideoSubmissionReleaseClaimKey, true)
		msg := "当前套餐暂未开通网页版权限，请升级已包含网页版权益的套餐"
		if i18n.GetLangFromContext(c) == i18n.LangEn {
			msg = "Your current plan does not include web edition access. Please upgrade to a plan with web access."
		}
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"error": gin.H{
				"message": msg,
				"type":    types.ErrorCodeAccessDenied,
				"code":    "web_membership_required",
			},
		})
		return false
	}
	return true
}

// BlockExternalAPIWhenGloballyDisabled rejects external manual API key calls on
// non-Distribute write/compute endpoints (such as /v1/tools/* and reference
// uploads) when the global external API pause switch is enabled.
func BlockExternalAPIWhenGloballyDisabled() gin.HandlerFunc {
	return func(c *gin.Context) {
		if service.ExternalAPIGloballyBlocked(c) {
			abortExternalAPIBlocked(c, true)
			return
		}
		c.Next()
	}
}

func workBuddyRouteAllowsSelectedChannel(c *gin.Context, usingGroup string, modelName string, channel *model.Channel) bool {
	if channel == nil {
		return false
	}
	return service.ChannelAllowsCaller(c, channel) && ratio_setting.WorkBuddyRouteAllowsChannel(usingGroup, modelName, channel.GetGroups()) && service.VideoChannelAllowsRequest(c, usingGroup, modelName, channel) && service.ImageChannelAllowsRequest(c, modelName, channel)
}

func Distribute() func(c *gin.Context) {
	return func(c *gin.Context) {
		if shouldBypassDistributionForCodexResponsesWebSocketHandshake(c) {
			if service.ExternalAPIGloballyBlocked(c) {
				abortExternalAPIBlocked(c, true)
				return
			}
			c.Next()
			return
		}
		if !resolvePrivateMediaReferencesInRequest(c) {
			return
		}
		var channel *model.Channel
		channelId, ok := common.GetContextKey(c, constant.ContextKeyTokenSpecificChannelId)
		modelRequest, shouldSelectChannel, err := getModelRequest(c)
		if err != nil {
			abortWithOpenAiMessage(c, http.StatusBadRequest, i18n.T(c, i18n.MsgDistributorInvalidRequest, map[string]any{"Error": err.Error()}))
			return
		}
		shouldApplyExternalAPIPolicy := shouldSelectChannel || c.GetInt("relay_mode") == relayconstant.RelayModeVideoSubmit
		if shouldApplyExternalAPIPolicy && service.ExternalAPIGloballyBlocked(c) {
			abortExternalAPIBlocked(c, true)
			return
		}
		if c.GetString("token_site_scope") == model.WalletMarketEnterprise && shouldSelectChannel {
			source, configured := ratio_setting.EnterprisePricedModelSourceGroup(modelRequest.Model)
			if !configured || !ratio_setting.ContainsGroupRatio(source) {
				abortWithOpenAIInvalidRequestMessage(c, http.StatusNotFound, "该模型尚未在企业版开放", types.ErrorCodeModelNotFound)
				return
			}
			common.SetContextKey(c, constant.ContextKeyUsingGroup, source)
			common.SetContextKey(c, constant.ContextKeyTokenGroup, source)
		}
		if err := service.CaptureImageRouteInput(c); err != nil {
			abortWithOpenAiMessage(c, http.StatusBadRequest, "Invalid image parameters")
			return
		}
		requiredCapability := requiredChannelCapability(modelRequest)
		service.SetRequiredChannelCapability(c, requiredCapability)
		if shouldSelectChannel && modelRequest.Model == "" {
			abortWithOpenAiMessage(c, http.StatusBadRequest, i18n.T(c, i18n.MsgDistributorModelNameRequired))
			return
		}
		if shouldSelectChannel && !validateTokenModelAccess(c, modelRequest.Model) {
			return
		}
		if ok {
			id, err := strconv.Atoi(channelId.(string))
			if err != nil {
				abortWithOpenAiMessage(c, http.StatusBadRequest, i18n.T(c, i18n.MsgDistributorInvalidChannelId))
				return
			}
			if channel == nil {
				channel, err = model.GetChannelById(id, true)
				if err != nil {
					abortWithOpenAiMessage(c, http.StatusBadRequest, i18n.T(c, i18n.MsgDistributorInvalidChannelId))
					return
				}
			}
			usingGroup := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
			if shouldApplyExternalAPIPolicy && !service.ChannelAllowsCaller(c, channel) {
				abortExternalAPIBlocked(c, service.ExternalAPIGloballyBlocked(c))
				return
			}
			if !workBuddyRouteAllowsSelectedChannel(c, usingGroup, modelRequest.Model, channel) {
				abortWithOpenAIInvalidRequestMessage(c, http.StatusNotFound, modelNotFoundMessage(c, modelRequest.Model), types.ErrorCodeModelNotFound)
				return
			}
			if channel.Status != common.ChannelStatusEnabled {
				abortWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgDistributorChannelDisabled))
				return
			}
			if !service.ChannelSupportsCapability(channel, requiredCapability) {
				abortWithOpenAIInvalidRequestMessage(c, http.StatusBadRequest, channelCapabilityUnavailableMessage(c, requiredCapability, common.GetContextKeyString(c, constant.ContextKeyUsingGroup), modelRequest.Model), types.ErrorCodeInvalidRequest)
				return
			}
		} else {
			// Select a channel for the user
			if shouldSelectChannel {
				var selectGroup string
				usingGroup := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
				// playground requests can override the user's default group selection.
				if strings.HasPrefix(c.Request.URL.Path, "/pg/chat/completions") || strings.HasPrefix(c.Request.URL.Path, "/pg/images/generations") {
					playgroundRequest := &dto.PlayGroundRequest{}
					err = common.UnmarshalBodyReusable(c, playgroundRequest)
					if err != nil {
						abortWithOpenAiMessage(c, http.StatusBadRequest, i18n.T(c, i18n.MsgDistributorInvalidPlayground, map[string]any{"Error": err.Error()}))
						return
					}
					// Phase 3 Beefclaw 免费化: support 请求 (X-Beefclaw-Support: 1)
					// 后端**硬锁** group = service.BeefclawGroup ("gpt-plus")，
					// 完全忽略前端传的 group 字段。Codex review BLOCK fix —
					// 不硬锁的话, 用户伪造 X-Beefclaw-Support header + group=
					// claude-vip 能把高价 channel 计费转嫁到 system 账户 246。
					// 扣费替换 + 每日限流见 controller/playground.go。
					if c.GetHeader("X-Beefclaw-Support") == "1" {
						usingGroup = service.BeefclawGroup
						common.SetContextKey(c, constant.ContextKeyUsingGroup, usingGroup)
					} else if playgroundRequest.Group != "" {
						// Mirror TokenAuth's admin bypass (middleware/auth.go:390-396)
						// and validateTokenGroup's create-time bypass
						// (controller/token.go:37): admins can route playground
						// requests to any group with a configured ratio, regardless
						// of whether it's in user_usable_groups. Without this
						// bypass, even super-admins are 403'd when manually
						// switching to internal/hidden groups (e.g. "studio").
						isAdmin := c.GetInt("role") >= common.RoleAdminUser
						if !isAdmin && !service.GroupInUserUsableGroups(usingGroup, playgroundRequest.Group) && playgroundRequest.Group != usingGroup {
							abortWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgDistributorGroupAccessDenied))
							return
						}
						usingGroup = playgroundRequest.Group
						common.SetContextKey(c, constant.ContextKeyUsingGroup, usingGroup)
					}
				}
				configured, configErr := hasConfiguredModelForRequest(c, usingGroup, modelRequest.Model)
				if configErr != nil {
					abortWithOpenAiMessage(c, http.StatusServiceUnavailable, common.TranslateMessage(c, i18n.MsgDatabaseError))
					return
				}
				if !configured {
					abortWithOpenAIInvalidRequestMessage(c, http.StatusNotFound, modelNotFoundMessage(c, modelRequest.Model), types.ErrorCodeModelNotFound)
					return
				}

				if preferredChannelID, found := service.GetPreferredChannelByAffinity(c, modelRequest.Model, usingGroup); found {
					preferred, err := model.CacheGetChannel(preferredChannelID)
					if err == nil && preferred != nil && service.ChannelSupportsCapability(preferred, requiredCapability) && service.ImageChannelAvailable(c, preferred.Id, modelRequest.Model) {
						if preferred.Status != common.ChannelStatusEnabled {
							if service.ShouldSkipRetryAfterChannelAffinityFailure(c) {
								abortWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgDistributorChannelDisabled))
								return
							}
						} else if usingGroup == "auto" {
							userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
							autoGroups := service.GetUserAutoGroup(userGroup)
							for _, g := range autoGroups {
								if model.IsChannelEnabledForGroupModel(g, modelRequest.Model, preferred.Id) && workBuddyRouteAllowsSelectedChannel(c, g, modelRequest.Model, preferred) {
									selectGroup = g
									common.SetContextKey(c, constant.ContextKeyAutoGroup, g)
									channel = preferred
									service.MarkChannelAffinityUsed(c, g, preferred.Id)
									break
								}
							}
						} else if model.IsChannelEnabledForGroupModel(usingGroup, modelRequest.Model, preferred.Id) && workBuddyRouteAllowsSelectedChannel(c, usingGroup, modelRequest.Model, preferred) {
							channel = preferred
							selectGroup = usingGroup
							service.MarkChannelAffinityUsed(c, usingGroup, preferred.Id)
						}
					}
				}

				if channel == nil {
					channel, selectGroup, err = service.CacheGetRandomSatisfiedChannel(&service.RetryParam{
						Ctx:                c,
						ModelName:          modelRequest.Model,
						RequiredCapability: requiredCapability,
						TokenGroup:         usingGroup,
						Retry:              common.GetPointer(0),
					})
					if err != nil {
						showGroup := usingGroup
						if usingGroup == "auto" {
							showGroup = fmt.Sprintf("auto(%s)", selectGroup)
						}
						// The selection error carries cache/database detail and
						// channel ids; that belongs in the log, not in the client body.
						logger.LogError(c, i18n.Translate(i18n.LangEn, i18n.MsgDistributorGetChannelFailed, map[string]any{"Group": showGroup, "Model": modelRequest.Model, "Error": err.Error()}))
						abortWithOpenAiMessage(c, http.StatusServiceUnavailable, distributorMessageForSite(c, i18n.MsgRelayUpstreamUnavailable), types.ErrorCodeGetChannelFailed)
						return
					}
					if channel == nil {
						if service.ModelBlockedByExternalAPIPolicy(c, usingGroup, modelRequest.Model) {
							abortExternalAPIBlocked(c, service.ExternalAPIGloballyBlocked(c))
							return
						}
						if requiredCapability != "" {
							status := http.StatusServiceUnavailable
							errCode := types.ErrorCodeNoAvailableChannel
							if requiredCapability == service.ChannelCapabilityXSearch {
								status = http.StatusBadRequest
								errCode = types.ErrorCodeInvalidRequest
							}
							abortWithOpenAIInvalidRequestMessage(c, status, channelCapabilityUnavailableMessage(c, requiredCapability, usingGroup, modelRequest.Model), errCode)
							return
						}
						abortWithOpenAiMessage(c, http.StatusServiceUnavailable, distributorMessageForSite(c, i18n.MsgDistributorNoAvailableChannel, map[string]any{"Group": usingGroup, "Model": modelRequest.Model}), types.ErrorCodeModelNotFound)
						return
					}
				}
			}
		}
		common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())
		billedGroup := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
		if autoGroup := common.GetContextKeyString(c, constant.ContextKeyAutoGroup); autoGroup != "" {
			billedGroup = autoGroup
		}
		if message, violated := tokenBoxVideoOnlyViolation(billedGroup, modelRequest.Model, c.Request.Method, c.Request.URL.Path); violated {
			abortWithOpenAIInvalidRequestMessage(c, http.StatusBadRequest, message, types.ErrorCodeInvalidRequest)
			return
		}
		if c.GetString("token_site_scope") == model.WalletMarketEnterprise && shouldSelectChannel && channel != nil && !model.IsChannelEnabledForGroupModel(billedGroup, modelRequest.Model, channel.Id) {
			abortWithOpenAIInvalidRequestMessage(c, http.StatusNotFound, "该模型渠道不可用于企业请求", types.ErrorCodeModelNotFound)
			return
		}
		if shouldSelectChannel && channel != nil {
			if msg, violated := validateModelEndpointCompatibility(c, channel, modelRequest.Model); violated {
				abortModelEndpointIncompatible(c, msg)
				return
			}
		}
		SetupContextForSelectedChannel(c, channel, modelRequest.Model)
		c.Next()
		if channel != nil && c.Writer != nil && c.Writer.Status() < http.StatusBadRequest {
			service.RecordChannelAffinity(c, channel.Id)
			if c.Writer.Status() >= http.StatusOK && shouldCountReferenceUploadUsageActivity(c) {
				recordReferenceUploadUsageActivityFromContext(c)
			}
		}
	}
}

// SetupContextForModel performs the channel-selection portion of Distribute for
// request shapes whose model is only available after the HTTP middleware phase
// (for example WebSocket messages read after upgrade). It does not write to the
// response, so callers that already upgraded the connection can convert errors
// into protocol-specific frames.
func SetupContextForModel(c *gin.Context, modelName string) (*model.Channel, *types.NewAPIError) {
	modelName = strings.TrimSpace(modelName)
	requiredCapability := service.GetRequiredChannelCapability(c)
	if service.ExternalAPIGloballyBlocked(c) {
		return nil, types.NewErrorWithStatusCode(
			errors.New(service.ExternalAPIBlockedMessage(c, true)),
			types.ErrorCodeAccessDenied,
			http.StatusForbidden,
			types.ErrOptionWithSkipRetry(),
		)
	}
	if modelName == "" {
		return nil, types.NewErrorWithStatusCode(
			errors.New(i18n.T(c, i18n.MsgDistributorModelNameRequired)),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
		)
	}
	if tokenModelAccessError := validateTokenModelAccessForProtocol(c, modelName); tokenModelAccessError != nil {
		return nil, tokenModelAccessError
	}

	tokenSpecificChannelId, hasTokenSpecificChannel := getTokenSpecificChannelID(c)
	if hasTokenSpecificChannel {
		channel, err := model.GetChannelById(tokenSpecificChannelId, true)
		if err != nil {
			return nil, types.NewErrorWithStatusCode(
				errors.New(i18n.T(c, i18n.MsgDistributorInvalidChannelId)),
				types.ErrorCodeGetChannelFailed,
				http.StatusBadRequest,
			)
		}
		if channel.Status != common.ChannelStatusEnabled {
			return nil, types.NewErrorWithStatusCode(
				errors.New(i18n.T(c, i18n.MsgDistributorChannelDisabled)),
				types.ErrorCodeGetChannelFailed,
				http.StatusForbidden,
			)
		}
		if !service.ChannelSupportsCapability(channel, requiredCapability) {
			return nil, types.NewErrorWithStatusCode(
				service.RequiredChannelCapabilityError(requiredCapability),
				types.ErrorCodeInvalidRequest,
				http.StatusBadRequest,
				types.ErrOptionWithSkipRetry(),
			)
		}
		usingGroup := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
		if !service.ChannelAllowsCaller(c, channel) {
			return nil, types.NewErrorWithStatusCode(
				errors.New(service.ExternalAPIBlockedMessage(c, service.ExternalAPIGloballyBlocked(c))),
				types.ErrorCodeAccessDenied,
				http.StatusForbidden,
				types.ErrOptionWithSkipRetry(),
			)
		}
		if !workBuddyRouteAllowsSelectedChannel(c, usingGroup, modelName, channel) {
			return nil, newModelNotFoundError(c, modelName)
		}
		if msg, violated := validateModelEndpointCompatibility(c, channel, modelName); violated {
			return nil, newModelEndpointIncompatibleAPIError(msg)
		}
		common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())
		if err := SetupContextForSelectedChannel(c, channel, modelName); err != nil {
			return nil, err
		}
		return channel, nil
	}

	usingGroup := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	configured, configErr := hasConfiguredModelForRequest(c, usingGroup, modelName)
	if configErr != nil {
		return nil, types.NewErrorWithStatusCode(configErr, types.ErrorCodeGetChannelFailed, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}
	if !configured {
		return nil, newModelNotFoundError(c, modelName)
	}
	var channel *model.Channel
	var selectGroup string
	var err error

	if preferredChannelID, found := service.GetPreferredChannelByAffinity(c, modelName, usingGroup); found {
		preferred, preferredErr := model.CacheGetChannel(preferredChannelID)
		if preferredErr == nil && preferred != nil && service.ChannelSupportsCapability(preferred, requiredCapability) && service.ImageChannelAvailable(c, preferred.Id, modelName) {
			if preferred.Status != common.ChannelStatusEnabled {
				if service.ShouldSkipRetryAfterChannelAffinityFailure(c) {
					return nil, types.NewErrorWithStatusCode(
						errors.New(i18n.T(c, i18n.MsgDistributorChannelDisabled)),
						types.ErrorCodeGetChannelFailed,
						http.StatusForbidden,
					)
				}
			} else if usingGroup == "auto" {
				userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
				autoGroups := service.GetUserAutoGroup(userGroup)
				for _, g := range autoGroups {
					if model.IsChannelEnabledForGroupModel(g, modelName, preferred.Id) && workBuddyRouteAllowsSelectedChannel(c, g, modelName, preferred) {
						selectGroup = g
						common.SetContextKey(c, constant.ContextKeyAutoGroup, g)
						channel = preferred
						service.MarkChannelAffinityUsed(c, g, preferred.Id)
						break
					}
				}
			} else if model.IsChannelEnabledForGroupModel(usingGroup, modelName, preferred.Id) && workBuddyRouteAllowsSelectedChannel(c, usingGroup, modelName, preferred) {
				channel = preferred
				selectGroup = usingGroup
				service.MarkChannelAffinityUsed(c, usingGroup, preferred.Id)
			}
		}
	}

	if channel == nil {
		channel, selectGroup, err = service.CacheGetRandomSatisfiedChannel(&service.RetryParam{
			Ctx:                c,
			ModelName:          modelName,
			RequiredCapability: requiredCapability,
			TokenGroup:         usingGroup,
			Retry:              common.GetPointer(0),
		})
		if err != nil {
			showGroup := usingGroup
			if usingGroup == "auto" {
				showGroup = fmt.Sprintf("auto(%s)", selectGroup)
			}
			apiErr := types.NewErrorWithStatusCode(
				errors.New(i18n.T(c, i18n.MsgDistributorGetChannelFailed, map[string]any{"Group": showGroup, "Model": modelName, "Error": err.Error()})),
				types.ErrorCodeGetChannelFailed,
				http.StatusServiceUnavailable,
			)
			apiErr.SetMessage(i18n.TForSite(c, i18n.MsgDistributorGetChannelFailed, map[string]any{"Group": showGroup, "Model": modelName, "Error": err.Error()}))
			return nil, apiErr
		}
		if channel == nil {
			if service.ModelBlockedByExternalAPIPolicy(c, usingGroup, modelName) {
				return nil, types.NewErrorWithStatusCode(
					errors.New(service.ExternalAPIBlockedMessage(c, service.ExternalAPIGloballyBlocked(c))),
					types.ErrorCodeAccessDenied,
					http.StatusForbidden,
					types.ErrOptionWithSkipRetry(),
				)
			}
			if requiredCapability != "" {
				status := http.StatusServiceUnavailable
				errCode := types.ErrorCodeNoAvailableChannel
				if requiredCapability == service.ChannelCapabilityXSearch {
					status = http.StatusBadRequest
					errCode = types.ErrorCodeInvalidRequest
				}
				return nil, types.NewErrorWithStatusCode(
					service.RequiredChannelCapabilityError(requiredCapability),
					errCode,
					status,
					types.ErrOptionWithSkipRetry(),
				)
			}
			apiErr := types.NewErrorWithStatusCode(
				errors.New(i18n.T(c, i18n.MsgDistributorNoAvailableChannel, map[string]any{"Group": usingGroup, "Model": modelName})),
				types.ErrorCodeModelNotFound,
				http.StatusServiceUnavailable,
			)
			apiErr.SetMessage(i18n.TForSite(c, i18n.MsgDistributorNoAvailableChannel, map[string]any{"Group": usingGroup, "Model": modelName}))
			return nil, apiErr
		}
	}

	if msg, violated := validateModelEndpointCompatibility(c, channel, modelName); violated {
		return nil, newModelEndpointIncompatibleAPIError(msg)
	}
	common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())
	if err := SetupContextForSelectedChannel(c, channel, modelName); err != nil {
		return nil, err
	}
	return channel, nil
}

func resolveWorkBuddyModelAlias(_ *gin.Context, requestedModel string) (string, error) {
	return requestedModel, nil
}

func validateTokenModelAccess(c *gin.Context, modelName string) bool {
	if model.TeamModelExcluded(common.GetContextKeyStringSlice(c, constant.ContextKeyTeamExcludedModels), modelName) {
		abortWithOpenAiMessage(c, http.StatusForbidden, model.ErrBeefTVTeamModelExcluded.Error(), types.ErrorCodeAccessDenied)
		return false
	}
	if !common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled) {
		return true
	}
	s, ok := common.GetContextKey(c, constant.ContextKeyTokenModelLimit)
	if !ok {
		abortWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgDistributorTokenNoModelAccess))
		return false
	}
	tokenModelLimit, ok := s.(map[string]bool)
	if !ok {
		tokenModelLimit = map[string]bool{}
	}
	if !tokenModelLimitAllows(c, tokenModelLimit, modelName) {
		abortWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgDistributorTokenModelForbidden, map[string]any{"Model": modelName}))
		return false
	}
	return true
}

func validateTokenModelAccessForProtocol(c *gin.Context, modelName string) *types.NewAPIError {
	if model.TeamModelExcluded(common.GetContextKeyStringSlice(c, constant.ContextKeyTeamExcludedModels), modelName) {
		return types.NewErrorWithStatusCode(model.ErrBeefTVTeamModelExcluded, types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	if !common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled) {
		return nil
	}
	s, ok := common.GetContextKey(c, constant.ContextKeyTokenModelLimit)
	if !ok {
		return types.NewErrorWithStatusCode(
			errors.New(i18n.T(c, i18n.MsgDistributorTokenNoModelAccess)),
			types.ErrorCodeModelNotFound,
			http.StatusForbidden,
			types.ErrOptionWithSkipRetry(),
		)
	}
	tokenModelLimit, ok := s.(map[string]bool)
	if !ok {
		tokenModelLimit = map[string]bool{}
	}
	if !tokenModelLimitAllows(c, tokenModelLimit, modelName) {
		return types.NewErrorWithStatusCode(
			errors.New(i18n.T(c, i18n.MsgDistributorTokenModelForbidden, map[string]any{"Model": modelName})),
			types.ErrorCodeModelNotFound,
			http.StatusForbidden,
			types.ErrOptionWithSkipRetry(),
		)
	}
	return nil
}

func tokenModelLimitMatchName(_ *gin.Context, modelName string) string {
	return ratio_setting.FormatMatchingModelName(modelName)
}

// tokenModelLimitAllows treats /v1/responses/compact's synthetic
// "-openai-compact" suffix as the base model for token model_limits.
func tokenModelLimitAllows(c *gin.Context, tokenModelLimit map[string]bool, modelName string) bool {
	if tokenModelLimit == nil {
		return false
	}
	matchName := tokenModelLimitMatchName(c, modelName)
	if _, ok := tokenModelLimit[matchName]; ok {
		return true
	}
	if base, compact := ratio_setting.CompactBaseModelName(modelName); compact {
		_, ok := tokenModelLimit[ratio_setting.FormatMatchingModelName(base)]
		return ok
	}
	return false
}

func hasConfiguredModelForRequest(c *gin.Context, usingGroup string, modelName string) (bool, error) {
	groups := []string{usingGroup}
	if usingGroup == "auto" {
		groups = service.GetUserAutoGroup(common.GetContextKeyString(c, constant.ContextKeyUserGroup))
	}
	for _, group := range groups {
		configured, err := hasConfiguredModelInGroup(group, modelName)
		if err != nil {
			return false, err
		}
		if configured {
			return true, nil
		}
	}
	return false, nil
}

func hasConfiguredModelInGroup(group string, modelName string) (bool, error) {
	selectionModels, err := configuredSelectionModels(group, modelName)
	if err != nil {
		return false, err
	}
	return len(selectionModels) > 0, nil
}

// configuredSelectionModels mirrors channel selection, including compact's
// exact-route-first behavior. A disabled exact compact ability remains
// configured and intentionally prevents fallback to the base model.
func configuredSelectionModels(group string, modelName string) ([]string, error) {
	if baseModel, compact := ratio_setting.CompactBaseModelName(modelName); compact {
		hasExact, err := model.HasConfiguredAbility(group, modelName)
		if err != nil {
			return nil, err
		}
		if hasExact {
			return []string{modelName}, nil
		}
		modelName = baseModel
	}

	candidates := []string{modelName}
	normalized := ratio_setting.FormatMatchingModelName(modelName)
	if normalized != "" && normalized != modelName {
		candidates = append(candidates, normalized)
	}
	configured := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		hasAbility, err := model.HasConfiguredAbility(group, candidate)
		if err != nil {
			return nil, err
		}
		if hasAbility {
			configured = append(configured, candidate)
		}
	}
	return configured, nil
}

func specificChannelSupportsModel(c *gin.Context, channelID int, modelName string) (bool, error) {
	channel, err := model.GetChannelById(channelID, true)
	if err != nil {
		return false, err
	}
	usingGroup := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	groups := []string{usingGroup}
	if usingGroup == "auto" {
		groups = service.GetUserAutoGroup(common.GetContextKeyString(c, constant.ContextKeyUserGroup))
	}
	for _, group := range groups {
		selectionModels, err := configuredSelectionModels(group, modelName)
		if err != nil {
			return false, err
		}
		for _, selectionModel := range selectionModels {
			if model.IsChannelEnabledForGroupModel(group, selectionModel, channelID) && workBuddyRouteAllowsSelectedChannel(c, group, selectionModel, channel) {
				return true, nil
			}
		}
	}
	return false, nil
}

func modelNotFoundMessage(c *gin.Context, modelName string) string {
	return i18n.T(c, i18n.MsgDistributorModelNotFound, map[string]any{"Model": modelName})
}

func newModelNotFoundError(c *gin.Context, modelName string) *types.NewAPIError {
	return types.WithOpenAIError(types.OpenAIError{
		Message: modelNotFoundMessage(c, modelName),
		Type:    "invalid_request_error",
		Code:    string(types.ErrorCodeModelNotFound),
	}, http.StatusNotFound, types.ErrOptionWithSkipRetry(), types.ErrOptionWithUserFacingMessage())
}

func getTokenSpecificChannelID(c *gin.Context) (int, bool) {
	channelID, ok := common.GetContextKey(c, constant.ContextKeyTokenSpecificChannelId)
	if !ok {
		return 0, false
	}
	switch v := channelID.(type) {
	case int:
		return v, v != 0
	case int64:
		return int(v), v != 0
	case float64:
		return int(v), v != 0
	case string:
		id, err := strconv.Atoi(v)
		return id, err == nil && id != 0
	default:
		return 0, false
	}
}

// shouldBypassDistributionForCodexResponsesWebSocketHandshake skips HTTP-body
// model extraction for the GET upgrade request only. The actual WS execution
// path calls SetupContextForModel after it reads a response.create frame.
func shouldBypassDistributionForCodexResponsesWebSocketHandshake(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return false
	}
	if c.Request.Method != http.MethodGet {
		return false
	}
	if !common.GetContextKeyBool(c, constant.ContextKeyCodexResponsesWebSocketIngress) {
		return false
	}
	switch c.Request.URL.Path {
	case "/v1/responses", "/responses", "/backend-api/codex/responses":
		return true
	default:
		return false
	}
}

// getModelFromRequest 从请求中读取模型信息
// 根据 Content-Type 自动处理：
// - application/json
// - application/x-www-form-urlencoded
// - multipart/form-data
func getModelFromRequest(c *gin.Context) (*ModelRequest, error) {
	var modelRequest ModelRequest
	err := common.UnmarshalBodyReusable(c, &modelRequest)
	if err != nil {
		// The caller (Distribute) wraps this with MsgDistributorInvalidRequest.
		return nil, err
	}
	return &modelRequest, nil
}

func getModelRequest(c *gin.Context) (*ModelRequest, bool, error) {
	var modelRequest ModelRequest
	shouldSelectChannel := true
	var err error
	if strings.Contains(c.Request.URL.Path, "/mj/") {
		relayMode := relayconstant.Path2RelayModeMidjourney(c.Request.URL.Path)
		if relayMode == relayconstant.RelayModeMidjourneyTaskFetch ||
			relayMode == relayconstant.RelayModeMidjourneyTaskFetchByCondition ||
			relayMode == relayconstant.RelayModeMidjourneyNotify ||
			relayMode == relayconstant.RelayModeMidjourneyTaskImageSeed {
			shouldSelectChannel = false
		} else {
			midjourneyRequest := dto.MidjourneyRequest{}
			err = common.UnmarshalBodyReusable(c, &midjourneyRequest)
			if err != nil {
				return nil, false, errors.New(i18n.T(c, i18n.MsgDistributorInvalidMidjourney, map[string]any{"Error": err.Error()}))
			}
			midjourneyModel, mjErr, success := service.GetMjRequestModel(relayMode, &midjourneyRequest)
			if mjErr != nil {
				return nil, false, fmt.Errorf("%s", mjErr.Description)
			}
			if midjourneyModel == "" {
				if !success {
					return nil, false, fmt.Errorf("%s", i18n.T(c, i18n.MsgDistributorInvalidParseModel))
				} else {
					// task fetch, task fetch by condition, notify
					shouldSelectChannel = false
				}
			}
			modelRequest.Model = midjourneyModel
		}
		c.Set("relay_mode", relayMode)
	} else if strings.Contains(c.Request.URL.Path, "/suno/") {
		relayMode := relayconstant.Path2RelaySuno(c.Request.Method, c.Request.URL.Path)
		if relayMode == relayconstant.RelayModeSunoFetch ||
			relayMode == relayconstant.RelayModeSunoFetchByID {
			shouldSelectChannel = false
		} else {
			modelName := service.CoverTaskActionToModelName(constant.TaskPlatformSuno, c.Param("action"))
			modelRequest.Model = modelName
		}
		c.Set("platform", string(constant.TaskPlatformSuno))
		c.Set("relay_mode", relayMode)
	} else if strings.Contains(c.Request.URL.Path, "/v1/videos/") && strings.HasSuffix(c.Request.URL.Path, "/remix") {
		relayMode := relayconstant.RelayModeVideoSubmit
		c.Set("relay_mode", relayMode)
		shouldSelectChannel = false
	} else if strings.Contains(c.Request.URL.Path, "/v1/videos") {
		//curl https://api.openai.com/v1/videos \
		//  -H "Authorization: Bearer $OPENAI_API_KEY" \
		//  -F "model=sora-2" \
		//  -F "prompt=A calico cat playing a piano on stage"
		//	-F input_reference="@image.jpg"
		relayMode := relayconstant.RelayModeUnknown
		if c.Request.Method == http.MethodPost {
			relayMode = relayconstant.RelayModeVideoSubmit
			req, err := getModelFromRequest(c)
			if err != nil {
				return nil, false, err
			}
			if req != nil {
				modelRequest.Model = req.Model
			}
		} else if c.Request.Method == http.MethodGet {
			relayMode = relayconstant.RelayModeVideoFetchByID
			shouldSelectChannel = false
		}
		c.Set("relay_mode", relayMode)
	} else if strings.Contains(c.Request.URL.Path, "/v1/video/generations") {
		relayMode := relayconstant.RelayModeUnknown
		if c.Request.Method == http.MethodPost {
			req, err := getModelFromRequest(c)
			if err != nil {
				return nil, false, err
			}
			modelRequest.Model = req.Model
			relayMode = relayconstant.RelayModeVideoSubmit
		} else if c.Request.Method == http.MethodGet {
			relayMode = relayconstant.RelayModeVideoFetchByID
			shouldSelectChannel = false
		}
		if _, ok := c.Get("relay_mode"); !ok {
			c.Set("relay_mode", relayMode)
		}
	} else if strings.HasPrefix(c.Request.URL.Path, "/v1beta/models/") || strings.HasPrefix(c.Request.URL.Path, "/v1/models/") {
		// Gemini API 路径处理: /v1beta/models/gemini-2.0-flash:generateContent
		relayMode := relayconstant.RelayModeGemini
		modelName := extractModelNameFromGeminiPath(c.Request.URL.Path)
		if modelName != "" {
			modelRequest.Model = modelName
		}
		c.Set("relay_mode", relayMode)
	} else if !strings.HasPrefix(c.Request.URL.Path, "/v1/audio/transcriptions") && !strings.Contains(c.Request.Header.Get("Content-Type"), "multipart/form-data") {
		req, err := getModelFromRequest(c)
		if err != nil {
			return nil, false, err
		}
		modelRequest.Model = req.Model
		modelRequest.Tools = req.Tools
		modelRequest.ToolChoice = req.ToolChoice
	}
	if strings.HasPrefix(c.Request.URL.Path, "/v1/realtime") {
		//wss://api.openai.com/v1/realtime?model=gpt-4o-realtime-preview-2024-10-01
		modelRequest.Model = c.Query("model")
	}
	if strings.HasPrefix(c.Request.URL.Path, "/v1/moderations") {
		if modelRequest.Model == "" {
			modelRequest.Model = "text-moderation-stable"
		}
	}
	if strings.HasSuffix(c.Request.URL.Path, "embeddings") {
		if modelRequest.Model == "" {
			modelRequest.Model = c.Param("model")
		}
	}
	if strings.HasPrefix(c.Request.URL.Path, "/v1/images/generations") {
		modelRequest.Model = common.GetStringIfEmpty(modelRequest.Model, "dall-e")
	} else if strings.HasPrefix(c.Request.URL.Path, "/v1/images/edits") {
		//modelRequest.Model = common.GetStringIfEmpty(c.PostForm("model"), "gpt-image-1")
		contentType := c.ContentType()
		if slices.Contains([]string{gin.MIMEPOSTForm, gin.MIMEMultipartPOSTForm}, contentType) {
			req, err := getModelFromRequest(c)
			if err == nil && req.Model != "" {
				modelRequest.Model = req.Model
			}
		}
	}
	if strings.HasPrefix(c.Request.URL.Path, "/v1/audio") {
		relayMode := relayconstant.RelayModeAudioSpeech
		if strings.HasPrefix(c.Request.URL.Path, "/v1/audio/speech") {

			modelRequest.Model = common.GetStringIfEmpty(modelRequest.Model, "tts-1")
		} else if strings.HasPrefix(c.Request.URL.Path, "/v1/audio/translations") {
			// 先尝试从请求读取
			if req, err := getModelFromRequest(c); err == nil && req.Model != "" {
				modelRequest.Model = req.Model
			}
			modelRequest.Model = common.GetStringIfEmpty(modelRequest.Model, "whisper-1")
			relayMode = relayconstant.RelayModeAudioTranslation
		} else if strings.HasPrefix(c.Request.URL.Path, "/v1/audio/transcriptions") {
			// 先尝试从请求读取
			if req, err := getModelFromRequest(c); err == nil && req.Model != "" {
				modelRequest.Model = req.Model
			}
			modelRequest.Model = common.GetStringIfEmpty(modelRequest.Model, "whisper-1")
			relayMode = relayconstant.RelayModeAudioTranscription
		}
		c.Set("relay_mode", relayMode)
	}
	if strings.HasPrefix(c.Request.URL.Path, "/pg/chat/completions") || strings.HasPrefix(c.Request.URL.Path, "/pg/images/generations") {
		// playground requests support selecting a target group in the request body.
		req, err := getModelFromRequest(c)
		if err != nil {
			return nil, false, err
		}
		modelRequest.Model = req.Model
		modelRequest.Group = req.Group
		common.SetContextKey(c, constant.ContextKeyTokenGroup, modelRequest.Group)
	}

	if relayconstant.IsResponsesCompactPath(c.Request.URL.Path) && modelRequest.Model != "" {
		modelRequest.Model = ratio_setting.WithCompactModelSuffix(modelRequest.Model)
	}
	return &modelRequest, shouldSelectChannel, nil
}

func SetupContextForSelectedChannel(c *gin.Context, channel *model.Channel, modelName string) *types.NewAPIError {
	if err := setupChannelContextMeta(c, channel, modelName); err != nil {
		return err
	}
	key, index, newAPIError := channel.GetNextEnabledKey()
	if newAPIError != nil {
		return newAPIError
	}
	applyChannelCredential(c, channel, key, index)
	return nil
}

// SetupContextForPinnedChannelCredential restores the credential chosen at
// reservation without rotating a multi-key pointer.
func SetupContextForPinnedChannelCredential(c *gin.Context, channel *model.Channel, modelName, key string, index int) *types.NewAPIError {
	if err := setupChannelContextMeta(c, channel, modelName); err != nil {
		return err
	}
	if strings.TrimSpace(key) == "" {
		return types.NewError(errors.New("channel credential missing"), types.ErrorCodeChannelNoAvailableKey, types.ErrOptionWithSkipRetry())
	}
	applyChannelCredential(c, channel, key, index)
	return nil
}

func setupChannelContextMeta(c *gin.Context, channel *model.Channel, modelName string) *types.NewAPIError {
	c.Set("original_model", modelName) // for retry
	if channel == nil {
		return types.NewError(errors.New("channel is nil"), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}
	if channel.Type == constant.ChannelTypeSIWC {
		return types.NewError(errors.New("SIWC is administrator validation only"), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}
	common.SetContextKey(c, constant.ContextKeyChannelId, channel.Id)
	common.SetContextKey(c, constant.ContextKeyChannelName, channel.Name)
	common.SetContextKey(c, constant.ContextKeyChannelType, channel.Type)
	common.SetContextKey(c, constant.ContextKeyChannelCreateTime, channel.CreatedTime)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, channel.GetSetting())
	common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, channel.GetOtherSettings())
	paramOverride := channel.GetParamOverride()
	headerOverride := channel.GetHeaderOverride()
	if mergedParam, applied := service.ApplyChannelAffinityOverrideTemplate(c, paramOverride); applied {
		paramOverride = mergedParam
	}
	common.SetContextKey(c, constant.ContextKeyChannelParamOverride, paramOverride)
	common.SetContextKey(c, constant.ContextKeyChannelHeaderOverride, headerOverride)
	if nil != channel.OpenAIOrganization && *channel.OpenAIOrganization != "" {
		common.SetContextKey(c, constant.ContextKeyChannelOrganization, *channel.OpenAIOrganization)
	}
	common.SetContextKey(c, constant.ContextKeyChannelAutoBan, channel.GetAutoBan())
	common.SetContextKey(c, constant.ContextKeyChannelModelMapping, channel.GetModelMapping())
	common.SetContextKey(c, constant.ContextKeyChannelStatusCodeMapping, channel.GetStatusCodeMapping())
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, channel.GetBaseURL())
	common.SetContextKey(c, constant.ContextKeySystemPromptOverride, false)

	// TODO: api_version统一
	switch channel.Type {
	case constant.ChannelTypeAzure:
		c.Set("api_version", channel.Other)
	case constant.ChannelTypeVertexAi:
		c.Set("region", channel.Other)
	case constant.ChannelTypeXunfei:
		c.Set("api_version", channel.Other)
	case constant.ChannelTypeGemini:
		c.Set("api_version", channel.Other)
	case constant.ChannelTypeAli:
		c.Set("plugin", channel.Other)
	case constant.ChannelCloudflare:
		c.Set("api_version", channel.Other)
	case constant.ChannelTypeMokaAI:
		c.Set("api_version", channel.Other)
	case constant.ChannelTypeCoze:
		c.Set("bot_id", channel.Other)
	}
	return nil
}

func applyChannelCredential(c *gin.Context, channel *model.Channel, key string, index int) {
	if channel.ChannelInfo.IsMultiKey {
		common.SetContextKey(c, constant.ContextKeyChannelIsMultiKey, true)
		common.SetContextKey(c, constant.ContextKeyChannelMultiKeyIndex, index)
	} else {
		// 必须设置为 false，否则在重试到单个 key 的时候会导致日志显示错误
		common.SetContextKey(c, constant.ContextKeyChannelIsMultiKey, false)
	}
	common.SetContextKey(c, constant.ContextKeyChannelKey, key)
}

// extractModelNameFromGeminiPath 从 Gemini API URL 路径中提取模型名
// 输入格式: /v1beta/models/gemini-2.0-flash:generateContent
// 输出: gemini-2.0-flash
func extractModelNameFromGeminiPath(path string) string {
	// 查找 "/models/" 的位置
	modelsPrefix := "/models/"
	modelsIndex := strings.Index(path, modelsPrefix)
	if modelsIndex == -1 {
		return ""
	}

	// 从 "/models/" 之后开始提取
	startIndex := modelsIndex + len(modelsPrefix)
	if startIndex >= len(path) {
		return ""
	}

	// 查找 ":" 的位置，模型名在 ":" 之前
	colonIndex := strings.Index(path[startIndex:], ":")
	if colonIndex == -1 {
		// 如果没有找到 ":"，返回从 "/models/" 到路径结尾的部分
		return path[startIndex:]
	}

	// 返回模型名部分
	return path[startIndex : startIndex+colonIndex]
}
