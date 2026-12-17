package common

import (
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/require"
)

func TestFormatUpstreamImageReferenceErrorAttributesExactSlotAndRedactsURLs(t *testing.T) {
	cos1 := "https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/11111111111111111111111111111111?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig1"
	cos2 := "https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/dc15d4e6e6b2e93d92bda848f9ff0cb2?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig2"
	cos3 := "https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/33333333333333333333333333333333?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig3"
	maskURL := "https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/mmmmmmmmmmmmmmmmmmmmmmmmmmmmmmmm?X-Amz-Signature=sigm"

	req := &dto.ImageRequest{
		Image: []byte(`["` + cos1 + `","` + cos2 + `","` + cos3 + `"]`),
		Mask:  []byte(`"` + maskURL + `"`),
	}
	slots := ImageReferenceSlots(req)
	require.Len(t, slots, 4)

	// 1. Exact production timeout error (even when truncated mid-query at ?X-Amz-Algorithm…).
	rawTruncated := "The parameter `image` specified in the request are not valid: Timeout while downloading url=https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/dc15d4e6e6b2e93d92bda848f9ff0cb2?X-Amz-Algorithm…"
	msg, code, ok := FormatUpstreamImageReferenceError("InvalidParameter", rawTruncated, slots, true)
	require.True(t, ok)
	require.Equal(t, "media_download_timeout", code)
	require.Equal(t, "第 2 张参考图（@图片2）上游拉取超时，本次未扣费，请直接重试", msg)
	require.NotContains(t, msg, "example-objects-prod")
	require.NotContains(t, msg, "http")

	// English localization for global market.
	enMsg, enCode, ok := FormatUpstreamImageReferenceError("InvalidParameter", rawTruncated, slots, false)
	require.True(t, ok)
	require.Equal(t, "media_download_timeout", enCode)
	require.Equal(t, "Reference image #2 (@image2) timed out while upstream was downloading it; no charge was incurred, please retry", enMsg)

	// 2. Post-R2-bridge retry failure still resolves back to @图片2 via slot alias.
	r2Alias2 := "https://images.beefapi.com/o/v1.tokensecondimage9876543210abcdef/file.png"
	AddReferenceSlotAlias(slots, cos2, r2Alias2)
	rawCorruptedOnR2 := "InvalidParameter: corrupted image data at url=" + r2Alias2 + " Request id: 021794932021673"
	msg2, code2, ok := FormatUpstreamImageReferenceError("InvalidParameter", rawCorruptedOnR2, slots, true)
	require.True(t, ok)
	require.Equal(t, "InvalidParameter", code2)
	require.Equal(t, "第 2 张参考图（@图片2）格式不受支持或图片文件已损坏，本次未扣费，请重新导出（推荐 PNG/JPG/WebP）后重试", msg2)
	require.NotContains(t, msg2, "images.beefapi.com")
	require.NotContains(t, msg2, "021794932021673")

	// 3. Mask URL attribution.
	rawMask := "Failed to download mask url=" + maskURL + ": HTTP 403 Forbidden"
	maskMsg, maskCode, ok := FormatUpstreamImageReferenceError("InvalidParameter", rawMask, slots, true)
	require.True(t, ok)
	require.Equal(t, "media_download_failed", maskCode)
	require.Equal(t, "遮罩图（mask）无法被上游读取或链接已失效，本次未扣费，请重新上传该图片后重试", maskMsg)

	// 4. Unrelated text parameter error without URL is untouched (ok=false).
	_, _, ok = FormatUpstreamImageReferenceError("InvalidParameter", "size 999x999 is not supported", slots, true)
	require.False(t, ok)

	// 5. URL truncated BEFORE the 32-hex object ID matches multiple slots, so it must NOT guess @图片1.
	truncatedBeforeID := "The parameter `image` specified in the request are not valid: Timeout while downloading url=https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/…"
	ambiguousMsg, ambiguousCode, ok := FormatUpstreamImageReferenceError("InvalidParameter", truncatedBeforeID, slots, true)
	require.True(t, ok)
	require.Equal(t, "media_download_timeout", ambiguousCode)
	require.Equal(t, "上游拉取参考素材超时，本次未扣费，请直接重试", ambiguousMsg)
	require.NotContains(t, ambiguousMsg, "@图片1")

	// 6. Custom R2 delivery domain (/o/AQ... real worker token) without slot or input keyword still strips URL completely.
	customR2Err := "InvalidParameter: unsupported color profile url=https://custom-r2-edge.example.org/o/AQZlMjkxN2FiY2RlZjAxMjM0NTY3ODkwYWJjZGVm/file.png"
	customMsg, _, ok := FormatUpstreamImageReferenceError("InvalidParameter", customR2Err, nil, true)
	require.True(t, ok)
	require.NotContains(t, customMsg, "custom-r2-edge.example.org")
	require.NotContains(t, customMsg, "AQZlMjkx")

	// 7. Output/result download failures are never misclassified as input reference upload errors.
	normMsg, normCode := NormalizeTaskPublicError("video result download failed", "")
	require.Equal(t, "video result download failed", normMsg)
	require.Equal(t, "failed", normCode)
	normOutTimeout, normOutCode := NormalizeTaskPublicError("failed to download media result: timeout", "")
	require.Equal(t, "failed to download media result: timeout", normOutTimeout)
	require.Equal(t, "failed", normOutCode)

	// 8. BytePlus Seedream "Error while downloading: <url>, status code: 502" classifies as download failure and redacts URL.
	r2Alias1 := "https://media.beeftv.app/o/AQHtg8EdF4vIAaGkKzCyFlbhAAAAAGsO7wAB.k1.r5ERx34-4NxWelIP9kwQkjOE8x3vo-u1Fl337IGrLfE/file.png"
	AddReferenceSlotAlias(slots, cos1, r2Alias1)
	raw502 := "The parameter `image` specified in the request are not valid: Error while downloading: " + r2Alias1 + ", status code: 502. Request id: 021795874923107"
	cls502 := ClassifyUpstreamReferenceDownload("InvalidParameter", raw502, slots)
	require.True(t, cls502.IsDownloadFailure)
	require.False(t, cls502.IsDownloadTimeout)
	require.NotNil(t, cls502.MatchedSlot)
	require.Equal(t, 1, cls502.MatchedSlot.Ordinal)
	msg502, code502, ok := FormatUpstreamImageReferenceError("InvalidParameter", raw502, slots, true)
	require.True(t, ok)
	require.Equal(t, "media_download_failed", code502)
	require.Equal(t, "第 1 张参考图（@图片1）无法被上游读取或链接已失效，本次未扣费，请重新上传该图片后重试", msg502)
	require.NotContains(t, msg502, "media.beeftv.app")

	// 9. Ark Seedance wraps image dimension / aspect-ratio rejections inside
	// "Error while downloading image, error: expected ..."; must NOT be
	// misclassified as a download failure.
	singleSlot := []ReferenceMediaSlot{{Kind: "image", Ordinal: 1, URLs: []string{cos1}}}
	for _, tc := range []struct {
		name     string
		raw      string
		wantSub  string
		wantCode string
	}{
		{
			name:     "ark width at most",
			raw:      "Error while downloading image, error: expected the width to be at most 6000px, but received a 8190x3510px image instead Request id: 0217973",
			wantSub:  "宽度超出上限（当前 8190×3510 像素，宽度最大支持 6000 像素）",
			wantCode: "InvalidParameter",
		},
		{
			name:     "ark width at least",
			raw:      "Error while downloading image, error: expected the width to be at least 300px, but received a 257x324px image instead Request id: 0217973",
			wantSub:  "宽度过小（当前 257×324 像素，宽度至少需 300 像素）",
			wantCode: "InvalidParameter",
		},
		{
			name:     "ark aspect ratio between",
			raw:      "Error while downloading image, error: expected the aspect ratio to be between 0.39 and 2.50, but received image with aspect ratio: 3.00 instead Request id: 0217972",
			wantSub:  "宽高比不符合要求（当前 3.00，需在 0.39–2.50 之间）",
			wantCode: "InvalidParameter",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cls := ClassifyUpstreamReferenceDownload("InvalidParameter", tc.raw, singleSlot)
			require.False(t, cls.IsDownloadFailure)
			require.False(t, cls.IsDownloadTimeout)
			require.True(t, ShouldNormalizeTaskPublicError("InvalidParameter", tc.raw))
			gotMsg, gotCode, ok := FormatUpstreamImageReferenceError("InvalidParameter", tc.raw, singleSlot, true)
			require.True(t, ok)
			require.Equal(t, tc.wantCode, gotCode)
			require.Contains(t, gotMsg, "第 1 张参考图（@图片1）")
			require.Contains(t, gotMsg, tc.wantSub)
		})
	}
}

