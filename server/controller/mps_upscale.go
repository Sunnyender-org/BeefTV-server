package controller

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/mps"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func discoverSupportedUpscaleModels(c *gin.Context) []upscaleSupportedModel {
	if model.DB == nil {
		return defaultSupportedUpscaleModels()
	}
	limited, allow := service.TokenModelAllowlist(c)
	market := c.GetString("token_site_scope")
	if market == "" {
		market = service.ResolveSiteContext(c.Request.Host).Market
	}

	type candidate struct {
		item        upscaleSupportedModel
		channelType int
	}
	var candidates []candidate
	for _, spec := range ratio_setting.AllFalUpscaleModels() {
		candidates = append(candidates, candidate{
			channelType: constant.ChannelTypeFal,
			item:        upscaleModelMetadata(spec),
		})
	}
	for _, spec := range ratio_setting.MPSUpscaleModels() {
		if spec.HiddenFromDiscovery {
			continue
		}
		billingSummary := spec.BillingSummary
		if billingSummary == "" {
			billingSummary = "最长 10 分钟 · 按时长与分辨率计费，多扣自动退回"
		}
		candidates = append(candidates, candidate{
			channelType: constant.ChannelTypeTencent,
			item: upscaleSupportedModel{
				ID:              spec.ID,
				Label:           spec.Label,
				MediaType:       spec.MediaType,
				Mode:            spec.Mode,
				BillingMode:     service.MPSVideoBillingMode,
				BillingSummary:  billingSummary,
				MaxVideoSeconds: int(ratio_setting.MPSMaxUpscaleDurationSec),
			},
		})
	}

	matched := make([]upscaleSupportedModel, 0, len(candidates))
	for _, cand := range candidates {
		if (limited && !allow[cand.item.ID]) || service.TeamModelExcludedForContext(c, cand.item.ID) {
			continue
		}
		group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
		if market == model.WalletMarketEnterprise {
			src, ok := ratio_setting.EnterprisePricedModelSourceGroup(cand.item.ID)
			if !ok {
				continue
			}
			group = src
		}
		if group == "" {
			continue
		}
		if cand.channelType == constant.ChannelTypeTencent {
			if service.HasReadyMPSAbility(group, cand.item.ID) {
				matched = append(matched, cand.item)
			}
			continue
		}
		if spec, isFal := ratio_setting.FalUpscaleForModel(cand.item.ID); isFal && spec.SelfHosted {
			if service.HasReadySelfHostedFalAbility(group, cand.item.ID) {
				matched = append(matched, cand.item)
			}
			continue
		}
		if model.HasEnabledChannelAbility(group, cand.item.ID, cand.channelType) {
			matched = append(matched, cand.item)
		}
	}
	return matched
}

func isMPSSmartEraseModelReady(c *gin.Context, modelID string) bool {
	limited, allow := service.TokenModelAllowlist(c)
	if (limited && !allow[modelID]) || service.TeamModelExcludedForContext(c, modelID) {
		return false
	}
	if model.DB == nil {
		return true
	}
	market := c.GetString("token_site_scope")
	if market == "" {
		market = service.ResolveSiteContext(c.Request.Host).Market
	}
	group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	configured := true
	if market == model.WalletMarketEnterprise {
		group, configured = ratio_setting.EnterprisePricedModelSourceGroup(modelID)
	}
	if !configured || group == "" {
		return false
	}
	return service.HasReadyMPSAbility(group, modelID)
}

func resolveMPSMarkupForContext(c *gin.Context, modelID string) float64 {
	if model.DB == nil {
		return ratio_setting.DefaultMPSMarkup
	}
	market := c.GetString("token_site_scope")
	if market == "" {
		market = service.ResolveSiteContext(c.Request.Host).Market
	}
	group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	configured := true
	if market == model.WalletMarketEnterprise {
		group, configured = ratio_setting.EnterprisePricedModelSourceGroup(modelID)
	}
	if !configured || group == "" {
		return ratio_setting.DefaultMPSMarkup
	}
	return service.ResolveMPSDisplayMarkup(group, modelID)
}

