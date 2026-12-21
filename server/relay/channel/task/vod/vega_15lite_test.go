package vod

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestWandVega15LiteRoutingAndLimits(t *testing.T) {
	require.Equal(t, "vod/wand-vega-video/1.5-lite", rc.WandVideoMapping(constant.WandVegaVideo15LiteModel))
	require.Equal(t, "1.5-lite", rc.WandVideoVersion(constant.WandVegaVideo15LiteModel, "vod/wand-vega-video/1.5-lite"))
	require.True(t, rc.IsVODVegaWireModel("wand-vega-video", "1.5-lite"))
	require.False(t, rc.IsVODSeedanceWireModel("wand-vega-video", "1.5-lite"))
	require.True(t, rc.WandVideoChannelEligible(
		ratio_setting.EnterpriseBillingGroup,
		constant.WandVegaVideo15LiteModel,
		constant.ChannelTypeTencent,
		"vod|1500000001|sid|skey",
		`{"wand-vega-video-1.5-lite":"vod/wand-vega-video/1.5-lite"}`,
	))
	require.False(t, rc.WandVideoChannelEligible(
		ratio_setting.EnterpriseBillingGroup,
		constant.WandVegaVideo15LiteModel,
		constant.ChannelTypeTencent,
		"sk-tokenhub",
		`{"wand-vega-video-1.5-lite":"vod/wand-vega-video/1.5-lite"}`,
	))

	dur2 := 2
	require.NoError(t, rc.ValidateWandProOptions("1.5-lite", rc.SeedanceEffective{Duration: &dur2}))
	dur1 := 1
	require.Error(t, rc.ValidateWandProOptions("1.5-lite", rc.SeedanceEffective{Duration: &dur1}))
	editOp := "edit"
	ratioAdaptive := "adaptive"
	durAuto := -1
	require.NoError(t, rc.ValidateWandProOptions("1.5-lite", rc.SeedanceEffective{
		Duration:              &durAuto,
		Ratio:                 &ratioAdaptive,
		OmniReferenceTaskType: &editOp,
	}))
	draftTrue := true
	require.Error(t, rc.ValidateWandProOptions("1.5-lite", rc.SeedanceEffective{Draft: &draftTrue}))

	// Catalog validation must accept both WAND-Vega 1.5 Lite (adaptive + 4k) and PixVerse V7 (2:3 + max 2k).
	_, err := ratio_setting.ParseVideoCatalog(`{
		"wand-vega-video-1.5-lite": {
			"id": "wand-vega-video-1.5-lite",
			"label": "WAND-Vega Video 1.5 Lite",
			"family": "vega",
			"payload": "vod-vega-lite",
			"source_group": "企业",
			"images": {"max": 10, "maxBytes": 20000000},
			"videos": {"max": 5, "maxBytes": 100000000, "maxTotalSeconds": 15},
			"audios": {"max": 5, "maxBytes": 15000000, "maxTotalSeconds": 15},
			"seconds": {"min": 2, "max": 30, "fallback": 5, "auto": true},
			"resolutions": ["1080p", "720p", "480p", "2k", "4k"],
			"ratios": ["adaptive", "16:9", "9:16", "4:3", "3:4", "1:1", "21:9"],
			"sizes": [],
			"outputFormats": ["mp4", "mov"],
			"taskTypes": ["auto", "reference", "edit", "extend"],
			"frameRatioAdaptive": true,
			"audio": true,
			"pricing": {"mode": "seconds", "rates": {"480p": {"output": 0.27, "reference_video": 0.27}, "720p": {"output": 0.54, "reference_video": 0.54}, "1080p": {"output": 1.08, "reference_video": 1.08}, "2k": {"output": 1.296, "reference_video": 1.08}, "4k": {"output": 1.5552, "reference_video": 1.08}}}
		},
		"pixverse-v7": {
			"id": "pixverse-v7",
			"label": "PixVerse V7",
			"family": "pixverse",
			"payload": "vod-pixverse",
			"source_group": "企业",
			"images": {"max": 30, "maxBytes": 30000000},
			"videos": {"max": 5, "maxBytes": 200000000, "maxTotalSeconds": 30},
			"audios": {"max": 5, "maxBytes": 15000000, "maxTotalSeconds": 30},
			"seconds": {"min": 3, "max": 60, "fallback": 5},
			"resolutions": ["1080p", "720p", "480p", "2k"],
			"ratios": ["16:9", "4:3", "1:1", "3:4", "9:16", "2:3", "3:2", "21:9"],
			"sizes": [],
			"audio": true,
			"pricing": {"mode": "seconds", "rates": {"480p": {"output": 0.235, "reference_video": 0.235}, "720p": {"output": 0.469, "reference_video": 0.469}, "1080p": {"output": 0.939, "reference_video": 0.939}, "2k": {"output": 1.76, "reference_video": 1.76}}}
		}
	}`)
	require.NoError(t, err)
	require.True(t, ratio_setting.WandVegaVideo15LiteTemplate().FrameRatioAdaptive)
	_, err = ratio_setting.ParseVideoCatalog(`{
		"pixverse-v7": {
			"id": "pixverse-v7",
			"label": "PixVerse V7",
			"family": "pixverse",
			"payload": "vod-pixverse",
			"source_group": "企业",
			"images": {"max": 30, "maxBytes": 30000000},
			"videos": {"max": 5, "maxBytes": 200000000, "maxTotalSeconds": 30},
			"audios": {"max": 5, "maxBytes": 15000000, "maxTotalSeconds": 30},
			"seconds": {"min": 3, "max": 60, "fallback": 5},
			"resolutions": ["4k"],
			"ratios": ["16:9"],
			"sizes": [],
			"audio": true,
			"pricing": {"mode": "seconds", "rates": {"4k": {"output": 1.0, "reference_video": 1.0}}}
		}
	}`)
	require.Error(t, err)
}

