package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
)

func TestKlingV4FinalQuotaFrozenBillingSettlement(t *testing.T) {
	baseTask := func(modelName string, sb map[string]any) *model.Task {
		return &model.Task{
			TaskID: "task_kling4_1",
			PrivateData: model.TaskPrivateData{
				BillingContext: &model.TaskBillingContext{
					OriginModelName:    modelName,
					GroupRatio:         1,
					PreConsumed:        true,
					VideoSecondBilling: sb,
				},
			},
		}
	}

	// 1. No-video 4K HDR 5s: 5 * (3.5 + 0.5) = ¥20.0
	taskHDR := baseTask(constant.KlingV4VideoModel, map[string]any{
		"billing_mode":          "kling_v4_seconds",
		"resolution":            "4k",
		"dynamic_range":         "hdr",
		"output_seconds":        5.0,
		"input_video_seconds":   0.0,
		"output_price_cny":      3.5,
		"video_input_price_cny": 2.1,
		"hdr_price_cny":         0.5,
	})
	require.True(t, isKlingV4Task(taskHDR))
	out5 := 5.0
	q, receipt, err := klingV4FinalQuota(taskHDR, &rc.TaskInfo{BillableOutputSeconds: &out5})
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(20.0*common.QuotaPerUnit), q)
	require.InDelta(t, 20.0, receipt["settled_amount_cny"], 1e-9)

	// 2. With-video 1080p HDR: out=5, in=3 -> max(10, 8)=10 * 0.9 + 5 * 0.3 = ¥10.5
	taskWithVidShort := baseTask(constant.KlingV4VideoModel, map[string]any{
		"billing_mode":          "kling_v4_seconds",
		"resolution":            "1080p",
		"dynamic_range":         "hdr",
		"output_seconds":        5.0,
		"input_video_seconds":   3.0,
		"output_price_cny":      1.5,
		"video_input_price_cny": 0.9,
		"hdr_price_cny":         0.3,
	})
	in3 := 3.0
	q, receipt, err = klingV4FinalQuota(taskWithVidShort, &rc.TaskInfo{BillableOutputSeconds: &out5, BillableInputSeconds: &in3})
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(10.5*common.QuotaPerUnit), q)
	require.InDelta(t, 10.0, receipt["total_seconds"], 1e-9)

	// 3. With-video 1080p SDR: out=5, in=12 -> max(10, 17)=17 * 0.9 = ¥15.3
	taskWithVidLong := baseTask(constant.KlingV4VideoModel, map[string]any{
		"billing_mode":          "kling_v4_seconds",
		"resolution":            "1080p",
		"dynamic_range":         "sdr",
		"output_seconds":        5.0,
		"input_video_seconds":   10.0,
		"output_price_cny":      1.5,
		"video_input_price_cny": 0.9,
		"hdr_price_cny":         0.3,
	})
	in12 := 12.0
	q, receipt, err = klingV4FinalQuota(taskWithVidLong, &rc.TaskInfo{BillableOutputSeconds: &out5, BillableInputSeconds: &in12})
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(15.3*common.QuotaPerUnit), q)
	require.InDelta(t, 17.0, receipt["total_seconds"], 1e-9)

	// 4. Flash 720p rejects output > 20s
	taskFlash := baseTask(constant.KlingV4FlashVideoModel, map[string]any{
		"billing_mode":          "kling_v4_seconds",
		"resolution":            "720p",
		"dynamic_range":         "sdr",
		"output_seconds":        5.0,
		"output_price_cny":      0.6,
		"video_input_price_cny": 0.4,
	})
	out25 := 25.0
	_, _, err = klingV4FinalQuota(taskFlash, &rc.TaskInfo{BillableOutputSeconds: &out25})
	require.ErrorContains(t, err, "invalid Kling 4.0 output duration")

	// 5. Missing HDR frozen rate fails closed
	taskBadHDR := baseTask(constant.KlingV4VideoModel, map[string]any{
		"billing_mode":     "kling_v4_seconds",
		"resolution":       "4k",
		"dynamic_range":    "hdr",
		"output_seconds":   5.0,
		"output_price_cny": 3.5,
	})
	_, _, err = klingV4FinalQuota(taskBadHDR, &rc.TaskInfo{BillableOutputSeconds: &out5})
	require.ErrorContains(t, err, "HDR rate")

	// 6. Managed media task usage projection preserves kling_v4_seconds + dynamic_range
	settledTask := &model.Task{
		Status: model.TaskStatusSuccess,
		Quota:  common.QuotaFromFloat(10.5 * common.QuotaPerUnit),
		PrivateData: model.TaskPrivateData{
			BillingState: model.TaskBillingSettled,
			BillingContext: &model.TaskBillingContext{
				OriginModelName: constant.KlingV4VideoModel,
				GroupRatio:      1,
				PreConsumed:     true,
				VideoSecondBilling: map[string]any{
					"billing_mode":          "kling_v4_seconds",
					"resolution":            "1080p",
					"dynamic_range":         "hdr",
					"output_seconds":        5.0,
					"input_video_seconds":   3.0,
					"total_seconds":         10.0,
					"output_price_cny":      1.5,
					"video_input_price_cny": 0.9,
					"hdr_price_cny":         0.3,
					"settled_amount_cny":    10.5,
					"currency":              "CNY",
				},
			},
		},
	}
	usageRaw := projectManagedMediaTaskUsage(context.Background(), settledTask)
	require.NotEmpty(t, usageRaw)
	var usage map[string]any
	require.NoError(t, json.Unmarshal(usageRaw, &usage))
	require.Equal(t, "kling_v4_seconds", usage["billing_mode"])
	require.Equal(t, "1080p", usage["resolution"])
	require.Equal(t, "hdr", usage["dynamic_range"])
	require.InDelta(t, 10.0, usage["total_seconds"], 1e-9)
	require.InDelta(t, 5.0, usage["output_seconds"], 1e-9)
	require.InDelta(t, 3.0, usage["input_video_seconds"], 1e-9)

	// 7. Small fractional duration tolerance (+0.05s) passes; >30.05s fails
	out3004 := 30.04
	_, _, err = klingV4FinalQuota(taskHDR, &rc.TaskInfo{BillableOutputSeconds: &out3004})
	require.NoError(t, err)
	out3050 := 30.50
	_, _, err = klingV4FinalQuota(taskHDR, &rc.TaskInfo{BillableOutputSeconds: &out3050})
	require.ErrorContains(t, err, "invalid Kling 4.0 output duration")
}

