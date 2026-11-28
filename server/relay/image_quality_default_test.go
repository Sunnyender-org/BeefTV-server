package relay

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestImage2QualityDefaultsReachUpstreamWithPassthroughAndEdits(t *testing.T) {
	service.InitHttpClient()
	image := onlineImageExecutorPNG(t)
	for _, passthrough := range []bool{false, true} {
		for _, edit := range []bool{false, true} {
			for _, quality := range []string{"", "auto", "medium", "high"} {
				name := quality
				if name == "" {
					name = "omitted"
				}
				if edit {
					name += "/edit"
				} else {
					name += "/generate"
				}
				if passthrough {
					name += "/passthrough"
				}
				t.Run(name, func(t *testing.T) {
					want := quality
					if quality == "" || quality == "auto" {
						want = "low"
					}
					called := false
					upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						called = true
						if edit {
							require.NoError(t, r.ParseMultipartForm(1<<20))
							require.Equal(t, want, r.FormValue("quality"))
							require.Equal(t, "2048x2048", r.FormValue("size"))
							for _, field := range []string{"image", "mask"} {
								f, _, err := r.FormFile(field)
								require.NoError(t, err)
								defer f.Close()
								data, err := io.ReadAll(f)
								require.NoError(t, err)
								require.Equal(t, image, data)
							}
						} else {
							var body map[string]any
							require.NoError(t, common.DecodeJson(r.Body, &body))
							require.Equal(t, want, body["quality"])
							require.Equal(t, "2048x2048", body["size"])
							if passthrough {
								require.Equal(t, "kept", body["custom_field"])
							}
						}
						w.WriteHeader(http.StatusBadRequest)
						_, _ = io.WriteString(w, `{"error":{"message":"fixture rejection","type":"invalid_request_error"}}`)
					}))
					defer upstream.Close()
					var body bytes.Buffer
					contentType := "application/json"
					mode := relayconstant.RelayModeImagesGenerations
					path := "/v1/images/generations"
					if edit {
						mode, path = relayconstant.RelayModeImagesEdits, "/v1/images/edits"
						writer := multipart.NewWriter(&body)
						for field, value := range map[string]string{"model": "gpt-image-2", "prompt": "fixture", "size": "2048x2048"} {
							require.NoError(t, writer.WriteField(field, value))
						}
						if quality != "" {
							require.NoError(t, writer.WriteField("quality", quality))
						}
						for _, field := range []string{"image", "mask"} {
							part, err := writer.CreateFormFile(field, field+".png")
							require.NoError(t, err)
							_, err = part.Write(image)
							require.NoError(t, err)
						}
						require.NoError(t, writer.Close())
						contentType = writer.FormDataContentType()
					} else {
						payload := map[string]any{"model": "gpt-image-2", "prompt": "fixture", "size": "2048x2048", "custom_field": "kept"}
						if quality != "" {
							payload["quality"] = quality
						}
						data, err := common.Marshal(payload)
						require.NoError(t, err)
						body.Write(data)
					}
					c, _ := gin.CreateTestContext(httptest.NewRecorder())
					c.Request = httptest.NewRequest(http.MethodPost, path, &body)
					c.Request.Header.Set("Content-Type", contentType)
					request, err := helper.GetAndValidOpenAIImageRequest(c, mode)
					require.NoError(t, err)
					require.Equal(t, want, request.Quality)
					common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
					common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
					common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture-key")
					common.SetContextKey(c, constant.ContextKeyOriginalModel, "gpt-image-2")
					common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: passthrough})
					apiErr := ImageHelper(c, &relaycommon.RelayInfo{RelayMode: mode, OriginModelName: "gpt-image-2", Request: request})
					require.True(t, called)
					require.NotNil(t, apiErr)
					require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
				})
			}
		}
	}
}

func TestOnlineImageExecutorPreservesFrozenQuality(t *testing.T) {
	for _, quality := range []string{"", "auto", "medium", "high"} {
		request, err := onlineImageRequestFromExecutionInput(service.OnlineExperienceImageExecutionInput{Request: dto.OnlineExperienceTaskSubmitRequest{Model: "gpt-image-2", Quality: common.GetPointer(quality)}})
		require.NoError(t, err)
		require.Equal(t, quality, request.Quality)
	}
}