func TestWandVega15LiteParseResultAndBillingSeconds(t *testing.T) {
	// Sample upstream response shape captured from live test (t1 rooftop previs, sanitized IDs).
	outSec := 8.0
	inSec := 8.0
	task := &videoTask{TaskID: "1500000001-AigcVideoTask-example"}
	task.Input.ModelName = "wand-vega-video"
	task.Input.ModelVersion = "1.5-lite"
	task.Input.Files = append(task.Input.Files, struct {
		Category string `json:"Category"`
	}{Category: "Video"})
	task.Input.OutputConfig.Duration = 8
	task.Input.OutputConfig.Resolution = "720P"
	task.Output.Files = append(task.Output.Files, struct {
		URL       string `json:"FileUrl"`
		UsageType string `json:"UsageType"`
		MetaData  *struct {
			Width         int     `json:"Width"`
			Height        int     `json:"Height"`
			VideoDuration float64 `json:"VideoDuration"`
			VideoStreams  []struct {
				Width  int     `json:"Width"`
				Height int     `json:"Height"`
				FPS    float64 `json:"Fps"`
			} `json:"VideoStreamSet"`
		} `json:"MetaData"`
	}{
		URL: "https://store.vod-qcloud.com/examplevod/example/aigcVideoGenFile_ag2.mp4",
	})
	task.Output.Usage.OutputSeconds = &outSec
	task.Output.Usage.InputSeconds = &inSec
	task.Output.Usage.TotalSeconds = 16

	res, err := parseVegaResultWithBilling(task, "vod/wand-vega-video/1.5-lite", &rc.WandVideoBilling{
		Version:           "1.5-lite",
		InputVideoCount:   1,
		InputVideoSeconds: 8,
	})
	require.NoError(t, err)
	require.Equal(t, model.TaskStatusSuccess, res.Status)
	require.Equal(t, "720P", res.BillingResolution)
	require.Zero(t, res.TotalTokens)
	require.NotNil(t, res.BillableOutputSeconds)
	require.Equal(t, 8.0, *res.BillableOutputSeconds)
	require.NotNil(t, res.BillableInputSeconds)
	require.Equal(t, 8.0, *res.BillableInputSeconds)
	require.Equal(t, 16.0, res.BillableSeconds)

	// Missing OutputSeconds with padded container duration (4.042s) derives 4s instead of ceiling to 5s,
	// and trusts frozen measured InputVideoSeconds (7.2 -> 8s) over a truncated upstream InputSeconds (7).
	truncatedIn := 7.0
	taskNoUsage := *task
	taskNoUsage.Input.OutputConfig.Duration = 4
	taskNoUsage.Output.Usage.OutputSeconds = nil
	taskNoUsage.Output.Usage.InputSeconds = &truncatedIn
	taskNoUsage.Output.Usage.TotalSeconds = 0
	taskNoUsage.Output.Files = append([]struct {
		URL       string `json:"FileUrl"`
		UsageType string `json:"UsageType"`
		MetaData  *struct {
			Width         int     `json:"Width"`
			Height        int     `json:"Height"`
			VideoDuration float64 `json:"VideoDuration"`
			VideoStreams  []struct {
				Width  int     `json:"Width"`
				Height int     `json:"Height"`
				FPS    float64 `json:"Fps"`
			} `json:"VideoStreamSet"`
		} `json:"MetaData"`
	}{}, task.Output.Files...)
	taskNoUsage.Output.Files[0].MetaData = &struct {
		Width         int     `json:"Width"`
		Height        int     `json:"Height"`
		VideoDuration float64 `json:"VideoDuration"`
		VideoStreams  []struct {
			Width  int     `json:"Width"`
			Height int     `json:"Height"`
			FPS    float64 `json:"Fps"`
		} `json:"VideoStreamSet"`
	}{Width: 1280, Height: 720, VideoDuration: 4.042}
	fallbackRes, err := parseVegaResultWithBilling(&taskNoUsage, "vod/wand-vega-video/1.5-lite", &rc.WandVideoBilling{
		Version:           "1.5-lite",
		InputVideoCount:   1,
		InputVideoSeconds: 7.2,
	})
	require.NoError(t, err)
	require.Equal(t, 4.0, *fallbackRes.BillableOutputSeconds)
	require.Equal(t, 8.0, *fallbackRes.BillableInputSeconds)

	// Mismatched billing snapshot must be rejected.
	_, err = parseVegaResultWithBilling(&taskNoUsage, "vod/wand-vega-video/1.5-lite", &rc.WandVideoBilling{
		Version:           "1.5-pro",
		InputVideoCount:   1,
		InputVideoSeconds: 7.2,
	})
	require.Error(t, err)
}

