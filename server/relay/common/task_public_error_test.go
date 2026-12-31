package common

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// A local rejection stored by the task submit path carries the suffix from
// common.MessageWithRequestId; the projected reason must not end in "()".
func TestNormalizeTaskPublicErrorDropsBracketedRequestID(t *testing.T) {
	for raw, want := range map[string]string{
		"文字太长了，单次生成的音频最长约 2 分钟，请删减或分成几段生成 (request id: 202611100917552369763518268d9d6pWAyOgCb)": "文字太长了，单次生成的音频最长约 2 分钟，请删减或分成几段生成",
		"invalid resolution (request id: 2026abc) (request id: 2026def)":                         "invalid resolution",
		"invalid resolution, request_id: abc-123":                                                "invalid resolution",
		"文字太长了，单次生成的音频最长约 2 分钟，请删减或分成几段生成 (请求编号: 202611101224287818463818268d9d60FB5TGom)":       "文字太长了，单次生成的音频最长约 2 分钟，请删减或分成几段生成",
		"duration must be between 4s and 15s (actual 20s)":                                       "duration must be between 4s and 15s (actual 20s)",
		"请求ID=abc-123": "",
		"请求处理失败，请稍后重试；如持续出现，请联系客服并提供请求编号 (请求编号: abc-123)":                                                             "请求处理失败，请稍后重试；如持续出现，请联系客服并提供请求编号 (请求编号: abc-123)",
		"contact support and provide the request ID (request id: abc-123)":                                            "contact support and provide the request ID (request id: abc-123)",
		"please contact support with the request ID (request id: abc-123)":                                            "please contact support with the request ID (request id: abc-123)",
		"生成失败（请求编号: abc-123）":                                                                                         "生成失败",
		"图片服务当前繁忙。请稍后再试。 (upstream_task_id: 1250000000-AigcImageTask-fixture) (upstream_request_id: req-vod-fixture)": "图片服务当前繁忙。请稍后再试。",
	} {
		got, _ := NormalizeTaskPublicError(raw, "")
		require.Equal(t, want, got, raw)
		again, _ := NormalizeTaskPublicError(got, "")
		require.Equal(t, got, again, raw)
	}
}

func TestNormalizeTaskPublicErrorSanitizesSupplierPermissionAndInternalErrors(t *testing.T) {
	msg, code := NormalizeTaskPublicError(`{"detail":"User \"guiruofei\" cannot access application 'fal-ai/minimax_h3'"}`, "")
	require.Equal(t, "当前视频生成通道繁忙，本次未扣费，请稍后重试", msg)
	require.Equal(t, "upstream_crowded", code)
	require.NotContains(t, msg, "guiruofei")
	require.NotContains(t, msg, "fal-ai")

	for _, raw := range []struct {
		reason   string
		fallback string
	}{
		{"The service encountered an unexpected internal error.", ""},
		{"The service encountered an unexpected internal error.", "InternalServiceError"},
		{`{"error":{"code":"InternalServiceError","message":"The service encountered an unexpected internal error. Request id: 021794558290935"}}`, ""},
		{`{"error":{"code":"InternalServiceError","message":"Service unavailable temporarily"}}`, "video_generation_failed"},
		{`{"detail":"InternalServiceError"}`, "video_generation_failed"},
		{`{"detail":"InternalServiceError (request id: 021794558290935)"}`, "video_generation_failed"},
		{`{"detail":"An unexpected internal error occurred"}`, "video_generation_failed"},
	} {
		got, gotCode := NormalizeTaskPublicError(raw.reason, raw.fallback)
		require.Equal(t, "上游生成服务内部异常，本次未扣费，请稍后重试", got, raw.reason)
		require.Equal(t, "upstream_error", gotCode, raw.reason)
		again, againCode := NormalizeTaskPublicError(got, "")
		require.Equal(t, got, again)
		require.Equal(t, "upstream_error", againCode)
	}

	neutralCrowded, neutralCrowdedCode := NormalizeTaskPublicError(NeutralCrowdedTaskPublicMessage, "")
	require.Equal(t, NeutralCrowdedTaskPublicMessage, neutralCrowded)
	require.Equal(t, "upstream_crowded", neutralCrowdedCode)

	neutralInternal, neutralInternalCode := NormalizeTaskPublicError(NeutralInternalTaskPublicMessage, "")
	require.Equal(t, NeutralInternalTaskPublicMessage, neutralInternal)
	require.Equal(t, "upstream_error", neutralInternalCode)
}

