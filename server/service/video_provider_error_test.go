package service

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/i18n"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Wording below is copied from rejected provider responses observed on 2026-09-20
// (JSON envelope trimmed the way a truncated body may arrive).
func seedanceMiniLimits() VideoProviderErrorContext {
	return VideoProviderErrorContext{VideoLimit: 3, AudioLimit: 3, ImageLimit: 9, ReferenceTotalSeconds: 15}
}
func TestVideoProviderErrorMessageTranslatesObservedRejections(t *testing.T) {
	tests := []struct {
		name, body, want string
	}{
		{
			name: "video total duration",
			body: `{"error":{"code":"InvalidParameter","message":"The parameter content specified in the request is not valid: the parameter video total duration (seconds) specified in the request must be less than or equal to 15","type":"BadRequest"}}`,
			want: "The reference assets are too long in total: reference video and audio must stay within 15 seconds combined. Shorten or remove some assets and try again",
		},
		{
			name: "audio total duration",
			body: `{"error":{"code":"InvalidParameter","message":"The parameter content specified in the request is not valid: the parameter audio total duration (seconds) specified in the request must be less than or equal to 30","type":"BadRequest"}}`,
			want: "The reference assets are too long in total: reference video and audio must stay within 15 seconds combined. Shorten or remove some assets and try again",
		},
		{
			name: "too many videos",
			body: `{"error":{"code":"InvalidParameter","message":"The parameter content specified in the request is not valid: expected at most 3 video contents but got 4 instead. Request id: 021789888353101c891133c7aa592195d19c3080f8a135d697bd9","type":"BadRequest"}}`,
			want: "Too many reference videos: this model accepts at most 3. Remove some, or use Seedance 2.5 (up to 10)",
		},
		{
			name: "too many audios",
			body: `{"error":{"code":"InvalidParameter","message":"The parameter content specified in the request is not valid: expected at most 3 audio contents but got 4 instead. Request id: 0217898883459054b2f64bfb09d213dd2215030b1eaaf1faaefc4","type":"BadRequest"}}`,
			want: "Too many reference audios: this model accepts at most 3. Remove some, or use Seedance 2.5 (up to 10)",
		},
		{
			name: "too many images",
			body: `{"error":{"code":"InvalidParameter","message":"expected at most 9 image contents but got 10 instead"}}`,
			want: "Too many reference images: this model accepts at most 9. Remove some",
		},
		{
			// Observed live: the provider states the ceiling it derived for this
			// request (15.2s), not the model's published limit.
			name: "derived per-request ceiling is not echoed",
			body: `{"error":{"code":"InvalidParameter","message":"The parameter ` + "`content`" + ` specified in the request is not valid: the parameter video total duration (seconds) specified in the request must be less than or equal to 15.2 for model dreamina-seedance-2-0-mini in r2v","type":"BadRequest"}}`,
			want: "The reference assets are too long in total: reference video and audio must stay within 15 seconds combined. Shorten or remove some assets and try again",
		},
		{
			name: "audio only",
			body: `{"error":{"code":"InvalidParameter","message":"The parameter content specified in the request is not valid: reference_audio cannot be the only reference input. Request id: 0217898882644974b2f64bfb09d213dd2215030b1eaaf1faeff3f","type":"BadRequest"}}`,
			want: "Reference audio cannot be sent on its own: this model requires at least one reference image or reference video",
		},
		{
			name: "audio only underscore",
			body: `{"error":{"code":"InvalidParameter","message":"reference audio cannot be the only reference input"}}`,
			want: "Reference audio cannot be sent on its own: this model requires at least one reference image or reference video",
		},
		{
			name: "one text",
			body: `{"error":{"code":"InvalidParameter","message":"The parameter content specified in the request is not valid: expected at most one text content but got 3 instead","type":"BadRequest"}}`,
			want: "A request accepts only one text prompt; merge the prompts into one",
		},
		{
			name: "bare message field",
			body: `{"message":"reference_audio cannot be the only reference input"}`,
			want: "Reference audio cannot be sent on its own: this model requires at least one reference image or reference video",
		},
		{
			name: "first/last frame mixed with reference media",
			body: `{"error":{"code":"InvalidParameter","message":"The parameter content specified in the request is not valid: first/last frame content cannot be mixed with reference media content. Request id: 021789888353101c891133c7aa592195d19c3080f8a135d697bd9","type":"BadRequest"}}`,
			want: "First/last frame mode cannot be mixed with multi-asset reference mode (reference images/videos/audios). Please keep only first/last frames or only reference assets and try again",
		},
		{
			name: "input image copyright restriction",
			body: `{"error":{"code":"InvalidParameterValue","message":"The request failed because the input image may be related to copyright restrictions"}}`,
			want: "Reference image triggered copyright or portrait restrictions. Please replace the reference image and try again",
		},
		{
			name: "numeric error code preserves message translation",
			body: `{"code":400,"message":"The request failed because the input image may be related to copyright restrictions"}`,
			want: "Reference image triggered copyright or portrait restrictions. Please replace the reference image and try again",
		},
		{
			name: "ark wrapped width limit is not misclassified as download failure",
			body: `{"error":{"code":"InvalidParameter","message":"Error while downloading image, error: expected the width to be at most 6000px, but received a 8190x3510px image instead Request id: 0217973"}}`,
			want: "Reference image width exceeds the limit (current 8190x3510 px, max width 6000 px); no charge was incurred, please resize and retry",
		},
		{
			name: "ark wrapped aspect ratio limit is not misclassified as download failure",
			body: `{"error":{"code":"InvalidParameter","message":"Error while downloading image, error: expected the aspect ratio to be between 0.39 and 2.50, but received image with aspect ratio: 3.00 instead Request id: 0217972"}}`,
			want: "Reference image aspect ratio (3.00) must be between 0.39 and 2.50; no charge was incurred, please crop or replace it and retry",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, translated := VideoProviderErrorMessage(nil, []byte(tt.body), seedanceMiniLimits())
			require.True(t, translated, "expected %q to be recognised", tt.body)
			require.Equal(t, tt.want, got)
		})
	}
}

