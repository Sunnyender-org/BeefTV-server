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
			name:     "hy_image_security_rule",
			raw:      "generated image hit security rule",
			wantZH:   "生成图片未通过内容安全审核，本次未扣费，请调整提示词或参考素材后重试",
			wantEN:   "Generated image did not pass content safety checks; no charge was incurred, please adjust your prompt or reference media and retry",
			wantCode: "content_policy_violation",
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
		{
			name:         "happywan_media4_image_dimensions_0based",
			raw:          "task failed, code: InvalidParameter , message: media[4]: Media dimensions are outside the supported range",
			fallbackCode: "InvalidParameter",
			mediaKinds:   []string{"image", "image", "image", "image", "image", "image", "image", "video"},
			wantZH:       "第 5 张参考图（@图片5）尺寸超出模型支持范围（单边像素需在 240–8000 之间，且长宽比不超过 8:1），本次未扣费，请调整该图片分辨率或裁切比例后重试",
			wantEN:       "Reference image #5 (@image5) pixel dimensions are out of range (each side must be 240–8000 px with aspect ratio <= 8:1); no charge was incurred, please resize or crop the image and retry",
			wantCode:     "invalid_reference_media",
		},
		{
			name:         "happywan_media1_video_dimensions_0based",
			raw:          "media[1]: Media dimensions are outside the supported range",
			fallbackCode: "InvalidParameter",
			mediaKinds:   []string{"image", "video"},
			wantZH:       "第 1 个参考视频（@视频1）画面尺寸超出模型支持范围（单边像素需在 240–4096 之间，且长宽比不超过 8:1），本次未扣费，请调整该视频分辨率或裁切比例后重试",
			wantEN:       "Reference video #1 (@video1) video frame dimensions are out of range (each side must be 240–4096 px with aspect ratio <= 8:1); no charge was incurred, please resize or crop the video and retry",
			wantCode:     "invalid_reference_media",
		},
		{
			name:         "happywan_dimensions_without_kinds",
			raw:          "media[0]: Media dimensions are outside the supported range",
			fallbackCode: "InvalidParameter",
			wantZH:       "第 1 个参考素材尺寸超出模型支持范围（图片单边需 240–8000 像素、视频单边需 240–4096 像素，且长宽比不超过 8:1），本次未扣费，请调整该素材分辨率或比例后重试",
			wantEN:       "Reference media #1 pixel dimensions are out of range (images: 240–8000 px per side, videos: 240–4096 px per side, aspect ratio <= 8:1); no charge was incurred, please resize or crop the media and retry",
			wantCode:     "invalid_reference_media",
		},
		{
			name:         "happywan_aspect_ratio_exceeds_8_to_1",
			raw:          "task failed, code: InvalidParameter , message: media[0]: Media aspect ratio exceeds 8:1",
			fallbackCode: "InvalidParameter",
			mediaKinds:   []string{"first_frame"},
			wantZH:       "首帧参考图长宽比超出上限（最大支持 8:1），本次未扣费，请裁切或调整该素材比例后重试",
			wantEN:       "First frame image aspect ratio is beyond the 8:1 limit; no charge was incurred, please crop or resize the media and retry",
			wantCode:     "invalid_reference_media",
		},
		{
			name:         "happywan_audio_duration_range",
			raw:          "task failed, code: InvalidParameter , message: media[2]: Audio duration must be 2 to 45 seconds",
			fallbackCode: "InvalidParameter",
			mediaKinds:   []string{"image", "image", "audio"},
			wantZH:       "第 1 段参考音频（@音频1）时长不符合要求（需在 2–45 秒之间），本次未扣费，请裁剪或更换该素材后重试",
			wantEN:       "Reference audio #1 (@audio1) duration must stay within 2–45 seconds; no charge was incurred, please trim or replace it and retry",
			wantCode:     "InvalidParameter",
		},
		{
			name:         "happywan_unreadable_file_header",
			raw:          "task failed, code: InvalidParameter , message: media[0]: Cannot determine media file type from file header",
			fallbackCode: "InvalidParameter",
			mediaKinds:   []string{"image"},
			wantZH:       "第 1 张参考图（@图片1）文件格式无法识别或不受支持，本次未扣费，请转换为 JPG/PNG/WEBP 后重新上传重试",
			wantEN:       "Reference image #1 (@image1) file format is unreadable or unsupported; no charge was incurred, please convert it to JPG/PNG/WEBP and retry",
			wantCode:     "invalid_reference_media",
		},
		{
			name:         "happywan_unable_to_inspect_media",
			raw:          "Unable to inspect media[1]",
			fallbackCode: "InvalidParameter",
			mediaKinds:   []string{"image", "video"},
			wantZH:       "第 1 个参考视频（@视频1）无法读取或链接已失效，本次未扣费，请检查素材并重新上传后重试",
			wantEN:       "Reference video #1 (@video1) could not be read by upstream or its link expired; no charge was incurred, please re-upload the media and retry",
			wantCode:     "media_download_failed",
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

	// Bare output-duration errors without HappyWan media[N]: prefix must not be
	// misattributed to reference video/audio media.
	bareDur := "Video duration must be 2 to 10 seconds"
	require.False(t, ShouldNormalizeTaskPublicError("InvalidParameter", bareDur))
	_, matchedZH := LocalizeMediaValidationError("InvalidParameter", bareDur, true)
	require.False(t, matchedZH)
	_, matchedEN := LocalizeMediaValidationError("InvalidParameter", bareDur, false)
	require.False(t, matchedEN)
	gotBareZH, _ := NormalizeTaskPublicErrorForLang(bareDur, "InvalidParameter", nil, true)
	require.Equal(t, bareDur, gotBareZH)
	gotBareEN, _ := NormalizeTaskPublicErrorForLang(bareDur, "InvalidParameter", nil, false)
	require.Equal(t, bareDur, gotBareEN)

	// Proxy-wrapped status_code=400 prefix still resolves 0-based HappyWan media[N]: slot.
	wrappedDur, ok := LocalizeMediaValidationError("InvalidParameter", "status_code=400, media[2]: Audio duration must be 2 to 45 seconds", true)
	require.True(t, ok)
	require.Contains(t, wrappedDur, "参考音频（第 3 个参考素材）")
	require.Contains(t, wrappedDur, "2–45 秒")

	// Unknown-kind HappyWan unreadable file header keeps clean Chinese spacing.
	unknownFmt, _ := NormalizeTaskPublicErrorForLang("media[0]: Cannot determine media file type from file header", "InvalidParameter", nil, true)
	require.Contains(t, unknownFmt, "请转换为常见格式（图片 JPG/PNG/WEBP、视频 MP4/MOV、音频 MP3/WAV）后重新上传重试")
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
		{"happywan duration must be -1 or between 2 and 45 seconds", "自动（-1）或在 2–45 秒之间"},
		{"happywan supports 480p, 720p or 1080p", "HappyWan 仅支持 480P、720P 或 1080P"},
		{"unsupported happywan ratio", "画幅比例不受 HappyWan 支持"},
		{"unsupported happywan size", "输出尺寸不受 HappyWan 支持"},
		{"too many happywan reference_image items", "参考图片数量超过上限"},
		{"happywan edit task requires duration -1", "视频编辑模式仅支持自动时长（-1）"},
		{"happywan edit task requires at least one reference_video", "至少传入 1 段参考视频"},
		{"happywan edit task requires ratio adaptive", "自适应（adaptive）"},
		{"happywan extend task accepts only reference_video media", "视频续写模式仅支持传入参考视频"},
		{"happywan extend task requires ratio adaptive", "视频续写模式要求画幅比例"},
		{"happywan reference task requires at least one reference media item", "至少需要传入 1 个参考素材"},
		{"happywan requires at least prompt or media", "至少需要提供提示词或参考素材"},
		{"happywan output_format must be mp4 or mov", "仅支持 mp4 或 mov 输出格式"},
		{"happywan image_to_video accepts at most two frame images", "最多支持 2 张图片"},
		{"happywan image_to_video requires first_frame and/or last_frame images", "需要提供首帧或尾帧图片"},
		{"happywan reference/edit/extend mode cannot use frame roles", "不支持设置首尾帧角色"},
		{"happywan text_to_video does not accept media", "文生视频模式不能附带参考素材"},
		{"happywan operation and references disagree", "生成模式与参考素材不匹配"},
		{"unsupported happywan operation", "不支持当前生成模式"},
		{"happywan frame-guided tasks require reference_task_type auto", "任务类型参数与当前模式不匹配"},
		{"unsupported happywan media URL", "参考素材链接或格式无效"},
		{"supply happywan media once", "请勿在同一次请求中重复传入"},
		{"reference video exceeds 200 MiB limit", "最大 200 MB"},
		{"reference video metadata could not be verified", "参考视频文件信息校验失败"},
		{"happywan supports 480p, 720p or 1080p; 4K requires happywan-prime", "仅限 happywan-prime"},
		{"happywan-prime supports 480p, 720p, 1080p or 4k", "4K 分辨率"},
		{"dynamic_range must be a string", "dynamic_range"},
		{"happywan dynamic_range must be sdr or hdr", "dynamic_range"},
		{"happywan dynamic_range hdr is only supported on happywan-prime at 4K resolution", "happywan-prime 模型的 4K 分辨率"},
		{"happywan 4K only supports mp4 output_format", "仅支持 mp4"},
		{"happywan UHD ratio requires 4K resolution on happywan-prime", "UHD / DCI"},
		{"happywan DCI ratio requires 4K resolution on happywan-prime", "UHD / DCI"},
		{"happywan image_to_video does not support UHD or DCI ratio", "首尾帧图生视频不支持 UHD / DCI"},
		{"wan3.0-video does not support dynamic_range", "万相 Wan 3.0 暂不支持 dynamic_range"},
		{"unsupported happywan size", "happywan-prime 另支持 4K"},
		{"unsupported video parameter prompt_expansion_mode", "提示词增强"},
		{"unsupported video parameter damage_level", "画面风格强度"},
		{"unsupported video parameter middle_frame_time", "中间帧时间"},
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

func TestNormalizeH3SGLangMediaErrorAndGatewayWrappers(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		wantZH   string
		wantEN   string
		wantCode string
	}{
		{
			name:     "ref_image_ratio_with_dimensions_wrapped",
			raw:      `Upstream HTTP error (HTTP 400): {"detail":"reference image ratio must be within the inclusive range 1:4 to 4:1, got 400x2000"}`,
			wantZH:   "参考图比例过长或过扁（当前 400×2000 像素，约 1:5，需在 1:4 到 4:1 之间），本次未扣费，请裁剪图片比例后重试",
			wantEN:   "Reference image aspect ratio is out of range (current 400×2000 px, about 1:5; must be between 1:4 and 4:1). You were not charged. Please crop the image and retry",
			wantCode: "invalid_reference_media",
		},
		{
			name:     "ref_image_ratio_bare_json",
			raw:      `{"detail":"reference image ratio must be within the inclusive range 1:4 to 4:1"}`,
			wantZH:   "参考图比例过长或过扁（需在 1:4 到 4:1 之间），本次未扣费，请裁剪图片比例后重试",
			wantEN:   "Reference image aspect ratio is out of range (must be between 1:4 and 4:1). You were not charged. Please crop the image and retry",
			wantCode: "invalid_reference_media",
		},
		{
			name:     "adapt_shape_ratio_wrapped",
			raw:      `Upstream HTTP error (HTTP 400): {"detail":"adapt_shape_v1 ratio must be within the inclusive range 1:4 to 4:1, got 1:5"}`,
			wantZH:   "参考图或所选画面比例太细长或太扁（当前 1:5，需在 1:4 到 4:1 之间），本次未扣费，请裁剪图片或换个画面比例后重试",
			wantEN:   "Reference image or selected aspect ratio is out of range (current 1:5; must be between 1:4 and 4:1). You were not charged. Please crop the image or choose another aspect ratio and retry",
			wantCode: "invalid_reference_media",
		},
		{
			name:     "no_usable_display_geometry",
			raw:      `Upstream HTTP error (HTTP 400): {"detail":"conditions[0] has no usable display geometry"}`,
			wantZH:   "无法识别参考图或参考视频的画面尺寸（文件可能已损坏或格式不支持），本次未扣费，请重新导出为标准 JPG/PNG 图片或 MP4 视频后重试",
			wantEN:   "Could not read reference image or video dimensions (the file may be damaged or unsupported). You were not charged. Please re-export as standard JPG/PNG or MP4 and retry",
			wantCode: "invalid_reference_media",
		},
		{
			name:     "ref_image_non_positive_dimensions",
			raw:      `Upstream HTTP error (HTTP 400): {"detail":"reference image width and height must be positive finite numbers"}`,
			wantZH:   "无法识别参考图或参考视频的画面尺寸（文件可能已损坏或格式不支持），本次未扣费，请重新导出为标准 JPG/PNG 图片或 MP4 视频后重试",
			wantEN:   "Could not read reference image or video dimensions (the file may be damaged or unsupported). You were not charged. Please re-export as standard JPG/PNG or MP4 and retry",
			wantCode: "invalid_reference_media",
		},
		{
			name:     "audio_duration_out_of_range_with_got",
			raw:      `Upstream HTTP error (HTTP 400): {"detail":"audio reference duration must be in [1.0, 15.0] seconds, got 18.75"}`,
			wantZH:   "参考音频时长不符合要求（当前约 18.75 秒，需在 1–15 秒之间），本次未扣费，请裁剪或更换音频后重试",
			wantEN:   "Reference audio duration is out of range (current 18.75s, must be 1–15s). You were not charged. Please trim or replace the audio and retry",
			wantCode: "InvalidParameter",
		},
		{
			name:     "audio_duration_out_of_range_without_got",
			raw:      `{"detail":"audio reference duration must be in [2, 10] seconds"}`,
			wantZH:   "参考音频时长不符合要求（需在 2–10 秒之间），本次未扣费，请裁剪或更换音频后重试",
			wantEN:   "Reference audio duration is out of range (must be 2–10s). You were not charged. Please trim or replace the audio and retry",
			wantCode: "InvalidParameter",
		},
		{
			name:     "audio_no_positive_duration",
			raw:      `Upstream HTTP error (HTTP 400): {"detail":"audio reference has no positive probed duration"}`,
			wantZH:   "参考音频无法读取时长（文件可能损坏或里面没有声音），本次未扣费，请重新导出为 MP3/WAV 格式后重试（请勿直接改文件后缀）",
			wantEN:   "Reference audio has no readable duration (the file may be damaged or contain no sound). You were not charged. Please re-export as MP3/WAV and retry",
			wantCode: "invalid_reference_media",
		},
		{
			name:     "conditions_no_usable_audio_duration",
			raw:      `Upstream HTTP error (HTTP 400): {"detail":"conditions[1] has no usable audio duration"}`,
			wantZH:   "参考音频无法读取时长（文件可能损坏或里面没有声音），本次未扣费，请重新导出为 MP3/WAV 格式后重试（请勿直接改文件后缀）",
			wantEN:   "Reference audio has no readable duration (the file may be damaged or contain no sound). You were not charged. Please re-export as MP3/WAV and retry",
			wantCode: "invalid_reference_media",
		},
		{
			name:     "start_time_exceeds_video_duration",
			raw:      `Upstream HTTP error (HTTP 400): {"detail":"conditions[0].start_time_seconds must be less than the video duration 5.5, got 6.0"}`,
			wantZH:   "参考视频的起始截取时间超出素材总时长（当前设为 6 秒，素材总长约 5.5 秒，需小于 5.5 秒），本次未扣费，请调小起始时间后重试",
			wantEN:   "Reference video start time exceeds media duration (current 6s, total 5.5s). You were not charged. Please lower the start time and retry",
			wantCode: "InvalidParameter",
		},
		{
			name:     "start_time_exceeds_soundtrack_duration",
			raw:      `Upstream HTTP error (HTTP 400): {"detail":"conditions[0].start_time_seconds must be less than the soundtrack duration 3.25, got 4.5"}`,
			wantZH:   "参考音频的起始截取时间超出素材总时长（当前设为 4.5 秒，素材总长约 3.25 秒，需小于 3.25 秒），本次未扣费，请调小起始时间后重试",
			wantEN:   "Reference audio start time exceeds media duration (current 4.5s, total 3.25s). You were not charged. Please lower the start time and retry",
			wantCode: "InvalidParameter",
		},
		{
			name:     "start_time_requires_positive_video_duration",
			raw:      `Upstream HTTP error (HTTP 400): {"detail":"conditions[0].start_time_seconds requires a video with a positive probed duration"}`,
			wantZH:   "参考视频无法读取有效时长，无法按起始时间截取，本次未扣费，请重新导出为标准 MP4 视频后重试",
			wantEN:   "Reference video has no readable duration for start-time trimming. You were not charged. Please re-export as standard MP4 and retry",
			wantCode: "invalid_reference_media",
		},
		{
			name:     "fl2va_keyframe_count",
			raw:      `Upstream HTTP error (HTTP 400): {"detail":"fl2va requires one or two keyframe materials, got 0"}`,
			wantZH:   "首尾帧生成需要 1 张（首帧）或 2 张（首帧+尾帧）参考图，本次未扣费，请保留 1 张或 2 张参考图后重试",
			wantEN:   "First/last frame generation requires 1 (first frame) or 2 (first + last frame) reference images. You were not charged. Please keep 1 or 2 images and retry",
			wantCode: "InvalidParameter",
		},
		{
			name:     "frame_index_out_of_range",
			raw:      `Upstream HTTP error (HTTP 400): {"detail":"conditions[0].frame_index must be -1 or in [0, 121)"}`,
			wantZH:   "参考图指定出现的位置超出了当前视频时长，本次未扣费，请把位置/时间往回调小后重试",
			wantEN:   "The specified reference frame position is past the end of the target video. You were not charged. Please choose an earlier position and retry",
			wantCode: "InvalidParameter",
		},
		{
			name:     "gateway_download_403_image",
			raw:      `Failed to download reference image (HTTP 403): AccessDenied`,
			wantZH:   "参考图暂时读取不到（可能是上传状态已过期或无访问权限），本次未扣费，请重新上传这张图片后重试（错误码：403）",
			wantEN:   "The reference image could not be accessed (the upload may have expired or lack permission). You were not charged. Please re-upload it and retry (code 403)",
			wantCode: "media_download_failed",
		},
		{
			name:     "gateway_download_404_video",
			raw:      `Failed to download reference video (HTTP 404): NoSuchKey`,
			wantZH:   "参考视频暂时读取不到（可能是上传状态已过期或无访问权限），本次未扣费，请重新上传这段视频后重试（错误码：404）",
			wantEN:   "The reference video could not be accessed (the upload may have expired or lack permission). You were not charged. Please re-upload it and retry (code 404)",
			wantCode: "media_download_failed",
		},
		{
			name:     "gateway_download_408_image",
			raw:      `Failed to download reference image (HTTP 408): Request Timeout`,
			wantZH:   "读取参考图时出现临时网络波动，不用改素材，本次未扣费，请等几秒后直接重试（错误码：408）",
			wantEN:   "A temporary error occurred while reading the reference image. You were not charged. Please retry in a few seconds (code 408)",
			wantCode: "media_download_timeout",
		},
		{
			name:     "gateway_download_502_audio",
			raw:      `Failed to download reference audio (HTTP 502): Bad Gateway`,
			wantZH:   "读取参考音频时出现临时网络波动，不用改素材，本次未扣费，请等几秒后直接重试（错误码：502）",
			wantEN:   "A temporary network error occurred while reading the reference audio. You were not charged. Please retry in a few seconds (code 502)",
			wantCode: "media_download_timeout",
		},
		{
			name:     "gateway_max_input_bytes_video",
			raw:      `Reference video exceeds max_input_bytes (104857600)`,
			wantZH:   "参考视频文件体积超出上限（最大 100 MB），本次未扣费，请压缩后重试",
			wantEN:   "Reference video file size exceeds the limit (max 100 MB). You were not charged. Please compress it and retry",
			wantCode: "InvalidParameter",
		},
		{
			name:     "gateway_empty_inline_image",
			raw:      `Empty inline image`,
			wantZH:   "参考图文件内容为空或已损坏，请先确认文件能正常打开，再重新上传重试（本次未扣费）",
			wantEN:   "Reference image file is empty or unreadable. You were not charged. Please check that the file opens normally and re-upload it",
			wantCode: "invalid_reference_media",
		},
		{
			name:     "unknown_wrapped_http_400",
			raw:      `Upstream HTTP error (HTTP 400): {"detail":"some new validation failure"}`,
			wantZH:   "当前模型不支持这次的设置或内容，本次未扣费。请先检查：① 提示词是否包含敏感词或过长；② 视频时长、画面比例和参考素材是否符合要求；③ 若多次失败，请复制错误信息联系客服",
			wantEN:   "This model rejected the current settings or content. You were not charged. Please check your prompt length/content, video duration, aspect ratio, and reference media before retrying",
			wantCode: "upstream_rejected",
		},
		{
			name:     "unknown_wrapped_http_422_multiline",
			raw:      "Upstream HTTP error (HTTP 422): {\n  \"detail\": \"unprocessable input\"\n}",
			wantZH:   "当前模型不支持这次的设置或内容，本次未扣费。请先检查：① 提示词是否包含敏感词或过长；② 视频时长、画面比例和参考素材是否符合要求；③ 若多次失败，请复制错误信息联系客服",
			wantEN:   "This model rejected the current settings or content. You were not charged. Please check your prompt length/content, video duration, aspect ratio, and reference media before retrying",
			wantCode: "upstream_rejected",
		},
		{
			name:     "unknown_wrapped_http_429",
			raw:      `Upstream HTTP error (HTTP 429): {"detail":"too many requests"}`,
			wantZH:   CrowdedTaskPublicMessage,
			wantEN:   "The generation channel is currently busy; no charge was incurred, please retry later",
			wantCode: "upstream_crowded",
		},
		{
			name:     "unknown_wrapped_http_502",
			raw:      `Upstream HTTP error (HTTP 502): bad gateway`,
			wantZH:   InternalTaskPublicMessage,
			wantEN:   "Upstream generation service encountered an internal error; no charge was incurred, please retry later",
			wantCode: "upstream_error",
		},
		{
			name:     "wrapped_400_voice_id_not_swallowed",
			raw:      `Upstream HTTP error (HTTP 400): {"detail":"voice id not exist"}`,
			wantZH:   "当前选择的音色不存在或已失效，本次未扣费，请重新选择音色后重试",
			wantEN:   "The selected voice does not exist or is no longer available; no charge was incurred, please choose another voice and retry",
			wantCode: "invalid_voice",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.True(t, ShouldNormalizeTaskPublicError("video_generation_failed", tc.raw))

			gotZH, codeZH := NormalizeTaskPublicErrorForLang(tc.raw, "video_generation_failed", nil, true)
			require.Equal(t, tc.wantZH, gotZH)
			require.Equal(t, tc.wantCode, codeZH)
			require.NotContains(t, gotZH, "Upstream HTTP error")
			require.NotContains(t, gotZH, `{"detail"`)
			require.NotContains(t, gotZH, "conditions[")
			require.NotContains(t, gotZH, "frame_index")

			againZH, _ := NormalizeTaskPublicErrorForLang(gotZH, "", nil, true)
			require.Equal(t, gotZH, againZH, "zh normalization must be idempotent")

			gotEN, codeEN := NormalizeTaskPublicErrorForLang(tc.raw, "video_generation_failed", nil, false)
			require.Equal(t, tc.wantEN, gotEN)
			require.Equal(t, tc.wantCode, codeEN)
			require.NotContains(t, gotEN, "Upstream HTTP error")
			require.NotContains(t, gotEN, `{"detail"`)
			require.NotContains(t, gotEN, "conditions[")
			require.NotContains(t, gotEN, "frame_index")
			require.NotContains(t, gotEN, "start_time_seconds")

			againEN, _ := NormalizeTaskPublicErrorForLang(gotEN, "", nil, false)
			require.Equal(t, gotEN, againEN, "en normalization must be idempotent")
		})
	}

	// Sync validation path translates deterministic H3 400 errors (both ZH and EN),
	// preserves specific non-H3 errors inside wrappers, and leaves transient 408/429/5xx unmatched.
	detRaw := `Upstream HTTP error (HTTP 400): {"detail":"reference image ratio must be within the inclusive range 1:4 to 4:1, got 400x2000"}`
	zhSync, ok := LocalizeMediaValidationError("invalid_video_parameters", detRaw, true)
	require.True(t, ok)
	require.Contains(t, zhSync, "400×2000")
	require.Contains(t, zhSync, "1:5")
	enSync, ok := LocalizeMediaValidationError("invalid_video_parameters", detRaw, false)
	require.True(t, ok)
	require.Contains(t, enSync, "400×2000")
	require.Contains(t, enSync, "1:5")

	voiceWrapped := `Upstream HTTP error (HTTP 400): {"detail":"voice id not exist"}`
	voiceSync, ok := LocalizeMediaValidationError("invalid_video_parameters", voiceWrapped, true)
	require.True(t, ok)
	require.Contains(t, voiceSync, "音色不存在")

	for _, transient := range []string{
		`Upstream HTTP error (HTTP 502): bad gateway`,
		`Upstream HTTP error (HTTP 429): {"detail":"too many requests"}`,
		`Failed to download reference image (HTTP 408): Request Timeout`,
		`Failed to download reference image (HTTP 429): Too Many Requests`,
		`Failed to download reference image (HTTP 502): Bad Gateway`,
	} {
		_, matchedZH := LocalizeMediaValidationError("invalid_video_parameters", transient, true)
		require.False(t, matchedZH, "sync path must not claim transient error: %s", transient)
		_, matchedEN := LocalizeMediaValidationError("invalid_video_parameters", transient, false)
		require.False(t, matchedEN, "sync path must not claim transient error: %s", transient)
	}
}
