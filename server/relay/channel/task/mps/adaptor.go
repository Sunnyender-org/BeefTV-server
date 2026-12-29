package mps

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/tencentmps"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

type TaskAdaptor struct {
	taskcommon.BaseBilling
	baseURL       string
	key           string
	plan          *mpsTaskPlan
	signedPayload []byte
	signedRegion  string
	stagedInput   bool
}

type mpsClientRequest struct {
	Model            string                     `json:"model"`
	Operation        string                     `json:"operation,omitempty"`
	EraseType        string                     `json:"erase_type,omitempty"`
	VideoURL         string                     `json:"video_url,omitempty"`
	UpscaleFactor    *float64                   `json:"upscale_factor,omitempty"`
	H264Output       *bool                      `json:"H264_output,omitempty"`
	EraseMethod      string                     `json:"erase_method,omitempty"`
	SubtitleModel    string                     `json:"subtitle_model,omitempty"`
	WatermarkModel   string                     `json:"watermark_model,omitempty"`
	PrivacyModel     string                     `json:"privacy_model,omitempty"`
	PrivacyTargets   []string                   `json:"privacy_targets,omitempty"`
	Region           *subtitleEraseRegion       `json:"region,omitempty"`
	AutoAreas        []*subtitleEraseRegion     `json:"auto_areas,omitempty"`
	CustomAreas      []*mpsClientCustomTimeArea `json:"custom_areas,omitempty"`
	OCRExtract       *bool                      `json:"ocr_extract,omitempty"`
	SubtitleLang     string                     `json:"subtitle_lang,omitempty"`
	SubtitleFormat   string                     `json:"subtitle_format,omitempty"`
	Translate        *bool                      `json:"translate,omitempty"`
	TranslateDstLang string                     `json:"translate_dst_lang,omitempty"`
	SubtitleEmbedID  *int64                     `json:"subtitle_embed_id,omitempty"`
	UseOriginalPos   *bool                      `json:"use_original_pos,omitempty"`
	UseOriginalSize  *bool                      `json:"use_original_size,omitempty"`
	Width            *int                       `json:"width,omitempty"`
	Height           *int                       `json:"height,omitempty"`
	DurationSeconds  *float64                   `json:"duration_seconds,omitempty"`
	FrameRate        *float64                   `json:"frame_rate,omitempty"`
}

type mpsTaskPlan struct {
	platform        constant.TaskPlatform
	action          string
	modelID         string
	videoURL        string
	outputExt       string
	upscaleFactor   float64
	definition      uint64
	tier            string
	outputShortEdge int
	smartErase      *mpsSmartErasePlan
	sourceMeta      service.UpscaleSourceMeta
	ratePerMinute   float64
	markup          float64
	reserveCNY      float64
	currency        string
	cosRegion       string
	cosBucket       string
	signedPayload   []byte
}

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	a.baseURL = tencentmps.ResolveEndpoint(info.ChannelBaseUrl)
	info.ChannelBaseUrl = a.baseURL
	a.key = info.ApiKey
}

func (a *TaskAdaptor) GetChannelName() string { return "Tencent Cloud MPS" }

func (a *TaskAdaptor) GetModelList() []string {
	ids := make([]string, 0, len(ratio_setting.MPSUpscaleModels())+len(ratio_setting.MPSSmartEraseModels()))
	for _, spec := range ratio_setting.MPSUpscaleModels() {
		ids = append(ids, spec.ID)
	}
	ids = append(ids, ratio_setting.MPSSmartEraseModels()...)
	return ids
}