func TestNormalizeTaskPublicErrorTranslatesCopyrightSensitiveAndSeedAudio500(t *testing.T) {
	cases := []struct {
		raw      string
		wantMsg  string
		wantCode string
	}{
		{
			raw:      "The output image may be related to copyright restrictions. Request id: 02177618162364000000000000000000000ffffac157dc3be0e19",
			wantMsg:  "生成图片未通过上游版权审核。请调整提示词；如使用了参考素材，请检查并更换后重新生成。",
			wantCode: "OutputImageSensitiveContentDetected.PolicyViolation",
		},
		{
			raw:      "The input image may be related to copyright restrictions. Request id: 02177618162364000000000000000000000ffffac157dc3be0e19",
			wantMsg:  "参考图片未通过上游版权审核。请检查并更换参考图片后重新生成。",
			wantCode: "InputImageSensitiveContentDetected.PolicyViolation",
		},
		{
			raw:      `{"error":{"code":"OutputVideoSensitiveContentDetected","message":"The output video may contain sensitive information. Request id: 0217761999"}}`,
			wantMsg:  "生成视频未通过内容安全审核。请调整提示词；如使用了参考素材，请检查并更换后重新生成。",
			wantCode: "OutputVideoSensitiveContentDetected",
		},
		{
			raw:      "The input text may contain sensitive information. Request id: 0217761888",
			wantMsg:  "输入文本未通过内容安全审核。请调整提示词后重新生成。",
			wantCode: "InputTextSensitiveContentDetected",
		},
		{
			raw:      `音频服务拒绝了这次请求：seedaudi api status 500, body: {"code":55001309,"message":"internal server error"}`,
			wantMsg:  ManagedAudioInternalTaskPublicMessage,
			wantCode: "upstream_error",
		},
	}
	for _, tc := range cases {
		got, code := NormalizeTaskPublicError(tc.raw, "")
		require.Equal(t, tc.wantMsg, got, tc.raw)
		require.Equal(t, tc.wantCode, code, tc.raw)
		require.NotContains(t, got, "0217761")
		again, againCode := NormalizeTaskPublicError(got, "")
		require.Equal(t, got, again, tc.raw)
		if tc.wantCode != "upstream_error" {
			require.Equal(t, tc.wantCode, againCode, tc.raw)
		}
	}

	// Unbracketed, unpunctuated-leading, "with Request id:", bracketed, RequestId:, and leading variants are stripped
	// without truncating legitimate validation messages (e.g. "request_id: must be 32 characters"), while sync
	// StripUpstreamRequestID preserves VOD (upstream_task_id: ...) and async NormalizeTaskPublicError drops it.
	for raw, want := range map[string]string{
		"invalid aspect ratio. Request id: 02177618162364":         "invalid aspect ratio",
		"invalid parameter with Request id: 02177618162364":        "invalid parameter",
		"invalid parameter (RequestId: 02177618162364)":            "invalid parameter",
		"invalid parameter [request_id: req-abc-123]":              "invalid parameter",
		"RequestId: 02177618162364, invalid parameter":             "invalid parameter",
		"RequestId: 0217 invalid parameter":                        "invalid parameter",
		"RequestId: 0217: invalid parameter":                       "invalid parameter",
		"RequestId: 0217/invalid parameter":                        "invalid parameter",
		"RequestId: 0217 RequestId: 0218 invalid parameter":        "invalid parameter",
		"InvalidParameter: request_id: 0217, please retry":         "InvalidParameter: please retry",
		"InvalidParameter: (RequestId: 0217), please retry":        "InvalidParameter: please retry",
		"生成失败：请求编号：0217，请重试":                                       "生成失败：请重试",
		"invalid parameter request_id: 0217 please retry":          "invalid parameter please retry",
		"invalid parameter. Request id: 0217. Please retry":        "invalid parameter. Please retry",
		"invalid parameter request_id: 0217, try again":            "invalid parameter, try again",
		"Request id: 02177618162364":                               "",
		"failed request_id=req_998877":                             "failed",
		"request_id: must be 32 characters":                        "request_id: must be 32 characters",
		"field error: request_id: invalid":                         "field error: request_id: invalid",
		"field error: request_id: must, RequestId: 02177618162364": "field error: request_id: must",
		"field hint (request_id: must)":                            "field hint (request_id: must)",
	} {
		require.Equal(t, want, StripUpstreamRequestID(raw), raw)
		normMsg, _ := NormalizeTaskPublicError(raw, "")
		require.Equal(t, want, normMsg, raw)
	}
	require.False(t, ContainsUpstreamRequestID("request_id: must be 32 characters"))
	require.False(t, ContainsTaskPublicRequestID("request_id: must be 32 characters"))
	require.True(t, ContainsUpstreamRequestID("RequestId: 0217 invalid parameter"))
	vodDiag := "图片生成失败 (upstream_task_id: 1250000000-AigcImageTask-abc) (upstream_request_id: req-vod-1)"
	require.Equal(t, vodDiag, StripUpstreamRequestID(vodDiag))
	require.False(t, ContainsUpstreamRequestID(vodDiag))
	require.True(t, ContainsTaskPublicRequestID(vodDiag))
	vodAsyncMsg, _ := NormalizeTaskPublicError(vodDiag, "")
	require.Equal(t, "图片生成失败", vodAsyncMsg)
}