func scaleMPSDisplayRate(rate, markup float64) float64 {
	return math.Round(rate*markup*1e6) / 1e6
}

func smartEraseTierRates(spec ratio_setting.MPSSmartErasePricingSpec, markup float64) gin.H {
	r720, _, _, _ := ratio_setting.MPSSmartEraseRate(1280, 720, spec)
	r1080, _, _, _ := ratio_setting.MPSSmartEraseRate(1920, 1080, spec)
	r2k, _, _, _ := ratio_setting.MPSSmartEraseRate(2560, 1440, spec)
	r4k, _, _, _ := ratio_setting.MPSSmartEraseRate(3840, 2160, spec)
	out := gin.H{
		"720p":  scaleMPSDisplayRate(r720, markup),
		"1080p": scaleMPSDisplayRate(r1080, markup),
		"2k":    scaleMPSDisplayRate(r2k, markup),
		"4k":    scaleMPSDisplayRate(r4k, markup),
	}
	if spec.EraseType == "watermark" && spec.WatermarkModel == "basic" {
		r480, _, _, _ := ratio_setting.MPSSmartEraseRate(854, 480, spec)
		out["480p"] = scaleMPSDisplayRate(r480, markup)
	}
	return out
}

func buildMPSSmartEraseMatrix(c *gin.Context) gin.H {
	modelsReady := make([]string, 0, len(ratio_setting.MPSSmartEraseModels()))
	for _, id := range ratio_setting.MPSSmartEraseModels() {
		if isMPSSmartEraseModelReady(c, id) {
			modelsReady = append(modelsReady, id)
		}
	}
	subMarkup := resolveMPSMarkupForContext(c, ratio_setting.MPSSubtitleErase)
	megaMarkup := resolveMPSMarkupForContext(c, ratio_setting.MPSSubtitleEraseMega)
	wmMarkup := resolveMPSMarkupForContext(c, ratio_setting.MPSWatermarkErase)
	privacyMarkup := resolveMPSMarkupForContext(c, ratio_setting.MPSPrivacyProtect)
	return gin.H{
		"available_models":    modelsReady,
		"erase_types":         []string{"subtitle", "watermark", "privacy"},
		"erase_methods":       []string{"auto", "custom"},
		"subtitle_models":     []string{"standard", "area", "mega"},
		"watermark_models":    []string{"advanced", "basic"},
		"privacy_models":      []string{"blur", "mosaic"},
		"privacy_targets":     []string{"face", "plate"},
		"subtitle_langs":      []string{"zh_en", "multi"},
		"subtitle_formats":    []string{"srt", "vtt"},
		"translate_dst_langs": ratio_setting.MPSSupportedTranslateLangs(),
		"area_limits": gin.H{
			"max_auto_areas":        16,
			"max_custom_time_areas": 32,
			"coordinate_unit":       "normalized_0_to_1",
		},
		"rates_cny_per_minute": gin.H{
			"subtitle_standard":  smartEraseTierRates(ratio_setting.MPSSmartErasePricingSpec{EraseType: "subtitle", SubtitleModel: "standard"}, subMarkup),
			"subtitle_mega":      smartEraseTierRates(ratio_setting.MPSSmartErasePricingSpec{EraseType: "subtitle", SubtitleModel: "mega"}, megaMarkup),
			"watermark_advanced": smartEraseTierRates(ratio_setting.MPSSmartErasePricingSpec{EraseType: "watermark", WatermarkModel: "advanced"}, wmMarkup),
			"watermark_basic":    smartEraseTierRates(ratio_setting.MPSSmartErasePricingSpec{EraseType: "watermark", WatermarkModel: "basic"}, wmMarkup),
			"privacy":            smartEraseTierRates(ratio_setting.MPSSmartErasePricingSpec{EraseType: "privacy"}, privacyMarkup),
			"addons_cny_per_minute": gin.H{
				"ocr_extract":    scaleMPSDisplayRate(ratio_setting.MPSOCRExtractRatePerMin, subMarkup),
				"ocr_translate":  scaleMPSDisplayRate(ratio_setting.MPSOCRTranslateRatePerMin, subMarkup),
				"subtitle_embed": scaleMPSDisplayRate(ratio_setting.MPSSubtitleEmbedRatePerMin, subMarkup),
			},
		},
	}
}

