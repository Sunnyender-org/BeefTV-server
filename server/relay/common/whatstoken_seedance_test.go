package common

import (
	core "github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestWhatsTokenSeedanceMeasuredLimits(t *testing.T) {
	off, on := false, true
	for _, tc := range []struct {
		name, host, model, resolution string
		audio                         *bool
		allowed                       bool
	}{
		{"self 480", "https://www.whatstoken.ai", "seedance-2.0-self-developed", "480p", nil, false},
		{"nsfw self 480", "https://whatstoken.ai", "seedance-2.0-self-developed-NSFW", "480p", &off, false},
		{"self 720 mute", "https://whatstoken.ai", "seedance-2.0-self-developed", "720p", &off, true},
		{"aicc 480", "https://whatstoken.ai", "seedance-2.0-aicc", "480p", &off, true},
		{"proxy mute", "https://whatstoken.ai", "seedance-2.0-proxy", "720p", &off, false},
		{"proxy audio", "https://whatstoken.ai", "seedance-2.0-proxy", "720p", &on, true},
		{"proxy omitted audio", "https://whatstoken.ai", "seedance-2.0-proxy", "720p", nil, true},
		{"different host", "https://whatstoken.ai.evil.example", "seedance-2.0-proxy", "720p", &off, true},
		{"different model", "https://whatstoken.ai", "seedance-2.0", "480p", &off, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := WhatsTokenSeedanceRequestError(tc.host, tc.model, tc.resolution, tc.audio)
			require.Equal(t, tc.allowed, err == nil)
		})
	}
}

func TestOfficialRelayPricedResolutionsAndTransparentRequests(t *testing.T) {
	const sample = `{"resolution":"480p","duration":5,"ratio":"16:9","generate_audio":false,"content":[{"type":"text","text":"portrait"},{"type":"image_url","image_url":{"url":"https://example.test/adult.jpg"},"role":"reference_image"}]}`
	for _, tc := range []struct {
		name    string
		change  func(map[string]any)
		allowed bool
	}{
		{"verified", func(m map[string]any) {}, true},
		{"720p", func(m map[string]any) { m["resolution"] = "720p" }, true},
		{"1080p", func(m map[string]any) { m["resolution"] = "1080p" }, false},
		{"longer", func(m map[string]any) { m["duration"] = 10 }, true},
		{"automatic", func(m map[string]any) { m["duration"] = -1 }, true},
		{"omitted audio", func(m map[string]any) { delete(m, "generate_audio") }, true},
		{"audio", func(m map[string]any) { m["generate_audio"] = true }, true},
		{"ratio", func(m map[string]any) { m["ratio"] = "9:16" }, true},
		{"first frame", func(m map[string]any) { m["content"].([]any)[1].(map[string]any)["role"] = "first_frame" }, true},
		{"extra image", func(m map[string]any) { m["content"] = append(m["content"].([]any), m["content"].([]any)[1]) }, true},
		{"no image", func(m map[string]any) { m["content"] = m["content"].([]any)[:1] }, true},
		{"video", func(m map[string]any) {
			m["content"] = append(m["content"].([]any), map[string]any{"type": "video_url", "video_url": map[string]any{"url": "https://example.test/reference.mp4"}, "role": "reference_video"})
		}, true},
		{"asset", func(m map[string]any) {
			m["content"].([]any)[1].(map[string]any)["image_url"].(map[string]any)["url"] = "asset://private"
		}, false},
		{"extra option", func(m map[string]any) { m["return_last_frame"] = true }, true},
		{"caller callback", func(m map[string]any) { m["callback_url"] = "https://customer.test/hook" }, false},
		{"managed callback", func(m map[string]any) { m["callback_url"] = "https://gateway.test/hook" }, true},
		{"metadata precedence", func(m map[string]any) { m["metadata"] = map[string]any{"resolution": "1080p", "generate_audio": true} }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var raw map[string]any
			require.NoError(t, core.UnmarshalJsonStr(sample, &raw))
			tc.change(raw)
			eff, err := ParseSeedanceEffective(raw)
			require.NoError(t, err)
			err = WhatsTokenOfficialRelayRequestError("https://www.whatstoken.ai", "seedance-2.5-official-relay", eff, "https://gateway.test/hook")
			require.Equal(t, tc.allowed, err == nil)
			require.NoError(t, WhatsTokenOfficialRelayRequestError("https://ark.cn-beijing.volces.com", "seedance-2.5-official-relay", eff, ""))
			require.NoError(t, WhatsTokenOfficialRelayRequestError("https://www.whatstoken.ai", "seedance-2.5", eff, ""))
		})
	}
}

func TestOfficialRelayFirstFrameUsesNormalParameters(t *testing.T) {
	const sample = `{"resolution":"480p","duration":6,"ratio":"adaptive","generate_audio":true,"watermark":false,"content":[{"type":"image_url","image_url":{"url":"https://example.test/adult.jpg"},"role":"first_frame"}]}`
	for _, tc := range []struct {
		name    string
		change  func(map[string]any)
		allowed bool
	}{
		{"verified", func(m map[string]any) {}, true},
		{"other duration", func(m map[string]any) { m["duration"] = 5 }, true},
		{"other ratio", func(m map[string]any) { m["ratio"] = "16:9" }, true},
		{"silent", func(m map[string]any) { m["generate_audio"] = false }, true},
		{"watermark", func(m map[string]any) { m["watermark"] = true }, true},
		{"omitted watermark", func(m map[string]any) { delete(m, "watermark") }, true},
		{"other role", func(m map[string]any) { m["content"].([]any)[0].(map[string]any)["role"] = "reference_image" }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var raw map[string]any
			require.NoError(t, core.UnmarshalJsonStr(sample, &raw))
			tc.change(raw)
			eff, err := ParseSeedanceEffective(raw)
			require.NoError(t, err)
			require.Equal(t, tc.allowed, WhatsTokenOfficialRelayRequestError("https://www.whatstoken.ai", "seedance-2.5-official-relay", eff, "") == nil)
		})
	}
}

