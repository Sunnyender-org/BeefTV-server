package common

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func TestUnwrapUpstreamEnvelopeAllVendorShapes(t *testing.T) {
	t.Run("OpenAI and Volcengine Ark", func(t *testing.T) {
		env := UnwrapUpstreamEnvelope(`{"error":{"code":"InputTextSensitiveContentDetected","type":"invalid_request_error","message":"The request failed because the input text may contain sensitive information. Request ID: req-ark-1"}}`)
		require.Equal(t, "InputTextSensitiveContentDetected", env.Code)
		require.Equal(t, "invalid_request_error", env.Type)
		require.Contains(t, env.PrimaryMessage, "input text may contain sensitive information")
	})

	t.Run("Tencent VOD nested Response Error with RequestId", func(t *testing.T) {
		env := UnwrapUpstreamEnvelope(`{"Response":{"RequestId":"vod-req-99","Error":{"Code":"RequestLimitExceeded","Message":"Your current request times equals to 21 in a second"}}}`)
		require.Equal(t, "RequestLimitExceeded", env.Code)
		require.Equal(t, "vod-req-99", env.RequestID)
		require.Contains(t, env.PrimaryMessage, "21 in a second")
	})

	t.Run("Tencent TokenHub source and upstream_code", func(t *testing.T) {
		env := UnwrapUpstreamEnvelope(`{"error":{"code":"internal_server_error","type":"CodeUpstreamError","source":"upstream","upstream_code":"1002","upstream_status":502,"request_id":"th-req-1","message":"type:business, code:1002, msg:Input Prompt violates policy"}}`)
		require.Equal(t, "internal_server_error", env.Code)
		require.Equal(t, "1002", env.SubCode)
		require.Equal(t, "upstream", env.Source)
		require.Equal(t, 502, env.HTTPStatus)
		require.Equal(t, "th-req-1", env.RequestID)
	})

	t.Run("MiniMax base_resp numeric code", func(t *testing.T) {
		env := UnwrapUpstreamEnvelope(`{"base_resp":{"status_code":1026,"status_msg":"input content sensitive"}}`)
		require.Equal(t, "1026", env.Code)
		require.Equal(t, "input content sensitive", env.PrimaryMessage)
	})

	t.Run("Google Gemini RESOURCE_EXHAUSTED", func(t *testing.T) {
		env := UnwrapUpstreamEnvelope(`{"error":{"code":429,"message":"Quota exceeded","status":"RESOURCE_EXHAUSTED"}}`)
		require.Equal(t, "RESOURCE_EXHAUSTED", env.Code)
		require.Equal(t, 429, env.HTTPStatus)
		require.Equal(t, "RESOURCE_EXHAUSTED", env.Type)
	})

	t.Run("fal.ai FastAPI detail array", func(t *testing.T) {
		env := UnwrapUpstreamEnvelope(`{"detail":[{"loc":["body","image_urls",1],"msg":"content_policy_violation","type":"content_policy_violation"}]}`)
		require.Equal(t, "content_policy_violation", env.Code)
		require.Len(t, env.Candidates, 2)
		require.True(t, env.Candidates[0].LocIsImage)
		require.Equal(t, 2, env.Candidates[0].LocSlot)
	})
}