func isMPSSmartEraseModelDomesticStageReady(c *gin.Context, modelID string) bool {
	limited, allow := service.TokenModelAllowlist(c)
	if (limited && !allow[modelID]) || service.TeamModelExcludedForContext(c, modelID) {
		return false
	}
	if model.DB == nil {
		return service.MPSDomesticTransferConfigured()
	}
	market := c.GetString("token_site_scope")
	if market == "" {
		market = service.ResolveSiteContext(c.Request.Host).Market
	}
	group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	configured := true
	if market == model.WalletMarketEnterprise {
		group, configured = ratio_setting.EnterprisePricedModelSourceGroup(modelID)
	}
	if !configured || group == "" {
		return false
	}
	return service.HasReadyMPSDomesticStageAbility(group, modelID)
}

func mpsMaxVideoBytesForContext(c *gin.Context, modelIDs ...string) int64 {
	if len(modelIDs) == 0 {
		return service.SeedanceReferenceVideoMaxBytes
	}
	for _, id := range modelIDs {
		if !isMPSSmartEraseModelDomesticStageReady(c, id) {
			return service.SeedanceReferenceVideoMaxBytes
		}
	}
	return service.MediaToolVideoMaxBytes
}

func MPSSubtitleEraseCapabilities(c *gin.Context) {
	enabled := isMPSSmartEraseModelReady(c, ratio_setting.MPSSubtitleErase)
	maxVideoBytes := mpsMaxVideoBytesForContext(c, ratio_setting.MPSSubtitleErase)
	subMarkup := resolveMPSMarkupForContext(c, ratio_setting.MPSSubtitleErase)
	rate720, _, _, _ := ratio_setting.MPSSubtitleEraseRate(1280, 720)
	rate1080, _, _, _ := ratio_setting.MPSSubtitleEraseRate(1920, 1080)
	rate2k, _, _, _ := ratio_setting.MPSSubtitleEraseRate(2560, 1440)
	rate4k, _, _, _ := ratio_setting.MPSSubtitleEraseRate(3840, 2160)
	// Top-level erase_methods and subtitle_models intentionally remain ["auto","custom"]
	// and ["standard","area"] for strict backward compatibility with shipped BeefTV clients;
	// full SmartErase modes, OCR/translation, watermark, privacy, and mega presets live in smart_erase.
	c.JSON(http.StatusOK, gin.H{
		"enabled":              enabled,
		"available":            enabled,
		"model":                ratio_setting.MPSSubtitleErase,
		"label":                "智能视频去字幕",
		"billing_mode":         service.MPSVideoBillingMode,
		"billing_summary":      "保留原视频音轨 · 按实际时长结算，失败或多扣自动退回",
		"currency":             "CNY",
		"max_video_seconds":    int(ratio_setting.MPSMaxEraseDurationSec),
		"max_video_bytes":      maxVideoBytes,
		"video_input_formats":  []string{"mp4", "mov"},
		"video_output_formats": []string{"mp4", "mov"},
		"erase_methods":        []string{"auto", "custom"},
		"subtitle_models":      []string{"standard", "area"},
		"rates_cny_per_minute": gin.H{
			"720p":  scaleMPSDisplayRate(rate720, subMarkup),
			"1080p": scaleMPSDisplayRate(rate1080, subMarkup),
			"2k":    scaleMPSDisplayRate(rate2k, subMarkup),
			"4k":    scaleMPSDisplayRate(rate4k, subMarkup),
		},
		"smart_erase": buildMPSSmartEraseMatrix(c),
	})
}

