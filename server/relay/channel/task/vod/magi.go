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
	tasksandai "github.com/QuantumNous/new-api/relay/channel/task/sandai"
	"github.com/QuantumNous/new-api/relay/channel/tencent"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const (
	// Magi2UpstreamModel is the explicit channel model_mapping target selecting
	// Tencent Cloud VOD CreateAigcVideoTask (ModelName="MAGI", ModelVersion="2.0").
	Magi2UpstreamModel = common.VODMagi2UpstreamModel

	vodMagi2MaxReferenceFiles = 20
)

func isVODMagi2Upstream(upstream string) bool {
	return strings.EqualFold(strings.TrimSpace(upstream), Magi2UpstreamModel)
}

func resolveVODUpstream(c *gin.Context, info *relaycommon.RelayInfo) string {
	if info == nil {
		return ""
	}
	upstream := strings.TrimSpace(info.UpstreamModelName)
	if (upstream == "" || upstream == info.OriginModelName) && c != nil {
		if mapped, ok := relaycommon.ResolveModelMappingChain(info.OriginModelName, c.GetString("model_mapping")); ok {
			upstream = strings.TrimSpace(mapped)
		}
	}
	return upstream
}

func isVODMagi2Request(c *gin.Context, info *relaycommon.RelayInfo) bool {
	return isVODMagi2Upstream(resolveVODUpstream(c, info))
}

func (a *TaskAdaptor) buildMagi2Plan(c *gin.Context, info *relaycommon.RelayInfo) (*tasksandai.SubmitPlan, error) {
	if !isVODMagi2Request(c, info) {
		return nil, errors.New("VOD MAGI-2 requires an explicit vod/MAGI/2.0 model mapping")
	}
	plan, err := tasksandai.BuildMagi2Plan(c, info, tasksandai.PlanOptions{
		AllowWatermark:       false,
		DisallowImageToVideo: true,
		RequirePrompt:        true,
		RequireHTTPSMedia:    true,
		AllowUpstreamModel: func(modelName, specID string) bool {
			trimmed := strings.TrimSpace(modelName)
			return trimmed == "" || trimmed == specID || isVODMagi2Upstream(trimmed)
		},
	})
	if err != nil {
		return nil, err
	}
	if len(plan.MediaItems) > vodMagi2MaxReferenceFiles {
		return nil, fmt.Errorf("VOD MAGI-2 accepts at most %d reference media items", vodMagi2MaxReferenceFiles)
	}
	plan.UpstreamModel = Magi2UpstreamModel
	return plan, nil
}

func (a *TaskAdaptor) validateMagi2(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	plan, err := a.buildMagi2Plan(c, info)
	if err != nil {
		var refPrep *relaycommon.ReferenceAssetPrepError
		if errors.As(err, &refPrep) {
			msg := relaycommon.FormatReferenceAssetPrepError(c, info, refPrep)
			return service.TaskErrorWrapperLocal(errors.New(msg), "invalid_reference_media", http.StatusBadRequest)
		}
		return service.TaskErrorWrapperLocal(err, "invalid_video_parameters", http.StatusBadRequest)
	}
	a.magi = plan
	a.upstream = Magi2UpstreamModel
	action := constant.TaskActionText2Video
	if plan.Mode == tasksandai.ModeReferenceToVideo {
		action = constant.TaskActionReferenceGenerate
	}
	if info != nil && info.TaskRelayInfo != nil {
		info.Action = action
		if len(plan.MediaItems) > 0 {
			kinds := make([]string, 0, len(plan.MediaItems))
			for _, item := range plan.MediaItems {
				switch item.Kind {
				case "image_url":
					kinds = append(kinds, "image")
				case "video_url":
					kinds = append(kinds, "video")
				case "audio_url":
					kinds = append(kinds, "audio")
				}
			}
			info.ReferenceMediaKinds = kinds
		}
	}
	c.Set("task_request", relaycommon.TaskSubmitReq{
		Model:    info.OriginModelName,
		Prompt:   plan.Prompt,
		Duration: plan.Duration,
	})
	return nil
}

