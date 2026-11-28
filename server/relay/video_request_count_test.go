package relay

import (
	"bytes"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func videoCountCtx(t *testing.T, marked bool, contentType, body string) *gin.Context {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", contentType)
	if marked {
		c.Set(string(constant.ContextKeyVideoBatchEntry), true)
	}
	return c
}

func multipartVideoBody(t *testing.T, fields map[string]string, repeatedN bool) (string, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for key, value := range fields {
		require.NoError(t, w.WriteField(key, value))
	}
	if repeatedN {
		require.NoError(t, w.WriteField("n", "1"))
		require.NoError(t, w.WriteField("n", "2"))
	}
	require.NoError(t, w.Close())
	return w.FormDataContentType(), buf.String()
}

// Only the routes the router marked with middleware.VideoBatchEntry take part:
// Kling/Jimeng/Suno and the read routes keep their existing behavior and are
// read as a single request.
func TestVideoCountContractOnlyAppliesToMarkedEntries(t *testing.T) {
	count, err := validateRequestedVideoCount(videoCountCtx(t, false, "application/json", `{"prompt":"cube","n":3}`))
	require.NoError(t, err)
	require.Equal(t, 1, count)
}

func TestVideoCountContractReadsTheRequestedCount(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want int
	}{
		"absent":  {`{"prompt":"cube"}`, 1},
		"single":  {`{"prompt":"cube","n":1}`, 1},
		"batch":   {`{"prompt":"cube","n":3}`, 3},
		"at cap":  {`{"prompt":"cube","n":4}`, 4},
		"as text": {`{"prompt":"cube","n":"2"}`, 2},
	} {
		t.Run(name, func(t *testing.T) {
			count, err := validateRequestedVideoCount(videoCountCtx(t, true, "application/json", tc.body))
			require.NoError(t, err)
			require.Equal(t, tc.want, count)
		})
	}
}

func TestVideoCountContractRejectsMalformedCountBeforeCharge(t *testing.T) {
	for name, body := range map[string]string{
		"zero":     `{"prompt":"cube","n":0}`,
		"negative": `{"prompt":"cube","n":-2}`,
		"decimal":  `{"prompt":"cube","n":1.5}`,
		"boolean":  `{"prompt":"cube","n":true}`,
		"null":     `{"prompt":"cube","n":null}`,
		"text":     `{"prompt":"cube","n":"two"}`,
		"over cap": `{"prompt":"cube","n":5}`,
	} {
		t.Run(name, func(t *testing.T) {
			count, err := validateRequestedVideoCount(videoCountCtx(t, true, "application/json", body))
			require.EqualError(t, err, "n must be an integer between 1 and 4")
			require.Zero(t, count)
			require.Equal(t, "invalid_video_parameters", requestedVideoCountErrorCode(err))
		})
	}
}

func TestVideoCountContractRejectsNestedCount(t *testing.T) {
	_, err := validateRequestedVideoCount(videoCountCtx(t, true, "application/json", `{"prompt":"cube","metadata":{"n":2}}`))
	require.EqualError(t, err, "n must be declared at the top level")
}

// A batch is opt-in twice over: the deployment must enable the batch path, and
// the request must have been claimed so the paid generations have one receipt.
func TestVideoBatchAdmissionRequiresTheSwitchAndAReplayableRequest(t *testing.T) {
	c := videoCountCtx(t, true, "application/json", `{"prompt":"cube","n":2}`)

	err := videoBatchAdmission(c, 2)
	require.True(t, errors.Is(err, errVideoBatchNotEnabled))
	require.Equal(t, "video_batch_unavailable", requestedVideoCountErrorCode(err))

	t.Setenv("VIDEO_BATCH_ENABLED", "true")
	err = videoBatchAdmission(c, 2)
	require.True(t, errors.Is(err, errVideoBatchNeedsIdempotency))
	require.Equal(t, "video_batch_unavailable", requestedVideoCountErrorCode(err))

	c.Set(service.VideoSubmissionContextKey, &model.VideoSubmission{ID: "claim"})
	require.NoError(t, videoBatchAdmission(c, 2))

	// A single video never needs the switch, the guard or a claim.
	t.Setenv("VIDEO_BATCH_ENABLED", "false")
	require.NoError(t, videoBatchAdmission(videoCountCtx(t, true, "application/json", `{"prompt":"cube","n":1}`), 1))
}