func TestTranslateUpstreamMediaPolicyErrorMatrixNeverCollapsesConcreteMedia(t *testing.T) {
	directions := []struct {
		dir    string
		dirCap string
		zh     string
		en     string
	}{
		{"input", "Input", "参考", "Reference"},
		{"output", "Output", "生成", "Generated"},
	}
	mediaList := []struct {
		media    string
		mediaCap string
		zhIn     string
		zhOut    string
		enIn     string
		enOut    string
	}{
		{"text", "Text", "输入文本", "生成文字", "Input text", "Generated text"},
		{"image", "Image", "参考图片", "生成图片", "Reference image", "Generated image"},
		{"video", "Video", "参考视频", "生成视频", "Reference video", "Generated video"},
		{"audio", "Audio", "参考音频", "生成音频", "Reference audio", "Generated audio"},
	}
	causes := []struct {
		suffix    string
		phrase    string
		zhKeyword string
	}{
		{"", "may contain sensitive information", "未通过内容安全审核"},
		{".PolicyViolation", "may be related to copyright restrictions", "未通过上游版权审核"},
		{".PrivacyInformation", "may contain real person", "隐私审核"},
		{".DeepFake", "counterfeit documents or credentials", "未通过伪造内容审核"},
	}

	for _, d := range directions {
		for _, m := range mediaList {
			for _, c := range causes {
				code := d.dirCap + m.mediaCap + "SensitiveContentDetected" + c.suffix
				enRaw := "The request failed because the " + d.dir + " " + m.media + " " + c.phrase + ". Request id: 021799999999999"

				zhFromCode, codeOut, ok := TranslateUpstreamMediaPolicyErrorWithCode(code, "upstream rejected", true)
				require.True(t, ok, code)
				require.Equal(t, code, codeOut)

				zhFromMsg, msgCodeOut, ok := TranslateUpstreamMediaPolicyErrorWithCode("", enRaw, true)
				require.True(t, ok, enRaw)
				require.Equal(t, code, msgCodeOut)
				require.Equal(t, zhFromCode, zhFromMsg)

				expectedLabel := m.zhOut
				expectedEnLabel := m.enOut
				if d.dir == "input" {
					expectedLabel = m.zhIn
					expectedEnLabel = m.enIn
				}
				require.True(t, strings.HasPrefix(zhFromCode, expectedLabel), "got %q for %s", zhFromCode, code)
				require.NotContains(t, zhFromCode, "参考素材触发")
				require.NotContains(t, zhFromCode, "生成结果未通过")
				require.NotContains(t, zhFromCode, "生成结果触发")
				if d.dir == "input" && (m.media == "image" || m.media == "video") && c.suffix == ".PrivacyInformation" {
					require.Contains(t, zhFromCode, "疑似包含真人形象，该模型拒绝生成")
				} else {
					require.Contains(t, zhFromCode, c.zhKeyword)
				}

				enFromCode, _, ok := TranslateUpstreamMediaPolicyErrorWithCode(code, "", false)
				require.True(t, ok, code)
				require.True(t, strings.HasPrefix(enFromCode, expectedEnLabel), "got %q for %s", enFromCode, code)
				enFromMsg, _, ok := TranslateUpstreamMediaPolicyErrorWithCode("", enRaw, false)
				require.True(t, ok, enRaw)
				require.Equal(t, enFromCode, enFromMsg)

				again, againCode := NormalizeTaskPublicError(zhFromCode, "")
				require.Equal(t, zhFromCode, again)
				require.Equal(t, code, againCode)
			}
		}
	}

	audioOutCopy, audioOutCode, ok := TranslateUpstreamMediaPolicyErrorWithCode("OutputAudioSensitiveContentDetected.PolicyViolation", "The output audio may be related to copyright restrictions", true)
	require.True(t, ok)
	require.Equal(t, "OutputAudioSensitiveContentDetected.PolicyViolation", audioOutCode)
	require.Equal(t, "生成音频未通过上游版权审核。请调整音乐或音频相关提示词；如使用了参考音频，请检查并更换后重新生成。", audioOutCopy)

	inMediaMsg, inMediaCode, ok := TranslateUpstreamMediaPolicyError("The input media may be related to copyright restrictions", true)
	require.True(t, ok)
	require.Equal(t, "InputMediaCopyrightRestricted", inMediaCode)
	require.Equal(t, "参考素材未通过上游版权审核。请检查并更换参考素材后重新生成。", inMediaMsg)

	outMediaMsg, outMediaCode, ok := TranslateUpstreamMediaPolicyError("The output may contain sensitive information", true)
	require.True(t, ok)
	require.Equal(t, "OutputMediaSensitiveContent", outMediaCode)
	require.Equal(t, "生成结果未通过内容安全审核。请调整提示词或参考素材后重新生成。", outMediaMsg)

	_, _, ok = TranslateUpstreamMediaPolicyError("The prompt or reference image may contain sensitive information", true)
	require.False(t, ok)
	_, _, ok = TranslateUpstreamMediaPolicyError("The prompt or input may contain a real person", true)
	require.False(t, ok)
	_, _, ok = TranslateUpstreamMediaPolicyError("The input or output may contain sensitive information", true)
	require.False(t, ok)
	_, _, ok = TranslateUpstreamMediaPolicyError("The input may contain invalid JSON", true)
	require.False(t, ok)
}

