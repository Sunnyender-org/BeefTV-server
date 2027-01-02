package vod

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/doubao"
	"github.com/QuantumNous/new-api/relay/channel/task/fal"
	"github.com/QuantumNous/new-api/relay/channel/tencent"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

type vegaPlan struct {
	modelName, version, upstream, resolution string
	body                                     map[string]any
	files                                    []map[string]string
	parameters                               map[string]any
	additional                               map[string]any
	seconds, cost                            float64
}

func publicPricingInfo(info *rc.RelayInfo) *rc.RelayInfo {
	copy := *info
	meta := *info.ChannelMeta
	meta.UpstreamModelName, meta.IsModelMapped = info.OriginModelName, false
	copy.ChannelMeta = &meta
	return &copy
}

func (a *TaskAdaptor) validateVega(c *gin.Context, info *rc.RelayInfo, req rc.TaskSubmitReq) *dto.TaskError {
	fail := func(err error) *dto.TaskError {
		return service.TaskErrorWrapperLocal(err, "invalid_video_parameters", http.StatusBadRequest)
	}
	if info.WalletMarket != model.WalletMarketEnterprise && info.WalletMarket != model.WalletMarketGlobal {
		return fail(fmt.Errorf("video route is available only in the enterprise or global market"))
	}
	mappedUpstream := rc.ResolveWandVideoUpstream(c, info)
	version := rc.WandVideoVersion(info.OriginModelName, mappedUpstream)
	modelName, _, ok := rc.ParseVODVegaUpstream(mappedUpstream)
	// Admission also runs before model mapping. The final body below requires
	// the exact explicit mapping; no public request can pick a supplier version.
	if version == "" || !ok {
		return fail(fmt.Errorf("video model has no compatible supplier route"))
	}
	p := &vegaPlan{
		modelName:  modelName,
		version:    version,
		upstream:   mappedUpstream,
		body:       map[string]any{},
		parameters: map[string]any{},
		additional: map[string]any{},
	}
	var err error
	switch p.version {
	case "1.0-lite":
		p.parameters["ReturnVegaUsage"] = true
		err = p.buildH3(c, info)
	default:
		err = p.buildPro(c, info, req, mappedUpstream)
	}
	if err != nil {
		return fail(err)
	}
	a.vega, a.upstream = p, p.upstream
	if info.ChannelMeta != nil && (info.IsModelMapped || (info.UpstreamModelName != "" && info.UpstreamModelName != info.OriginModelName)) {
		info.UpstreamModelName = p.upstream
	}
	draftID, _ := p.additional["draft_task_id"].(string)
	omniType, _ := p.additional["omni_reference_task_type"].(string)
	info.Action = vegaTaskAction(p.files, draftID, omniType)
	return nil
}

func vegaTaskAction(files []map[string]string, draftTaskID, omniReferenceTaskType string) string {
	isDraft := strings.TrimSpace(draftTaskID) != ""
	if !isDraft && strings.TrimSpace(omniReferenceTaskType) != "" {
		return constant.TaskActionReferenceGenerate
	}
	items := make([]model.VideoActionMedia, 0, len(files))
	for _, file := range files {
		items = append(items, model.VideoActionMedia{Kind: file["Category"], Role: file["Usage"]})
	}
	return model.ClassifyVideoTaskAction(items, isDraft)
}

func (p *vegaPlan) addFile(category, usage, source string) error {
	if strings.HasPrefix(source, "data:"+strings.ToLower(category)+"/") {
		p.files = append(p.files, map[string]string{"Type": "Url", "Category": category, "Usage": usage, "Url": source})
		return nil
	}
	u, err := url.Parse(source)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("this video route requires HTTP reference URLs")
	}
	p.files = append(p.files, map[string]string{"Type": "Url", "Category": category, "Usage": usage, "Url": source})
	return nil
}