func (a *TaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	platform := constant.TaskPlatform(c.GetString("platform"))
	if !constant.IsMPSTaskPlatform(platform) || info.ChannelType != constant.ChannelTypeTencent ||
		(info.WalletMarket != model.WalletMarketEnterprise && info.WalletMarket != model.WalletMarketGlobal) {
		return service.TaskErrorWrapperLocal(errors.New("Tencent MPS requires an enterprise or global Tencent channel"), "invalid_mps_channel", http.StatusBadRequest)
	}
	if info.UpstreamModelName != "" && info.UpstreamModelName != info.OriginModelName {
		return service.TaskErrorWrapperLocal(errors.New("MPS model mapping must preserve model identity"), "invalid_mps_model", http.StatusBadRequest)
	}
	if a.plan != nil && a.plan.modelID == info.OriginModelName && a.plan.platform == platform {
		info.Action = a.plan.action
		info.UpstreamModelName = info.OriginModelName
		return nil
	}

	cosRegion, cosBucket, _, _, err := tencentmps.ParseStorage(a.key)
	if err != nil {
		return service.TaskErrorWrapperLocal(errors.New("Tencent MPS staging storage is not configured"), "mps_storage_unavailable", http.StatusServiceUnavailable)
	}
	mpsSettings := info.ChannelSetting.MPSUpscale
	if info.WalletMarket == model.WalletMarketGlobal {
		if _, ok := ratio_setting.MPSGlobalUSDScaleForModel(info.OriginModelName); !ok {
			return service.TaskErrorWrapperLocal(errors.New("Tencent MPS USD price is not configured"), "mps_billing_unavailable", http.StatusServiceUnavailable)
		}
	} else if _, ok := mpsSettings.EffectiveMarkupForModel(info.OriginModelName); !ok {
		return service.TaskErrorWrapperLocal(errors.New("Tencent MPS pricing markup is invalid"), "mps_billing_unavailable", http.StatusServiceUnavailable)
	}

	estimateOnly := taskcommon.IsEstimateOnly(c)
	plan, code, status, buildErr := buildMPSTaskPlanForMarket(c, platform, info.OriginModelName, info.WalletMarket, cosRegion, cosBucket, mpsSettings, estimateOnly)
	if buildErr != nil {
		return service.TaskErrorWrapperLocal(buildErr, code, status)
	}
	a.plan = plan
	info.Action = plan.action
	info.UpstreamModelName = info.OriginModelName
	return nil
}

func effectiveMPSMarkupModelID(modelName string, se *mpsSmartErasePlan) string {
	if se == nil {
		return modelName
	}
	switch se.eraseType {
	case "subtitle":
		if se.subtitleModel == "mega" {
			return ratio_setting.MPSSubtitleEraseMega
		}
		return ratio_setting.MPSSubtitleErase
	case "watermark":
		return ratio_setting.MPSWatermarkErase
	case "privacy":
		return ratio_setting.MPSPrivacyProtect
	default:
		return modelName
	}
}

func buildMPSTaskPlan(c *gin.Context, platform constant.TaskPlatform, modelName, cosRegion, cosBucket string, mpsSettings *dto.MPSUpscaleSettings, estimateOnly bool) (*mpsTaskPlan, string, int, error) {
	return buildMPSTaskPlanForMarket(c, platform, modelName, model.WalletMarketEnterprise, cosRegion, cosBucket, mpsSettings, estimateOnly)
}

