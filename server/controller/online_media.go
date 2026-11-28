package controller

import (
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"net/http"
)

func GetOnlineMediaCapabilities(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("Vary", "Cookie, New-Api-User, Host")
	capabilities, err := service.ResolveOnlineMediaCapabilities(c.GetInt("id"), service.ResolveSiteContext(c.Request.Host).Market)
	if err != nil {
		respondOnlineExperienceTaskError(c, http.StatusInternalServerError, "ONLINE_CAPABILITIES_UNAVAILABLE", "暂无法加载可用模型。")
		return
	}
	surface, _ := service.ResolveOnlineExperienceSurface(c.GetInt("id"))
	common.ApiSuccess(c, dto.OnlineMediaCapabilitiesResponse{Enabled: surface == service.OnlineExperienceSurfaceV3, Capabilities: capabilities})
}

func QuoteOnlineExperienceImage(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("Vary", "Cookie, New-Api-User, Host")
	userID := c.GetInt("id")
	surface, _ := service.ResolveOnlineExperienceSurface(userID)
	if surface != service.OnlineExperienceSurfaceV3 {
		respondOnlineExperienceTaskError(c, http.StatusNotFound, "ONLINE_EXPERIENCE_NOT_AVAILABLE", "在线体验暂未开放。")
		return
	}
	if service.ResolveSiteContext(c.Request.Host).Market == service.SiteMarketEnterprise {
		respondOnlineExperienceTaskError(c, http.StatusUnprocessableEntity, "MODEL_PRICE_UNAVAILABLE", "暂无法预估费用。")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, onlineExperienceTaskSubmitMaxBodyBytes)
	var request dto.OnlineExperienceImageQuoteRequest
	if err := common.UnmarshalBodyReusable(c, &request); err != nil {
		respondOnlineExperienceTaskError(c, http.StatusBadRequest, "INVALID_REQUEST", "请求参数不正确。")
		return
	}
	normalized, err := service.NormalizeOnlineExperienceTaskRequest(request)
	if err != nil || service.IsOnlineExperienceVideoOperation(normalized.Operation) || normalized.Seconds != nil || normalized.InputSeconds != nil || normalized.Resolution != nil || normalized.Ratio != nil {
		respondOnlineExperienceTaskError(c, http.StatusBadRequest, "INVALID_REQUEST", "请求参数不正确。")
		return
	}
	walletMarket := service.ResolveSiteContext(c.Request.Host).Market
	group, err := service.ResolveOnlineExperienceTaskGroupForMarket(userID, normalized.Model, optionalOnlineExperienceTaskValue(normalized.Group), normalized.Operation, walletMarket)
	if err != nil {
		if errors.Is(err, service.ErrOnlineExperienceCapabilityUnavailable) {
			respondOnlineExperienceTaskError(c, http.StatusUnprocessableEntity, "ONLINE_CAPABILITY_UNAVAILABLE", "当前模型不支持该操作，请选择可用模型后重试。")
		} else {
			respondOnlineExperienceTaskError(c, http.StatusInternalServerError, "ONLINE_CAPABILITIES_UNAVAILABLE", "暂无法加载可用模型。")
		}
		return
	}
	normalized.Group = &group
	maxRefs, err := service.ResolveOnlineExperienceImageMaxReferenceImages(userID, normalized.Model, group, normalized.Operation, walletMarket)
	if err != nil {
		if errors.Is(err, service.ErrOnlineExperienceCapabilityUnavailable) {
			respondOnlineExperienceTaskError(c, http.StatusUnprocessableEntity, "ONLINE_CAPABILITY_UNAVAILABLE", "当前模型不支持该操作，请选择可用模型后重试。")
		} else {
			respondOnlineExperienceTaskError(c, http.StatusInternalServerError, "ONLINE_CAPABILITIES_UNAVAILABLE", "暂无法加载可用模型。")
		}
		return
	}
	if err := validateOnlineExperienceTaskReferences(userID, normalized, maxRefs); err != nil {
		respondOnlineExperienceImageSourceError(c, err)
		return
	}
	user, err := model.GetUserById(userID, false)
	if err != nil {
		respondOnlineExperienceTaskError(c, http.StatusInternalServerError, "ONLINE_QUOTE_UNAVAILABLE", "暂无法预估费用。")
		return
	}
	price, err := quoteOnlineExperienceImageTask(c, user, normalized, group)
	if err != nil {
		respondOnlineExperienceTaskError(c, http.StatusUnprocessableEntity, "MODEL_PRICE_UNAVAILABLE", "暂无法预估费用。")
		return
	}
	quota, approximate, err := service.OnlineExperienceImageReservationEstimate(price)
	if err != nil {
		respondOnlineExperienceTaskError(c, http.StatusUnprocessableEntity, "MODEL_PRICE_UNAVAILABLE", "暂无法预估费用。")
		return
	}
	currency, amount, err := service.OnlineMediaQuoteAmount(quota, c.GetString("billing_currency"), c.Request.Host)
	if err != nil {
		respondOnlineExperienceTaskError(c, http.StatusUnprocessableEntity, "MODEL_PRICE_UNAVAILABLE", "暂无法预估费用。")
		return
	}
	basis := "per_call"
	if approximate {
		basis = "precharge"
	}
	currencySymbol := ""
	if currency == operation_setting.QuotaDisplayTypeCustom {
		currencySymbol = operation_setting.GetCurrencySymbol()
	}
	common.ApiSuccess(c, dto.OnlineExperienceImageQuoteResponse{PricingVersion: c.GetString("pricing_version"), CurrencySymbol: currencySymbol, Model: normalized.Model, Group: group, EstimatedQuota: quota, Approximate: approximate, Currency: currency, EstimatedAmount: amount, EstimateBasis: basis})
}