func (a *TaskAdaptor) estimateMagi2(c *gin.Context, _ *relaycommon.RelayInfo) map[string]float64 {
	if a.magi == nil {
		return nil
	}
	if c != nil && a.magi.Duration > 0 {
		c.Set("video_second_billing", map[string]any{
			"billing_mode":   "video_seconds",
			"resolution":     a.magi.Resolution,
			"output_seconds": float64(a.magi.Duration),
			"currency":       "CNY",
			"per_second_cny": a.magi.Cost / float64(a.magi.Duration),
		})
	}
	return map[string]float64{"billable_units": a.magi.Cost}
}

func (a *TaskAdaptor) buildMagi2Body(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	plan := a.magi
	if plan == nil {
		var err error
		plan, err = a.buildMagi2Plan(c, info)
		if err != nil {
			return nil, err
		}
		a.magi = plan
	}
	app, _, _, err := tencent.ParseVODCredential(a.key)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"StorageMode":     "Temporary",
		"Duration":        plan.Duration,
		"Resolution":      strings.ToUpper(plan.Resolution),
		"AspectRatio":     plan.AspectRatio,
		"AudioGeneration": enabled(plan.GenerateAudio),
	}
	body := map[string]any{
		"SubAppId":     app,
		"ModelName":    "MAGI",
		"ModelVersion": "2.0",
		"Prompt":       plan.Prompt,
		"OutputConfig": out,
	}
	if plan.EnhancePrompt != nil {
		body["EnhancePrompt"] = enabled(*plan.EnhancePrompt)
	}
	if plan.Seed != nil {
		body["Seed"] = *plan.Seed
	}
	if len(plan.MediaItems) > 0 {
		files := make([]map[string]string, 0, len(plan.MediaItems))
		for _, item := range plan.MediaItems {
			category := ""
			switch item.Kind {
			case "image_url":
				category = "Image"
			case "video_url":
				category = "Video"
			case "audio_url":
				category = "Audio"
			default:
				return nil, fmt.Errorf("unsupported VOD MAGI-2 reference kind: %s", item.Kind)
			}
			files = append(files, map[string]string{
				"Type":     "Url",
				"Category": category,
				"Url":      strings.TrimSpace(item.URL),
				"Usage":    "Reference",
			})
		}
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

func parseMagi2Result(t *videoTask) (*relaycommon.TaskInfo, error) {
	if !strings.EqualFold(strings.TrimSpace(t.Input.ModelName), "MAGI") || strings.TrimSpace(t.Input.ModelVersion) != "2.0" {
		return nil, errors.New("VOD task model does not match MAGI 2.0")
	}
	var videoURL string
	for _, f := range t.Output.Files {
		u := strings.TrimSpace(f.URL)
		if u == "" {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(f.UsageType), "last_frame_url") {
			continue
		}
		videoURL = u
		break
	}
	if videoURL == "" {
		return nil, relaycommon.NewTerminalSuccessMissingOutputError("finished VOD MAGI-2 task is missing its video")
	}
	parsed, err := url.Parse(videoURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return nil, relaycommon.NewTerminalSuccessMissingOutputError("finished VOD MAGI-2 task has no valid HTTPS video URL")
	}
	res := strings.TrimSpace(t.Input.OutputConfig.Resolution)
	if res != "" && !strings.EqualFold(res, "1080P") {
		return nil, errors.New("finished VOD MAGI-2 task has an unpriced resolution")
	}
	r := &relaycommon.TaskInfo{
		TaskID:            t.TaskID,
		Status:            model.TaskStatusSuccess,
		Progress:          "100%",
		Url:               videoURL,
		BillingResolution: res,
	}
	if t.Output.Usage.OutputSeconds != nil {
		outSec := *t.Output.Usage.OutputSeconds
		if math.IsNaN(outSec) || math.IsInf(outSec, 0) || outSec < 0 {
			return nil, errors.New("finished VOD MAGI-2 task has invalid OutputSeconds")
		}
		maxOut := float64(tasksandai.MaxDurationSeconds)
		if d := t.Input.OutputConfig.Duration; !math.IsNaN(d) && !math.IsInf(d, 0) && d > 0 && d < maxOut {
			maxOut = d
		}
		if outSec > maxOut+0.05 {
			return nil, fmt.Errorf("finished VOD MAGI-2 task OutputSeconds %.2f exceeds cap %.0f", outSec, maxOut)
		}
		if outSec > maxOut {
			outSec = maxOut
		}
		if outSec > 0 {
			r.BillableOutputSeconds = &outSec
		}
	}
	return r, nil
}