func TestTranslateUpstreamMediaPolicyErrorBytePlusGenericInputRealPerson(t *testing.T) {
	const (
		rawJSON   = `{"error":{"code":"InputSensitiveContentDetected.PrivacyInformation","message":"The request failed because the input may contain a real person. Request id: 021796367830185f6ba3ba09f8d739ff3017972d8947b2eab4f3a","param":"content[2]","type":"BadRequest"}}`
		rawMsg    = "The request failed because the input may contain a real person. Request id: 021796367830185f6ba3ba09f8d739ff3017972d8947b2eab4f3a"
		wantZH    = "参考素材疑似包含真人形象，该模型拒绝生成。请检查并更换参考素材后重新生成。"
		wantEN    = "Reference media may contain a real person's likeness and was rejected by this model. Please replace the asset and try again"
		wantCode  = "InputSensitiveContentDetected.PrivacyInformation"
		leakReqID = "021796367830"
	)

	// Code + prose, prose-only, code-only, and raw JSON directly all resolve cleanly in ZH & EN.
	for _, tc := range []struct {
		name, code, raw string
	}{
		{"code_and_prose", wantCode, rawMsg},
		{"prose_only", "", rawMsg},
		{"code_only", wantCode, "upstream rejected"},
		{"raw_json_only", "", rawJSON},
		{"raw_json_with_placeholder_code", "fail_to_fetch_task", rawJSON},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gotZH, gotCode, ok := TranslateUpstreamMediaPolicyErrorWithCode(tc.code, tc.raw, true)
			require.True(t, ok)
			require.Equal(t, wantZH, gotZH)
			require.Equal(t, wantCode, gotCode)
			require.NotContains(t, gotZH, leakReqID)
			require.NotContains(t, gotZH, "{")

			gotEN, gotEnCode, ok := TranslateUpstreamMediaPolicyErrorWithCode(tc.code, tc.raw, false)
			require.True(t, ok)
			require.Equal(t, wantEN, gotEN)
			require.Equal(t, wantCode, gotEnCode)
			require.NotContains(t, gotEN, leakReqID)
			require.NotContains(t, gotEN, "{")
		})
	}

	// Poll translation handles real-person prose while preserving non-prose rejection behavior.
	pollZH, pollCode, ok := TranslateUpstreamMediaPolicyErrorFromPoll(wantCode, rawMsg, true)
	require.True(t, ok)
	require.Equal(t, wantZH, pollZH)
	require.Equal(t, wantCode, pollCode)
	require.NotContains(t, pollZH, leakReqID)

	_, _, ok = TranslateUpstreamMediaPolicyErrorFromPoll(wantCode, "rejected", true)
	require.False(t, ok)

	// NormalizeTaskPublicError handles raw JSON with empty or placeholder fallback code idempotently.
	for _, fallback := range []string{"", "video_generation_failed", "failed"} {
		got, gotCode := NormalizeTaskPublicError(rawJSON, fallback)
		require.Equal(t, wantZH, got)
		require.Equal(t, wantCode, gotCode)
		require.NotContains(t, got, leakReqID)
		require.NotContains(t, got, "{")

		again, againCode := NormalizeTaskPublicError(got, "")
		require.Equal(t, wantZH, again)
		require.Equal(t, wantCode, againCode)
	}

	// Concrete medium prose with "a real person" keeps concrete attribution (does not collapse to 参考素材).
	imgZH, imgCode, ok := TranslateUpstreamMediaPolicyError("The request failed because the input image may contain a real person. Request id: 021796367830", true)
	require.True(t, ok)
	require.Equal(t, "InputImageSensitiveContentDetected.PrivacyInformation", imgCode)
	require.Equal(t, "参考图片疑似包含真人形象，该模型拒绝生成。请检查并更换参考图片后重新生成。", imgZH)

	// Generic-subject Ark codes across directions and causes resolve cleanly as media: "media".
	for _, tc := range []struct {
		code, wantZH, wantCode string
	}{
		{"InputSensitiveContentDetected", "参考素材未通过内容安全审核。请检查并更换参考素材后重新生成。", "InputMediaSensitiveContent"},
		{"InputSensitiveContentDetected.PolicyViolation", "参考素材未通过上游版权审核。请检查并更换参考素材后重新生成。", "InputMediaCopyrightRestricted"},
		{"InputSensitiveContentDetected.PrivacyInformation", wantZH, "InputSensitiveContentDetected.PrivacyInformation"},
		{"InputSensitiveContentDetected.DeepFake", "参考素材未通过伪造内容审核。请检查并更换参考素材后重新生成。", "InputSensitiveContentDetected.DeepFake"},
		{"OutputSensitiveContentDetected", "生成结果未通过内容安全审核。请调整提示词或参考素材后重新生成。", "OutputMediaSensitiveContent"},
		{"OutputSensitiveContentDetected.PolicyViolation", "生成结果未通过上游版权审核。请调整提示词或参考素材后重新生成。", "OutputMediaCopyrightRestricted"},
		{"OutputSensitiveContentDetected.PrivacyInformation", "生成结果未通过隐私审核。请调整提示词或参考素材后重新生成。", "OutputSensitiveContentDetected.PrivacyInformation"},
		{"OutputSensitiveContentDetected.DeepFake", "生成结果未通过伪造内容审核。请调整提示词或参考素材后重新生成。", "OutputSensitiveContentDetected.DeepFake"},
	} {
		msg, canonical, ok := TranslateUpstreamMediaPolicyErrorWithCode(tc.code, "", true)
		require.True(t, ok, tc.code)
		require.Equal(t, tc.wantZH, msg, tc.code)
		require.Equal(t, tc.wantCode, canonical, tc.code)
	}
}

