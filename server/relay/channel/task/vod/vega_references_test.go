package vod

import (
	"encoding/base64"
	"encoding/binary"
	"math"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func wandInlineReferences(t *testing.T) (string, string) {
	t.Helper()
	data, err := os.ReadFile("../../../../service/testdata/wand-reference-2s.mp4")
	require.NoError(t, err)
	wav := make([]byte, 44+16000)
	copy(wav, "RIFF")
	binary.LittleEndian.PutUint32(wav[4:], uint32(len(wav)-8))
	copy(wav[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(wav[16:], 16)
	binary.LittleEndian.PutUint16(wav[20:], 1)
	binary.LittleEndian.PutUint16(wav[22:], 1)
	binary.LittleEndian.PutUint32(wav[24:], 8000)
	binary.LittleEndian.PutUint32(wav[28:], 8000)
	binary.LittleEndian.PutUint16(wav[32:], 1)
	binary.LittleEndian.PutUint16(wav[34:], 8)
	copy(wav[36:], "data")
	binary.LittleEndian.PutUint32(wav[40:], 16000)
	return "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(data), "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(wav)
}

func wandInline5sVideo(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../../../service/testdata/wand-reference-5s.mp4")
	require.NoError(t, err)
	return "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(data)
}

func TestVegaH3PreservesBeefTVMixedReferencesAndExistingCharge(t *testing.T) {
	vegaCatalog(t)
	video, audio := wandInlineReferences(t)
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
	spec.ID, spec.Label = "minimax-h3", "H3"
	spec.Pricing.Rates = map[string]ratio_setting.VideoRate{"768p": {Output: .610326}}
	spec.Resolutions = []string{"768p"}
	spec.Pricing.FreeReferenceImages = 5
	spec.Images.Max = 9
	spec.Videos = ratio_setting.VideoReferenceLimits{Max: 3, MaxBytes: 50 << 20, MaxTotalSeconds: 15}
	spec.Audios = ratio_setting.VideoReferenceLimits{Max: 3, MaxBytes: 15 << 20, MaxTotalSeconds: 15}
	encoded, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{"minimax-h3": spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(encoded)))
	c, info, a := vegaContext(t, "minimax-h3", `"duration":14,"resolution":"768P","aspect_ratio":"16:9","reference_image_urls":["https://example.com/one.png","https://example.com/two.png","https://example.com/three.png"],"reference_video_urls":["`+video+`"],"reference_audio_urls":["`+audio+`"],"enable_safety_checker":true,"sync_mode":false,"prompt_expansion_mode":"balanced"`)
	require.NoError(t, helper.ModelMappedHelper(c, info, nil))
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	reader, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	var body map[string]any
	require.NoError(t, common.DecodeJson(reader, &body))
	files := body["FileInfos"].([]any)
	require.Len(t, files, 5)
	for i, category := range []string{"Image", "Image", "Image", "Video", "Audio"} {
		require.Equal(t, category, files[i].(map[string]any)["Category"])
		require.Equal(t, "Reference", files[i].(map[string]any)["Usage"])
	}
	require.Equal(t, video, files[3].(map[string]any)["Url"])
	require.Equal(t, audio, files[4].(map[string]any)["Url"])
	require.InDelta(t, 8.544564, a.EstimateBilling(c, info)["billable_units"], .000001)
}

func TestVegaProPreservesInlineVideoAudioAndFreezesMeasuredSeconds(t *testing.T) {
	vegaCatalog(t)
	video, audio := wandInlineReferences(t)
	for _, name := range []string{"seedance-2.0", "seedance-2.5"} {
		c, info, a := vegaContext(t, name, `"duration":4,"resolution":"720p","content":[{"type":"image_url","image_url":{"url":"https://example.com/face.png"},"role":"reference_image"},{"type":"video_url","video_url":{"url":"`+video+`"},"role":"reference_video"},{"type":"audio_url","audio_url":{"url":"`+audio+`"},"role":"reference_audio"}]`)
		require.NoError(t, helper.ModelMappedHelper(c, info, nil))
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		b, ok := c.Get("wand_video_billing")
		require.True(t, ok)
		billing := b.(*rc.WandVideoBilling)
		require.Equal(t, 1, billing.InputVideoCount)
		require.InDelta(t, 2, billing.InputVideoSeconds, .001)
		reader, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		var body map[string]any
		require.NoError(t, common.DecodeJson(reader, &body))
		files := body["FileInfos"].([]any)
		require.Equal(t, "Video", files[1].(map[string]any)["Category"])
		require.Equal(t, "Audio", files[2].(map[string]any)["Category"])
	}
}

func TestVegaReferenceBillingUsesFrozenMeasuredSecondsNotSupplierMinimum(t *testing.T) {
	version := "1.5-pro"
	data := string(vegaResult(version, `{"InputSeconds":4,"OutputSeconds":4,"TotalSeconds":8,"CompletionTokens":9000000}`))
	data = strings.Replace(data, `"OutputConfig":`, `"FileInfos":[{"Category":"Video"}],"OutputConfig":`, 1)
	billing := &rc.WandVideoBilling{Version: version, InputVideoCount: 1, InputVideoSeconds: 2}
	a := &TaskAdaptor{upstream: rc.WandVideoPrefix + version, wandBilling: billing}
	result, err := a.ParseTaskResult([]byte(data))
	require.NoError(t, err)
	require.Equal(t, 129600, result.TotalTokens)
	// Restart/public response reconstructs the same snapshot from the task,
	// rather than depending on a request-time in-memory adaptor.
	task := &model.Task{TaskID: "task_reference", Status: model.TaskStatusSuccess,
		Properties:  model.Properties{OriginModelName: "seedance-2.5", UpstreamModelName: a.upstream},
		PrivateData: model.TaskPrivateData{BillingContext: &model.TaskBillingContext{WandVideoBilling: billing}}, Data: []byte(data)}
	public, err := (&TaskAdaptor{}).ConvertToOpenAIVideo(task)
	require.NoError(t, err)
	require.Contains(t, string(public), `"total_tokens":129600`)
	for _, bad := range []*rc.WandVideoBilling{nil, {Version: version, InputVideoCount: 2, InputVideoSeconds: 2}, {Version: "1.0-pro", InputVideoCount: 1, InputVideoSeconds: 2}, {Version: version, InputVideoCount: 1, InputVideoSeconds: -1}} {
		a.wandBilling = bad
		_, err = a.ParseTaskResult([]byte(data))
		require.Error(t, err)
	}
}

func TestVegaProPreservesBeefTVGroupedProtocolReferences(t *testing.T) {
	vegaCatalog(t)
	video, audio := wandInlineReferences(t)
	for _, name := range []string{"seedance-2.0", "seedance-2.5"} {
		c, info, a := vegaContext(t, name, `"seconds":"4","resolution":"720p","image_urls":["https://example.com/face.png"],"video_urls":["`+video+`"],"audio_urls":["`+audio+`"]`)
		require.NoError(t, helper.ModelMappedHelper(c, info, nil))
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		require.Len(t, a.vega.files, 3)
		for i, category := range []string{"Image", "Video", "Audio"} {
			require.Equal(t, category, a.vega.files[i]["Category"])
			require.Equal(t, "Reference", a.vega.files[i]["Usage"])
		}
		billing, ok := c.Get("wand_video_billing")
		require.True(t, ok)
		require.Equal(t, 2.0, billing.(*rc.WandVideoBilling).InputVideoSeconds)
	}
}

func TestVegaLegacySingleImageKeepsFirstFrameMode(t *testing.T) {
	vegaCatalog(t)
	for _, name := range []string{"seedance-2.0", "seedance-2.5"} {
		for _, params := range []string{`"image":"https://example.com/frame.png"`, `"content":[{"type":"image_url","image_url":{"url":"https://example.com/frame.png"},"role":"reference_image"}]`} {
			c, info, a := vegaContext(t, name, `"duration":4,`+params)
			require.NoError(t, helper.ModelMappedHelper(c, info, nil))
			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			want := "FirstFrame"
			if strings.Contains(params, "reference_image") {
				want = "Reference"
			}
			require.Equal(t, want, a.vega.files[0]["Usage"])
		}
	}
}

func TestVegaReferencePrechargeUsesMeasuredSecondsAtTwentyYuanBalance(t *testing.T) {
	vegaCatalog(t)
	video, _ := wandInlineReferences(t)
	for _, name := range []string{"seedance-2.0", "seedance-2.5"} {
		t.Run(name, func(t *testing.T) {
			c, info, a := vegaContext(t, name, `"duration":6,"resolution":"1080p","ratio":"16:9","content":[{"type":"video_url","video_url":{"url":"`+video+`"},"role":"reference_video"}]`)
			require.NoError(t, helper.ModelMappedHelper(c, info, nil))
			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			var err error
			info.PriceData, err = helper.ModelPriceHelperPerCall(c, info)
			require.NoError(t, err)
			for k, v := range a.EstimateBilling(c, info) {
				info.PriceData.AddOtherRatio(k, v)
			}
			before := info.PriceData.ToSetting()
			quota, err := a.EstimatePreConsumedQuota(c, info)
			require.NoError(t, err)
			// 6 output + 2 measured input seconds, 24fps, 1920x1080,
			// one frame plus 5% reservation headroom, CNY31/M reference tier.
			require.InDelta(t, 6360689, quota, 1)
			require.Less(t, quota, 20*500000)
			require.Equal(t, before, info.PriceData.ToSetting(), "settlement prices and multipliers must stay unchanged")
			c.Set("wand_video_billing", (*rc.WandVideoBilling)(nil))
			_, err = a.EstimatePreConsumedQuota(c, info)
			require.Error(t, err, "a broken snapshot cannot silently reduce the hold")
		})
	}
}

func TestVegaReferencePrechargeRejectsMismatchedMeasurement(t *testing.T) {
	vegaCatalog(t)
	video, _ := wandInlineReferences(t)
	c, info, a := vegaContext(t, "seedance-2.0", `"duration":6,"resolution":"720p","content":[{"type":"video_url","video_url":{"url":"`+video+`"},"role":"reference_video"}]`)
	require.NoError(t, helper.ModelMappedHelper(c, info, nil))
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	var err error
	info.PriceData, err = helper.ModelPriceHelperPerCall(c, info)
	require.NoError(t, err)
	for _, snapshot := range []*rc.WandVideoBilling{
		{Version: "1.0-pro", InputVideoCount: 0, InputVideoSeconds: 2},
		{Version: "1.5-pro", InputVideoCount: 1, InputVideoSeconds: 2},
		{Version: "1.0-pro", InputVideoCount: 1, InputVideoSeconds: 0},
		{Version: "1.0-pro", InputVideoCount: 1, InputVideoSeconds: 16},
		{Version: "1.0-pro", InputVideoCount: 1, InputVideoSeconds: math.NaN()},
		{Version: "1.0-pro", InputVideoCount: 1, InputVideoSeconds: math.Inf(1)},
	} {
		c.Set("wand_video_billing", snapshot)
		_, err := a.EstimatePreConsumedQuota(c, info)
		require.Error(t, err)
	}
}