func TestWandVega15LiteAdmissionAndWireDefaults(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldPB := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() { _ = ratio_setting.UpdateEnterpriseCNYPricebook(oldPB) })
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"wand-vega-video-1.5-lite": {
			"video_pricing": {
				"mode": "seconds",
				"rates": {
					"480p": {"output": 0.27, "reference_video": 0.27},
					"720p": {"output": 0.54, "reference_video": 0.54},
					"1080p": {"output": 1.08, "reference_video": 1.08},
					"2k": {"output": 1.296, "reference_video": 1.08},
					"4k": {"output": 1.5552, "reference_video": 1.08}
				}
			}
		}
	}`))

	newCtx := func(path, body string, refs map[string]service.ReferenceVideoMetadata) (*gin.Context, *rc.RelayInfo) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", path, strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("token_site_scope", model.WalletMarketEnterprise)
		if refs != nil {
			c.Set("measured_reference_video_metadata", refs)
		}
		info := &rc.RelayInfo{
			OriginModelName: constant.WandVegaVideo15LiteModel,
			WalletMarket:    model.WalletMarketEnterprise,
			UsingGroup:      ratio_setting.EnterpriseBillingGroup,
			TaskRelayInfo:   &rc.TaskRelayInfo{},
			ChannelMeta: &rc.ChannelMeta{
				ChannelType:       constant.ChannelTypeTencent,
				IsModelMapped:     true,
				UpstreamModelName: "vod/wand-vega-video/1.5-lite",
			},
		}
		return c, info
	}

	// 1) edit with duration: -1 must pass the full ValidateRequestAndSetAction admission gate.
	refMeta := map[string]service.ReferenceVideoMetadata{
		"https://example.com/ref.mp4": {DurationSeconds: 7.2, Width: 1280, Height: 720, SizeBytes: 1024, VideoCodec: "avc1", FrameRate: 24},
	}
	adaptor := &TaskAdaptor{key: "vod|1500000001|sid|skey"}
	c, info := newCtx("/v1/videos", `{"model":"wand-vega-video-1.5-lite","operation":"edit","prompt":"swap background","duration":-1,"resolution":"480p","ratio":"adaptive","content":[{"type":"video_url","video_url":{"url":"https://example.com/ref.mp4"}}]}`, refMeta)
	require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))
	outCfg := adaptor.vega.body["OutputConfig"].(map[string]any)
	require.Equal(t, -1, outCfg["Duration"])
	require.Equal(t, "Enabled", outCfg["AudioGeneration"])
	sbVal, exists := c.Get("video_second_billing")
	require.True(t, exists)
	sb := sbVal.(map[string]any)
	require.Equal(t, true, sb["is_auto_duration"])
	require.Equal(t, 8.0, sb["input_video_seconds"])
	require.Equal(t, 8.0, sb["output_seconds"])

	// 2) T2V omitting duration and generate_audio must explicitly serialize defaults (5s + Enabled).
	adaptor2 := &TaskAdaptor{key: "vod|1500000001|sid|skey"}
	c2, info2 := newCtx("/v1/videos", `{"model":"wand-vega-video-1.5-lite","operation":"text_to_video","prompt":"rainy rooftop"}`, nil)
	require.Nil(t, adaptor2.ValidateRequestAndSetAction(c2, info2))
	outCfg2 := adaptor2.vega.body["OutputConfig"].(map[string]any)
	require.Equal(t, 5, outCfg2["Duration"])
	require.Equal(t, "Enabled", outCfg2["AudioGeneration"])

	// 3) watermark: true must be rejected.
	adaptor3 := &TaskAdaptor{key: "vod|1500000001|sid|skey"}
	c3, info3 := newCtx("/v1/videos", `{"model":"wand-vega-video-1.5-lite","operation":"text_to_video","prompt":"rainy rooftop","watermark":true}`, nil)
	require.NotNil(t, adaptor3.ValidateRequestAndSetAction(c3, info3))

	// 4) empty prompt must be rejected to match documented contract.
	adaptor4 := &TaskAdaptor{key: "vod|1500000001|sid|skey"}
	c4, info4 := newCtx("/v1/videos", `{"model":"wand-vega-video-1.5-lite","operation":"edit","prompt":"","duration":-1,"resolution":"480p","ratio":"adaptive","content":[{"type":"video_url","video_url":{"url":"https://example.com/ref.mp4"}}]}`, refMeta)
	require.NotNil(t, adaptor4.ValidateRequestAndSetAction(c4, info4))

	// 5) output_format: mov accepted on valid request.
	adaptor5 := &TaskAdaptor{key: "vod|1500000001|sid|skey"}
	c5, info5 := newCtx("/v1/videos", `{"model":"wand-vega-video-1.5-lite","operation":"text_to_video","prompt":"rainy rooftop","output_format":"mov"}`, nil)
	require.Nil(t, adaptor5.ValidateRequestAndSetAction(c5, info5))
	require.Equal(t, "mov", adaptor5.vega.additional["output_format"])
}

func TestWandVega15LiteSubmitRejectsCombinedOver30s(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldPB := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() { _ = ratio_setting.UpdateEnterpriseCNYPricebook(oldPB) })
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"wand-vega-video-1.5-lite": {
			"video_pricing": {
				"mode": "seconds",
				"rates": {
					"480p": {"output": 0.27, "reference_video": 0.27},
					"720p": {"output": 0.54, "reference_video": 0.54},
					"1080p": {"output": 1.08, "reference_video": 1.08},
					"2k": {"output": 1.296, "reference_video": 1.08},
					"4k": {"output": 1.5552, "reference_video": 1.08}
				}
			}
		}
	}`))

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	body := `{"model":"wand-vega-video-1.5-lite","prompt":"test","duration":20,"resolution":"720p","ratio":"adaptive","content":[{"type":"video_url","video_url":{"url":"https://example.com/ref.mp4"}}]}`
	c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("token_site_scope", model.WalletMarketEnterprise)
	c.Set("measured_reference_video_metadata", map[string]service.ReferenceVideoMetadata{
		"https://example.com/ref.mp4": {DurationSeconds: 12.0, Width: 1280, Height: 720, SizeBytes: 1024, VideoCodec: "avc1", FrameRate: 24},
	})

	adaptor := &TaskAdaptor{key: "vod|1500000001|sid|skey"}
	info := &rc.RelayInfo{
		OriginModelName: constant.WandVegaVideo15LiteModel,
		WalletMarket:    model.WalletMarketEnterprise,
		UsingGroup:      ratio_setting.EnterpriseBillingGroup,
		TaskRelayInfo:   &rc.TaskRelayInfo{},
		ChannelMeta: &rc.ChannelMeta{
			ChannelType:       constant.ChannelTypeTencent,
			IsModelMapped:     true,
			UpstreamModelName: "vod/wand-vega-video/1.5-lite",
		},
	}
	taskErr := adaptor.validateVega(c, info, rc.TaskSubmitReq{Model: constant.WandVegaVideo15LiteModel, Prompt: "test", Duration: 20})
	require.NotNil(t, taskErr)
	require.Contains(t, taskErr.Message, "30s")
}