// Edits and remix stay single-video entries until their own acceptance runs, even
// when the batch switch is on.
func TestVideoBatchAdmissionKeepsEditsAndRemixSingleVideo(t *testing.T) {
	t.Setenv("VIDEO_BATCH_ENABLED", "true")
	for _, path := range []string{"/v1/videos/edits", "/v1/videos/video_abc/remix"} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"prompt":"cube","n":2}`))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set(string(constant.ContextKeyVideoBatchEntry), true)
		c.Set(service.VideoSubmissionContextKey, &model.VideoSubmission{ID: "claim"})
		err := videoBatchAdmission(c, 2)
		require.ErrorIs(t, err, errVideoBatchEntrySingleOnly, path)
		require.Equal(t, "video_batch_unavailable", requestedVideoCountErrorCode(err))
		require.NoError(t, videoBatchAdmission(c, 1), "the single-video contract is untouched")
	}
}

func TestVideoCountContractReadsMultipartText(t *testing.T) {
	contentType, body := multipartVideoBody(t, map[string]string{"prompt": "cube", "n": "1"}, false)
	count, err := validateRequestedVideoCount(videoCountCtx(t, true, contentType, body))
	require.NoError(t, err)
	require.Equal(t, 1, count)

	contentType, body = multipartVideoBody(t, map[string]string{"prompt": "cube", "n": "2"}, false)
	count, err = validateRequestedVideoCount(videoCountCtx(t, true, contentType, body))
	require.NoError(t, err)
	require.Equal(t, 2, count)

	contentType, body = multipartVideoBody(t, map[string]string{"prompt": "cube"}, true)
	_, err = validateRequestedVideoCount(videoCountCtx(t, true, contentType, body))
	require.EqualError(t, err, "n must be an integer between 1 and 4")
}

// A body this layer cannot read keeps the existing per-model error instead of
// failing earlier with a different one.
func TestVideoCountContractLeavesUnreadableBodyAlone(t *testing.T) {
	for _, tc := range []struct{ contentType, body string }{
		{"application/json", `{"prompt":`},
		{"text/plain", `not json`},
	} {
		count, err := validateRequestedVideoCount(videoCountCtx(t, true, tc.contentType, tc.body))
		require.NoError(t, err)
		require.Equal(t, 1, count)
	}
}

// A multipart upload carries its own boundary and form fields, so a batch cannot
// replay one frozen body per position yet: refuse it instead of sending a body
// the provider will reject (or, worse, one that still contains `n`).
func TestVideoBatchAdmissionRefusesMultipartUploads(t *testing.T) {
	t.Setenv("VIDEO_BATCH_ENABLED", "true")
	contentType, body := multipartVideoBody(t, map[string]string{"prompt": "cube", "n": "2"}, false)
	c := videoCountCtx(t, true, contentType, body)
	c.Set(service.VideoSubmissionContextKey, &model.VideoSubmission{ID: "claim"})

	err := videoBatchAdmission(c, 2)
	require.ErrorIs(t, err, errVideoBatchMultipartUnsupported)
	require.Equal(t, "video_batch_unavailable", requestedVideoCountErrorCode(err))
	require.NoError(t, videoBatchAdmission(c, 1), "a single video from an upload keeps working")
}

// The count is a BeefAPI contract field: it must never reach the provider, which
// would create n videos per position.
func TestVideoBatchPayloadDropsTheRequestCount(t *testing.T) {
	payload := []byte(`{"model":"seedance-2.0-fast","prompt":"cube","n":2,"seconds":4}`)
	normalized := normalizeVideoBatchPayload(payload)
	require.NotContains(t, string(normalized), `"n"`)
	require.Contains(t, string(normalized), `"prompt":"cube"`)

	// A body without the field is passed through untouched, and a body that is not
	// a JSON object is left for the adapter that produced it.
	untouched := []byte(`{"prompt":"cube"}`)
	require.JSONEq(t, string(untouched), string(normalizeVideoBatchPayload(untouched)))
	require.Equal(t, []byte("not-json"), normalizeVideoBatchPayload([]byte("not-json")))
}