func TestClassifyCanonicalErrorPrecedenceAndVendorMatrix(t *testing.T) {
	slots := []ReferenceMediaSlot{{Kind: "image", Ordinal: 1, URLs: []string{"https://cos.example/a.png"}}}

	cases := []struct {
		name           string
		in             CanonicalClassifyInput
		wantKind       types.ErrorKind
		wantCertainty  types.DeliveryCertainty
		wantRetryable  bool
		wantPublicCode string
		wantZhSub      string
	}{
		{
			name: "Ark download wrapper around width limit stays media constraint (specific > generic)",
			in: CanonicalClassifyInput{
				Provider:   "ark",
				HTTPStatus: http.StatusBadRequest,
				Code:       "InvalidParameter",
				RawMessage: "Error while downloading image, error: expected the width to be at most 6000px, but received a 8190x3510px image instead Request id: 0217973",
				Slots:      slots,
			},
			wantKind:       types.ErrKindMediaConstraint,
			wantCertainty:  types.CertaintyDefiniteRejection,
			wantPublicCode: "InvalidParameter",
			wantZhSub:      "宽度超出上限",
		},
		{
			name: "Tencent VOD ModelGenerateFailed wrapping unsupported_file_mimetype",
			in: CanonicalClassifyInput{
				Provider:         "tencent_vod",
				HTTPStatus:       http.StatusBadRequest,
				Code:             "ModelGenerateFailed",
				RawMessage:       "task failed with status: FAIL, message: recv from gpt image edit api failed. http_code:400, code:unsupported_file_mimetype",
				TerminalNoOutput: true,
			},
			wantKind:       types.ErrKindMediaConstraint,
			wantCertainty:  types.CertaintyTerminalNoOutput,
			wantPublicCode: "InvalidParameter",
			wantZhSub:      "格式不受支持",
		},
		{
			name: "Tencent VOD official InvalidParameter.VoilationContent typo",
			in: CanonicalClassifyInput{
				Provider:         "tencent_vod",
				HTTPStatus:       http.StatusBadRequest,
				Code:             "InvalidParameter.VoilationContent",
				RawMessage:       "The input content violated moderation rules.",
				TerminalNoOutput: true,
			},
			wantKind:       types.ErrKindContentPolicy,
			wantCertainty:  types.CertaintyTerminalNoOutput,
			wantPublicCode: "InputMediaSensitiveContent",
			wantZhSub:      "内容安全审核",
		},
		{
			name: "Tencent TokenHub 502 type:business copyright rejection never locks unknown",
			in: CanonicalClassifyInput{
				Provider:   "tokenhub",
				HTTPStatus: http.StatusBadGateway,
				RawMessage: `TokenHub error internal_server_error: type:business, code:1002, msg:input image may be related to copyright restrictions`,
			},
			wantKind:       types.ErrKindContentPolicy,
			wantCertainty:  types.CertaintyDefiniteRejection,
			wantPublicCode: "InputImageSensitiveContentDetected.PolicyViolation",
			wantZhSub:      "版权审核",
		},
		{
			name: "Tencent TokenHub 401007 unopened postpaid even on 200 wrapper",
			in: CanonicalClassifyInput{
				Provider:   "tokenhub",
				HTTPStatus: http.StatusOK,
				RawMessage: `{"error":{"code":"401007","message_zh":"服务无可用免费体验额度，且未开启后付费"}}`,
			},
			wantKind:      types.ErrKindUpstreamAuth,
			wantCertainty: types.CertaintyDefiniteRejection,
			wantRetryable: true,
		},
		{
			name: "MiniMax numeric 1026 sensitive text",
			in: CanonicalClassifyInput{
				Provider:   "minimax",
				HTTPStatus: http.StatusBadRequest,
				RawMessage: `{"base_resp":{"status_code":1026,"status_msg":"sensitive content"}}`,
			},
			wantKind:       types.ErrKindContentPolicy,
			wantCertainty:  types.CertaintyDefiniteRejection,
			wantPublicCode: "InputTextSensitiveContentDetected",
			wantZhSub:      "输入文本未通过内容安全审核",
		},
		{
			name: "MiniMax numeric 1045 concurrency limit",
			in: CanonicalClassifyInput{
				Provider:   "minimax",
				HTTPStatus: http.StatusBadRequest,
				RawMessage: `{"base_resp":{"status_code":1045,"status_msg":"task concurrency limit"}}`,
			},
			wantKind:       types.ErrKindUpstreamCapacity,
			wantCertainty:  types.CertaintyDefiniteRejection,
			wantRetryable:  true,
			wantPublicCode: string(types.ErrorCodeUpstreamCrowded),
		},
		{
			name: "Kling 1300 content moderation",
			in: CanonicalClassifyInput{
				Provider:   "kling",
				HTTPStatus: http.StatusBadRequest,
				RawMessage: `{"code":1300,"message":"risk control triggered"}`,
			},
			wantKind:       types.ErrKindContentPolicy,
			wantCertainty:  types.CertaintyDefiniteRejection,
			wantPublicCode: "InputMediaSensitiveContent",
		},
		{
			name: "Kling 1304 HTTP 429 capacity failover (per constant/kling_v4.go)",
			in: CanonicalClassifyInput{
				Provider:   "kling",
				HTTPStatus: http.StatusTooManyRequests,
				RawMessage: `{"code":1304,"message":"too many requests"}`,
			},
			wantKind:       types.ErrKindUpstreamCapacity,
			wantCertainty:  types.CertaintyDefiniteRejection,
			wantRetryable:  true,
			wantPublicCode: string(types.ErrorCodeUpstreamCrowded),
		},
		{
			name: "CRITICAL billing safety: Kling 1304 under HTTP 502 dispatched stays AmbiguousInFlight",
			in: CanonicalClassifyInput{
				Provider:           "kling",
				HTTPStatus:         http.StatusBadGateway,
				RawMessage:         `{"code":1304,"message":"upstream route busy"}`,
				InFlightDispatched: true,
			},
			wantKind:      types.ErrKindUpstreamCapacity,
			wantCertainty: types.CertaintyAmbiguousInFlight,
			wantRetryable: false,
		},
		{
			name: "CRITICAL billing safety: Stage 1.2c lifecycle text under 502 stays AmbiguousInFlight",
			in: CanonicalClassifyInput{
				HTTPStatus:         http.StatusBadGateway,
				RawMessage:         "gateway restarted while job was in flight",
				InFlightDispatched: true,
			},
			wantKind:      types.ErrKindResultUnknown,
			wantCertainty: types.CertaintyAmbiguousInFlight,
			wantRetryable: false,
		},
		{
			name: "Google Gemini IMAGE_SAFETY",
			in: CanonicalClassifyInput{
				Provider:   "gemini",
				HTTPStatus: http.StatusBadRequest,
				RawMessage: `{"error":{"code":400,"status":"IMAGE_SAFETY","message":"blocked by image safety"}}`,
			},
			wantKind:       types.ErrKindContentPolicy,
			wantCertainty:  types.CertaintyDefiniteRejection,
			wantPublicCode: "OutputImageSensitiveContentDetected",
		},
		{
			name: "fal.ai 422 content_policy_violation",
			in: CanonicalClassifyInput{
				Provider:   "fal",
				HTTPStatus: http.StatusUnprocessableEntity,
				RawMessage: `{"detail":[{"loc":["body","prompt"],"msg":"nsfw","type":"content_policy_violation"}]}`,
			},
			wantKind:       types.ErrKindContentPolicy,
			wantCertainty:  types.CertaintyDefiniteRejection,
			wantPublicCode: "InputTextSensitiveContentDetected",
		},
		{
			name: "DashScope InternalServiceError wrapping policy never masks policy (specific > generic)",
			in: CanonicalClassifyInput{
				Provider:   "dashscope",
				HTTPStatus: http.StatusBadRequest,
				RawMessage: `{"code":"InternalServiceError","message":"task failed, code: DataInspectionFailed , message: Input text may contain sensitive information"}`,
			},
			wantKind:       types.ErrKindContentPolicy,
			wantCertainty:  types.CertaintyDefiniteRejection,
			wantPublicCode: "InputTextSensitiveContentDetected",
		},
		{
			name: "CRITICAL billing safety: 502 mentioning rate limit exceeded MUST stay AmbiguousInFlight & non-retryable",
			in: CanonicalClassifyInput{
				Provider:           "openai",
				HTTPStatus:         http.StatusBadGateway,
				RawMessage:         `bad response status code 502: downstream poll saw rate limit exceeded`,
				InFlightDispatched: true,
			},
			wantKind:      types.ErrKindUpstreamCapacity,
			wantCertainty: types.CertaintyAmbiguousInFlight,
			wantRetryable: false,
		},
		{
			name: "Pre-send TLS handshake timeout sets CertaintyPreSend & Retryable",
			in: CanonicalClassifyInput{
				HTTPStatus:    0,
				PreSendProven: true,
				RawMessage:    "Post https://ark.example: net/http: TLS handshake timeout",
			},
			wantKind:      types.ErrKindUpstreamTransport,
			wantCertainty: types.CertaintyPreSend,
			wantRetryable: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyCanonicalError(tc.in)
			require.NotNil(t, got)
			require.Equal(t, tc.wantKind, got.Kind)
			require.Equal(t, tc.wantCertainty, got.Certainty)
			require.Equal(t, tc.wantRetryable, got.Retryable)
			if tc.wantPublicCode != "" {
				require.Equal(t, tc.wantPublicCode, got.PublicCode)
			}
			if tc.wantZhSub != "" {
				zhMsg, _, _, ok := FormatCanonicalError(got, true)
				require.True(t, ok)
				require.Contains(t, zhMsg, tc.wantZhSub)
			}
		})
	}
}