func TestNormalizeTaskPublicErrorAlignsVODAuditBlocksAndProviderFallbacks(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		fallback string
		wantMsg  string
		wantCode string
		wantEn   string
	}{
		{
			name:     "wand_output_video_porn_audit_block",
			raw:      "task failed with status: FAIL, message: audit block video_output: label=Porn",
			fallback: "ContentViolated",
			wantMsg:  "生成视频未通过内容安全审核。请调整提示词；如使用了参考素材，请检查并更换后重新生成。",
			wantCode: "ContentViolated",
			wantEn:   "Generated video did not pass content safety review. Please adjust the prompt or replace any reference assets and try again",
		},
		{
			name:     "wand_video_polity_audit_block",
			raw:      "task failed with status: FAIL, message: audit block video: label=Polity",
			fallback: "ContentViolated",
			wantMsg:  "生成视频未通过内容安全审核。请调整提示词；如使用了参考素材，请检查并更换后重新生成。",
			wantCode: "ContentViolated",
			wantEn:   "Generated video did not pass content safety review. Please adjust the prompt or replace any reference assets and try again",
		},
		{
			name:     "audit_block_input_image_copyright",
			raw:      "task failed with status: FAIL, message: audit block image_input: label=Copyright",
			fallback: "ContentViolated",
			wantMsg:  "参考图片未通过上游版权审核。请检查并更换参考图片后重新生成。",
			wantCode: "ContentViolated",
			wantEn:   "Reference image triggered copyright or portrait restrictions. Please replace the reference image and try again",
		},
		{
			name:     "bare_content_violated_code",
			raw:      "rejected",
			fallback: "ContentViolated",
			wantMsg:  "生成结果未通过内容安全审核。请调整提示词或参考素材后重新生成。",
			wantCode: "ContentViolated",
			wantEn:   "Generated output did not pass content safety review. Please adjust the prompt or replace any reference assets and try again",
		},
		{
			name:     "tokenhub_prompt_violation_json",
			raw:      `{"status":"failed","error":{"code":"InvalidParameter.ViolationContent","message":"Input Prompt violates policy"}}`,
			fallback: "",
			wantMsg:  "输入文本未通过内容安全审核。请调整提示词后重新生成。",
			wantCode: "InvalidParameter.ViolationContent",
		},
		{
			name:     "violation_content_without_subject_does_not_blame_reference_media",
			raw:      "rejected",
			fallback: "InvalidParameter.ViolationContent",
			wantMsg:  "生成结果未通过内容安全审核。请调整提示词或参考素材后重新生成。",
			wantCode: "InvalidParameter.ViolationContent",
			wantEn:   "Generated output did not pass content safety review. Please adjust the prompt or replace any reference assets and try again",
		},
		{
			name:     "violation_content_with_output_audit_block_keeps_output_direction",
			raw:      "task failed with status: FAIL, message: audit block video_output: label=Porn",
			fallback: "InvalidParameter.ViolationContent",
			wantMsg:  "生成视频未通过内容安全审核。请调整提示词；如使用了参考素材，请检查并更换后重新生成。",
			wantCode: "InvalidParameter.ViolationContent",
			wantEn:   "Generated video did not pass content safety review. Please adjust the prompt or replace any reference assets and try again",
		},
		{
			name:     "zero_placeholder_code_upgrades_to_policy_code",
			raw:      "task failed with status: FAIL, message: audit block video_output: label=Porn",
			fallback: "0",
			wantMsg:  "生成视频未通过内容安全审核。请调整提示词；如使用了参考素材，请检查并更换后重新生成。",
			wantCode: "OutputVideoSensitiveContentDetected",
		},
		{
			name:     "vod_content_review_failed_code",
			raw:      "rejected",
			fallback: "FailedOperation.ContentReviewFailed",
			wantMsg:  "生成结果未通过内容安全审核。请调整提示词或参考素材后重新生成。",
			wantCode: "FailedOperation.ContentReviewFailed",
			wantEn:   "Generated output did not pass content safety review. Please adjust the prompt or replace any reference assets and try again",
		},
		{
			name:     "wand_empty_task_fail_wrapper",
			raw:      "task failed with status: FAIL, message:",
			fallback: "video_generation_failed",
			wantMsg:  InternalTaskPublicMessage,
			wantCode: "upstream_error",
		},
		{
			name:     "wand_request_id_only_task_fail_wrapper",
			raw:      "task failed with status: FAIL, message: Request id: 0217999888",
			fallback: "video_generation_failed",
			wantMsg:  InternalTaskPublicMessage,
			wantCode: "upstream_error",
		},
		{
			name:     "wand_punctuation_only_task_fail_wrapper",
			raw:      "task failed with status: FAIL, message: .",
			fallback: "video_generation_failed",
			wantMsg:  InternalTaskPublicMessage,
			wantCode: "upstream_error",
		},
		{
			name:     "wand_draft_task_resolution",
			raw:      `AdditionalParameters.draft_task_id requires ExtraParameters.Resolution "1080P"`,
			fallback: "InvalidParameter",
			wantMsg:  "基于样片精修（draft_task_id）仅支持 1080p 分辨率，本次未扣费，请调整分辨率后重试",
			wantCode: "InvalidParameter",
		},
		{
			name:     "wan3_combined_duration_limit",
			raw:      "task failed with status: FAIL, message: input_video_duration(4.83s) + duration(30.0s) = 34.83s exceeds 30s limit",
			fallback: "InvalidParameter",
			wantMsg:  "参考视频与生成总时长超出上限（当前共 34.83 秒，上限 30 秒），本次未扣费，请缩短参考视频或生成时长后重试",
			wantCode: "InvalidParameter",
		},
		{
			name:     "wan3_unsupported_gif_format",
			raw:      "task failed with status: FAIL, message: Image format gif is not supported. Supported formats: ['jpeg', 'jpg', 'png', 'bmp', 'webp'] (media[1], )",
			fallback: "InvalidParameter",
			wantMsg:  "参考图片格式不受支持（不支持 gif），本次未扣费，请转换为 JPG/PNG/WEBP 后重试",
			wantCode: "invalid_reference_media",
		},
		{
			name:     "supplier_bare_fal_failure",
			raw:      "fal video generation failed",
			fallback: "video_generation_failed",
			wantMsg:  InternalTaskPublicMessage,
			wantCode: "upstream_error",
		},
		{
			name:     "supplier_bare_higgsfield_failure",
			raw:      "Higgsfield video generation failed",
			fallback: "video_generation_failed",
			wantMsg:  InternalTaskPublicMessage,
			wantCode: "upstream_error",
		},
		{
			name:     "supplier_bare_tokenhub_failure",
			raw:      "tokenhub kling task failed",
			fallback: "failed",
			wantMsg:  InternalTaskPublicMessage,
			wantCode: "upstream_error",
		},
		{
			name:     "supplier_bare_topaz_failure",
			raw:      "Topaz upscaling failed",
			fallback: "upscale_failed",
			wantMsg:  InternalTaskPublicMessage,
			wantCode: "upstream_error",
		},
		{
			name:     "bare_http_400_bad_request",
			raw:      "HTTP Error 400: Bad Request",
			fallback: "video_generation_failed",
			wantMsg:  "上游拒绝了此次请求参数，本次未扣费，请检查提示词或参考素材后重试",
			wantCode: "InvalidParameter",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.True(t, ShouldNormalizeTaskPublicError(tc.fallback, tc.raw))
			got, gotCode := NormalizeTaskPublicError(tc.raw, tc.fallback)
			require.Equal(t, tc.wantMsg, got)
			require.Equal(t, tc.wantCode, gotCode)
			require.NotContains(t, strings.ToLower(got), "audit block")
			require.NotContains(t, strings.ToLower(got), "fal ")
			require.NotContains(t, strings.ToLower(got), "higgsfield")
			require.NotContains(t, strings.ToLower(got), "tokenhub")
			require.NotContains(t, strings.ToLower(got), "topaz")

			again, _ := NormalizeTaskPublicError(got, "")
			require.Equal(t, got, again, "normalization must be idempotent")

			if tc.wantEn != "" {
				enMsg, _, ok := TranslateUpstreamMediaPolicyErrorWithCode(tc.fallback, tc.raw, false)
				require.True(t, ok)
				require.Equal(t, tc.wantEn, enMsg)
			}
		})
	}

	// Negative draft_task_id wording must not be inverted into "only supports 480p".
	negDraft, _ := NormalizeTaskPublicError(`AdditionalParameters.draft_task_id does not support ExtraParameters.Resolution "480P"`, "InvalidParameter")
	require.NotContains(t, negDraft, "仅支持 480p")
}