func MPSSmartEraseCapabilities(c *gin.Context) {
	matrix := buildMPSSmartEraseMatrix(c)
	readyModels, _ := matrix["available_models"].([]string)
	enabled := len(readyModels) > 0
	maxVideoBytes := mpsMaxVideoBytesForContext(c, readyModels...)
	defaultModel := ""
	for _, m := range readyModels {
		if m == ratio_setting.MPSSubtitleErase {
			defaultModel = m
			break
		}
	}
	if defaultModel == "" && len(readyModels) > 0 {
		defaultModel = readyModels[0]
	}
	c.JSON(http.StatusOK, gin.H{
		"enabled":              enabled,
		"available":            enabled,
		"default_model":        defaultModel,
		"label":                "智能视频擦除（去字幕 / 去水印 / 隐私保护）",
		"billing_mode":         service.MPSVideoBillingMode,
		"billing_summary":      "保留原视频音轨 · 按实际时长与功能档位结算，失败或多扣自动退回",
		"currency":             "CNY",
		"max_video_seconds":    int(ratio_setting.MPSMaxEraseDurationSec),
		"max_video_bytes":      maxVideoBytes,
		"video_input_formats":  []string{"mp4", "mov"},
		"video_output_formats": []string{"mp4", "mov"},
		"available_models":     matrix["available_models"],
		"erase_types":          matrix["erase_types"],
		"erase_methods":        matrix["erase_methods"],
		"subtitle_models":      matrix["subtitle_models"],
		"watermark_models":     matrix["watermark_models"],
		"privacy_models":       matrix["privacy_models"],
		"privacy_targets":      matrix["privacy_targets"],
		"subtitle_langs":       matrix["subtitle_langs"],
		"subtitle_formats":     matrix["subtitle_formats"],
		"translate_dst_langs":  matrix["translate_dst_langs"],
		"area_limits":          matrix["area_limits"],
		"rates_cny_per_minute": matrix["rates_cny_per_minute"],
	})
}

func EstimateMPSSubtitleErase(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	c.Request = c.Request.WithContext(ctx)
	c.Set("platform", string(constant.TaskPlatformMPSSubtitleErase))
	taskcommon.SetEstimateOnly(c)

	info, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "invalid_request", "message": "Invalid subtitle erase request."}})
		return
	}
	info.InitChannelMeta(c)
	adapter := &mps.TaskAdaptor{}
	adapter.Init(info)
	if taskErr := adapter.ValidateRequestAndSetAction(c, info); taskErr != nil {
		respondTaskError(c, taskErr)
		return
	}
	reserve := adapter.EstimateBilling(c, info)["billable_units"]
	billingMeta, _ := c.Get("video_second_billing")
	currency := "CNY"
	if info.WalletMarket == model.WalletMarketGlobal {
		currency = "USD"
	}
	var tier string
	var ratePerMin float64
	var billedSeconds int
	markup := ratio_setting.DefaultMPSMarkup
	if m, ok := billingMeta.(map[string]any); ok {
		tier, _ = m["resolution"].(string)
		if currency == "USD" {
			ratePerMin, _ = m["rate_usd_per_minute"].(float64)
		} else {
			ratePerMin, _ = m["rate_cny_per_minute"].(float64)
			if mv, ok := m["markup"].(float64); ok && mv >= 1.0 && mv <= 10.0 {
				markup = mv
			}
		}
		if sec, ok := m["source_seconds"].(float64); ok && sec > 0 {
			billedSeconds = int(math.Ceil(sec))
		}
	}
	displayRatePerMin := ratePerMin
	if currency != "USD" {
		displayRatePerMin = scaleMPSDisplayRate(ratePerMin, markup)
	}
	c.Header("Cache-Control", "private, no-store")
	if currency == "USD" {
		c.JSON(http.StatusOK, gin.H{
			"model":                info.OriginModelName,
			"currency":             "USD",
			"reservation":          reserve,
			"tier":                 tier,
			"resolution_tier":      tier,
			"billed_seconds":       billedSeconds,
			"rate_usd_per_minute":  displayRatePerMin,
			"rate_per_minute_usd":  displayRatePerMin,
			"billing_mode":         service.MPSVideoBillingMode,
			"billing_summary":      "Preserves original audio track · billed on actual duration with automatic refund on failure",
			"final_price":          "actual_output_seconds / 60 * effective_rate_usd_per_minute",
			"generation_submitted": false,
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"model":                info.OriginModelName,
		"currency":             "CNY",
		"reservation":          reserve,
		"tier":                 tier,
		"resolution_tier":      tier,
		"billed_seconds":       billedSeconds,
		"rate_cny_per_minute":  displayRatePerMin,
		"rate_per_minute_cny":  displayRatePerMin,
		"billing_mode":         service.MPSVideoBillingMode,
		"billing_summary":      "保留原视频音轨 · 按实际时长结算，失败或多扣自动退回",
		"final_price":          "actual_output_seconds / 60 * effective_rate_cny_per_minute",
		"generation_submitted": false,
	})
}

