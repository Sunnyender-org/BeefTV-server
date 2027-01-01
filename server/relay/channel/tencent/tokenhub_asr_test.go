package tencent

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestHandleTokenHubASRResponseFallbackWhenSentencesEmpty(t *testing.T) {
	gin.SetMode(gin.TestMode)

	makeResp := func(body string) *http.Response {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewBufferString(body)),
		}
	}

	raw := `{"id":"asr-1","object":"asr.task","status":"completed","output":{"source":"en","duration_ms":4200,"text":"Hello world from TokenHub.","sentences":[]},"usage":{"total_token":7}}`

	t.Run("verbose_json synthesizes one segment", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		_, apiErr := handleTokenHubASRResponse(c, makeResp(raw), &relaycommon.RelayInfo{}, "verbose_json")
		require.Nil(t, apiErr)
		var out dto.WhisperVerboseJSONResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		require.Equal(t, "en", out.Language)
		require.Len(t, out.Segments, 1)
		require.Equal(t, 0.0, out.Segments[0].Start)
		require.InDelta(t, 4.2, out.Segments[0].End, 0.001)
		require.Equal(t, "Hello world from TokenHub.", out.Segments[0].Text)
	})

	t.Run("srt synthesizes one cue", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		_, apiErr := handleTokenHubASRResponse(c, makeResp(raw), &relaycommon.RelayInfo{}, "srt")
		require.Nil(t, apiErr)
		body := rec.Body.String()
		require.True(t, strings.Contains(body, "00:00:00,000 --> 00:00:04,200"))
		require.True(t, strings.Contains(body, "Hello world from TokenHub."))
	})

	t.Run("vtt falls back to 1s when duration_ms missing", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		noDur := `{"id":"asr-2","status":"completed","output":{"source":"en","duration_ms":0,"text":"Short clip","sentences":[]}}`
		_, apiErr := handleTokenHubASRResponse(c, makeResp(noDur), &relaycommon.RelayInfo{}, "vtt")
		require.Nil(t, apiErr)
		body := rec.Body.String()
		require.True(t, strings.Contains(body, "WEBVTT"))
		require.True(t, strings.Contains(body, "00:00:00.000 --> 00:00:01.000"))
		require.True(t, strings.Contains(body, "Short clip"))
	})

	t.Run("empty text and empty sentences stays empty", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		empty := `{"id":"asr-3","status":"completed","output":{"source":"en","duration_ms":1200,"text":"   ","sentences":[]}}`
		_, apiErr := handleTokenHubASRResponse(c, makeResp(empty), &relaycommon.RelayInfo{}, "verbose_json")
		require.Nil(t, apiErr)
		var out dto.WhisperVerboseJSONResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		require.Empty(t, out.Segments)
	})
}
