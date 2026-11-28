package middleware

import (
	"bytes"
	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"mime/multipart"
	"net/http/httptest"
	"testing"
)

func fingerprint(t *testing.T, contentType string, body []byte) string {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/videos", bytes.NewReader(body))
	storage, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	defer common.CleanupBodyStorage(c)
	hash, err := videoRequestFingerprint("scope", "/v1/videos", contentType, storage)
	require.NoError(t, err)
	return hash
}
func TestVideoFingerprintJSONAndMultipartSDKRetries(t *testing.T) {
	a := fingerprint(t, "application/json", []byte(`{"model":"grok","n":9007199254740993,"flag":false}`))
	require.Equal(t, a, fingerprint(t, "application/json; charset=utf-8", []byte("{\n\"flag\":false,\"n\":9007199254740993, \"model\":\"grok\"}")))
	require.NotEqual(t, a, fingerprint(t, "application/json", []byte(`{"model":"grok","n":9007199254740992,"flag":false}`)))
	build := func(boundary, value string) (string, []byte) {
		var b bytes.Buffer
		w := multipart.NewWriter(&b)
		require.NoError(t, w.SetBoundary(boundary))
		require.NoError(t, w.WriteField("prompt", value))
		p, err := w.CreateFormFile("input_reference", "ref.mp4")
		require.NoError(t, err)
		_, err = p.Write([]byte("video bytes"))
		require.NoError(t, err)
		require.NoError(t, w.Close())
		return w.FormDataContentType(), b.Bytes()
	}
	typ, body := build("first-sdk-boundary", "hello")
	first := fingerprint(t, typ, body)
	typ, body = build("second-sdk-boundary", "hello")
	require.Equal(t, first, fingerprint(t, typ, body))
	typ, body = build("third-sdk-boundary", "changed")
	require.NotEqual(t, first, fingerprint(t, typ, body))
}

type streamingVideoBody struct{ *bytes.Reader }

func (s streamingVideoBody) Close() error { return nil }
func (s streamingVideoBody) Bytes() ([]byte, error) {
	panic("large JSON must not be materialized for fingerprinting")
}
func (s streamingVideoBody) Size() int64  { return s.Reader.Size() }
func (s streamingVideoBody) IsDisk() bool { return true }
func TestVideoFingerprintLargeJSONUsesStreamingFallback(t *testing.T) {
	body := streamingVideoBody{bytes.NewReader(bytes.Repeat([]byte("x"), (1<<20)+1))}
	hash, err := videoRequestFingerprint("scope", "/v1/videos", "application/json", body)
	require.NoError(t, err)
	require.Len(t, hash, 64)
	at, err := body.Seek(0, 1)
	require.NoError(t, err)
	require.Zero(t, at)
}
func TestVideoLegacyIdempotencyHeaderCompatibility(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/videos", nil)
	c.Request.Header.Set("x-idempotency-key", "job-1")
	key, err := videoIdempotencyKey(c)
	require.NoError(t, err)
	require.Equal(t, "job-1", key)
	require.NoError(t, validateVideoIdempotencyKey(key))
	c.Request.Header.Set("Idempotency-Key", "another-job")
	_, err = videoIdempotencyKey(c)
	require.Error(t, err)
}
