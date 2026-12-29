package vod

import (
	"bytes"
	"errors"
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
	taskklingv4 "github.com/QuantumNous/new-api/relay/channel/task/klingv4"
	"github.com/QuantumNous/new-api/relay/channel/tencent"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const (
	// Kling40UpstreamModel, Kling40FlashUpstreamModel, and
	// Kling45PreviewUpstreamModel are the explicit channel model_mapping
	// targets selecting Tencent Cloud VOD CreateAigcVideoTask
	// (ModelName="Kling", ModelVersion="4.0" / "4.0-flash" / "4.5-preview").
	Kling40UpstreamModel        = common.VODKling40UpstreamModel
	Kling40FlashUpstreamModel   = common.VODKling40FlashUpstreamModel
	Kling45PreviewUpstreamModel = common.VODKling45PreviewUpstreamModel

	vodKlingMinDurationSeconds = 3
	vodKlingMaxDurationSeconds = 30
)

var (
	vodKlingAllowedResolutions   = []string{"720p", "1080p", "2k", "4k"}
	vodKling45AllowedResolutions = []string{"480p", "1080p"}
)

type vodKlingPlan struct {
	modelName    string
	modelVersion string
	upstream     string
	plan         *taskklingv4.SubmitPlan
}

func isVODKlingUpstream(upstream string) bool {
	return common.IsVODKlingUpstreamModel(upstream)
}

func isVODKlingTaskModel(modelName, modelVersion string) bool {
	if !strings.EqualFold(strings.TrimSpace(modelName), "Kling") {
		return false
	}
	v := strings.ToLower(strings.TrimSpace(modelVersion))
	return v == "4.0" || v == "4.0-flash" || v == "4.5-preview"
}

func isVODKlingRequest(c *gin.Context, info *relaycommon.RelayInfo) bool {
	return isVODKlingUpstream(resolveVODUpstream(c, info))
}

func resolveVODKlingTarget(c *gin.Context, info *relaycommon.RelayInfo) (modelName, modelVersion, canonicalUpstream string, isFlash, isV45 bool, err error) {
	upstream := resolveVODUpstream(c, info)
	modelName, modelVersion, isFlash, ok := common.ParseVODKlingUpstream(upstream)
	if !ok {
		return "", "", "", false, false, errors.New("VOD Kling requires an explicit vod/Kling/4.0, vod/Kling/4.0-flash, or vod/Kling/4.5-preview model mapping")
	}
	isV45 = modelVersion == "4.5-preview"
	if info != nil && constant.IsKlingV4VideoModel(info.OriginModelName) {
		wantV45 := constant.IsKlingV45PreviewModel(info.OriginModelName)
		if isV45 != wantV45 || (!isV45 && isFlash != ratio_setting.IsKlingV4FlashModel(info.OriginModelName)) {
			return "", "", "", false, false, fmt.Errorf("VOD Kling model mapping %q does not match public model %q", upstream, info.OriginModelName)
		}
	}
	canonicalUpstream = Kling40UpstreamModel
	if isV45 {
		canonicalUpstream = Kling45PreviewUpstreamModel
	} else if isFlash {
		canonicalUpstream = Kling40FlashUpstreamModel
	}
	return modelName, modelVersion, canonicalUpstream, isFlash, isV45, nil
}

func (a *TaskAdaptor) buildVODKlingPlan(c *gin.Context, info *relaycommon.RelayInfo) (*vodKlingPlan, error) {
	modelName, modelVersion, canonicalUpstream, isFlash, isV45, err := resolveVODKlingTarget(c, info)
	if err != nil {
		return nil, err
	}
	planOpts := taskklingv4.PlanOptions{
		AllowEmptyPromptWithImages:                 true,
		AllowSmartDuration:                         true,
		MinDurationSeconds:                         vodKlingMinDurationSeconds,
		MaxFlashDurationSeconds:                    vodKlingMaxDurationSeconds,
		AllowedResolutions:                         vodKlingAllowedResolutions,
		AllowFlashLastFrame:                        true,
		AllowHDR:                                   false,
		DisallowOmniReferences:                     true,
		DisallowWatermarkTrue:                      !isFlash,
		AllowAllRatios:                             true,
		AllowSingleUntypedContentImageAsFirstFrame: true,
		ResolveUpstream: func(_, _ string) (string, bool, error) {
			return canonicalUpstream, isFlash, nil
		},
	}
	if isV45 {
		planOpts = taskklingv4.PlanOptions{
			AllowEmptyPromptWithImages:                 false,
			AllowSmartDuration:                         false,
			DisallowSmartDuration:                      true,
			MinDurationSeconds:                         vodKlingMinDurationSeconds,
			AllowedResolutions:                         vodKling45AllowedResolutions,
			AllowHDR:                                   false,
			DisallowOmniReferences:                     true,
			DisallowWatermarkTrue:                      true,
			DisallowPrecisionPromptMode:                true,
			AllowAllRatios:                             true,
			AllowSingleUntypedContentImageAsFirstFrame: true,
			ResolveUpstream: func(_, _ string) (string, bool, error) {
				return canonicalUpstream, false, nil
			},
		}
	}
	plan, err := taskklingv4.BuildPlan(c, info, planOpts)
	if err != nil {
		return nil, err
	}
	return &vodKlingPlan{
		modelName:    modelName,
		modelVersion: modelVersion,
		upstream:     canonicalUpstream,
		plan:         plan,
	}, nil
}

func (a *TaskAdaptor) validateVODKling(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	vp, err := a.buildVODKlingPlan(c, info)
	if err != nil {
		var refPrep *relaycommon.ReferenceAssetPrepError
		if errors.As(err, &refPrep) {
			msg := relaycommon.FormatReferenceAssetPrepError(c, info, refPrep)
			return service.TaskErrorWrapperLocal(errors.New(msg), "invalid_reference_media", http.StatusBadRequest)
		}
		return service.TaskErrorWrapperLocal(err, "invalid_video_parameters", http.StatusBadRequest)
	}
	// Fail fast before quota reservation when an inline base64 data: image is
	// malformed or transient reference storage is unavailable to host it.
	for _, img := range vp.plan.Images {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(img.URL)), "data:") {
			if _, _, err := service.ValidateInlineReferenceImage(img.URL); err != nil {
				return service.TaskErrorWrapperLocal(err, "invalid_reference_media", http.StatusBadRequest)
			}
			if !service.VideoReferenceStorageReady() {
				return service.TaskErrorWrapperLocal(errors.New("reference media storage unavailable"), "reference_storage_unavailable", http.StatusServiceUnavailable)
			}
		}
	}
	a.kling = vp
	a.upstream = vp.upstream

	action := constant.TaskActionText2Video
	if vp.plan.DraftID != "" {
		action = constant.TaskActionGenerate
	} else if len(vp.plan.Images) > 0 {
		action = constant.TaskActionImage2Video
		for _, img := range vp.plan.Images {
			if img.Role == "last_frame" {
				action = constant.TaskActionFirstTailGenerate
				break
			}
		}
	}
	if info != nil && info.TaskRelayInfo != nil {
		info.Action = action
		if len(vp.plan.Images) > 0 {
			kinds := make([]string, len(vp.plan.Images))
			for i := range kinds {
				kinds[i] = "image"
			}
			info.ReferenceMediaKinds = kinds
		}
	}
	c.Set("task_request", relaycommon.TaskSubmitReq{
		Model:    info.OriginModelName,
		Prompt:   vp.plan.Prompt,
		Duration: vp.plan.ReserveDuration,
	})
	return nil
}