func TestKlingV4NativeImageCatalogCapability(t *testing.T) {
	capCfg := nativeImageCatalogCapability(constant.ChannelTypeKlingV4, constant.KlingImage40Model)
	require.NotNil(t, capCfg)
	require.Equal(t, 21000, capCfg.References.PromptMaxChars)
	require.Equal(t, 10, capCfg.References.MaxImages)
	require.Equal(t, 9, capCfg.MaxOutputs)
	require.Equal(t, []string{"2K", "4K", "8K"}, capCfg.Size.Values)
	require.Equal(t, "2K", capCfg.Size.Default)
	require.True(t, capCfg.SequentialGeneration.Supported)
	require.Contains(t, capCfg.Controls, "aspect_ratio")
	require.Contains(t, capCfg.Controls, "result_type")
	require.Contains(t, capCfg.Controls, "series_amount")
	require.Nil(t, nativeImageCatalogCapability(constant.ChannelTypeKlingV4, "kling-4.0"))

	longCap := nativeImageCatalogCapability(constant.ChannelTypeKlingV4, constant.KlingLongImage40Model)
	require.NotNil(t, longCap)
	require.Equal(t, 71000, longCap.References.PromptMaxChars)
	require.Equal(t, 3, longCap.References.MaxImages)
	require.Equal(t, 1, longCap.MaxOutputs)
	require.Equal(t, []string{"1K", "2K"}, longCap.Size.Values)
	require.Equal(t, "1K", longCap.Size.Default)
	require.False(t, longCap.SequentialGeneration.Supported)
	require.Contains(t, longCap.Controls, "skill")
	require.Contains(t, longCap.Controls, "length")
}

