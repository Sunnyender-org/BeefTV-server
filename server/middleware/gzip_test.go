package middleware

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/andybalholm/brotli"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/require"
)

func compressZstdRequestBody(t *testing.T, body []byte) []byte {
	t.Helper()

	encoder, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, encoder.Close())
	})
	return encoder.EncodeAll(body, nil)
}

func compressGzipRequestBody(t *testing.T, body []byte) []byte {
	t.Helper()

	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	_, err := writer.Write(body)
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	return compressed.Bytes()
}

func compressBrotliRequestBody(t *testing.T, body []byte) []byte {
	t.Helper()

	var compressed bytes.Buffer
	writer := brotli.NewWriter(&compressed)
	_, err := writer.Write(body)
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	return compressed.Bytes()
}

func TestDecompressRequestMiddlewareAllowsZstdJSONAtHTTPBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)

	type requestPayload struct {
		Model string `json:"model"`
		Input string `json:"input"`
	}

	const rawBody = `{"model":"gpt-5.6-terra","input":"hello"}`
	compressedBody := compressZstdRequestBody(t, []byte(rawBody))

	router := gin.New()
	router.Use(DecompressRequestMiddleware())
	router.POST("/v1/responses", func(c *gin.Context) {
		var payload requestPayload
		if err := common.DecodeJson(c.Request.Body, &payload); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		require.Empty(t, c.GetHeader("Content-Encoding"))
		require.Equal(t, "gpt-5.6-terra", payload.Model)
		require.Equal(t, "hello", payload.Input)
		c.Status(http.StatusNoContent)
	})

	request := httptest.NewRequest(
		http.MethodPost,
		"/v1/responses",
		bytes.NewReader(compressedBody),
	)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Content-Encoding", "zstd")

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusNoContent, recorder.Code, recorder.Body.String())
}

func TestDecompressRequestMiddlewareRejectsCorruptZstdAtHTTPBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)

	corruptBody := []byte("not a zstd frame")
	var bodySeenByHandler []byte

	router := gin.New()
	router.Use(DecompressRequestMiddleware())
	router.POST("/v1/responses", func(c *gin.Context) {
		decoded, err := io.ReadAll(c.Request.Body)
		bodySeenByHandler = decoded
		if err != nil {
			c.Status(http.StatusBadRequest)
			return
		}
		c.Status(http.StatusNoContent)
	})

	request := httptest.NewRequest(
		http.MethodPost,
		"/v1/responses",
		bytes.NewReader(corruptBody),
	)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Content-Encoding", "zstd")

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusBadRequest, recorder.Code)
	require.NotEqual(t, corruptBody, bodySeenByHandler)
}

func TestDecompressRequestMiddlewareRejectsZstdWhoseDecodedBodyExceedsLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)

	oldMaxRequestBodyMB := constant.MaxRequestBodyMB
	constant.MaxRequestBodyMB = 1
	t.Cleanup(func() {
		constant.MaxRequestBodyMB = oldMaxRequestBodyMB
	})

	rawBody := []byte(
		`{"model":"gpt-5.6-terra","input":"` +
			strings.Repeat("x", (1<<20)+1024) +
			`"}`,
	)
	compressedBody := compressZstdRequestBody(t, rawBody)
	var decodedBytesSeen int

	router := gin.New()
	router.Use(DecompressRequestMiddleware())
	router.POST("/v1/responses", func(c *gin.Context) {
		decoded, err := io.ReadAll(c.Request.Body)
		decodedBytesSeen = len(decoded)
		if err != nil {
			c.Status(http.StatusRequestEntityTooLarge)
			return
		}
		c.Status(http.StatusNoContent)
	})

	request := httptest.NewRequest(
		http.MethodPost,
		"/v1/responses",
		bytes.NewReader(compressedBody),
	)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Content-Encoding", "zstd")

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	require.NotEqual(t, http.StatusNoContent, recorder.Code)
	require.LessOrEqual(t, decodedBytesSeen, 1<<20)
}

func TestDecompressRequestMiddlewareKeepsExistingEncodingsStable(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const rawBody = `{"model":"gpt-5.6-terra","input":"hello"}`
	testCases := []struct {
		name        string
		encoding    string
		requestBody func(*testing.T, []byte) []byte
	}{
		{
			name:     "identity",
			encoding: "",
			requestBody: func(_ *testing.T, body []byte) []byte {
				return body
			},
		},
		{
			name:        "gzip",
			encoding:    "gzip",
			requestBody: compressGzipRequestBody,
		},
		{
			name:        "brotli",
			encoding:    "br",
			requestBody: compressBrotliRequestBody,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			var decodedBody []byte
			var remainingEncoding string

			router := gin.New()
			router.Use(DecompressRequestMiddleware())
			router.POST("/v1/responses", func(c *gin.Context) {
				var err error
				decodedBody, err = io.ReadAll(c.Request.Body)
				if err != nil {
					c.Status(http.StatusBadRequest)
					return
				}
				remainingEncoding = c.GetHeader("Content-Encoding")
				c.Status(http.StatusNoContent)
			})

			request := httptest.NewRequest(
				http.MethodPost,
				"/v1/responses",
				bytes.NewReader(testCase.requestBody(t, []byte(rawBody))),
			)
			request.Header.Set("Content-Type", "application/json")
			if testCase.encoding != "" {
				request.Header.Set("Content-Encoding", testCase.encoding)
			}

			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, request)

			require.Equal(t, http.StatusNoContent, recorder.Code)
			require.Equal(t, rawBody, string(decodedBody))
			require.Empty(t, remainingEncoding)
		})
	}
}