func (a *TaskAdaptor) estimateVODKling(c *gin.Context, info *relaycommon.RelayInfo) map[string]float64 {
	if a.kling == nil || a.kling.plan == nil {
		return nil
	}
	p := a.kling.plan
	reserveSeconds := float64(p.ReserveDuration)
	currency := "CNY"
	if info != nil && info.WalletMarket == model.WalletMarketGlobal {
		currency = "USD"
	}
	billing := map[string]any{
		"billing_mode":        "kling_v4_seconds",
		"resolution":          p.Resolution,
		"dynamic_range":       "sdr",
		"output_seconds":      reserveSeconds,
		"input_video_seconds": 0.0,
		"total_seconds":       reserveSeconds,
		"currency":            currency,
	}
	if currency == "USD" {
		billing["output_price_usd"] = p.OutputRateCNY
		billing["video_input_price_usd"] = p.VideoInputRateCNY
		billing["hdr_price_usd"] = 0.0
		if reserveSeconds > 0 {
			billing["per_second_usd"] = p.Cost / reserveSeconds
		}
	} else {
		billing["output_price_cny"] = p.OutputRateCNY
		billing["video_input_price_cny"] = p.VideoInputRateCNY
		billing["hdr_price_cny"] = 0.0
		if reserveSeconds > 0 {
			billing["per_second_cny"] = p.Cost / reserveSeconds
		}
	}
	if p.Duration < 0 {
		billing["smart_duration"] = true
	}
	if c != nil {
		c.Set("video_second_billing", billing)
	}
	return map[string]float64{"billable_units": p.Cost}
}