func (p *vegaPlan) buildPro(c *gin.Context, info *rc.RelayInfo, req rc.TaskSubmitReq, mappedUpstream string) error {
	var raw map[string]any
	if err := rc.UnmarshalVideoRequest(c, &raw); err != nil {
		return err
	}
	operationSpec, _ := rc.RequestVideoCapability(c, publicPricingInfo(info))
	if err := rc.NormalizeSeedanceOperation(operationSpec, raw); err != nil {
		return err
	}
	eff, err := rc.ParseSeedanceEffective(raw)
	if err != nil {
		return err
	}
	if err = rc.ValidateWandProOptions(p.version, eff); err != nil {
		return err
	}
	if err = rc.ValidateSeedanceFrameReferenceMix(eff); err != nil {
		return err
	}
	if err = rc.ValidateWandProTaskInvariants(p.version, eff); err != nil {
		return err
	}
	body, err := doubao.NormalizeSeedanceRequest(c, publicPricingInfo(info), &req)
	if err != nil {
		return err
	}
	p.resolution = strings.ToLower(body.Resolution)
	imageCount, videoCount, audioCount, _, _ := eff.MediaCounts()
	selModel, selVersion, selUpstream, ok := rc.SelectVODSeedanceRoute(info.OriginModelName, mappedUpstream, p.resolution, videoCount > 0)
	if !ok {
		return fmt.Errorf("video model has no compatible supplier route")
	}
	p.modelName, p.version, p.upstream = selModel, selVersion, selUpstream
	if p.modelName == "wand-vega-video" {
		p.parameters["ReturnVegaUsage"] = true
	}
	out := map[string]any{"StorageMode": "Temporary", "Resolution": strings.ToUpper(p.resolution)}
	if body.DraftTaskID != "" {
		// Supplier 1.5-pro draft_task_id rejects resent generation fields such as
		// Prompt, Duration and AspectRatio even when identical to the draft.
		if body.Watermark != nil {
			out["LogoAdd"] = enabled(bool(*body.Watermark))
		}
		if body.Seed != nil {
			p.body["Seed"] = int(*body.Seed)
		}
		if body.ReturnLastFrame != nil {
			p.additional["return_last_frame"] = bool(*body.ReturnLastFrame)
		}
		if body.OutputFormat != "" {
			p.additional["output_format"] = body.OutputFormat
		}
		p.additional["draft_task_id"] = body.DraftTaskID
		c.Set("wand_video_billing", &rc.WandVideoBilling{Version: p.version})
		p.body["OutputConfig"] = out
		return nil
	}
	if body.Duration != nil {
		out["Duration"] = int(*body.Duration)
	}
	if body.GenerateAudio != nil {
		out["AudioGeneration"] = enabled(bool(*body.GenerateAudio))
	}
	if body.Watermark != nil {
		out["LogoAdd"] = enabled(bool(*body.Watermark))
	}
	if body.Seed != nil {
		p.body["Seed"] = int(*body.Seed)
	}
	if body.ReturnLastFrame != nil {
		p.additional["return_last_frame"] = bool(*body.ReturnLastFrame)
	}
	if body.Draft != nil {
		p.additional["draft"] = bool(*body.Draft)
	}
	if body.OmniReferenceTaskType != "" {
		p.additional["omni_reference_task_type"] = body.OmniReferenceTaskType
	}
	if body.OutputFormat != "" {
		p.additional["output_format"] = strings.ToLower(strings.TrimSpace(body.OutputFormat))
	}
	var texts []string
	for _, item := range body.Content {
		category, usage, source := "Image", "Reference", ""
		switch item.Type {
		case "text":
			texts = append(texts, item.Text)
			continue
		case "image_url":
			if item.ImageURL != nil {
				source = item.ImageURL.URL
			}
			switch item.Role {
			case "first_frame":
				usage = "FirstFrame"
			case "last_frame":
				usage = "LastFrame"
			case "":
				if imageCount == 1 && videoCount == 0 && audioCount == 0 {
					usage = "FirstFrame"
				}
			case "reference_image":
			default:
				return fmt.Errorf("unsupported image reference role")
			}
		case "video_url":
			category = "Video"
			if item.VideoURL != nil {
				source = item.VideoURL.URL
			}
		case "audio_url":
			category = "Audio"
			if item.AudioURL != nil {
				source = item.AudioURL.URL
			}
		default:
			return fmt.Errorf("unsupported reference type")
		}
		if err := p.addFile(category, usage, source); err != nil {
			return err
		}
	}
	// Pure keyframe tasks omit adaptive so WAND-Vega follows the source frame;
	// text, omni-reference, edit and extend preserve adaptive on the wire.
	if body.Ratio != "" && !(body.Ratio == "adaptive" && body.OmniReferenceTaskType == "" && hasOnlyKeyframeFiles(p.files)) {
		out["AspectRatio"] = body.Ratio
	}
	var billing *rc.WandVideoBilling
	if body.OmniReferenceTaskType == "edit" {
		billing, err = service.WandEditVideoReferenceBilling(c, p.version, p.files)
		if err != nil {
			return err
		}
		if err := service.ValidateWandEditVideoDurationForVersion(c, p.version, p.files); err != nil {
			return err
		}
	} else {
		billing, err = service.WandVideoReferenceBilling(c, p.version, p.files)
		if err != nil {
			return err
		}
	}
	c.Set("wand_video_billing", billing)
	if rc.IsWandVega15LiteVersion(p.version) {
		var spec ratio_setting.VideoModelSpec
		var specOK bool
		if info.WalletMarket == model.WalletMarketGlobal {
			spec, specOK = ratio_setting.ResolveGlobalUSDVideoModel(info.OriginModelName)
		} else {
			spec, specOK = ratio_setting.ResolveEnterpriseVideoModel(info.OriginModelName)
		}
		if !specOK || !ratio_setting.IsVODVegaLitePayload(spec.Payload) {
			return fmt.Errorf("HappyWan Lite model %s is not configured in the video pricebook", info.OriginModelName)
		}
		limits, _ := rc.WandSeedanceLimitsForVersion(p.version)
		if body.Watermark != nil && *body.Watermark {
			return fmt.Errorf("HappyWan Lite does not support watermark")
		}
		if body.Ratio != "" && len(spec.Ratios) > 0 && !common.StringsContains(spec.Ratios, body.Ratio) {
			return fmt.Errorf("HappyWan Lite does not support ratio %q", body.Ratio)
		}
		if body.OmniReferenceTaskType != "" && len(spec.TaskTypes) > 0 && !common.StringsContains(spec.TaskTypes, body.OmniReferenceTaskType) {
			return fmt.Errorf("HappyWan Lite does not support task type %q", body.OmniReferenceTaskType)
		}
		if body.OutputFormat != "" && len(spec.OutputFormats) > 0 && !common.StringsContains(spec.OutputFormats, strings.ToLower(strings.TrimSpace(body.OutputFormat))) {
			return fmt.Errorf("HappyWan Lite does not support output_format %q", body.OutputFormat)
		}
		rate, priced := spec.Pricing.Rates[p.resolution]
		if !priced || rate.Output <= 0 {
			return fmt.Errorf("HappyWan Lite resolution %s is missing output price", p.resolution)
		}
		if billing != nil && billing.InputVideoCount > 0 && rate.Input <= 0 {
			return fmt.Errorf("HappyWan Lite resolution %s is missing reference video input price", p.resolution)
		}
		inSec := 0.0
		if billing != nil && billing.InputVideoSeconds > 0 {
			inSec = math.Ceil(billing.InputVideoSeconds - 1e-6)
		}
		defaultDur := limits.DefaultDuration
		if defaultDur <= 0 {
			defaultDur = 5
		}
		// Ensure advertised defaults are sent explicitly on the wire so VOD never
		// picks a silent or unexpected-duration fallback.
		if body.Duration == nil {
			out["Duration"] = defaultDur
		}
		if body.GenerateAudio == nil {
			out["AudioGeneration"] = enabled(true)
		}
		isAutoDuration := false
		outSec := float64(defaultDur)
		if body.Duration != nil {
			if int(*body.Duration) == -1 {
				isAutoDuration = true
				if body.OmniReferenceTaskType == "edit" && inSec > 0 {
					outSec = inSec
				} else {
					outSec = math.Max(float64(limits.MinSeconds), float64(limits.MaxSeconds)-inSec)
				}
			} else {
				outSec = float64(int(*body.Duration))
			}
		}
		if inSec > 0 && outSec+inSec > float64(limits.MaxSeconds)+1e-6 {
			return fmt.Errorf("HappyWan Lite combined input and output duration must not exceed %ds (got %.0fs + %.0fs)", limits.MaxSeconds, inSec, outSec)
		}
		p.seconds = outSec
		p.cost = outSec*rate.Output + inSec*rate.Input
		currency := "CNY"
		if info.WalletMarket == model.WalletMarketGlobal {
			currency = "USD"
		}
		vsb := map[string]any{
			"billing_mode":        "video_seconds",
			"resolution":          p.resolution,
			"output_seconds":      outSec,
			"input_video_seconds": inSec,
			"total_seconds":       outSec + inSec,
			"is_auto_duration":    isAutoDuration,
			"currency":            currency,
		}
		if currency == "USD" {
			vsb["output_price_usd"] = rate.Output
			vsb["video_input_price_usd"] = rate.Input
			vsb["per_second_usd"] = rate.Output
		} else {
			vsb["output_price_cny"] = rate.Output
			vsb["video_input_price_cny"] = rate.Input
			vsb["per_second_cny"] = rate.Output
		}
		c.Set("video_second_billing", vsb)
	}
	p.body["Prompt"], p.body["OutputConfig"] = strings.Join(texts, "\n"), out
	return nil
}