// The safety property: anything the table does not understand keeps the provider's
// own wording, so the gateway never invents a reason for a rejection.
func TestVideoProviderErrorMessagePreservesUnknownRejections(t *testing.T) {
	bodies := []string{
		`{"error":{"code":"InvalidParameter","message":"the parameter duration specified in the request is not valid for model dreamina-seedance-2-5 in r2v"}}`,
		`{"error":{"code":"AccessDenied","message":"account is not authorized for this model"}}`,
		`{"error":{"code":"InvalidParameter","message":"the parameter resolution specified in the request is not valid"}}`,
		`{"error":{"code":"ContentPolicyViolation","message":"the request was flagged"}}`,
	}
	for _, body := range bodies {
		got, translated := VideoProviderErrorMessage(nil, []byte(body), seedanceMiniLimits())
		require.False(t, translated, "expected %q to stay untranslated", body)
		require.Equal(t, body, got, "an unparaphrased rejection must arrive verbatim")
	}
}

// Without a configured ceiling the gateway cannot state a limit honestly, so a
// duration rejection keeps the provider's own wording instead of guessing.
func TestVideoProviderErrorMessageKeepsDurationVerbatimWithoutConfiguredLimit(t *testing.T) {
	body := `{"error":{"code":"InvalidParameter","message":"the parameter video total duration (seconds) specified in the request must be less than or equal to 15.2 for model dreamina-seedance-2-0-mini in r2v"}}`
	got, translated := VideoProviderErrorMessage(nil, []byte(body), VideoProviderErrorContext{})
	require.False(t, translated)
	require.Equal(t, body, got)
}

// A configured ceiling below the provider's stated number is the binding one, so the
// smaller value is the one worth showing.
func TestVideoProviderCountLimitUsesTheConfiguredBindingValue(t *testing.T) {
	body := `{"error":{"code":"InvalidParameter","message":"expected at most 5 video contents but got 6 instead"}}`
	got, translated := VideoProviderErrorMessage(nil, []byte(body), seedanceMiniLimits())
	require.True(t, translated)
	require.Equal(t, "Too many reference videos: this model accepts at most 3. Remove some, or use Seedance 2.5 (up to 10)", got)
}

func TestVideoProviderErrorMessageHandlesEmptyBody(t *testing.T) {
	got, translated := VideoProviderErrorMessage(nil, nil, VideoProviderErrorContext{})
	require.False(t, translated)
	require.Equal(t, "", got)
}

// The domestic site must not receive English copy: the same rejection is
// localized by the request host, exactly like the existing media constraint.
func TestVideoProviderErrorMessageFollowsTheSiteLanguage(t *testing.T) {
	require.NoError(t, i18n.Init())
	i18n.SetSiteLangResolver(SiteLocaleForHost)
	cases := []struct {
		host, body, want string
	}{
		{
			host: "beefapi.com",
			body: `{"error":{"code":"InvalidParameter","message":"The parameter content specified in the request is not valid: the parameter video total duration (seconds) specified in the request must be less than or equal to 15.2 for model dreamina-seedance-2-0-mini in r2v"}}`,
			want: "参考素材合计时长超出模型上限：参考视频与参考音频合计不得超过 15 秒。请缩短或删除部分素材后重试",
		},
		{
			host: "beefapi.com",
			body: `{"error":{"code":"InvalidParameter","message":"expected at most 3 video contents but got 4 instead"}}`,
			want: "参考视频数量超出模型上限：该型号最多接受 3 个参考视频。请减少到上限以内，或改用 Seedance 2.5（最多 10 个）",
		},
		{
			host: "global.beefapi.com",
			body: `{"error":{"code":"InvalidParameter","message":"expected at most 3 video contents but got 4 instead"}}`,
			want: "Too many reference videos: this model accepts at most 3. Remove some, or use Seedance 2.5 (up to 10)",
		},
	}
	for _, tt := range cases {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
		c.Request.Host = tt.host
		got, translated := VideoProviderErrorMessage(c, []byte(tt.body), seedanceMiniLimits())
		require.True(t, translated)
		require.Equal(t, tt.want, got, "host %s", tt.host)
	}
}