func buildMPSTaskPlanForMarket(c *gin.Context, platform constant.TaskPlatform, modelName, walletMarket, cosRegion, cosBucket string, mpsSettings *dto.MPSUpscaleSettings, estimateOnly bool) (*mpsTaskPlan, string, int, error) {
	var raw map[string]any
	if err := common.UnmarshalBodyReusable(c, &raw); err != nil {
		return nil, "invalid_request", http.StatusBadRequest, errors.New("invalid MPS media request")
	}
	allowed := map[string]bool{
		"model":             true,
		"clientOperationId": true,
		"video_url":         true,
	}
	if platform == constant.TaskPlatformMPSUpscale {
		allowed["upscale_factor"] = true
		allowed["H264_output"] = true
	} else {
		for _, k := range []string{
			"operation", "erase_type", "erase_method", "subtitle_model", "watermark_model",
			"privacy_model", "privacy_targets", "region", "auto_areas", "custom_areas",
			"ocr_extract", "subtitle_lang", "subtitle_format", "translate",
			"translate_dst_lang", "subtitle_embed_id", "use_original_pos", "use_original_size",
		} {
			allowed[k] = true
		}
	}
	if estimateOnly {
		for _, k := range []string{"width", "height", "duration_seconds", "frame_rate"} {
			allowed[k] = true
		}
	}
	for name := range raw {
		if !allowed[name] {
			return nil, "invalid_parameters", http.StatusBadRequest, fmt.Errorf("unsupported parameter: %s", name)
		}
	}

	data, err := common.Marshal(raw)
	if err != nil {
		return nil, "invalid_request", http.StatusBadRequest, errors.New("invalid MPS request payload")
	}
	var req mpsClientRequest
	if err := common.Unmarshal(data, &req); err != nil {
		return nil, "invalid_parameters", http.StatusBadRequest, errors.New("invalid MPS parameter type")
	}

	videoURL := strings.TrimSpace(req.VideoURL)
	hasEstimateMeta := estimateOnly && req.Width != nil && req.Height != nil && req.DurationSeconds != nil
	if videoURL == "" && !hasEstimateMeta {
		return nil, "invalid_parameters", http.StatusBadRequest, errors.New("video_url is required")
	}
	if videoURL != "" {
		u, parseErr := url.Parse(videoURL)
		if parseErr != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			return nil, "invalid_source_url", http.StatusBadRequest, errors.New("video_url must be a public HTTPS URL without credentials")
		}
	}

	isGlobal := walletMarket == model.WalletMarketGlobal
	currency := "CNY"
	var markup float64
	if isGlobal {
		currency = "USD"
		scale, ok := ratio_setting.MPSGlobalUSDScaleForModel(modelName)
		if !ok {
			return nil, "mps_billing_unavailable", http.StatusServiceUnavailable, errors.New("Tencent MPS USD price is not configured")
		}
		markup = scale
	} else {
		var ok bool
		markup, ok = mpsSettings.EffectiveMarkupForModel(modelName)
		if !ok {
			return nil, "mps_billing_unavailable", http.StatusServiceUnavailable, errors.New("Tencent MPS pricing markup is invalid")
		}
	}
	plan := &mpsTaskPlan{
		platform:  platform,
		modelID:   modelName,
		videoURL:  videoURL,
		markup:    markup,
		currency:  currency,
		cosRegion: cosRegion,
		cosBucket: cosBucket,
	}

	maxDuration := ratio_setting.MPSMaxUpscaleDurationSec
	if platform == constant.TaskPlatformMPSSubtitleErase {
		maxDuration = ratio_setting.MPSMaxEraseDurationSec
		if err := validateSubtitleEmbedID(req.SubtitleEmbedID); err != nil {
			return nil, "invalid_subtitle_erase_parameters", http.StatusBadRequest, err
		}
	}

	if hasEstimateMeta {
		fps := 30.0
		if req.FrameRate != nil {
			fps = *req.FrameRate
		}
		if *req.Width <= 0 || *req.Height <= 0 || *req.DurationSeconds <= 0 {
			return nil, "invalid_source_video", http.StatusBadRequest, errors.New("视频尺寸或时长无效，请重新导入有效视频后重试")
		}
		if *req.DurationSeconds > maxDuration {
			return nil, "invalid_source_video", http.StatusBadRequest, fmt.Errorf("视频时长为 %s 秒，超过当前模型上限（最长 %s），请裁剪视频或切换支持更长时长的模型", service.FormatExceededDurationSecZh(*req.DurationSeconds, maxDuration), service.FormatMediaDurationLimitZh(maxDuration))
		}
		plan.sourceMeta = service.UpscaleSourceMeta{
			Width:           *req.Width,
			Height:          *req.Height,
			DurationSeconds: *req.DurationSeconds,
			FrameRate:       fps,
		}
	} else {
		meta, probeErr := service.InspectMPSSourceVideo(c.Request.Context(), videoURL, maxDuration)
		if probeErr != nil {
			if service.IsUpscaleSourceUnavailable(probeErr) {
				return nil, "source_unavailable", http.StatusServiceUnavailable, probeErr
			}
			return nil, "invalid_source_video", http.StatusBadRequest, probeErr
		}
		plan.sourceMeta = meta
	}

	if platform == constant.TaskPlatformMPSUpscale {
		if _, ok := ratio_setting.MPSUpscaleForModel(modelName); !ok {
			return nil, "invalid_upscale_model", http.StatusBadRequest, errors.New("unsupported MPS upscale model")
		}
		factor := 2.0
		if req.UpscaleFactor != nil {
			factor = *req.UpscaleFactor
		}
		if math.IsNaN(factor) || math.IsInf(factor, 0) || factor < 1 || factor > 4 {
			return nil, "invalid_upscale_parameters", http.StatusBadRequest, errors.New("upscale_factor must be between 1 and 4")
		}
		if req.H264Output != nil && !*req.H264Output {
			return nil, "invalid_upscale_parameters", http.StatusBadRequest, errors.New("MPS video output must use H.264")
		}
		def, tier, outShort, defErr := ratio_setting.MPSUpscaleDefinition(modelName, plan.sourceMeta.Width, plan.sourceMeta.Height, factor)
		if defErr != nil {
			return nil, "invalid_upscale_parameters", http.StatusBadRequest, defErr
		}
		rate, rateErr := ratio_setting.MPSUpscaleRate(modelName, outShort, plan.sourceMeta.FrameRate)
		if rateErr != nil {
			return nil, "invalid_upscale_parameters", http.StatusBadRequest, rateErr
		}
		if exceedsMPSManagedVideoCeiling(outShort, plan.sourceMeta.FrameRate, plan.sourceMeta.DurationSeconds) {
			return nil, "invalid_upscale_parameters", http.StatusBadRequest, errors.New("预计增强后视频体积超过单任务 2 GiB 交付上限，请缩短时长或选择较低目标分辨率")
		}
		var charge float64
		var sellErr error
		if isGlobal {
			charge, sellErr = ratio_setting.MPSVideoSellUSD(rate, markup, plan.sourceMeta.DurationSeconds)
		} else {
			charge, sellErr = ratio_setting.MPSVideoSellCNY(rate, markup, plan.sourceMeta.DurationSeconds)
		}
		if sellErr != nil {
			return nil, "mps_billing_unavailable", http.StatusServiceUnavailable, sellErr
		}
		plan.action = "upscale_video"
		plan.outputExt = "mp4"
		plan.upscaleFactor = factor
		plan.definition = def
		plan.tier = tier
		plan.outputShortEdge = outShort
		plan.ratePerMinute = rate
		plan.reserveCNY = charge
		return plan, "", http.StatusOK, nil
	}

	if !ratio_setting.IsMPSSubtitleEraseModel(modelName) {
		return nil, "invalid_subtitle_erase_model", http.StatusBadRequest, errors.New("unsupported subtitle erase model")
	}
	se, seErr := populateMPSSmartErasePlan(&req, modelName, plan.sourceMeta.DurationSeconds)
	if seErr != nil {
		return nil, "invalid_subtitle_erase_parameters", http.StatusBadRequest, seErr
	}
	rate, tier, shortEdge, rateErr := ratio_setting.MPSSmartEraseRate(plan.sourceMeta.Width, plan.sourceMeta.Height, se.pricingSpec())
	if rateErr != nil {
		return nil, "invalid_subtitle_erase_parameters", http.StatusBadRequest, rateErr
	}
	if exceedsMPSManagedVideoCeiling(shortEdge, plan.sourceMeta.FrameRate, plan.sourceMeta.DurationSeconds) {
		return nil, "invalid_subtitle_erase_parameters", http.StatusBadRequest, errors.New("预计擦除后视频体积超过单任务 2 GiB 交付上限，请分段处理后重试")
	}
	markupModelID := effectiveMPSMarkupModelID(modelName, se)
	var effectiveMarkup float64
	var charge float64
	var sellErr error
	if isGlobal {
		scale, ok := ratio_setting.MPSGlobalUSDScaleForModel(markupModelID)
		if !ok {
			scale, ok = ratio_setting.MPSGlobalUSDScaleForModel(modelName)
		}
		if !ok {
			return nil, "mps_billing_unavailable", http.StatusServiceUnavailable, errors.New("Tencent MPS USD price is not configured")
		}
		effectiveMarkup = scale
		charge, sellErr = ratio_setting.MPSVideoSellUSD(rate, effectiveMarkup, plan.sourceMeta.DurationSeconds)
	} else {
		var ok bool
		effectiveMarkup, ok = mpsSettings.EffectiveMarkupForModel(markupModelID)
		if !ok {
			return nil, "mps_billing_unavailable", http.StatusServiceUnavailable, errors.New("Tencent MPS pricing markup is invalid")
		}
		charge, sellErr = ratio_setting.MPSVideoSellCNY(rate, effectiveMarkup, plan.sourceMeta.DurationSeconds)
	}
	plan.markup = effectiveMarkup
	if sellErr != nil {
		return nil, "mps_billing_unavailable", http.StatusServiceUnavailable, sellErr
	}
	plan.action = "subtitle_erase"
	plan.smartErase = se
	plan.outputExt = mpsSmartEraseContainerExt(plan.videoURL, plan.sourceMeta.Mime)
	plan.tier = tier
	plan.outputShortEdge = shortEdge
	plan.ratePerMinute = rate
	plan.reserveCNY = charge
	return plan, "", http.StatusOK, nil
}