func (a *TaskAdaptor) buildVODKlingBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	vp := a.kling
	if vp == nil {
		var err error
		vp, err = a.buildVODKlingPlan(c, info)
		if err != nil {
			return nil, err
		}
		a.kling = vp
	}
	app, _, _, err := tencent.ParseVODCredential(a.key)
	if err != nil {
		return nil, err
	}
	p := vp.plan

	if p.IsV45Preview && p.DraftID != "" {
		inner, err := common.Marshal(map[string]any{"draft_id": p.DraftID})
		if err != nil {
			return nil, err
		}
		outer, err := common.Marshal(map[string]string{"AdditionalParameters": string(inner)})
		if err != nil {
			return nil, err
		}
		body := map[string]any{
			"SubAppId":     app,
			"ModelName":    vp.modelName,
			"ModelVersion": vp.modelVersion,
			"OutputConfig": map[string]any{
				"StorageMode": "Temporary",
				"Resolution":  "1080P",
			},
			"ExtInfo": string(outer),
		}
		if info != nil && info.TaskRelayInfo != nil && info.PublicTaskID != "" {
			body["SessionId"] = info.PublicTaskID
			if ctxToken := service.SignedTaskCallbackContext(info.PublicTaskID, 0); ctxToken != "" {
				body["SessionContext"] = ctxToken
			}
		}
		data, err := common.Marshal(body)
		return bytes.NewReader(data), err
	}

	// Strict VOD Kling keyframe ordering: FirstFrame -> middle_image(s) -> LastFrame.
	files := make([]map[string]string, 0, len(p.Images))
	for _, img := range p.Images {
		if img.Role == "first_frame" {
			files = append(files, map[string]string{
				"Type":     "Url",
				"Category": "Image",
				"Url":      strings.TrimSpace(img.URL),
				"Usage":    "FirstFrame",
			})
		}
	}
	for _, img := range p.Images {
		if img.Role == "middle_frame" {
			files = append(files, map[string]string{
				"Type":          "Url",
				"Category":      "Image",
				"Url":           strings.TrimSpace(img.URL),
				"Usage":         "Reference",
				"ReferenceType": "middle_image",
			})
		}
	}
	for _, img := range p.Images {
		if img.Role == "last_frame" {
			files = append(files, map[string]string{
				"Type":     "Url",
				"Category": "Image",
				"Url":      strings.TrimSpace(img.URL),
				"Usage":    "LastFrame",
			})
		}
	}

	out := map[string]any{
		"StorageMode":     "Temporary",
		"Duration":        p.Duration,
		"Resolution":      strings.ToUpper(p.Resolution),
		"AudioGeneration": "Enabled",
	}
	if p.IsV45Preview {
		// Kling 4.5 Preview on VOD omits AspectRatio on I2V (follows input image)
		// and maps T2V adaptive/empty to 16:9.
		if len(files) == 0 {
			if p.AspectRatio != "" && p.AspectRatio != "adaptive" {
				out["AspectRatio"] = p.AspectRatio
			} else {
				out["AspectRatio"] = "16:9"
			}
		}
	} else {
		if p.AspectRatio != "" {
			out["AspectRatio"] = p.AspectRatio
		} else if len(files) == 0 {
			out["AspectRatio"] = "16:9"
		}
		if p.IsFlash && p.WatermarkSet {
			out["LogoAdd"] = enabled(p.Watermark)
		}
	}

	body := map[string]any{
		"SubAppId":     app,
		"ModelName":    vp.modelName,
		"ModelVersion": vp.modelVersion,
		"OutputConfig": out,
	}
	if p.Prompt != "" {
		body["Prompt"] = p.Prompt
	}
	if len(files) > 0 {
		body["FileInfos"] = files
	}
	if info != nil && info.TaskRelayInfo != nil && info.PublicTaskID != "" {
		body["SessionId"] = info.PublicTaskID
		if ctxToken := service.SignedTaskCallbackContext(info.PublicTaskID, 0); ctxToken != "" {
			body["SessionContext"] = ctxToken
		}
	}
	data, err := common.Marshal(body)
	return bytes.NewReader(data), err
}