func TestParseWhatsTokenPollRejectionAndSanitizeReason(t *testing.T) {
	for _, tc := range []struct {
		name, code, msg      string
		wantOK               bool
		wantCode, wantReason string
	}{
		{
			name:       "text moderation code",
			code:       "InputTextSensitiveContentDetected",
			msg:        "Input text did not pass moderation",
			wantOK:     true,
			wantCode:   "InputTextSensitiveContentDetected",
			wantReason: "Input text did not pass moderation",
		},
		{
			name:       "image moderation policy violation",
			code:       "InputImageSensitiveContentDetected.PolicyViolation",
			msg:        "The request failed because the input image may contain sensitive information.",
			wantOK:     true,
			wantCode:   "InputImageSensitiveContentDetected.PolicyViolation",
			wantReason: "The request failed because the input image may contain sensitive information.",
		},
		{
			name:       "plain unsupported media format",
			code:       "",
			msg:        "[Unsupported media format.] get image info: tos: request error:  Message=Input image file may be corrupted, RequestID=75fa9ae0, EC=0022-00000005",
			wantOK:     true,
			wantCode:   "unsupported_media_format",
			wantReason: "[Unsupported media format.] get image info: tos: request error:  Message=Input image file may be corrupted, RequestID=75fa9ae0, EC=0022-00000005",
		},
		{
			name:       "plain media process timeout strips capability url",
			code:       "",
			msg:        "素材处理超时(180s): https://images.beefapi.com/o/AQZlQz3CNg_bgKA7XsQPzAjKAAAAAGrTjXAB.k1.9H6hBf4NP4IJvDwIUGpRJMbI9s70hjyac1hx-WFtsnA/video.mp4",
			wantOK:     true,
			wantCode:   "media_process_timeout",
			wantReason: "素材处理超时(180s)",
		},
		{
			name:       "fullwidth colon glued capability url is stripped",
			code:       "",
			msg:        "素材处理超时(180s)：https://images.beefapi.com/o/AQZlQz3CNg_bgKA7XsQPzAjKAAAAAGrTjXAB.k1.9H6hBf4NP4IJvDwIUGpRJMbI9s70hjyac1hx-WFtsnA/video.mp4",
			wantOK:     true,
			wantCode:   "media_process_timeout",
			wantReason: "素材处理超时(180s)",
		},
		{
			name:       "escaped slash capability url is stripped",
			code:       "400",
			msg:        `素材处理超时(180s): https:\/\/images.beefapi.com\/o\/AQZlQz3CNg_bgKA7XsQPzAjKAAAAAGrTjXAB.k1.9H6hBf4NP4IJvDwIUGpRJMbI9s70hjyac1hx-WFtsnA\/video.mp4`,
			wantOK:     true,
			wantCode:   "400",
			wantReason: "素材处理超时(180s)",
		},
		{
			name:       "plain media convert height failure",
			code:       "",
			msg:        "素材转换失败: Height must be between 300px and 6000px.",
			wantOK:     true,
			wantCode:   "media_convert_failed",
			wantReason: "素材转换失败: Height must be between 300px and 6000px.",
		},
		{
			name:       "upstream create failed prefix",
			code:       "",
			msg:        "上游创建任务失败：The parameter 'duration' specified in the request is not valid.",
			wantOK:     true,
			wantCode:   "upstream_create_failed",
			wantReason: "上游创建任务失败：The parameter 'duration' specified in the request is not valid.",
		},
		{
			name:     "non-terminal task not found",
			code:     "InvalidParameter",
			msg:      "task not found",
			wantOK:   false,
			wantCode: "",
		},
		{
			name:     "non-terminal balance error",
			code:     "InsufficientBalance",
			msg:      "余额不足",
			wantOK:   false,
			wantCode: "",
		},
		{
			name:       "volcengine 50412 content risk code is terminal",
			code:       "50412",
			msg:        "The request failed because the input image may contain sensitive information.",
			wantOK:     true,
			wantCode:   "50412",
			wantReason: "The request failed because the input image may contain sensitive information.",
		},
		{
			name:     "http 500 quoting rejection phrase is non-terminal",
			code:     "500",
			msg:      "The request failed because the input image may contain sensitive information.",
			wantOK:   false,
			wantCode: "",
		},
		{
			name:     "non-terminal rate limit quoting rejection phrase",
			code:     "TooManyRequests",
			msg:      "retry later; upstream said [Unsupported media format.]",
			wantOK:   false,
			wantCode: "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, reason, ok := ParseWhatsTokenPollRejection(tc.code, "", tc.msg)
			require.Equal(t, tc.wantOK, ok)
			require.Equal(t, tc.wantCode, code)
			if tc.wantOK {
				require.Equal(t, tc.wantReason, reason)
				require.NotContains(t, reason, "images.beefapi.com")
				require.NotContains(t, reason, "://")
				require.NotContains(t, reason, "/o/")
				require.NotContains(t, reason, "http")
			}
		})
	}
}