func (a *TaskAdaptor) EstimateBilling(c *gin.Context, _ *relaycommon.RelayInfo) map[string]float64 {
	if a.plan == nil {
		return nil
	}
	outputExt := a.plan.outputExt
	if outputExt == "" {
		if a.plan.platform == constant.TaskPlatformMPSUpscale {
			outputExt = "mp4"
		} else {
			outputExt = mpsSmartEraseContainerExt(a.plan.videoURL, a.plan.sourceMeta.Mime)
		}
	}
	currency := a.plan.currency
	if currency == "" {
		currency = "CNY"
	}
	meta := map[string]any{
		"billing_mode":   service.MPSVideoBillingMode,
		"media_type":     "video",
		"resolution":     a.plan.tier,
		"markup":         a.plan.markup,
		"source_seconds": a.plan.sourceMeta.DurationSeconds,
		"output_seconds": math.Max(1.0, a.plan.sourceMeta.DurationSeconds),
		"currency":       currency,
		"source_ext":     mpsSmartEraseContainerExt(a.plan.videoURL, a.plan.sourceMeta.Mime),
		"output_ext":     outputExt,
	}
	if currency == "USD" {
		meta["rate_usd_per_minute"] = math.Round(a.plan.ratePerMinute*a.plan.markup*1e6) / 1e6
		meta["output_price_usd"] = a.plan.reserveCNY
	} else {
		meta["rate_cny_per_minute"] = a.plan.ratePerMinute
		meta["output_price_cny"] = a.plan.reserveCNY
	}
	c.Set("video_second_billing", meta)
	return map[string]float64{"billable_units": a.plan.reserveCNY}
}