func ownedMPSSubtitleEraseTask(c *gin.Context) *model.Task {
	caller := service.MediaTaskCallerFromContext(c)
	task, exists, err := service.GetOwnedTaskForCaller(caller, c.Param("task_id"))
	if err != nil || !exists || task.Platform != constant.TaskPlatformMPSSubtitleErase || task.ResultHidden() || !model.TaskMatchesEnterpriseBoundary(task, service.ResolveSiteContext(c.Request.Host).Market) || caller.ModelLimited && !caller.AllowedModels[task.Properties.OriginModelName] {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "task_not_found", "message": "Subtitle erase task not found."}})
		return nil
	}
	c.Header("Cache-Control", "private, no-store")
	return task
}

func mpsSmartEraseReceiptForRoute(c *gin.Context, task *model.Task) map[string]any {
	var path string
	if c != nil && c.Request != nil && c.Request.URL != nil {
		path = c.Request.URL.Path
	}
	return service.MPSEraseReceiptForRoute(c.Request.Context(), task, path)
}

func GetMPSSubtitleEraseTask(c *gin.Context) {
	if task := ownedMPSSubtitleEraseTask(c); task != nil {
		c.JSON(http.StatusOK, mpsSmartEraseReceiptForRoute(c, task))
	}
}

func GetMPSSmartEraseTask(c *gin.Context) {
	GetMPSSubtitleEraseTask(c)
}

func RecoverMPSSubtitleEraseTask(c *gin.Context) {
	task := ownedMPSSubtitleEraseTask(c)
	if task == nil {
		return
	}
	if task.Status != model.TaskStatusSuccess && task.Status != model.TaskStatusFailure && task.GetUpstreamTaskID() != "" && task.Status != model.TaskStatusReconciling && task.Status != model.TaskStatusSubmitting {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
		err := service.UpdateVideoTasks(ctx, task.Platform, map[int][]string{task.ChannelId: {task.GetUpstreamTaskID()}}, map[string]*model.Task{task.GetUpstreamTaskID(): task})
		cancel()
		if err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "subtitle_erase_query_unavailable", "message": "The original task is retained. Query it again; do not submit a new operation."}, "task_id": task.TaskID})
			return
		}
		task = ownedMPSSubtitleEraseTask(c)
		if task == nil {
			return
		}
	}
	if task.Status == model.TaskStatusSuccess {
		if err := service.RecoverMPSDelivery(c.Request.Context(), task); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "subtitle_erase_delivery_unavailable", "message": "The original task is retained. Its saved result is not currently available; do not submit a new operation."}, "task_id": task.TaskID})
			return
		}
	}
	c.JSON(http.StatusOK, mpsSmartEraseReceiptForRoute(c, task))
}

func RecoverMPSSmartEraseTask(c *gin.Context) {
	RecoverMPSSubtitleEraseTask(c)
}

func CancelMPSSubtitleEraseTask(c *gin.Context) {
	task := ownedMPSSubtitleEraseTask(c)
	if task == nil {
		return
	}
	if task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure || task.Status == model.TaskStatusSubmitting || task.Status == model.TaskStatusReconciling || task.GetUpstreamTaskID() == "" {
		c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "subtitle_erase_not_cancellable", "message": "This task cannot currently be cancelled. Query its original status."}})
		return
	}
	ch, err := model.GetChannelById(task.ChannelId, true)
	if err != nil || ch.Type != constant.ChannelTypeTencent {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	key := task.PrivateData.Key
	if key == "" {
		if ch.ChannelInfo.IsMultiKey {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		key = ch.Key
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	if err := mps.CancelTask(ctx, ch.GetBaseURL(), key, task.GetUpstreamTaskID(), ch.GetSetting().Proxy); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"code": "subtitle_erase_cancel_unknown", "message": "Cancellation could not be confirmed. Keep querying the original task."}})
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"task_id": task.TaskID, "cancellation_requested": true, "refunded": false})
}

