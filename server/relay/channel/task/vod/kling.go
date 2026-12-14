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
	// Kling40UpstreamModel and Kling40FlashUpstreamModel are the explicit
	// channel model_mapping targets selecting Tencent Cloud VOD
	// CreateAigcVideoTask (ModelName="Kling", ModelVersion="4.0" / "4.0-flash").
	Kling40UpstreamModel      = common.VODKling40UpstreamModel
	Kling40FlashUpstreamModel = common.VODKling40FlashUpstreamModel

	vodKlingMinDurationSeconds = 3
	vodKlingMaxDurationSeconds = 30
)

var vodKlingAllowedResolutions = []string{"720p", "1080p", "2k", "4k"}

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
	return v == "4.0" || v == "4.0-flash"
}

func isVODKlingRequest(c *gin.Context, info *relaycommon.RelayInfo) bool {
	return isVODKlingUpstream(resolveVODUpstream(c, info))
}

func resolveVODKlingTarget(c *gin.Context, info *relaycommon.RelayInfo) (modelName, modelVersion, canonicalUpstream string, isFlash bool, err error) {
	upstream := resolveVODUpstream(c, info)
	modelName, modelVersion, isFlash, ok := common.ParseVODKlingUpstream(upstream)
	if !ok {
		return "", "", "", false, errors.New("VOD Kling 4.0 requires an explicit vod/Kling/4.0 or vod/Kling/4.0-flash model mapping")
	}
	if info != nil && constant.IsKlingV4VideoModel(info.OriginModelName) && isFlash != ratio_setting.IsKlingV4FlashModel(info.OriginModelName) {
		return "", "", "", false, fmt.Errorf("VOD Kling model mapping %q does not match public model %q", upstream, info.OriginModelName)
	}
	canonicalUpstream = Kling40UpstreamModel
	if isFlash {
		canonicalUpstream = Kling40FlashUpstreamModel
	}
	return modelName, modelVersion, canonicalUpstream, isFlash, nil
}

func (a *TaskAdaptor) buildVODKlingPlan(c *gin.Context, info *relaycommon.RelayInfo) (*vodKlingPlan, error) {
	modelName, modelVersion, canonicalUpstream, isFlash, err := resolveVODKlingTarget(c, info)
	if err != nil {
		return nil, err
	}
	plan, err := taskklingv4.BuildPlan(c, info, taskklingv4.PlanOptions{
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
	})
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
	if len(vp.plan.Images) > 0 {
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

func (a *TaskAdaptor) estimateVODKling(c *gin.Context, _ *relaycommon.RelayInfo) map[string]float64 {
	if a.kling == nil || a.kling.plan == nil {
		return nil
	}
	p := a.kling.plan
	reserveSeconds := float64(p.ReserveDuration)
	billing := map[string]any{
		"billing_mode":          "kling_v4_seconds",
		"resolution":            p.Resolution,
		"dynamic_range":         "sdr",
		"output_seconds":        reserveSeconds,
		"input_video_seconds":   0.0,
		"total_seconds":         reserveSeconds,
		"output_price_cny":      p.OutputRateCNY,
		"video_input_price_cny": p.VideoInputRateCNY,
		"hdr_price_cny":         0.0,
		"currency":              "CNY",
	}
	if reserveSeconds > 0 {
		billing["per_second_cny"] = p.Cost / reserveSeconds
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
	if p.AspectRatio != "" {
		out["AspectRatio"] = p.AspectRatio
	} else if len(files) == 0 {
		out["AspectRatio"] = "16:9"
	}
	if p.IsFlash && p.WatermarkSet {
		out["LogoAdd"] = enabled(p.Watermark)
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
		return nil, errors.New("VOD task model does not match Kling 4.0")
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
		return nil, errors.New("finished VOD Kling 4.0 task is missing its video")
	}
	parsed, err := url.Parse(videoURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return nil, errors.New("finished VOD Kling 4.0 task has no valid HTTPS video URL")
	}

	res := strings.TrimSpace(t.Input.OutputConfig.Resolution)
	if res != "" && !common.StringsContains(vodKlingAllowedResolutions, strings.ToLower(res)) {
		return nil, errors.New("finished VOD Kling 4.0 task has an unpriced resolution")
	}

	maxOut := float64(vodKlingMaxDurationSeconds)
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

	if math.IsNaN(t.Output.Usage.TotalSeconds) || math.IsInf(t.Output.Usage.TotalSeconds, 0) || t.Output.Usage.TotalSeconds < 0 {
		return nil, errors.New("finished VOD Kling 4.0 task has invalid TotalSeconds")
	}
	if t.Output.Usage.TotalSeconds > maxOut+1e-6 {
		return nil, fmt.Errorf("finished VOD Kling 4.0 task TotalSeconds %.2f exceeds cap %.0f", t.Output.Usage.TotalSeconds, maxOut)
	}
	if t.Output.Usage.InputSeconds != nil {
		inSec := *t.Output.Usage.InputSeconds
		if math.IsNaN(inSec) || math.IsInf(inSec, 0) || inSec < 0 {
			return nil, errors.New("finished VOD Kling 4.0 task has invalid InputSeconds")
		}
		if inSec > 1e-6 {
			return nil, fmt.Errorf("finished VOD Kling 4.0 task unexpectedly reported InputSeconds %.2f", inSec)
		}
	}
	if t.Output.Usage.OutputSeconds != nil {
		outSec := *t.Output.Usage.OutputSeconds
		if math.IsNaN(outSec) || math.IsInf(outSec, 0) || outSec < 0 {
			return nil, errors.New("finished VOD Kling 4.0 task has invalid OutputSeconds")
		}
		if outSec > maxOut+1e-6 {
			return nil, fmt.Errorf("finished VOD Kling 4.0 task OutputSeconds %.2f exceeds cap %.0f", outSec, maxOut)
		}
		if outSec > 0 {
			r.BillableOutputSeconds = &outSec
			r.BillableSeconds = outSec
		}
	}
	if r.BillableOutputSeconds == nil && t.Output.Usage.TotalSeconds > 0 {
		tot := t.Output.Usage.TotalSeconds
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
		return nil, errors.New("finished VOD Kling 4.0 smart-duration task is missing billable duration")
	}
	if t.Output.Usage.TotalSeconds > 0 {
		r.BillableSeconds = t.Output.Usage.TotalSeconds
	}
	return r, nil
}
