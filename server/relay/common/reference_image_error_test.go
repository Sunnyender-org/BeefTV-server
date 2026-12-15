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