func TestNormalizeTaskPublicErrorContentModerationStageAndSlots(t *testing.T) {
	cases := []struct {
		name   string
		raw    string
		wantZH string
		wantEN string
	}{
		{
			name:   "single reference image slot",
			raw:    "content_moderation_rejected: Request or generated output did not pass content moderation (stage=input_ref_image, media=image, label=Porn, sub_label=WomenChest, slot=2, role=reference_image)",
			wantZH: "第 2 张参考图（@图片2）未通过内容安全审核，本次未扣费，请更换该参考图后重试",
			wantEN: "Reference image #2 (@image2) did not pass content moderation; no charge was incurred, please replace that reference image and retry",
		},
		{
			name:   "multiple reference image slots",
			raw:    "content_moderation_rejected: Request or generated output did not pass content moderation (stage=input_ref_image, media=image, label=Porn, sub_label=WomenPrivatePart, slots=1,2, role=reference_image)",
			wantZH: "第 1、2 张参考图（@图片1、@图片2）未通过内容安全审核，本次未扣费，请更换这些参考图后重试",
			wantEN: "Reference images #1, #2 (@image1, @image2) did not pass content moderation; no charge was incurred, please replace those reference images and retry",
		},
		{
			name:   "first frame keyframe",
			raw:    "content_moderation_rejected: Request or generated output did not pass content moderation (stage=input_ref_image, media=image, label=Porn, slot=1, role=first_frame)",
			wantZH: "首帧参考图未通过内容安全审核，本次未扣费，请更换首帧图片后重试",
			wantEN: "First-frame reference image did not pass content moderation; no charge was incurred, please replace that reference image and retry",
		},
		{
			name:   "last frame keyframe",
			raw:    "content_moderation_rejected: Request or generated output did not pass content moderation (stage=input_ref_image, media=image, label=Porn, slot=2, role=last_frame)",
			wantZH: "尾帧参考图未通过内容安全审核，本次未扣费，请更换尾帧图片后重试",
			wantEN: "Last-frame reference image did not pass content moderation; no charge was incurred, please replace that reference image and retry",
		},
		{
			name:   "both first and last frame",
			raw:    "content_moderation_rejected: Request or generated output did not pass content moderation (stage=input_ref_image, media=image, label=Porn, slots=1,2, role=first_and_last_frame)",
			wantZH: "首尾帧参考图未通过内容安全审核，本次未扣费，请更换首尾帧图片后重试",
			wantEN: "First- and last-frame reference images did not pass content moderation; no charge was incurred, please replace those reference images and retry",
		},
		{
			name:   "prompt and reference images combined",
			raw:    "content_moderation_rejected: Request or generated output did not pass content moderation (stage=input_text+input_ref_image, media=image, label=Porn, slots=1,2, role=reference_image)",
			wantZH: "输入提示词及第 1、2 张参考图（@图片1、@图片2）未通过内容安全审核，本次未扣费，请调整提示词并更换对应参考图后重试",
			wantEN: "Input prompt and reference images #1, #2 (@image1, @image2) did not pass content moderation; no charge was incurred, please adjust your prompt and replace the flagged reference image(s) before retrying",
		},
		{
			name:   "single reference video slot",
			raw:    "content_moderation_rejected: Request or generated output did not pass content moderation (stage=input_ref_video, media=video, label=Porn, slot=1, role=reference_video)",
			wantZH: "第 1 个参考视频（@视频1）未通过内容安全审核，本次未扣费，请更换该参考视频后重试",
			wantEN: "Reference video #1 (@video1) did not pass content moderation; no charge was incurred, please replace that reference video and retry",
		},
		{
			name:   "multiple reference video slots",
			raw:    "content_moderation_rejected: Request or generated output did not pass content moderation (stage=input_ref_video, media=video, label=Porn, slots=1,2, role=reference_video)",
			wantZH: "第 1、2 个参考视频（@视频1、@视频2）未通过内容安全审核，本次未扣费，请更换这些参考视频后重试",
			wantEN: "Reference videos #1, #2 (@video1, @video2) did not pass content moderation; no charge was incurred, please replace those reference videos and retry",
		},
		{
			name:   "reference image without explicit slot",
			raw:    "content_moderation_rejected: Request or generated output did not pass content moderation (stage=input_ref_image, media=image, label=Porn)",
			wantZH: "上传的参考图未通过内容安全审核，本次未扣费，请更换参考图后重试",
			wantEN: "Uploaded reference image did not pass content moderation; no charge was incurred, please replace the reference image and retry",
		},
		{
			name:   "tts text input",
			raw:    "content_moderation_rejected: Request or generated output did not pass content moderation (stage=input_tts, media=text, label=Porn)",
			wantZH: "输入文本未通过内容安全审核，本次未扣费，请调整文本内容后重试",
			wantEN: "Input text did not pass content moderation; no charge was incurred, please adjust your text and retry",
		},
		{
			name:   "input text only",
			raw:    "content_moderation_rejected: Request or generated output did not pass content moderation (stage=input_text, media=text, label=Porn, sub_label=SexualBehavior)",
			wantZH: "输入提示词未通过内容安全审核，本次未扣费，请调整提示词后重试",
			wantEN: "Input prompt did not pass content moderation; no charge was incurred, please adjust your prompt and retry",
		},
		{
			name:   "output video",
			raw:    "content_moderation_rejected: Request or generated output did not pass content moderation (stage=output_video, media=image, label=Porn, sub_label=ACGPorn)",
			wantZH: "生成结果未通过内容安全审核，本次未扣费，请调整提示词或参考素材后重试",
			wantEN: "Generated output did not pass content moderation; no charge was incurred, please adjust your prompt or reference media and retry",
		},
		{
			name:   "image upscale input",
			raw:    "content_moderation_rejected: Request or generated output did not pass content moderation (stage=input_image_upscale, media=image, label=Porn)",
			wantZH: "上传的图片未通过内容安全审核，本次未扣费，请更换图片后重试",
			wantEN: "Uploaded image did not pass content moderation; no charge was incurred, please replace the image and retry",
		},
		{
			name:   "video upscale input",
			raw:    "content_moderation_rejected: Request or generated output did not pass content moderation (stage=input_video_upscale, media=video, label=Porn)",
			wantZH: "上传的视频未通过内容安全审核，本次未扣费，请更换视频后重试",
			wantEN: "Uploaded video did not pass content moderation; no charge was incurred, please replace the video and retry",
		},
		{
			name:   "generic fallback without stage",
			raw:    "Request or generated output did not pass content moderation",
			wantZH: "输入内容或生成结果未通过内容安全审核，本次未扣费，请调整提示词或参考素材后重试",
			wantEN: "Input or generated output did not pass content moderation; no charge was incurred, please adjust your prompt or reference media and retry",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.True(t, ShouldNormalizeTaskPublicError("video_generation_failed", tc.raw))

			gotZH, codeZH := NormalizeTaskPublicErrorForLang(tc.raw, "video_generation_failed", nil, true)
			require.Equal(t, "content_moderation_rejected", codeZH)
			require.Equal(t, tc.wantZH, gotZH)
			require.NotContains(t, gotZH, "Porn")
			require.NotContains(t, gotZH, "WomenChest")
			require.NotContains(t, gotZH, "stage=")

			gotEN, codeEN := NormalizeTaskPublicErrorForLang(tc.raw, "video_generation_failed", nil, false)
			require.Equal(t, "content_moderation_rejected", codeEN)
			require.Equal(t, tc.wantEN, gotEN)

			// Idempotency: re-normalizing the already-localized message must preserve exact slot copy.
			againZH, againCodeZH := NormalizeTaskPublicErrorForLang(gotZH, "content_moderation_rejected", nil, true)
			require.Equal(t, "content_moderation_rejected", againCodeZH)
			require.Equal(t, tc.wantZH, againZH)

			againEN, againCodeEN := NormalizeTaskPublicErrorForLang(gotEN, "content_moderation_rejected", nil, false)
			require.Equal(t, "content_moderation_rejected", againCodeEN)
			require.Equal(t, tc.wantEN, againEN)
		})
	}
}