func (a *TaskAdaptor) BuildRequestURL(_ *relaycommon.RelayInfo) (string, error) {
	return a.baseURL, nil
}

type mpsProcessMediaRequest struct {
	InputInfo        mpsInputInfo             `json:"InputInfo"`
	OutputStorage    mpsOutputStorage         `json:"OutputStorage"`
	OutputDir        string                   `json:"OutputDir,omitempty"`
	MediaProcessTask *mpsMediaProcessTaskBody `json:"MediaProcessTask,omitempty"`
	SmartEraseTask   *mpsSmartEraseTaskBody   `json:"SmartEraseTask,omitempty"`
	SessionId        string                   `json:"SessionId,omitempty"`
}

type mpsInputInfo struct {
	Type         string           `json:"Type"`
	UrlInputInfo *mpsURLInputInfo `json:"UrlInputInfo,omitempty"`
	CosInputInfo *mpsCosInputInfo `json:"CosInputInfo,omitempty"`
}

type mpsURLInputInfo struct {
	Url string `json:"Url"`
}

type mpsCosInputInfo struct {
	Bucket string `json:"Bucket,omitempty"`
	Region string `json:"Region,omitempty"`
	Object string `json:"Object,omitempty"`
}

type mpsOutputStorage struct {
	Type             string              `json:"Type"`
	CosOutputStorage mpsCosOutputStorage `json:"CosOutputStorage"`
}

type mpsCosOutputStorage struct {
	Bucket string `json:"Bucket"`
	Region string `json:"Region"`
}

type mpsMediaProcessTaskBody struct {
	TranscodeTaskSet []mpsTranscodeTaskInput `json:"TranscodeTaskSet"`
}

type mpsTranscodeTaskInput struct {
	Definition       uint64 `json:"Definition"`
	OutputObjectPath string `json:"OutputObjectPath"`
}

func mpsSessionID(publicTaskID string) string {
	trimmed := strings.TrimSpace(publicTaskID)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) <= 50 {
		return trimmed
	}
	sum := sha256.Sum256([]byte(trimmed))
	return "mps_" + hex.EncodeToString(sum[:20])
}

func (a *TaskAdaptor) BuildRequestBody(_ *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	if a.plan == nil {
		return nil, errors.New("MPS task plan was not initialized")
	}
	if strings.TrimSpace(info.PublicTaskID) == "" {
		return nil, errors.New("MPS submission requires a public task ID")
	}
	hexID := tencentmps.StagingObjectHex(info.PublicTaskID)
	req := mpsProcessMediaRequest{
		InputInfo: mpsInputInfo{
			Type:         "URL",
			UrlInputInfo: &mpsURLInputInfo{Url: a.plan.videoURL},
		},
		OutputStorage: mpsOutputStorage{
			Type: "COS",
			CosOutputStorage: mpsCosOutputStorage{
				Bucket: a.plan.cosBucket,
				Region: a.plan.cosRegion,
			},
		},
		SessionId: mpsSessionID(info.PublicTaskID),
	}

	if a.plan.platform == constant.TaskPlatformMPSUpscale {
		// System presets 327001–327036 all output MP4 containers; BuildRequestBody keeps
		// UrlInputInfo in the frozen payload and DoRequest stages restore presets (327021–327024)
		// to CosInputInfo with an explicit .mp4/.mov suffix before signing and sending.
		// Using an explicit .mp4 OutputObjectPath avoids MPS .{format} expansion failures.
		req.MediaProcessTask = &mpsMediaProcessTaskBody{
			TranscodeTaskSet: []mpsTranscodeTaskInput{
				{
					Definition:       a.plan.definition,
					OutputObjectPath: "/" + tencentmps.StagingPrefix + hexID + ".mp4",
				},
			},
		}
	} else {
		req.OutputDir = "/" + tencentmps.StagingPrefix
		req.SmartEraseTask = buildSmartEraseTaskBody(a.plan.smartErase, "/"+tencentmps.StagingPrefix+hexID+".{format}")
	}

	payload, err := common.Marshal(req)
	if err != nil {
		return nil, err
	}
	a.plan.signedPayload = payload
	a.signedPayload = payload
	a.signedRegion = a.plan.cosRegion
	return bytes.NewReader(payload), nil
}