func TestFormatReferenceAssetPrepErrorMasksUpstreamQuotaAndRateLimit(t *testing.T) {
	zhInfo := &RelayInfo{WalletMarket: "enterprise"}
	enInfo := &RelayInfo{WalletMarket: "global"}

	for _, tc := range []struct {
		name   string
		rawErr string
		wantZH string
		wantEN string
	}{
		{
			name:   "byteplus_write_qpm_exceeded",
			rawErr: "QuotaWriteQPMExceeded: Create asset rate limit exceeded, please retry later.",
			wantZH: CrowdedTaskPublicMessage,
			wantEN: "The video generation channel is currently busy; no video generation was submitted, please retry later",
		},
		{
			name:   "byteplus_shared_pool_exceeded",
			rawErr: "QuotaSharedPoolExceeded: Asset quota exceeded: the shared pool for projects without explicit allocation is full.",
			wantZH: CrowdedTaskPublicMessage,
			wantEN: "The video generation channel is currently busy; no video generation was submitted, please retry later",
		},
		{
			name:   "ark_asset_api_502",
			rawErr: "ark asset API status 502",
			wantZH: InternalTaskPublicMessage,
			wantEN: "Upstream generation service encountered an internal error; no video generation was submitted, please retry later",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prepErr := &ReferenceAssetPrepError{Kind: "image", Ordinal: 1, Err: errors.New(tc.rawErr)}
			gotZH := FormatReferenceAssetPrepError(nil, zhInfo, prepErr)
			require.Equal(t, tc.wantZH, gotZH)
			require.NotContains(t, gotZH, "@图片1")
			require.NotContains(t, gotZH, "Quota")

			gotEN := FormatReferenceAssetPrepError(nil, enInfo, prepErr)
			require.Equal(t, tc.wantEN, gotEN)
			require.NotContains(t, gotEN, "@image1")
			require.NotContains(t, gotEN, "Quota")
		})
	}

	// Historical or raw task fail_reason carrying Ark asset quota/QPM errors also normalizes idempotently.
	for _, raw := range []string{
		"第 1 张参考图（@图片1）未通过上游素材校验（QuotaWriteQPMExceeded: Create asset rate limit exceeded, please retry later），本次未扣费，请检查或更换该素材后重试",
		"第 1 张参考图（@图片1）未通过上游素材校验（QuotaSharedPoolExceeded: Asset quota exceeded: the shared pool for projects without explicit allocation is full），本次未扣费，请检查或更换该素材后重试",
	} {
		require.True(t, ShouldNormalizeTaskPublicError("", raw))
		msg, code := NormalizeTaskPublicError(raw, "")
		require.Equal(t, CrowdedTaskPublicMessage, msg)
		require.Equal(t, "upstream_crowded", code)
		againMsg, againCode := NormalizeTaskPublicError(msg, "")
		require.Equal(t, CrowdedTaskPublicMessage, againMsg)
		require.Equal(t, "upstream_crowded", againCode)
	}

	// User-supplied URL returning 429/503 during upstream download must stay attributed to the slot, never masked as crowded/internal.
	for _, downloadRaw := range []string{
		"InvalidParameter.DownloadFailed: [Failed to download media from the provided URL.] status 429 Too Many Requests",
		"InvalidParameter.DownloadFailed: [Failed to download media from the provided URL.] status 503 ServiceUnavailable",
	} {
		prepErr := &ReferenceAssetPrepError{Kind: "image", Ordinal: 2, Err: errors.New(downloadRaw)}
		gotZH := FormatReferenceAssetPrepError(nil, zhInfo, prepErr)
		require.Equal(t, "第 2 张参考图（@图片2）无法被上游读取或链接已失效，本次未扣费，请重新上传该素材后重试", gotZH)
		gotEN := FormatReferenceAssetPrepError(nil, enInfo, prepErr)
		require.Equal(t, "Reference image #2 (@image2) could not be fetched by upstream; no video generation was submitted, please re-upload and retry", gotEN)
	}
}