func parseVODKlingResult(t *videoTask, expectedUpstream string) (*relaycommon.TaskInfo, error) {
	if !isVODKlingTaskModel(t.Input.ModelName, t.Input.ModelVersion) {
		return nil, errors.New("VOD task model does not match Kling")
	}
	if strings.TrimSpace(expectedUpstream) != "" {
		if _, wantVersion, _, ok := common.ParseVODKlingUpstream(expectedUpstream); ok && !strings.EqualFold(strings.TrimSpace(t.Input.ModelVersion), wantVersion) {
			return nil, fmt.Errorf("VOD task model version %q does not match expected %q", t.Input.ModelVersion, wantVersion)
		}
	}

	var (
		videoURL      string
		videoDuration float64
	)
	for _, f := range t.Output.Files {
		u := strings.TrimSpace(f.URL)
		if u == "" {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(f.UsageType), "last_frame_url") {
			continue
		}
		videoURL = u
		if f.MetaData != nil && !math.IsNaN(f.MetaData.VideoDuration) && !math.IsInf(f.MetaData.VideoDuration, 0) && f.MetaData.VideoDuration > 0 {
			videoDuration = f.MetaData.VideoDuration
		}
		break
	}
	if videoURL == "" {
		return nil, relaycommon.NewTerminalSuccessMissingOutputError("finished VOD Kling task is missing its video")
	}
	parsed, err := url.Parse(videoURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return nil, relaycommon.NewTerminalSuccessMissingOutputError("finished VOD Kling task has no valid HTTPS video URL")
	}

	isV45 := strings.EqualFold(strings.TrimSpace(t.Input.ModelVersion), "4.5-preview") || common.IsVODKling45PreviewUpstream(expectedUpstream)
	allowedRes := vodKlingAllowedResolutions
	maxOut := float64(vodKlingMaxDurationSeconds)
	if isV45 {
		allowedRes = vodKling45AllowedResolutions
		maxOut = float64(taskklingv4.MaxV45DurationSeconds)
	}

	res := strings.TrimSpace(t.Input.OutputConfig.Resolution)
	if res != "" && !common.StringsContains(allowedRes, strings.ToLower(res)) {
		return nil, errors.New("finished VOD Kling task has an unpriced resolution")
	}

	if d := t.Input.OutputConfig.Duration; !math.IsNaN(d) && !math.IsInf(d, 0) && d > 0 && d < maxOut {
		maxOut = d
	}

	r := &relaycommon.TaskInfo{
		TaskID:            t.TaskID,
		Status:            model.TaskStatusSuccess,
		Progress:          "100%",
		Url:               videoURL,
		BillingResolution: res,
	}

	totalSec := t.Output.Usage.TotalSeconds
	if math.IsNaN(totalSec) || math.IsInf(totalSec, 0) || totalSec < 0 {
		return nil, errors.New("finished VOD Kling task has invalid TotalSeconds")
	}
	if totalSec > maxOut+0.05 {
		return nil, fmt.Errorf("finished VOD Kling task TotalSeconds %.2f exceeds cap %.0f", totalSec, maxOut)
	}
	if totalSec > maxOut {
		totalSec = maxOut
	}
	// VOD Kling routes only accept text/keyframe inputs and bill output seconds;
	// Usage.InputSeconds is an unused procurement field. Ignore any non-zero value
	// instead of stranding a finished video in retries on upstream usage quirks.
	if t.Output.Usage.OutputSeconds != nil {
		outSec := *t.Output.Usage.OutputSeconds
		if math.IsNaN(outSec) || math.IsInf(outSec, 0) || outSec < 0 {
			return nil, errors.New("finished VOD Kling task has invalid OutputSeconds")
		}
		if outSec > maxOut+0.05 {
			return nil, fmt.Errorf("finished VOD Kling task OutputSeconds %.2f exceeds cap %.0f", outSec, maxOut)
		}
		if outSec > maxOut {
			outSec = maxOut
		}
		if outSec > 0 {
			r.BillableOutputSeconds = &outSec
			r.BillableSeconds = outSec
		}
	}
	if r.BillableOutputSeconds == nil && totalSec > 0 {
		tot := totalSec
		r.BillableOutputSeconds = &tot
		r.BillableSeconds = tot
	}
	if r.BillableOutputSeconds == nil && t.Input.OutputConfig.Duration <= 0 && videoDuration > 0 {
		rounded := math.Round(videoDuration)
		if rounded < float64(vodKlingMinDurationSeconds) {
			rounded = float64(vodKlingMinDurationSeconds)
		}
		if rounded > maxOut {
			rounded = maxOut
		}
		r.BillableOutputSeconds = &rounded
		r.BillableSeconds = rounded
	}
	if t.Input.OutputConfig.Duration < 0 && r.BillableOutputSeconds == nil {
		return nil, errors.New("finished VOD Kling smart-duration task is missing billable duration")
	}
	return r, nil
}
