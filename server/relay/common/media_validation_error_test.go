package common

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResolveMediaSlotLabel(t *testing.T) {
	// Mixed [image, audio]: media[2] is the 1st audio (@音频1 / @audio1), NOT image #2.
	require.Equal(t, "第 1 段参考音频（@音频1）", ResolveMediaSlotLabel([]string{"image", "audio"}, 2, "", true))
	require.Equal(t, "Reference audio #1 (@audio1)", ResolveMediaSlotLabel([]string{"image", "audio"}, 2, "", false))

	// Mixed [image, image, video, audio]: media[3] is @视频1, media[4] is @音频1, media[2] is @图片2.
	kinds := []string{"image", "image", "video", "audio"}
	require.Equal(t, "第 2 张参考图（@图片2）", ResolveMediaSlotLabel(kinds, 2, "image", true))
	require.Equal(t, "第 1 个参考视频（@视频1）", ResolveMediaSlotLabel(kinds, 3, "", true))
	require.Equal(t, "第 1 段参考音频（@音频1）", ResolveMediaSlotLabel(kinds, 4, "", true))

	// Frame mode labels.
	require.Equal(t, "首帧参考图", ResolveMediaSlotLabel([]string{"first_frame", "last_frame"}, 1, "image", true))
	require.Equal(t, "尾帧参考图", ResolveMediaSlotLabel([]string{"first_frame", "last_frame"}, 2, "image", true))

	// Historical tasks without saved mediaKinds never guess a wrong @图片2/@音频2.
	require.Equal(t, "第 2 个参考素材（视频或音频）", ResolveMediaSlotLabel(nil, 2, "", true))
	require.NotContains(t, ResolveMediaSlotLabel(nil, 2, "", true), "@图片")
	require.NotContains(t, ResolveMediaSlotLabel(nil, 2, "", true), "@视频")
	require.NotContains(t, ResolveMediaSlotLabel(nil, 2, "", true), "@音频")
	require.Equal(t, "第 1 张参考图（@图片1）", ResolveMediaSlotLabel(nil, 1, "image", true))
	require.Equal(t, "参考图（第 2 个参考素材）", ResolveMediaSlotLabel(nil, 2, "image", true))
}