func (a *TaskAdaptor) BuildRequestHeader(_ *gin.Context, req *http.Request, _ *relaycommon.RelayInfo) error {
	if len(a.signedPayload) > 0 && a.signedRegion != "" {
		return tencentmps.SignRequest(req, a.key, "ProcessMedia", a.signedRegion, a.signedPayload, time.Now().Unix())
	}
	if a.plan == nil || len(a.plan.signedPayload) == 0 {
		if req.Body != nil {
			raw, err := io.ReadAll(io.LimitReader(req.Body, (1<<20)+1))
			if err != nil || len(raw) > 1<<20 {
				return errors.New("invalid MPS request payload")
			}
			req.Body = io.NopCloser(bytes.NewReader(raw))
			req.ContentLength = int64(len(raw))
			cosRegion, _, _, _, storageErr := tencentmps.ParseStorage(a.key)
			if storageErr != nil {
				return storageErr
			}
			return tencentmps.SignRequest(req, a.key, "ProcessMedia", cosRegion, raw, time.Now().Unix())
		}
		return errors.New("MPS payload was not built")
	}
	return tencentmps.SignRequest(req, a.key, "ProcessMedia", a.plan.cosRegion, a.plan.signedPayload, time.Now().Unix())
}

func mpsTranscodeRequiresInputStaging(task *mpsMediaProcessTaskBody) bool {
	if task == nil {
		return false
	}
	for _, item := range task.TranscodeTaskSet {
		if ratio_setting.IsMPSRestoreDefinition(item.Definition) {
			return true
		}
	}
	return false
}

var mpsStageSourceVideo = service.StageMPSSourceVideo