func (p *vegaPlan) buildH3(c *gin.Context, info *rc.RelayInfo) error {
	// VOD turns the soundtrack off for an explicit mute; fal cannot, so this
	// route builds the same plan with the choice kept.
	plan, err := fal.BuildH3PlanForMuteCapableRoute(c, publicPricingInfo(info))
	if err != nil {
		return err
	}
	r := plan.Request
	// VOD exposes prompt expansion as EnhancePrompt on/off only, so the fal
	// mode selects a documented value instead of changing the supplier. Prompt
	// length is the supplier's call: VOD documents none for this call.
	if plan.VideoEdit != nil || plan.InvoicePricing != nil || len(r.ReferenceConditions) > 0 || r.TargetAudioURL != "" ||
		r.MiddleImageURL != "" || r.Seed != nil || (r.EnableSafetyChecker != nil && !*r.EnableSafetyChecker) || (r.SyncMode != nil && *r.SyncMode) {
		return fmt.Errorf("video options require another compatible route")
	}
	p.resolution, p.seconds, p.cost = plan.Resolution, plan.Duration, plan.Cost
	p.parameters["EnhancePromptMode"] = "enable"
	if r.PromptExpansionMode == "disabled" {
		p.parameters["EnhancePromptMode"] = "disable"
	}
	for _, frame := range []struct{ usage, source string }{{"FirstFrame", r.ImageURL}, {"LastFrame", r.EndImageURL}} {
		if frame.source != "" {
			if err := p.addFile("Image", frame.usage, frame.source); err != nil {
				return err
			}
		}
	}
	for _, source := range r.ReferenceImageURLs {
		if err := p.addFile("Image", "Reference", source); err != nil {
			return err
		}
	}
	for _, media := range []struct {
		category string
		urls     []string
	}{{"Video", r.ReferenceVideoURLs}, {"Audio", r.ReferenceAudioURLs}} {
		for _, source := range media.urls {
			if err := p.addFile(media.category, "Reference", source); err != nil {
				return err
			}
		}
	}
	if _, err := service.WandVideoReferenceBilling(c, p.version, p.files); err != nil {
		return err
	}
	p.body["Prompt"] = r.Prompt
	audio := "Enabled"
	if plan.GenerateAudio != nil && !*plan.GenerateAudio {
		audio = "Disabled"
	}
	out := map[string]any{"StorageMode": "Temporary", "Duration": p.seconds, "Resolution": strings.ToUpper(p.resolution), "AudioGeneration": audio}
	// Omit ratio for keyframes so VOD follows the source image. Adaptive is
	// a reference-mode control, not a replacement for the frame's composition.
	if r.AspectRatio != "" {
		out["AspectRatio"] = r.AspectRatio
	}
	p.body["OutputConfig"] = out
	return nil
}