func MPSSubtitleEraseContent(c *gin.Context) {
	task := ownedMPSSubtitleEraseTask(c)
	if task == nil {
		return
	}
	writeMPSSubtitleEraseContent(c, task)
}

func MPSSubtitleEraseSubtitles(c *gin.Context) {
	task := ownedMPSSubtitleEraseTask(c)
	if task == nil {
		return
	}
	c.Header("Cache-Control", "private, no-store")
	if task.Status != model.TaskStatusSuccess {
		c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "subtitle_erase_not_ready", "message": "The subtitle erase result is not ready."}})
		return
	}
	subs, ok := service.GetMPSTaskSubtitles(c.Request.Context(), task)
	if !ok || subs == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "subtitles_not_found", "message": "No extracted subtitles are available for this task."}})
		return
	}
	kind := strings.ToLower(strings.TrimSpace(c.Query("kind")))
	ext := "srt"
	contentType := "text/plain; charset=utf-8"
	if subs.Format == "vtt" {
		ext = "vtt"
		contentType = "text/vtt; charset=utf-8"
	}
	switch kind {
	case "", "json":
		resp := gin.H{
			"task_id": task.TaskID,
			"format":  ext,
		}
		if subs.OriginText != "" {
			resp["origin_text"] = subs.OriginText
		}
		if subs.TranslatedText != "" {
			resp["translated_text"] = subs.TranslatedText
		}
		if subs.TargetLang != "" {
			resp["target_lang"] = subs.TargetLang
		}
		c.JSON(http.StatusOK, resp)
	case "origin":
		if subs.OriginText == "" {
			c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "subtitles_not_found", "message": "No origin subtitle file is available for this task."}})
			return
		}
		c.Header("Content-Disposition", fmt.Sprintf("inline; filename=%q", task.TaskID+".origin."+ext))
		c.Data(http.StatusOK, contentType, []byte(subs.OriginText))
	case "translated", "translate":
		if subs.TranslatedText == "" {
			c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "subtitles_not_found", "message": "No translated subtitle file is available for this task."}})
			return
		}
		c.Header("Content-Disposition", fmt.Sprintf("inline; filename=%q", task.TaskID+".translated."+ext))
		c.Data(http.StatusOK, contentType, []byte(subs.TranslatedText))
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "invalid_parameters", "message": "kind must be json, origin, or translated."}})
	}
}

func writeMPSSubtitleEraseContent(c *gin.Context, task *model.Task) {
	c.Header("Cache-Control", "private, no-store")
	if task.Status != model.TaskStatusSuccess {
		c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "subtitle_erase_not_ready", "message": "The subtitle erase result is not ready."}})
		return
	}
	if task.PrivateData.VideoDeliveryState == "" && task.PrivateData.MediaProtocol != constant.ManagedMediaProtocolV1 {
		if err := service.StreamMPSStagingContent(c.Request.Context(), c.Writer, c.Request, task); err != nil {
			if errors.Is(err, service.ErrMPSResultTooLargeRefundPending) {
				c.Header("Retry-After", "5")
				c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "refund_pending", "message": model.MPSDeliveryRefundPendingReason("result_too_large")}})
				return
			}
			if errors.Is(err, service.ErrMPSResultTooLarge) {
				c.JSON(http.StatusUnprocessableEntity, gin.H{"error": gin.H{"code": "result_too_large", "message": model.MPSDeliveryRefundReason("result_too_large")}})
				return
			}
			c.Header("Retry-After", "5")
			c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "subtitle_erase_delivery_pending", "message": "The original result is being saved. Query this task again."}})
		}
		return
	}
	targetURL, err := service.MPSVideoResultURL(c.Request.Context(), task)
	if err != nil {
		c.Header("Retry-After", "5")
		c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "subtitle_erase_delivery_pending", "message": "The original result is being saved. Query this task again."}})
		return
	}
	c.Redirect(http.StatusTemporaryRedirect, targetURL)
}