func (a *TaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, body io.Reader) (*http.Response, error) {
	if body == nil {
		return nil, service.WrapVideoSubmitPreSendError(c, errors.New("MPS request body is missing"))
	}
	raw, err := io.ReadAll(io.LimitReader(body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return nil, service.WrapVideoSubmitPreSendError(c, errors.New("invalid MPS request payload"))
	}
	var wire mpsProcessMediaRequest
	if err := common.Unmarshal(raw, &wire); err != nil {
		return nil, service.WrapVideoSubmitPreSendError(c, errors.New("invalid MPS request payload"))
	}
	cosRegion, cosBucket, _, _, storageErr := tencentmps.ParseStorage(a.key)
	if storageErr != nil {
		return nil, service.WrapVideoSubmitPreSendError(c, storageErr)
	}
	var publicTaskID, proxy string
	if info != nil {
		publicTaskID = strings.TrimSpace(info.PublicTaskID)
		if info.ChannelMeta != nil {
			proxy = info.ChannelSetting.Proxy
		}
	}
	if publicTaskID == "" {
		return nil, service.WrapVideoSubmitPreSendError(c, errors.New("MPS submission requires a public task ID"))
	}

	hexID := tencentmps.StagingObjectHex(publicTaskID)
	wire.OutputStorage = mpsOutputStorage{
		Type: "COS",
		CosOutputStorage: mpsCosOutputStorage{
			Bucket: cosBucket,
			Region: cosRegion,
		},
	}
	wire.SessionId = mpsSessionID(publicTaskID)

	if wire.SmartEraseTask != nil || mpsTranscodeRequiresInputStaging(wire.MediaProcessTask) {
		stageURL := ""
		if wire.InputInfo.UrlInputInfo != nil {
			stageURL = strings.TrimSpace(wire.InputInfo.UrlInputInfo.Url)
		}
		if stageURL == "" && a.plan != nil {
			stageURL = strings.TrimSpace(a.plan.videoURL)
		}
		if stageURL == "" {
			return nil, service.WrapVideoSubmitPreSendError(c, errors.New("MPS task requires a source video URL"))
		}
		ext := resolveMPSStagedInputExt(c, a.plan, stageURL)
		if err := mpsStageSourceVideo(c.Request.Context(), a.key, proxy, publicTaskID, stageURL, ext); err != nil {
			return nil, service.WrapVideoSubmitPreSendError(c, errors.New(service.FormatMPSStageError(relaycommon.ReferenceAssetUsesChinese(c, info), err)))
		}
		a.stagedInput = true
		inKey := tencentmps.StagingInputObjectKey(publicTaskID, ext)
		wire.InputInfo = mpsInputInfo{
			Type: "COS",
			CosInputInfo: &mpsCosInputInfo{
				Bucket: cosBucket,
				Region: cosRegion,
				Object: "/" + inKey,
			},
		}
	}
	if wire.SmartEraseTask != nil {
		wire.OutputDir = "/" + tencentmps.StagingPrefix
		wire.SmartEraseTask.OutputObjectPath = "/" + tencentmps.StagingPrefix + hexID + ".{format}"
	} else if wire.MediaProcessTask != nil {
		for i := range wire.MediaProcessTask.TranscodeTaskSet {
			wire.MediaProcessTask.TranscodeTaskSet[i].OutputObjectPath = "/" + tencentmps.StagingPrefix + hexID + ".mp4"
		}
	}

	finalPayload, err := common.Marshal(wire)
	if err != nil {
		if a.stagedInput {
			service.CleanupMPSStagedInput(context.Background(), a.key, proxy, publicTaskID)
		}
		return nil, service.WrapVideoSubmitPreSendError(c, err)
	}
	a.signedPayload = finalPayload
	a.signedRegion = cosRegion
	resp, reqErr := channel.DoTaskApiRequest(a, c, info, bytes.NewReader(finalPayload))
	if reqErr != nil {
		var preSend *service.VideoSubmitPreSendError
		if a.stagedInput && errors.As(reqErr, &preSend) {
			service.CleanupMPSStagedInput(context.Background(), a.key, proxy, publicTaskID)
		}
		return nil, reqErr
	}
	if a.stagedInput && resp != nil && isDefinitiveMPSHTTPRejection(resp.StatusCode) {
		service.CleanupMPSStagedInput(context.Background(), a.key, proxy, publicTaskID)
	}
	return resp, nil
}

func exceedsMPSManagedVideoCeiling(outShort int, frameRate, durationSeconds float64) bool {
	return estimateMPSUpscaleOutputBytes(outShort, frameRate, durationSeconds) > service.MaxManagedVideoBytes
}

func estimateMPSUpscaleOutputBytes(outShort int, frameRate, durationSeconds float64) int64 {
	var bytesPerSec float64
	switch {
	case outShort <= 720:
		bytesPerSec = 400_000
	case outShort <= 1080:
		bytesPerSec = 650_000
	case outShort <= 1440:
		bytesPerSec = 1_150_000
	default:
		bytesPerSec = 1_850_000
	}
	if frameRate > 30.001 {
		bytesPerSec *= 1.45
	}
	return int64(math.Ceil(bytesPerSec * math.Max(1.0, durationSeconds)))
}

func isDefinitiveMPSHTTPRejection(status int) bool {
	switch status {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusForbidden,
		http.StatusNotFound, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity, http.StatusTooManyRequests:
		return true
	default:
		return false
	}
}

func isDefinitiveMPSSubmitRejection(apiCode string) bool {
	trimmed := strings.TrimSpace(apiCode)
	if trimmed == "" || strings.Contains(strings.ToLower(trimmed), "session") {
		return false
	}
	if strings.Contains(trimmed, ".InvalidParameter") || strings.Contains(trimmed, ".MissingParameter") {
		return true
	}
	for _, prefix := range []string{
		"InvalidParameter",
		"MissingParameter",
		"UnsupportedOperation",
		"UnknownParameter",
		"AuthFailure",
		"UnauthorizedOperation",
		"OperationDenied",
		"ResourceNotFound",
		"ResourceUnavailable",
		"ResourceInsufficient",
		"LimitExceeded",
		"RequestLimitExceeded",
		"FailedOperation.CosBucket",
		"FailedOperation.Invalid",
		"FailedOperation.ErrorGetCos",
	} {
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	return false
}

type mpsProcessMediaEnvelope struct {
	Response struct {
		TaskId    string       `json:"TaskId"`
		RequestId string       `json:"RequestId"`
		Error     *mpsAPIError `json:"Error,omitempty"`
	} `json:"Response"`
}

type mpsAPIError struct {
	Code    string `json:"Code"`
	Message string `json:"Message"`
}

func validMPSTaskID(id string) bool {
	if len(id) < 4 || len(id) > 160 {
		return false
	}
	for i := 0; i < len(id); i++ {
		ch := id[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' {
			continue
		}
		return false
	}
	return true
}

func (a *TaskAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (string, []byte, *dto.TaskError) {
	data, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if closeErr := resp.Body.Close(); err == nil {
		err = closeErr
	}
	if err != nil || len(data) > 1<<20 || resp.StatusCode != http.StatusOK {
		return "", nil, service.TaskErrorWrapperLocal(errors.New("MPS acceptance could not be confirmed; retain the original task"), "mps_submission_unknown", http.StatusBadGateway)
	}
	var env mpsProcessMediaEnvelope
	if common.Unmarshal(data, &env) != nil {
		return "", nil, service.TaskErrorWrapperLocal(errors.New("MPS acceptance response could not be parsed; retain the original task"), "mps_submission_unknown", http.StatusBadGateway)
	}
	if env.Response.Error != nil {
		diag := env.Response.Error.Code + ": " + sanitizeMPSReason(env.Response.Error.Message)
		if reqID := strings.TrimSpace(env.Response.RequestId); reqID != "" {
			diag += " (RequestId: " + reqID + ")"
		}
		c.Set(service.VideoProviderDiagnosticKey, diag)
		if isDefinitiveMPSSubmitRejection(env.Response.Error.Code) {
			c.Set("video_submission_rejected", true)
			if (a.stagedInput || (a.plan != nil && (a.plan.platform == constant.TaskPlatformMPSSubtitleErase || ratio_setting.IsMPSRestoreDefinition(a.plan.definition)))) && info != nil {
				var proxy string
				if info.ChannelMeta != nil {
					proxy = info.ChannelSetting.Proxy
				}
				service.CleanupMPSStagedInput(context.Background(), a.key, proxy, info.PublicTaskID)
			}
		}
		code, status, msg := classifyMPSSubmitError(env.Response.Error.Code, env.Response.Error.Message)
		return "", nil, service.TaskErrorWrapperLocal(errors.New(msg), code, status)
	}
	if !validMPSTaskID(env.Response.TaskId) {
		return "", nil, service.TaskErrorWrapperLocal(errors.New("MPS acceptance returned an invalid TaskId"), "mps_submission_unknown", http.StatusBadGateway)
	}

	snap := mpsPollSnapshot{
		ID:        env.Response.TaskId,
		RequestID: strings.TrimSpace(env.Response.RequestId),
		Status:    "WAITING",
	}
	if a.plan != nil && a.plan.smartErase != nil {
		snap.SubtitleFormat = a.plan.smartErase.subtitleFormat
		snap.TranslateDstLang = a.plan.smartErase.translateDstLang
	}
	stored, _ := common.Marshal(snap)
	taskRow := &model.Task{
		TaskID:     info.PublicTaskID,
		Platform:   constant.TaskPlatform(c.GetString("platform")),
		Status:     model.TaskStatusSubmitted,
		Properties: model.Properties{OriginModelName: info.OriginModelName},
		SubmitTime: time.Now().Unix(),
	}
	if taskRow.Platform == constant.TaskPlatformMPSUpscale {
		c.JSON(http.StatusAccepted, service.MediaUpscaleReceipt(c.Request.Context(), taskRow))
	} else {
		var path string
		if c.Request != nil && c.Request.URL != nil {
			path = c.Request.URL.Path
		}
		c.JSON(http.StatusAccepted, service.MPSEraseReceiptForRoute(c.Request.Context(), taskRow, path))
	}
	return env.Response.TaskId, stored, nil
}

func classifyMPSSubmitError(apiCode, rawMsg string) (code string, status int, publicMsg string) {
	trimmed := strings.TrimSpace(apiCode)
	switch {
	case strings.HasPrefix(trimmed, "InvalidParameter"),
		strings.HasPrefix(trimmed, "MissingParameter"),
		strings.Contains(trimmed, ".InvalidParameter"),
		strings.Contains(trimmed, ".MissingParameter"),
		strings.HasPrefix(trimmed, "UnsupportedOperation"),
		strings.HasPrefix(trimmed, "UnknownParameter"):
		return "invalid_mps_parameters", http.StatusBadRequest, translateMPSErrorMessage(trimmed, rawMsg)
	case strings.HasPrefix(trimmed, "RequestLimitExceeded"), strings.HasPrefix(trimmed, "LimitExceeded"):
		return "mps_rate_limited", http.StatusTooManyRequests, "当前媒体处理并发繁忙，请稍后重试"
	case strings.HasPrefix(trimmed, "AuthFailure"),
		strings.HasPrefix(trimmed, "UnauthorizedOperation"),
		strings.HasPrefix(trimmed, "OperationDenied"),
		strings.HasPrefix(trimmed, "ResourceInsufficient"),
		strings.HasPrefix(trimmed, "ResourceUnavailable"),
		strings.HasPrefix(trimmed, "FailedOperation.CosBucket"),
		strings.HasPrefix(trimmed, "FailedOperation.ErrorGetCos"):
		return "mps_upstream_unavailable", http.StatusServiceUnavailable, "媒体处理服务暂时不可用，请稍后重试"
	default:
		msg := translateMPSErrorMessage(trimmed, rawMsg)
		if msg == "" {
			msg = "媒体处理提交失败，请稍后重试"
		}
		return "mps_upstream_error", http.StatusBadGateway, msg
	}
}

func (a *TaskAdaptor) ConvertToOpenAIVideo(task *model.Task) ([]byte, error) {
	if task != nil && task.Platform == constant.TaskPlatformMPSUpscale {
		return common.Marshal(service.MediaUpscaleReceipt(context.Background(), task))
	}
	return common.Marshal(service.MPSSubtitleEraseReceipt(context.Background(), task))
}