func TestCanonicalReviewRegressions(t *testing.T) {
	t.Run("Audio and output decode failures never match input image constraint copy", func(t *testing.T) {
		for _, sample := range []string{
			"failed to decode audio data",
			"failed to decode mp3 frame",
			"failed to decode output result from upstream",
			"corrupted generated output file",
			"corrupted generated image",
			"failed to decode generated image",
		} {
			require.False(t, HasExplicitImageConstraintError(sample), sample)
			_, _, ok := NormalizeImageConstraintUpstreamError(sample, "", "", true)
			require.False(t, ok, sample)
		}

		require.True(t, HasExplicitImageConstraintError("Input image file may be corrupted"))
	})

	t.Run("TokenHub type:business image rejection keeps canonical image code in NormalizeTaskPublicErrorForLang", func(t *testing.T) {
		msg, code := NormalizeTaskPublicErrorForLang(
			`TokenHub error internal_server_error: type:business, code:1002, msg:input image may be related to copyright restrictions`,
			"internal_server_error",
			nil,
			true,
		)
		require.Contains(t, msg, "版权审核")
		require.Equal(t, "InputImageSensitiveContentDetected.PolicyViolation", code)
	})

	t.Run("FormatCanonicalError is read-only", func(t *testing.T) {
		c := &types.CanonicalError{
			Kind:   types.ErrKindContentPolicy,
			Policy: &types.MediaPolicyDetail{Direction: "input", Media: "image", Cause: "policyviolation"},
		}
		_, code, _, ok := FormatCanonicalError(c, true)
		require.True(t, ok)
		require.Equal(t, "InputImageSensitiveContentDetected.PolicyViolation", code)
		require.Empty(t, c.PublicCode)
	})

	t.Run("H3 SGLang 400 and gateway 403 classify as specific media errors", func(t *testing.T) {
		ratioErr := ClassifyCanonicalError(CanonicalClassifyInput{
			Provider:   "fal",
			HTTPStatus: http.StatusBadRequest,
			RawMessage: `Upstream HTTP error (HTTP 400): {"detail":"reference image ratio must be within the inclusive range 1:4 to 4:1, got 400x2000"}`,
		})
		require.Equal(t, types.ErrKindMediaConstraint, ratioErr.Kind)
		require.Equal(t, "invalid_reference_media", ratioErr.PublicCode)
		require.False(t, ratioErr.IsGenericTemplate)
		require.Contains(t, ratioErr.PublicMessageZH, "400×2000")

		dlErr := ClassifyCanonicalError(CanonicalClassifyInput{
			Provider:   "fal",
			HTTPStatus: http.StatusBadRequest,
			RawMessage: `Failed to download reference image (HTTP 403): AccessDenied`,
		})
		require.Equal(t, types.ErrKindMediaDownload, dlErr.Kind)
		require.Equal(t, "media_download_failed", dlErr.PublicCode)
		require.False(t, dlErr.IsGenericTemplate)
		require.Contains(t, dlErr.PublicMessageZH, "403")

		dl502 := ClassifyCanonicalError(CanonicalClassifyInput{
			Provider:         "fal",
			HTTPStatus:       http.StatusBadGateway,
			RawMessage:       `Failed to download reference audio (HTTP 502): Bad Gateway`,
			TerminalNoOutput: true,
		})
		require.Equal(t, types.ErrKindMediaDownloadTime, dl502.Kind)
		require.Equal(t, "media_download_timeout", dl502.PublicCode)
		require.False(t, dl502.IsGenericTemplate)
	})
}