func TestNormalizeTaskPublicErrorLocalizesSelfHostedQueueFull(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		fallback string
	}{
		{
			name:     "h3_gateway_json_envelope_with_fallback",
			raw:      `{"error": {"message": "Queue for partition 'ref2va' is full (max 20)", "type": "rate_limit_error", "code": "queue_full", "queue_depth": 20, "max_queue_depth": 20, "retry_after_seconds": 90}}`,
			fallback: "video_generation_failed",
		},
		{
			name:     "h3_gateway_plain_text",
			raw:      `Queue for partition 'fl2va' is full (max 20)`,
			fallback: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.True(t, ShouldNormalizeTaskPublicError(tc.fallback, tc.raw))
			msg, code := NormalizeTaskPublicError(tc.raw, tc.fallback)
			require.Equal(t, CrowdedTaskPublicMessage, msg)
			require.Equal(t, "upstream_crowded", code)
			againMsg, againCode := NormalizeTaskPublicError(msg, "")
			require.Equal(t, CrowdedTaskPublicMessage, againMsg)
			require.Equal(t, "upstream_crowded", againCode)
		})
	}
}

func TestNormalizeTaskPublicErrorHandlesUpstreamEmptyOutput(t *testing.T) {
	require.True(t, ShouldNormalizeTaskPublicError(UpstreamEmptyOutputErrorCode, UpstreamEmptyOutputPublicMessage))
	require.True(t, ShouldNormalizeTaskPublicError("", UpstreamEmptyOutputPublicMessage))
	require.True(t, ShouldNormalizeTaskPublicError(UpstreamEmptyOutputErrorCode, "raw message"))

	msgZH, codeZH := NormalizeTaskPublicErrorForLang("", UpstreamEmptyOutputErrorCode, nil, true)
	require.Equal(t, UpstreamEmptyOutputPublicMessage, msgZH)
	require.Equal(t, UpstreamEmptyOutputErrorCode, codeZH)

	msgEN, codeEN := NormalizeTaskPublicErrorForLang("", UpstreamEmptyOutputErrorCode, nil, false)
	require.Equal(t, "Upstream finished the task without returning a usable media file; no charge was incurred, please retry", msgEN)
	require.Equal(t, UpstreamEmptyOutputErrorCode, codeEN)

	againEN, againCode := NormalizeTaskPublicErrorForLang(UpstreamEmptyOutputPublicMessage, "", nil, false)
	require.Equal(t, msgEN, againEN)
	require.Equal(t, UpstreamEmptyOutputErrorCode, againCode)
}

func TestIsDeliverableHTTPSMediaURL(t *testing.T) {
	require.True(t, IsDeliverableHTTPSMediaURL("https://cdn.example.com/out.mp4?token=1"))
	require.True(t, IsDeliverableHTTPSMediaURL("  HTTPS://cdn.example.com:8443/out.mp4  "))
	for _, bad := range []string{
		"",
		"   ",
		"http://cdn.example.com/out.mp4",
		"https://user:pass@cdn.example.com/out.mp4",
		"https://:443/out.mp4",
		"https://cdn.example.com/out.mp4#frag",
		"https:opaque",
	} {
		require.False(t, IsDeliverableHTTPSMediaURL(bad), bad)
	}
}