func TestKlingV4ManagedMediaTaskDecode(t *testing.T) {
	// 1. Long-image webpage via references (style_refer_image + subject_refer_image)
	_, normalized, path, err := DecodeMediaTaskRequest([]byte(`{
		"task_ref": "kling-long-1",
		"media_type": "image",
		"model": "kling-long-image-4.0",
		"operation": "edit",
		"input": {
			"prompt": "官网设计长图",
			"references": [
				{"kind": "image", "role": "style_refer_image", "url": "https://cdn.example.com/style.png"},
				{"kind": "image", "role": "subject_refer_image", "url": "https://cdn.example.com/subj.png"}
			]
		},
		"options": {"skill": "webpage", "size": "2K"}
	}`))
	require.NoError(t, err)
	require.Equal(t, "/v1/images/edits", path)
	require.Contains(t, string(normalized), `"style_refer_image":"https://cdn.example.com/style.png"`)
	require.Contains(t, string(normalized), `"subject_refer_image":"https://cdn.example.com/subj.png"`)

	// Rejects non-HTTPS options.style_refer_image
	_, _, _, err = DecodeMediaTaskRequest([]byte(`{
		"task_ref": "kling-long-bad",
		"media_type": "image",
		"model": "kling-long-image-4.0",
		"operation": "generate",
		"input": {"prompt": "官网设计长图"},
		"options": {"skill": "webpage", "style_refer_image": "http://127.0.0.1/ssrf.png"}
	}`))
	require.Error(t, err)

	// 2. Kling 4.0 video supports multiple middle_frame, base_video, elements, and voices
	_, vNorm, vPath, err := DecodeMediaTaskRequest([]byte(`{
		"task_ref": "kling-vid-1",
		"media_type": "video",
		"model": "kling-4.0",
		"operation": "reference_to_video",
		"input": {
			"prompt": "多关键帧与视频编辑",
			"references": [
				{"kind": "image", "role": "first_frame", "url": "https://cdn.example.com/f1.png"},
				{"kind": "image", "role": "middle_frame", "url": "https://cdn.example.com/m1.png"},
				{"kind": "image", "role": "middle_frame", "url": "https://cdn.example.com/m2.png"},
				{"kind": "video", "role": "base_video", "url": "https://cdn.example.com/src.mp4"}
			]
		},
		"options": {
			"duration": 5,
			"elements": [{"element_id": "1001", "id": "hero"}],
			"voices": [{"voice_id": "v1", "id": "voice_1"}]
		}
	}`))
	require.NoError(t, err)
	require.Equal(t, "/v1/videos", vPath)
	require.Contains(t, string(vNorm), `"role":"base_video"`)
	require.Contains(t, string(vNorm), `"elements":[{"element_id":"1001","id":"hero"}]`)
	require.Contains(t, string(vNorm), `"voices":[{"voice_id":"v1","id":"voice_1"}]`)

	// 3. Kling 4.0 reference_to_video with elements only (empty references) succeeds
	_, _, _, err = DecodeMediaTaskRequest([]byte(`{
		"task_ref": "kling-vid-elem-only",
		"media_type": "video",
		"model": "kling-4.0",
		"operation": "reference_to_video",
		"input": {"prompt": "让 @hero 在海边奔跑"},
		"options": {"duration": 5, "elements": [{"element_id": "1001", "id": "hero"}]}
	}`))
	require.NoError(t, err)

	// 4. Kling 4.5 Preview supports 45s settlement, smart duration, draft_to_final, and prompt_mode; rejects elements/voices
	_, v45Norm, v45Path, err := DecodeMediaTaskRequest([]byte(`{
		"task_ref": "kling45-draft-1",
		"media_type": "video",
		"model": "kling-4.5-preview",
		"operation": "text_to_video",
		"input": {"prompt": "长镜头叙事"},
		"options": {"resolution": "480p", "draft": true, "duration": 45, "prompt_mode": "director"}
	}`))
	require.NoError(t, err)
	require.Equal(t, "/v1/videos", v45Path)
	require.Contains(t, string(v45Norm), `"prompt_mode":"director"`)

	_, _, _, err = DecodeMediaTaskRequest([]byte(`{
		"task_ref": "kling45-elem-bad",
		"media_type": "video",
		"model": "kling-4.5-preview",
		"operation": "text_to_video",
		"input": {"prompt": "hi"},
		"options": {"elements": [{"element_id": "1001"}]}
	}`))
	require.Error(t, err)

	out45 := 45.0
	task45 := &model.Task{
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{
				OriginModelName: constant.KlingV45PreviewVideoModel,
				PreConsumed:     true,
				GroupRatio:      1,
				VideoSecondBilling: map[string]any{
					"billing_mode":     "kling_v4_seconds",
					"resolution":       "1080p",
					"dynamic_range":    "sdr",
					"output_seconds":   45.0,
					"smart_duration":   true,
					"output_price_cny": 1.08,
					"currency":         "CNY",
				},
			},
		},
	}
	q45, rec45, err := klingV4FinalQuota(task45, &rc.TaskInfo{BillableOutputSeconds: &out45})
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(45.0*1.08*common.QuotaPerUnit), q45)
	require.InDelta(t, 48.60, rec45["settled_amount_cny"], 1e-9)
}
