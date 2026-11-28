package middleware

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func withAnonymousLimitKB(t *testing.T, kb int) {
	t.Helper()
	previous := constant.AnonymousRequestBodyLimitKB
	constant.AnonymousRequestBodyLimitKB = kb
	t.Cleanup(func() { constant.AnonymousRequestBodyLimitKB = previous })
}

func runLimitMiddleware(t *testing.T, request *http.Request) (*gin.Context, *httptest.ResponseRecorder, []byte) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	var downstream []byte
	recorder := httptest.NewRecorder()
	router := gin.New()
	router.POST("/hook", AnonymousRequestBodyLimit(), func(c *gin.Context) {
		body, err := io.ReadAll(c.Request.Body)
		if err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		downstream = body
		c.Status(http.StatusOK)
	})
	router.ServeHTTP(recorder, request)

	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	return ctx, recorder, downstream
}

func newChunkedRequest(body []byte) *http.Request {
	request := httptest.NewRequest(http.MethodPost, "/hook", bytes.NewReader(body))
	request.ContentLength = -1 // chunked / unknown length
	return request
}

func TestAnonymousRequestBodyLimitRejectsOversizedChunkedBody(t *testing.T) {
	withAnonymousLimitKB(t, 1) // 1 KiB

	oversized := bytes.Repeat([]byte("a"), 4096)
	_, recorder, downstream := runLimitMiddleware(t, newChunkedRequest(oversized))

	require.Equal(t, http.StatusRequestEntityTooLarge, recorder.Code)
	require.Nil(t, downstream, "the handler must never see an over-limit body")
}

func TestAnonymousRequestBodyLimitIgnoresForgedContentLength(t *testing.T) {
	withAnonymousLimitKB(t, 1)

	oversized := bytes.Repeat([]byte("b"), 8192)
	request := httptest.NewRequest(http.MethodPost, "/hook", bytes.NewReader(oversized))
	// A caller claiming 16 bytes while shipping 8 KiB must still be capped:
	// the limit is enforced by reading, not by trusting the header.
	request.ContentLength = 16
	request.Header.Set("Content-Length", strconv.Itoa(16))

	_, recorder, downstream := runLimitMiddleware(t, request)

	require.Equal(t, http.StatusRequestEntityTooLarge, recorder.Code)
	require.Nil(t, downstream)
}

func TestAnonymousRequestBodyLimitAllowsBodyAtTheLimit(t *testing.T) {
	withAnonymousLimitKB(t, 1)

	atLimit := bytes.Repeat([]byte("c"), 1024)
	_, recorder, downstream := runLimitMiddleware(t, newChunkedRequest(atLimit))

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, atLimit, downstream)
}

func TestAnonymousRequestBodyLimitAllowsEmptyBody(t *testing.T) {
	withAnonymousLimitKB(t, 1)

	_, recorder, downstream := runLimitMiddleware(t, newChunkedRequest(nil))

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Empty(t, downstream)
}

func TestAnonymousRequestBodyLimitCanBeDisabled(t *testing.T) {
	withAnonymousLimitKB(t, -1)

	oversized := bytes.Repeat([]byte("d"), 4096)
	_, recorder, downstream := runLimitMiddleware(t, newChunkedRequest(oversized))

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Len(t, downstream, 4096)
}

func TestGetAnonymousRequestBodyLimitBytesDefaults(t *testing.T) {
	withAnonymousLimitKB(t, 0)
	require.EqualValues(t, 512<<10, common.GetAnonymousRequestBodyLimitBytes(),
		"a zero config must fall back to the default, never to unlimited")

	withAnonymousLimitKB(t, 64)
	require.EqualValues(t, 64<<10, common.GetAnonymousRequestBodyLimitBytes())

	withAnonymousLimitKB(t, -5)
	require.Zero(t, common.GetAnonymousRequestBodyLimitBytes(), "negative disables the cap explicitly")
}