func TestNormalizeTaskPublicErrorProdAuditPatterns(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		code     string
		kinds    []string
		wantZH   string
		wantEN   string
		wantCode string
	}{
		{
			name:     "qwen_image_rate_limit_exceeded",
			raw:      "Requests rate limit exceeded, please try again later. For details, see",
			code:     "rate_limit_exceeded",
			wantZH:   CrowdedTaskPublicMessage,
			wantEN:   "The generation channel is currently busy; no charge was incurred, please retry later",
			wantCode: "upstream_crowded",
		},
		{
			name:     "supplier_account_balance_not_enough",
			raw:      "Account balance not enough, please recharge",
			code:     "invalid_request",
			wantZH:   CrowdedTaskPublicMessage,
			wantEN:   "The generation channel is currently busy; no charge was incurred, please retry later",
			wantCode: "upstream_crowded",
		},
		{
			name:     "risk_control_system_rejection",
			raw:      "Failure to pass the risk control system",
			code:     "invalid_request",
			wantZH:   "输入内容或生成结果未通过内容安全审核，本次未扣费，请调整提示词或参考素材后重试",
			wantEN:   "Input or generated output did not pass content moderation; no charge was incurred, please adjust your prompt or reference media and retry",
			wantCode: "content_moderation_rejected",
		},
		{
			name:     "green_net_text_input",
			raw:      "Green net check rejected text (input)",
			code:     "invalid_request",
			wantZH:   "输入文本未通过内容安全审核。请调整提示词后重新生成。",
			wantEN:   "Input text did not pass content safety review. Please adjust the prompt and try again",
			wantCode: "InputTextSensitiveContentDetected",
		},
		{
			name:     "green_net_image_input",
			raw:      "Green net check rejected image (input)",
			code:     "invalid_request",
			wantZH:   "参考图片未通过内容安全审核。请检查并更换参考图片后重新生成。",
			wantEN:   "Reference image did not pass content safety review. Please replace the reference image and try again",
			wantCode: "InputImageSensitiveContentDetected",
		},
		{
			name:     "green_net_video_output",
			raw:      "Green net check rejected video (output)",
			code:     "video_generation_failed",
			wantZH:   "生成视频未通过内容安全审核。请调整提示词；如使用了参考素材，请检查并更换后重新生成。",
			wantEN:   "Generated video did not pass content safety review. Please adjust the prompt or replace any reference assets and try again",
			wantCode: "OutputVideoSensitiveContentDetected",
		},
		{
			name:     "check_input_text_security_failed",
			raw:      "check input text security failed",
			code:     "invalid_request",
			wantZH:   "输入文本未通过内容安全审核。请调整提示词后重新生成。",
			wantEN:   "Input text did not pass content safety review. Please adjust the prompt and try again",
			wantCode: "InputTextSensitiveContentDetected",
		},
		{
			name:     "wan_face_detection_suspect",
			raw:      "detected real person face",
			code:     "FaceDetectionSuspect",
			wantZH:   "参考素材疑似包含真人形象，该模型拒绝生成。请检查并更换参考素材后重新生成。",
			wantEN:   "Reference media may contain a real person's likeness and was rejected by this model. Please replace the asset and try again",
			wantCode: "FaceDetectionSuspect",
		},
		{
			name:     "wan_total_audio_duration_exceeded",
			raw:      "Total audio duration must not exceed 45 seconds",
			code:     "InvalidParameter",
			wantZH:   "参考音频总时长超出上限（最多 45 秒），本次未扣费，请裁剪或减少参考音频后重试",
			wantEN:   "Total reference audio duration exceeds the limit (max 45s); no charge was incurred, please trim or reduce the reference audio and retry",
			wantCode: "InvalidParameter",
		},
		{
			name:     "happywan_video_fps_range",
			raw:      "media[1]: Input video average fps must be 24 to 60",
			code:     "InvalidParameter",
			kinds:    []string{"image", "video"},
			wantZH:   "第 1 个参考视频（@视频1）帧率不符合模型要求（需在 24–60 fps 之间），本次未扣费，请转换该视频帧率后重试",
			wantEN:   "Reference video #1 (@video1) frame rate is outside the supported range (must be 24–60 fps); no charge was incurred, please convert the video frame rate and retry",
			wantCode: "invalid_reference_media",
		},
		{
			name:     "seedream_layer_too_complex",
			raw:      "The image is too complex to decompose into layers.",
			code:     "InvalidParameter",
			wantZH:   "参考图画面结构过于复杂，无法进行图层拆分，本次未扣费，请更换主体更清晰的参考图后重试",
			wantEN:   "Reference image is too complex to decompose into layers; no charge was incurred, please try another image with clearer subjects",
			wantCode: "InvalidParameter",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.True(t, ShouldNormalizeTaskPublicError(tc.code, tc.raw))
			gotZH, gotCode := NormalizeTaskPublicErrorForLang(tc.raw, tc.code, tc.kinds, true)
			require.Equal(t, tc.wantZH, gotZH)
			require.Equal(t, tc.wantCode, gotCode)
			gotEN, gotENCode := NormalizeTaskPublicErrorForLang(tc.raw, tc.code, tc.kinds, false)
			require.Equal(t, tc.wantEN, gotEN)
			require.Equal(t, tc.wantCode, gotENCode)
		})
	}

	t.Run("reference_download_429_never_masked_as_crowded", func(t *testing.T) {
		raw := "InvalidParameter.DownloadFailed: [Failed to download media from the provided URL.] status 429 Too Many Requests"
		gotZH, gotCode := NormalizeTaskPublicErrorForLang(raw, "InvalidParameter.DownloadFailed", nil, true)
		require.Equal(t, "media_download_failed", gotCode)
		require.NotEqual(t, CrowdedTaskPublicMessage, gotZH)
		require.Contains(t, gotZH, "参考素材")

		h3Raw := "Failed to download reference image (HTTP 429): Too Many Requests"
		h3ZH, h3Code := NormalizeTaskPublicErrorForLang(h3Raw, "", nil, true)
		require.NotEqual(t, "upstream_crowded", h3Code)
		require.NotEqual(t, CrowdedTaskPublicMessage, h3ZH)
		require.Contains(t, h3ZH, "参考图")
	})

	t.Run("en_and_neutral_capacity_internal_copy_idempotent_with_code", func(t *testing.T) {
		gotEN, codeEN := NormalizeTaskPublicErrorForLang(CrowdedTaskPublicMessageEN, "", nil, false)
		require.Equal(t, CrowdedTaskPublicMessageEN, gotEN)
		require.Equal(t, "upstream_crowded", codeEN)

		neutralToEN, neutralCode := NormalizeTaskPublicErrorForLang(NeutralCrowdedTaskPublicMessage, "", nil, false)
		require.Equal(t, CrowdedTaskPublicMessageEN, neutralToEN)
		require.Equal(t, "upstream_crowded", neutralCode)

		errEN, errCode := NormalizeTaskPublicErrorForLang(InternalTaskPublicMessageEN, "", nil, false)
		require.Equal(t, InternalTaskPublicMessageEN, errEN)
		require.Equal(t, "upstream_error", errCode)

		neutralErrToEN, neutralErrCode := NormalizeTaskPublicErrorForLang(NeutralInternalTaskPublicMessage, "", nil, false)
		require.Equal(t, NeutralInternalTaskPublicMessageEN, neutralErrToEN)
		require.Equal(t, "upstream_error", neutralErrCode)
	})
}