func TestNormalizeTaskPublicErrorCovers14DayProductionSamples(t *testing.T) {
	cases := []struct {
		name         string
		raw          string
		fallbackCode string
		mediaKinds   []string
		wantZH       string
		wantEN       string
		wantCode     string
	}{
		{
			name:         "wan3_prime_audio_duration_with_kinds",
			raw:          "task failed, code: InvalidParameter , message: Duration should be at most 15s, got 16.747s (media[2], url: )",
			fallbackCode: "InvalidParameter",
			mediaKinds:   []string{"image", "audio"},
			wantZH:       "第 1 段参考音频（@音频1）时长超出上限（当前约 16.7 秒，上限 15 秒），本次未扣费，请裁剪到 15 秒以内后重试",
			wantEN:       "Reference audio #1 (@audio1) duration exceeds the limit (current 16.7s, max 15s); no charge was incurred, please trim to at most 15s and retry",
			wantCode:     "InvalidParameter",
		},
		{
			name:         "wan3_prime_audio_duration_without_kinds",
			raw:          "task failed, code: InvalidParameter , message: Duration should be at most 15s, got 16.747s (media[2], url: )",
			fallbackCode: "InvalidParameter",
			wantZH:       "第 2 个参考素材（视频或音频）时长超出上限（当前约 16.7 秒，上限 15 秒），本次未扣费，请裁剪到 15 秒以内后重试",
			wantEN:       "Reference media #2 (video or audio) duration exceeds the limit (current 16.7s, max 15s); no charge was incurred, please trim to at most 15s and retry",
			wantCode:     "InvalidParameter",
		},
		{
			name:         "wan3_duration_too_short",
			raw:          "Duration should be at least 1s, got 0.966667s (media[4], )",
			fallbackCode: "InvalidParameter",
			mediaKinds:   []string{"image", "image", "video", "audio"},
			wantZH:       "第 1 段参考音频（@音频1）时长过短（当前约 0.97 秒，至少需要 1 秒），本次未扣费，请更换或延长至 1 秒以上后重试",
			wantEN:       "Reference audio #1 (@audio1) duration is too short (current 0.97s, min 1s); no charge was incurred, please use at least 1s and retry",
			wantCode:     "InvalidParameter",
		},
		{
			name:         "wan3_image_res_too_low",
			raw:          "Image resolution must be at least 240x240, got 211x280 (media[1], )",
			fallbackCode: "InvalidParameter",
			mediaKinds:   []string{"image", "audio"},
			wantZH:       "第 1 张参考图（@图片1）分辨率过低（当前 211×280，最低要求 240×240），本次未扣费，请更换更高清的图片后重试",
			wantEN:       "Reference image #1 (@image1) resolution is too low (current 211x280, min 240x240); no charge was incurred, please use a higher-resolution image and retry",
			wantCode:     "invalid_reference_media",
		},
		{
			name:         "wan3_gif_with_kinds",
			raw:          "task failed with status: FAIL, message: Image format gif is not supported. Supported formats: ['jpeg', 'jpg', 'png', 'bmp', 'webp'] (media[1], )",
			fallbackCode: "InvalidParameter",
			mediaKinds:   []string{"image"},
			wantZH:       "第 1 张参考图（@图片1）格式不受支持（不支持 gif），本次未扣费，请转换为 JPG/PNG/WEBP 后重试",
			wantEN:       "Reference image #1 (@image1) format (gif) is not supported; no charge was incurred, please convert to JPG/PNG/WEBP and retry",
			wantCode:     "invalid_reference_media",
		},
		{
			name:         "seedream_pixel_too_high",
			raw:          "The parameter `image` specified in the request are not valid: expected the pixel to be at most 36000000px, but received a 4168x10063px image instead",
			fallbackCode: "InvalidParameter",
			wantZH:       "参考图总像素过高（当前 4168×10063，超过上限 3600 万像素（约 6000×6000）），本次未扣费，请缩小图片分辨率后重试",
			wantEN:       "Reference image has too many pixels (current 4168x10063, max 36000000 px (~6000x6000)); no charge was incurred, please resize and retry",
			wantCode:     "InvalidParameter",
		},
		{
			name:         "seedream_pixel_too_low",
			raw:          "The parameter `image` specified in the request are not valid: expected the pixel to be at least 262144px, but received a 330x400px image instead",
			fallbackCode: "InvalidParameter",
			wantZH:       "参考图分辨率过低（当前 330×400，低于最低要求 262144 像素（约 512×512）），本次未扣费，请更换更高清的图片后重试",
			wantEN:       "Reference image resolution is too low (current 330x400, min 262144 px (~512x512)); no charge was incurred, please use a higher-resolution image and retry",
			wantCode:     "InvalidParameter",
		},
		{
			name:         "seedream_transparent_not_png",
			raw:          "The parameter `image` specified in the request are not valid: transparent background requires a PNG input: png: invalid format: not a PNG file",
			fallbackCode: "InvalidParameter",
			wantZH:       "透明背景生成仅支持 PNG 格式的参考图（当前图片不是 PNG 文件），本次未扣费，请转换为 PNG 后重试",
			wantEN:       "Transparent background requires a PNG reference image; no charge was incurred, please convert the image to PNG and retry",
			wantCode:     "InvalidParameter",
		},
		{
			name:         "seedream_transparent_no_alpha",
			raw:          "The parameter `image` specified in the request are not valid: transparent background requires a PNG input with at least one transparent pixel",
			fallbackCode: "InvalidParameter",
			wantZH:       "透明背景生成要求 PNG 参考图包含透明区域（当前图片不含透明像素），本次未扣费，请更换带透明通道的 PNG 图片后重试",
			wantEN:       "Transparent background requires a PNG reference image with at least one transparent pixel; no charge was incurred, please upload a transparent PNG and retry",
			wantCode:     "InvalidParameter",
		},
		{
			name:         "seedream_image_size_exceeds_30mb",
			raw:          "The parameter `image` specified in the request are not valid: The request failed because the size of the input image (34.16 MiB) exceeds the limit (30 MiB)",
			fallbackCode: "InvalidParameter",
			wantZH:       "参考图文件体积过大（当前 34.16 MiB，超过上限 30 MiB），本次未扣费，请压缩图片后重试",
			wantEN:       "Reference image file size (34.16 MiB) exceeds the limit (30 MiB); no charge was incurred, please compress the image and retry",
			wantCode:     "InvalidParameter",
		},
		{
			name:         "seedream_layer_decomposition",
			raw:          "The parameter `image` specified in the request are not valid: the image content could not be processed for layer decomposition",
			fallbackCode: "InvalidParameter",
			wantZH:       "参考图内容无法进行图层拆分，本次未扣费，请更换主体更清晰的参考图后重试",
			wantEN:       "Reference image could not be processed for layer decomposition; no charge was incurred, please try another image with clearer subjects",
			wantCode:     "InvalidParameter",
		},
		{
			name:         "hy_image_security_rule",
			raw:          "generated image hit security rule",
			wantZH:       "生成图片未通过内容安全审核，本次未扣费，请调整提示词或参考素材后重试",
			wantEN:       "Generated image did not pass content safety checks; no charge was incurred, please adjust your prompt or reference media and retry",
			wantCode:     "content_policy_violation",
		},
		{
			name:         "stored_seedream_502_download",
			raw:          "第 1 张参考图（@图片1）：The parameter `image` specified in the request are not valid: Error while downloading: status code: 502",
			fallbackCode: "InvalidParameter",
			wantZH:       "第 1 张参考图（@图片1）在模型服务拉取时出现临时网络波动（HTTP 502），本次未扣费，请稍后直接重试",
			wantEN:       "Reference image #1 (@image1) hit a temporary network error while upstream fetched it (HTTP 502); no charge was incurred, please retry",
			wantCode:     "media_download_timeout",
		},
		{
			name:     "do_request_failed_upstream",
			raw:      "do request failed: upstream error: do request failed",
			wantZH:   InternalTaskPublicMessage,
			wantEN:   "Upstream service request failed; no charge was incurred, please retry later",
			wantCode: "upstream_error",
		},
		{
			name:     "magi2_model_unavailable",
			raw:      `{"detail":"model_unavailable"}`,
			wantZH:   "当前模型服务暂时不可用，本次未扣费，请稍后重试或切换其他模型",
			wantEN:   "This model service is temporarily unavailable; no charge was incurred, please retry later or switch models",
			wantCode: "model_unavailable",
		},
		{
			name:     "magi2_bare_generation_failed",
			raw:      "Generation failed",
			wantZH:   InternalTaskPublicMessage,
			wantEN:   "Generation failed on the upstream service; no charge was incurred, please retry later",
			wantCode: "upstream_error",
		},
		{
			name:     "h3_gateway_restarted",
			raw:      "Gateway restarted while job was in flight",
			wantZH:   "任务执行期间计算节点临时重启或迁移，本次未扣费，请直接重试",
			wantEN:   "The compute node restarted or migrated during execution; no charge was incurred, please retry",
			wantCode: "provider_restarted",
		},
		{
			name:     "h3_gpu_host_migrated",
			raw:      "GPU host migrated during execution",
			wantZH:   "任务执行期间计算节点临时重启或迁移，本次未扣费，请直接重试",
			wantEN:   "The compute node restarted or migrated during execution; no charge was incurred, please retry",
			wantCode: "provider_restarted",
		},
		{
			name:     "h3_http_404",
			raw:      "HTTP Error 404: Not Found",
			wantZH:   "模型任务状态不存在或已过期，本次未扣费，请重新提交生成",
			wantEN:   "The upstream task could not be found or has expired; no charge was incurred, please submit again",
			wantCode: "task_not_found",
		},
		{
			name:         "managed_audio_429005",
			raw:          `{"request_id":"11111111-2222-3333-4444-555555555555","error":{"code":"429005","message":"concurrency limit reached and queueing disabled","source":"gateway"}}`,
			fallbackCode: "429005",
			wantZH:       CrowdedTaskPublicMessage,
			wantEN:       "The generation channel is currently busy; no charge was incurred, please retry later",
			wantCode:     "upstream_crowded",
		},
		{
			name:         "managed_audio_voice_not_exist",
			raw:          `{"error":{"code":"502001","message":"synthesis failed: speech synthesize service return error: Synthesize error: Synthesize failed: tts failed: voice id not exist","message_zh":"后端服务异常"}}`,
			fallbackCode: "502001",
			wantZH:       "当前选择的音色不存在或已失效，本次未扣费，请重新选择音色后重试",
			wantEN:       "The selected voice does not exist or is no longer available; no charge was incurred, please choose another voice and retry",
			wantCode:     "invalid_voice",
		},
		{
			name:     "lifecycle_submission_interrupted",
			raw:      "Submission interrupted before contacting provider.",
			wantZH:   "请求在提交到模型服务前中断，本次未扣费，请直接重试",
			wantEN:   "The request was interrupted before reaching the model provider; no charge was incurred, please retry",
			wantCode: "submission_interrupted",
		},
		{
			name:     "lifecycle_reconciliation_deadline",
			raw:      "Provider did not confirm acceptance before the reconciliation deadline; the reservation was refunded.",
			wantZH:   "模型服务未在规定时间内确认接收任务，预扣费用已自动退回，请直接重试",
			wantEN:   "The model provider did not confirm acceptance in time; the reservation was refunded, please retry",
			wantCode: "provider_acceptance_timeout",
		},
		{
			name:     "lifecycle_submission_not_started",
			raw:      "The original submission did not start and was not charged. Start a new request with a new Idempotency-Key.",
			wantZH:   "原请求未实际开始且未扣费，请直接重新点击生成",
			wantEN:   "The original submission did not start and was not charged; please submit a new request",
			wantCode: "video_submission_not_started",
		},
		{
			name:         "seedance_missing_image_role",
			raw:          `{"error":{"code":"InvalidParameter","message":"The parameter content specified in the request is not valid: role must be specified for image contents. Request id: 021795665553562"}}`,
			fallbackCode: "InvalidParameter",
			wantZH:       "参考图缺少用途角色设置（首帧/尾帧/参考图），本次未扣费，请重新选择参考模式后重试",
			wantEN:       "Each image input must specify a role (first frame, last frame, or reference); no charge was incurred, please check your mode and retry",
			wantCode:     "InvalidParameter",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.True(t, ShouldNormalizeTaskPublicError(tc.fallbackCode, tc.raw), "ShouldNormalizeTaskPublicError must match")

			gotZH, codeZH := NormalizeTaskPublicErrorWithMediaKinds(tc.raw, tc.fallbackCode, tc.mediaKinds)
			require.Equal(t, tc.wantZH, gotZH)
			require.Equal(t, tc.wantCode, codeZH)

			// Idempotency check.
			againZH, _ := NormalizeTaskPublicErrorWithMediaKinds(gotZH, "", tc.mediaKinds)
			require.Equal(t, gotZH, againZH, "normalization must be idempotent")

			gotEN, codeEN := NormalizeTaskPublicErrorForLang(tc.raw, tc.fallbackCode, tc.mediaKinds, false)
			require.Equal(t, tc.wantEN, gotEN)
			require.Equal(t, tc.wantCode, codeEN)

			// English idempotency check (must never lose slot prefix or mix Chinese into en output).
			againEN, _ := NormalizeTaskPublicErrorForLang(gotEN, "", tc.mediaKinds, false)
			require.Equal(t, gotEN, againEN, "English normalization must be idempotent")
		})
	}

	// English layer decomposition with slot anchor must stay idempotent without dropping #2.
	enLayer := "Reference image #2 (@image2) could not be processed for layer decomposition; no charge was incurred, please try another image with clearer subjects"
	againLayer, _ := NormalizeTaskPublicErrorForLang(enLayer, "", nil, false)
	require.Equal(t, enLayer, againLayer)

	// Boundary seconds must never round onto the limit bound (e.g. 0.998 -> 0.998, 15.04 -> 15.04).
	boundShort, _ := NormalizeTaskPublicErrorWithMediaKinds("Duration should be at least 1s, got 0.998s (media[1], )", "InvalidParameter", []string{"audio"})
	require.Contains(t, boundShort, "0.998")
	boundLong, _ := NormalizeTaskPublicErrorWithMediaKinds("Duration should be at most 15s, got 15.04s (media[1], )", "InvalidParameter", []string{"audio"})
	require.Contains(t, boundLong, "15.04")

	// Output delivery 502 must not be blamed on reference image download.
	out502, _ := NormalizeTaskPublicErrorWithMediaKinds("Error while downloading video result: status code: 502", "", nil)
	require.NotContains(t, out502, "参考图")
}