func hasOnlyKeyframeFiles(files []map[string]string) bool {
	if len(files) == 0 {
		return false
	}
	for _, file := range files {
		if file["Category"] != "Image" || (file["Usage"] != "FirstFrame" && file["Usage"] != "LastFrame") {
			return false
		}
	}
	return true
}

func (a *TaskAdaptor) buildVegaBody(info *rc.RelayInfo) (io.Reader, error) {
	p := a.vega
	expectedModel, expectedVersion, ok := rc.ParseVODVegaUpstream(info.UpstreamModelName)
	if p == nil || (info.WalletMarket != model.WalletMarketEnterprise && info.WalletMarket != model.WalletMarketGlobal) || !ok ||
		expectedModel != p.modelName || expectedVersion != p.version ||
		rc.WandVideoVersion(info.OriginModelName, info.UpstreamModelName) != p.version {
		return nil, fmt.Errorf("video model requires an explicit compatible supplier mapping")
	}
	app, _, _, err := tencent.ParseVODCredential(a.key)
	if err != nil {
		return nil, err
	}
	body := p.body
	body["SubAppId"], body["ModelName"], body["ModelVersion"] = app, p.modelName, p.version
	if info.TaskRelayInfo != nil && info.PublicTaskID != "" {
		body["SessionId"] = info.PublicTaskID
	}
	if len(p.files) > 0 {
		body["FileInfos"] = p.files
	}
	ext := map[string]string{}
	for key, value := range map[string]map[string]any{"WandVegaParameters": p.parameters, "AdditionalParameters": p.additional} {
		if len(value) == 0 {
			continue
		}
		encoded, err := common.Marshal(value)
		if err != nil {
			return nil, err
		}
		ext[key] = string(encoded)
	}
	if len(ext) > 0 {
		encoded, err := common.Marshal(ext)
		if err != nil {
			return nil, err
		}
		body["ExtInfo"] = string(encoded)
	}
	encoded, err := common.Marshal(body)
	return bytes.NewReader(encoded), err
}

func (a *TaskAdaptor) estimateVega(c *gin.Context, info *rc.RelayInfo) map[string]float64 {
	p := a.vega
	switch p.version {
	case "1.0-lite":
		c.Set("video_second_billing", map[string]any{"billing_mode": "video_seconds", "resolution": p.resolution, "output_seconds": p.seconds, "currency": "CNY", "per_second_cny": p.cost / p.seconds})
		return map[string]float64{"billable_units": p.cost}
	case "1.5-lite":
		return map[string]float64{"billable_units": p.cost}
	default:
		return (&doubao.TaskAdaptor{}).EstimateBilling(c, publicPricingInfo(info))
	}
}

func (a *TaskAdaptor) EstimatePreConsumedQuota(c *gin.Context, info *rc.RelayInfo) (int, error) {
	if a.vega != nil && rc.IsWandSeedanceVersion(a.vega.version) {
		return (&doubao.TaskAdaptor{}).EstimatePreConsumedQuota(c, publicPricingInfo(info))
	}
	return info.PriceData.Quota, nil
}