func TestLocalizeMediaValidationError(t *testing.T) {
	zhCases := []struct {
		raw      string
		contains string
	}{
		{"wan3.0-video duration must be between 3 and 15 seconds", "3–15 秒"},
		{"wan3.0-video supports 480p, 720p or 1080p", "480P、720P 或 1080P"},
		{"unsupported wan3.0-video ratio", "画幅比例不受 Wan 3.0 支持"},
		{"too many Wan 3 reference_audio items", "参考音频数量超过上限"},
		{"last frame requires first frame", "必须同时提供首帧图片"},
		{"frame and reference modes cannot be mixed", "首尾帧模式不能与参考素材同时混用"},
		{"VOD Wan does not document seed support", "暂不支持固定随机种子"},
		{"duration must be between 4 and 12 seconds", "4–12 秒"},
		{"video resolution is not supported", "不支持所选分辨率"},
		{"audio generation is not supported", "不支持生成音频"},
		{"draft mode does not support reference videos", "草稿模式暂不支持传入参考视频"},
		{"this frame task requires ratio adaptive", "自适应（adaptive）"},
		{"web_search requires a text-only request", "仅支持纯文生视频"},
		{"edit requires a reference video, ratio adaptive, and duration -1", "视频编辑模式"},
		{"reference audio 1 is 18.250 seconds; use audio between 2 and 15 seconds", "第 1 段参考音频（@音频1）"},
		{"reference audio 2 exceeds the model's 15728640 byte limit", "第 2 段参考音频（@音频2）"},
		{"reference audio is 21.500 seconds in total; this model accepts at most 15 seconds of reference audio", "参考音频总时长超出上限"},
		{"duration is outside the model's configured range (5-15s, whole seconds)", "5–15 秒之间且为整数秒"},
		{"reference video #2 duration is 18.40s; must be between 2 and 15 seconds", "第 2 个参考视频（@视频2）"},
		{"reference audio #1 exceeds the size limit (max 15 MB)", "第 1 段参考音频（@音频1）"},
		{"reference video #2 cannot be read: unexpected EOF", "第 2 个参考视频（@视频2）无法读取"},
		{"reference videos must total at most 15 seconds", "参考视频总时长超出上限"},
		{"generate_audio is not supported by fal H3", "音频生成开关"},
		{"tools is not supported", "联网搜索/扩展工具（tools）"},
		{"tokenhub kling image-to-video accepts a single first frame image", "仅支持 1 张首帧图片"},
		{"music input must not exceed 2000 characters; lyrics must not exceed 3500 characters", "2000 字"},
		{"prompt is required", "请先输入提示词"},
	}

	for _, tc := range zhCases {
		t.Run(tc.raw, func(t *testing.T) {
			got, ok := LocalizeMediaValidationError("invalid_video_parameters", tc.raw, true)
			require.True(t, ok, "expected zh localization for: %s", tc.raw)
			require.Contains(t, got, tc.contains)
			// English callers keep the clean English validator message untouched.
			_, enChanged := LocalizeMediaValidationError("invalid_video_parameters", tc.raw, false)
			require.False(t, enChanged, "local English validation should stay untouched for en callers: %s", tc.raw)
		})
	}

	// Text-model "tools is not supported for this chat model" must NOT match Seedance's exact "tools is not supported".
	_, chatToolsMatched := LocalizeMediaValidationError("invalid_request_error", "tools is not supported for this chat model", true)
	require.False(t, chatToolsMatched)

	// Never treat uncertain transport errors as deterministic validation rejections.
	_, ok := LocalizeMediaValidationError("vod_music_result_unknown", "do request failed: upstream error: context canceled", true)
	require.False(t, ok)
	_, ok = LocalizeMediaValidationError("vod_music_result_unknown", "do request failed: upstream error: context canceled", false)
	require.False(t, ok)
}

func TestFormatUpstreamImageReferenceErrorCoversMultiImageWithoutURL(t *testing.T) {
	// Multi-image request where upstream did not echo the URL (matchedSlot == nil).
	slots := []ReferenceMediaSlot{
		{Kind: "image", Ordinal: 1, URLs: []string{"https://example.com/1.png"}},
		{Kind: "image", Ordinal: 2, URLs: []string{"https://example.com/2.png"}},
	}
	raw := "The parameter `image` specified in the request are not valid: expected the pixel to be at most 36000000px, but received a 4168x10063px image instead"
	msg, code, ok := FormatUpstreamImageReferenceError("InvalidParameter", raw, slots, true)
	require.True(t, ok)
	require.Equal(t, "InvalidParameter", code)
	require.Contains(t, msg, "4168×10063")
	require.Contains(t, msg, "3600 万像素")
	require.False(t, strings.Contains(msg, "@图片1"), "must not guess slot #1 on multi-image request without echoed URL")
}
