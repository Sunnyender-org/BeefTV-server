package openai

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type failingImageResponseWriter struct {
	gin.ResponseWriter
	writeErr error
}

func (w failingImageResponseWriter) Write(_ []byte) (int, error) {
	return 0, w.writeErr
}

func (w failingImageResponseWriter) WriteString(_ string) (int, error) {
	return 0, w.writeErr
}

func TestOpenaiHandlerWithUsageShadowsURLAndPreservesResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := service.NewInMemoryObjectStore()
	delivery := service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{
		Mode:       service.ImageDeliveryModeR2Shadow,
		Store:      store,
		ShadowSync: true,
		DownloadURL: func(_ context.Context, rawURL string, maxBytes int64) ([]byte, string, error) {
			require.Equal(t, "https://images.example.invalid/generated.jpg?sig=secret", rawURL)
			require.EqualValues(t, service.MaxArtifactUploadFileSize, maxBytes)
			return []byte("generated-image-bytes"), "image/jpeg", nil
		},
	})
	restore := service.SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)

	payload := `{"created":1784300000,"data":[{"url":"https://images.example.invalid/generated.jpg?sig=secret","revised_prompt":"sample"}],"usage":{"total_tokens":1}}`
	response := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(payload)),
		Header:     make(http.Header),
	}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	ctx.Request.Header.Set("X-BeefAPI-Require-Stable-Image", "1")
	info := &relaycommon.RelayInfo{
		RelayMode:   relayconstant.RelayModeImagesGenerations,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI},
	}

	usage, apiErr := OpenaiHandlerWithUsage(ctx, info, response)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	require.JSONEq(t, payload, recorder.Body.String())
	require.EqualValues(t, 1, delivery.SnapshotMetrics().ShadowVerified)
}

func TestOpenaiHandlerWithUsageShadowsBase64AndPreservesResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := service.NewInMemoryObjectStore()
	delivery := service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{
		Mode:       service.ImageDeliveryModeR2Shadow,
		Store:      store,
		ShadowSync: true,
		DownloadURL: func(context.Context, string, int64) ([]byte, string, error) {
			t.Fatal("base64 shadow must not invoke the URL downloader")
			return nil, "", nil
		},
	})
	restore := service.SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)

	imageBytes := []byte{'\x89', 'P', 'N', 'G', '\r', '\n', '\x1a', '\n'}
	encoded := base64.StdEncoding.EncodeToString(imageBytes)
	payload := `{"created":1784300000,"data":[{"b64_json":"` + encoded + `"}],"usage":{"total_tokens":1}}`
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(payload)), Header: make(http.Header)}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	info := &relaycommon.RelayInfo{
		RelayMode:   relayconstant.RelayModeImagesGenerations,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI},
	}

	usage, apiErr := OpenaiHandlerWithUsage(ctx, info, response)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	require.JSONEq(t, payload, recorder.Body.String())
	require.EqualValues(t, 1, delivery.SnapshotMetrics().ShadowVerified)
	require.Equal(t, 1, store.PutCalls)
	require.Equal(t, 1, store.GetCalls)
}

func TestOpenaiHandlerWithUsageRedirectModeRewritesUpstreamURLToStableR2Capability(t *testing.T) {
	imageBytes := validPNGBytes(t)
	keyring, err := service.NewDeliveryKeyringForTest(bytes.Repeat([]byte{0x42}, 32), nil)
	require.NoError(t, err)
	delivery := service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{
		Mode:            service.ImageDeliveryModeR2Redirect,
		Store:           service.NewInMemoryObjectStore(),
		Keyring:         keyring,
		DeliveryBaseURL: "https://images.example.invalid",
		DownloadURL: func(_ context.Context, rawURL string, maxBytes int64) ([]byte, string, error) {
			require.Equal(t, "https://upstream.example.invalid/result.png?signature=private", rawURL)
			require.EqualValues(t, service.MaxStableOpenAIImageBytes, maxBytes)
			return imageBytes, "image/png", nil
		},
	})
	restore := service.SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)
	previousAddress := system_setting.ServerAddress
	system_setting.ServerAddress = "https://beefapi.example.invalid"
	t.Cleanup(func() { system_setting.ServerAddress = previousAddress })

	payload := `{"created":1784300000,"data":[{"url":"https://upstream.example.invalid/result.png?signature=private","revised_prompt":"sample"}],"usage":{"total_tokens":1}}`
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(payload)), Header: make(http.Header)}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	info := &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeImagesGenerations, TokenGroup: "workbuddy", ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI}}

	usage, apiErr := OpenaiHandlerWithUsage(ctx, info, response)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	require.NotContains(t, recorder.Body.String(), "upstream.example.invalid")
	var result struct {
		Data []struct {
			URL           string `json:"url"`
			RevisedPrompt string `json:"revised_prompt"`
		} `json:"data"`
		Usage map[string]any `json:"usage"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
	require.Len(t, result.Data, 1)
	require.Equal(t, "sample", result.Data[0].RevisedPrompt)
	require.EqualValues(t, 1, result.Usage["total_tokens"])
	stable, err := url.Parse(result.Data[0].URL)
	require.NoError(t, err)
	require.Equal(t, "beefapi.example.invalid", stable.Host)
	token := stable.Query().Get("t")
	require.True(t, service.LooksLikeV2ImageProxyToken(token))
	location, err := service.RedirectImageProxyToken(token)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(location, "https://images.example.invalid/o/"))
	body, contentType, handled, err := service.LookupTransientImageBytes(token)
	require.NoError(t, err)
	require.True(t, handled)
	require.Equal(t, imageBytes, body)
	require.Equal(t, "image/png", contentType)
}

func TestOpenaiHandlerWithUsageRedirectModePreservesRecoverableURLWhenStabilizationFails(t *testing.T) {
	setStableServerAddress(t)
	keyring, err := service.NewDeliveryKeyringForTest(bytes.Repeat([]byte{0x43}, 32), nil)
	require.NoError(t, err)
	delivery := service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{
		Mode: service.ImageDeliveryModeR2Redirect, Store: service.NewInMemoryObjectStore(), Keyring: keyring,
		DeliveryBaseURL: "https://images.example.invalid",
		DownloadURL: func(context.Context, string, int64) ([]byte, string, error) {
			return nil, "", errors.New("fixture download outage")
		},
	})
	restore := service.SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)
	payload := `{"created":1784300000,"data":[{"url":"https://upstream.example.invalid/result.png?signature=private"}],"usage":{"total_tokens":1}}`
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(payload)), Header: make(http.Header)}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	usage, apiErr := OpenaiHandlerWithUsage(ctx, &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeImagesGenerations, TokenGroup: "workbuddy", ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI}}, response)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	require.JSONEq(t, payload, recorder.Body.String())
}

func TestOpenaiHandlerWithUsageStableHeaderDoesNotFailClosedOutsideWorkBuddyGroup(t *testing.T) {
	setStableServerAddress(t)
	keyring, err := service.NewDeliveryKeyringForTest(bytes.Repeat([]byte{0x48}, 32), nil)
	require.NoError(t, err)
	delivery := service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{
		Mode: service.ImageDeliveryModeR2Redirect, Store: service.NewInMemoryObjectStore(), Keyring: keyring,
		DeliveryBaseURL: "https://images.example.invalid",
		DownloadURL: func(context.Context, string, int64) ([]byte, string, error) {
			return nil, "", errors.New("fixture download outage")
		},
	})
	restore := service.SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)
	payload := `{"created":1784300000,"data":[{"url":"https://upstream.example.invalid/result.png?signature=private"}],"usage":{"total_tokens":1}}`
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(payload)), Header: make(http.Header)}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	ctx.Request.Header.Set("X-BeefAPI-Require-Stable-Image", "1")

	usage, apiErr := OpenaiHandlerWithUsage(ctx, &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeImagesGenerations, TokenGroup: "default", ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI}}, response)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	require.JSONEq(t, payload, recorder.Body.String())
	require.EqualValues(t, 1, delivery.SnapshotMetrics().Fallbacks)
}

func TestOpenaiHandlerWithUsageStableContractFailsBeforeSettlementWithoutRetry(t *testing.T) {
	setStableServerAddress(t)
	keyring, err := service.NewDeliveryKeyringForTest(bytes.Repeat([]byte{0x44}, 32), nil)
	require.NoError(t, err)
	delivery := service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{
		Mode: service.ImageDeliveryModeR2Redirect, Store: service.NewInMemoryObjectStore(), Keyring: keyring,
		DeliveryBaseURL: "https://images.example.invalid",
		DownloadURL: func(context.Context, string, int64) ([]byte, string, error) {
			return nil, "", errors.New("fixture download outage")
		},
	})
	restore := service.SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)
	payload := `{"created":1784300000,"data":[{"url":"https://upstream.example.invalid/result.png?signature=private"}],"usage":{"total_tokens":1}}`
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(payload)), Header: make(http.Header)}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	ctx.Request.Header.Set("X-BeefAPI-Require-Stable-Image", "1")
	usage, apiErr := OpenaiHandlerWithUsage(ctx, &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeImagesGenerations, TokenGroup: "workbuddy", ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI}}, response)
	require.Nil(t, usage)
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusFailedDependency, apiErr.StatusCode)
	require.True(t, types.IsSkipRetryError(apiErr))
	require.Empty(t, recorder.Body.String())
}

func TestOpenaiHandlerWithUsageStableContractFailsClosedOnImageShapeDrift(t *testing.T) {
	keyring, err := service.NewDeliveryKeyringForTest(bytes.Repeat([]byte{0x50}, 32), nil)
	require.NoError(t, err)
	delivery := service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{Mode: service.ImageDeliveryModeR2Redirect, Store: service.NewInMemoryObjectStore(), Keyring: keyring, DeliveryBaseURL: "https://images.example.invalid"})
	restore := service.SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"created":"1784300000","data":[{"url":"https://upstream.example.invalid/result.png"}],"usage":{"total_tokens":1}}`)), Header: make(http.Header)}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	ctx.Request.Header.Set("X-BeefAPI-Require-Stable-Image", "1")

	usage, apiErr := OpenaiHandlerWithUsage(ctx, &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeImagesGenerations, TokenGroup: "workbuddy", ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI}}, response)
	require.Nil(t, usage)
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusFailedDependency, apiErr.StatusCode)
	require.True(t, types.IsSkipRetryError(apiErr))
	require.Empty(t, recorder.Body.String())
}

func TestOpenaiHandlerWithUsageStableContractRejectsEmptyImageArraysWithoutRetry(t *testing.T) {
	for _, data := range []string{"[]", "null"} {
		t.Run(data, func(t *testing.T) {
			keyring, err := service.NewDeliveryKeyringForTest(bytes.Repeat([]byte{0x55}, 32), nil)
			require.NoError(t, err)
			delivery := service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{Mode: service.ImageDeliveryModeR2Redirect, Store: service.NewInMemoryObjectStore(), Keyring: keyring, DeliveryBaseURL: "https://images.example.invalid"})
			restore := service.SetImageDeliveryForTest(delivery)
			t.Cleanup(restore)
			response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"data":` + data + `,"usage":{"total_tokens":1}}`)), Header: make(http.Header)}
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
			ctx.Request.Header.Set("X-BeefAPI-Require-Stable-Image", "1")

			usage, apiErr := OpenaiHandlerWithUsage(ctx, &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeImagesGenerations, TokenGroup: "workbuddy", ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI}}, response)
			require.Nil(t, usage)
			require.NotNil(t, apiErr)
			require.Equal(t, http.StatusFailedDependency, apiErr.StatusCode)
			require.True(t, types.IsSkipRetryError(apiErr))
			require.Empty(t, recorder.Body.String())
		})
	}
}

func TestOpenaiHandlerWithUsageStableContractRejectsNonHTTPSProviderURL(t *testing.T) {
	keyring, err := service.NewDeliveryKeyringForTest(bytes.Repeat([]byte{0x45}, 32), nil)
	require.NoError(t, err)
	delivery := service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{Mode: service.ImageDeliveryModeR2Redirect, Store: service.NewInMemoryObjectStore(), Keyring: keyring, DeliveryBaseURL: "https://images.example.invalid"})
	restore := service.SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"data":[{"url":"http://unstable.example.invalid/result.png"}],"usage":{"total_tokens":1}}`)), Header: make(http.Header)}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	ctx.Request.Header.Set("X-BeefAPI-Require-Stable-Image", "1")
	usage, apiErr := OpenaiHandlerWithUsage(ctx, &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeImagesGenerations, TokenGroup: "workbuddy", ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI}}, response)
	require.Nil(t, usage)
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusFailedDependency, apiErr.StatusCode)
	require.True(t, types.IsSkipRetryError(apiErr))
	require.Empty(t, recorder.Body.String())
}

func TestOpenaiHandlerWithUsageStableContractPrefersInlineBytesOverUnstableURL(t *testing.T) {
	keyring, err := service.NewDeliveryKeyringForTest(bytes.Repeat([]byte{0x46}, 32), nil)
	require.NoError(t, err)
	delivery := service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{Mode: service.ImageDeliveryModeR2Redirect, Store: service.NewInMemoryObjectStore(), Keyring: keyring, DeliveryBaseURL: "https://images.example.invalid"})
	restore := service.SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)
	encoded := validPNGBase64(t)
	payload := `{"data":[{"url":"http://unstable.example.invalid/result.png","b64_json":"` + encoded + `"}],"usage":{"total_tokens":1}}`
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(payload)), Header: make(http.Header)}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	ctx.Request.Header.Set("X-BeefAPI-Require-Stable-Image", "1")
	usage, apiErr := OpenaiHandlerWithUsage(ctx, &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeImagesGenerations, TokenGroup: "workbuddy", ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI}}, response)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	require.NotContains(t, recorder.Body.String(), "unstable.example.invalid")
	require.Contains(t, recorder.Body.String(), encoded)
}

func TestOpenaiHandlerWithUsageStableContractRejectsHeaderOnlyImage(t *testing.T) {
	keyring, err := service.NewDeliveryKeyringForTest(bytes.Repeat([]byte{0x53}, 32), nil)
	require.NoError(t, err)
	downloadCalls := 0
	delivery := service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{
		Mode: service.ImageDeliveryModeR2Redirect, Store: service.NewInMemoryObjectStore(), Keyring: keyring, DeliveryBaseURL: "https://images.example.invalid",
		DownloadURL: func(context.Context, string, int64) ([]byte, string, error) {
			downloadCalls++
			return nil, "", errors.New("must not use URL after invalid inline image")
		},
	})
	restore := service.SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)
	headerOnly := base64.StdEncoding.EncodeToString([]byte{'\x89', 'P', 'N', 'G', '\r', '\n', '\x1a', '\n'})
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"data":[{"url":"https://upstream.example.invalid/result.png","b64_json":"` + headerOnly + `"}],"usage":{"total_tokens":1}}`)), Header: make(http.Header)}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	ctx.Request.Header.Set("X-BeefAPI-Require-Stable-Image", "1")

	usage, apiErr := OpenaiHandlerWithUsage(ctx, &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeImagesGenerations, TokenGroup: "workbuddy", ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI}}, response)
	require.Nil(t, usage)
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusFailedDependency, apiErr.StatusCode)
	require.Zero(t, downloadCalls)
	require.Empty(t, recorder.Body.String())
}

func TestOpenaiHandlerWithUsageStableContractRejectsEmptyArrayItem(t *testing.T) {
	keyring, err := service.NewDeliveryKeyringForTest(bytes.Repeat([]byte{0x54}, 32), nil)
	require.NoError(t, err)
	delivery := service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{Mode: service.ImageDeliveryModeR2Redirect, Store: service.NewInMemoryObjectStore(), Keyring: keyring, DeliveryBaseURL: "https://images.example.invalid"})
	restore := service.SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"data":[{"b64_json":"` + validPNGBase64(t) + `"},{"revised_prompt":"missing image"}],"usage":{"total_tokens":1}}`)), Header: make(http.Header)}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	ctx.Request.Header.Set("X-BeefAPI-Require-Stable-Image", "1")

	usage, apiErr := OpenaiHandlerWithUsage(ctx, &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeImagesGenerations, TokenGroup: "workbuddy", ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI}}, response)
	require.Nil(t, usage)
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusFailedDependency, apiErr.StatusCode)
	require.Empty(t, recorder.Body.String())
}

func TestOpenaiHandlerWithUsageStableContractRejectsInvalidBase64BeforeUsableURL(t *testing.T) {
	keyring, err := service.NewDeliveryKeyringForTest(bytes.Repeat([]byte{0x51}, 32), nil)
	require.NoError(t, err)
	downloadCalls := 0
	delivery := service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{
		Mode: service.ImageDeliveryModeR2Redirect, Store: service.NewInMemoryObjectStore(), Keyring: keyring, DeliveryBaseURL: "https://images.example.invalid",
		DownloadURL: func(context.Context, string, int64) ([]byte, string, error) {
			downloadCalls++
			return nil, "", errors.New("must not use the URL after invalid inline data")
		},
	})
	restore := service.SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"data":[{"url":"https://upstream.example.invalid/result.png","b64_json":"bm90LWltYWdl"}],"usage":{"total_tokens":1}}`)), Header: make(http.Header)}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	ctx.Request.Header.Set("X-BeefAPI-Require-Stable-Image", "1")

	usage, apiErr := OpenaiHandlerWithUsage(ctx, &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeImagesGenerations, TokenGroup: "workbuddy", ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI}}, response)
	require.Nil(t, usage)
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusFailedDependency, apiErr.StatusCode)
	require.Zero(t, downloadCalls)
	require.Empty(t, recorder.Body.String())
}

func TestOpenaiHandlerWithUsageStableContractNormalizesImageDataURL(t *testing.T) {
	keyring, err := service.NewDeliveryKeyringForTest(bytes.Repeat([]byte{0x47}, 32), nil)
	require.NoError(t, err)
	delivery := service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{Mode: service.ImageDeliveryModeR2Redirect, Store: service.NewInMemoryObjectStore(), Keyring: keyring, DeliveryBaseURL: "https://images.example.invalid"})
	restore := service.SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)
	encoded := validPNGBase64(t)
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"data":[{"url":"data:image/png;base64,` + encoded + `"}],"usage":{"total_tokens":1}}`)), Header: make(http.Header)}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	ctx.Request.Header.Set("X-BeefAPI-Require-Stable-Image", "1")
	usage, apiErr := OpenaiHandlerWithUsage(ctx, &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeImagesGenerations, TokenGroup: "workbuddy", ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI}}, response)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	require.NotContains(t, recorder.Body.String(), "data:image")
	require.Contains(t, recorder.Body.String(), `"b64_json"`)
}

func validPNGBase64(t *testing.T) string {
	t.Helper()
	return base64.StdEncoding.EncodeToString(validPNGBytes(t))
}

func validPNGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 0x21, G: 0x6e, B: 0xa6, A: 0xff})
	var body bytes.Buffer
	require.NoError(t, png.Encode(&body, img))
	return body.Bytes()
}

func TestStableImagePublicBaseRequiresHTTPS(t *testing.T) {
	for _, raw := range []string{"", "http://localhost:3000", "https://", "https://user@example.invalid", "https://example.invalid?prefix=1", "https://example.invalid#fragment"} {
		_, ok := stableImagePublicBase(raw)
		require.False(t, ok, raw)
	}
	base, ok := stableImagePublicBase("https://beefapi.example.invalid/")
	require.True(t, ok)
	require.Equal(t, "https://beefapi.example.invalid", base)
}

func TestOpenaiHandlerWithUsageStableContractReturnsValidatedBytesWithoutR2OrPublicBase(t *testing.T) {
	keyring, err := service.NewDeliveryKeyringForTest(bytes.Repeat([]byte{0x56}, 32), nil)
	require.NoError(t, err)
	store := service.NewInMemoryObjectStore()
	imageBytes := validPNGBytes(t)
	downloadCalls := 0
	delivery := service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{
		Mode: service.ImageDeliveryModeR2Redirect, Store: store, Keyring: keyring, DeliveryBaseURL: "https://images.example.invalid",
		DownloadURL: func(context.Context, string, int64) ([]byte, string, error) {
			downloadCalls++
			return imageBytes, "image/png", nil
		},
	})
	restore := service.SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)
	previousAddress := system_setting.ServerAddress
	system_setting.ServerAddress = "https://beefapi.example.invalid?broken=1"
	t.Cleanup(func() { system_setting.ServerAddress = previousAddress })
	payload := `{"created":1784300000,"data":[{"url":"https://upstream.example.invalid/result.png","revised_prompt":"preserve me","provider_field":"opaque"}],"usage":{"total_tokens":1}}`
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(payload)), Header: make(http.Header)}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	ctx.Request.Header.Set("X-BeefAPI-Require-Stable-Image", "1")

	usage, apiErr := OpenaiHandlerWithUsage(ctx, &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeImagesGenerations, TokenGroup: "workbuddy", ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI}}, response)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	require.Equal(t, 1, downloadCalls)
	require.Zero(t, store.PutCalls)
	require.Zero(t, store.GetCalls)
	metrics := delivery.SnapshotMetrics()
	require.Zero(t, metrics.PutSuccess)
	require.Zero(t, metrics.V2Issued)
	var result struct {
		Created int64 `json:"created"`
		Data    []struct {
			URL           string `json:"url"`
			B64JSON       string `json:"b64_json"`
			RevisedPrompt string `json:"revised_prompt"`
			ProviderField string `json:"provider_field"`
		} `json:"data"`
		Usage map[string]any `json:"usage"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
	require.EqualValues(t, 1784300000, result.Created)
	require.Len(t, result.Data, 1)
	require.Empty(t, result.Data[0].URL)
	require.Equal(t, base64.StdEncoding.EncodeToString(imageBytes), result.Data[0].B64JSON)
	require.Equal(t, "preserve me", result.Data[0].RevisedPrompt)
	require.Equal(t, "opaque", result.Data[0].ProviderField)
	require.EqualValues(t, 1, result.Usage["total_tokens"])
	require.NotContains(t, recorder.Body.String(), `"url"`)
}

func TestOpenaiHandlerWithUsageRedirectModeSharesOneDeadlineAcrossMultipleURLs(t *testing.T) {
	setStableServerAddress(t)
	keyring, err := service.NewDeliveryKeyringForTest(bytes.Repeat([]byte{0x52}, 32), nil)
	require.NoError(t, err)
	var (
		mu        sync.Mutex
		deadlines []time.Time
		allHaveDL = true
	)
	delivery := service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{
		Mode: service.ImageDeliveryModeR2Redirect, Store: service.NewInMemoryObjectStore(), Keyring: keyring, DeliveryBaseURL: "https://images.example.invalid",
		DownloadURL: func(ctx context.Context, _ string, _ int64) ([]byte, string, error) {
			deadline, ok := ctx.Deadline()
			mu.Lock()
			if !ok {
				allHaveDL = false
			} else {
				deadlines = append(deadlines, deadline)
			}
			mu.Unlock()
			return nil, "", errors.New("fixture download outage")
		},
	})
	restore := service.SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)
	payload := `{"data":[{"url":"https://upstream.example.invalid/one.png"},{"url":"https://upstream.example.invalid/two.png"}],"usage":{"total_tokens":1}}`
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(payload)), Header: make(http.Header)}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)

	usage, apiErr := OpenaiHandlerWithUsage(ctx, &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeImagesGenerations, TokenGroup: "default", ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI}}, response)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	require.JSONEq(t, payload, recorder.Body.String())
	require.True(t, allHaveDL)
	require.Len(t, deadlines, 2)
	require.Equal(t, deadlines[0], deadlines[1])
}

func TestOpenaiHandlerWithUsageStableContractRejectsMultipleImagesBeforeDownload(t *testing.T) {
	keyring, err := service.NewDeliveryKeyringForTest(bytes.Repeat([]byte{0x57}, 32), nil)
	require.NoError(t, err)
	store := service.NewInMemoryObjectStore()
	deadlines := make([]time.Time, 0, 2)
	delivery := service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{
		Mode: service.ImageDeliveryModeR2Redirect, Store: store, Keyring: keyring, DeliveryBaseURL: "https://images.example.invalid",
		DownloadURL: func(ctx context.Context, _ string, _ int64) ([]byte, string, error) {
			deadline, ok := ctx.Deadline()
			require.True(t, ok)
			deadlines = append(deadlines, deadline)
			return validPNGBytes(t), "image/png", nil
		},
	})
	restore := service.SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)
	payload := `{"data":[{"url":"https://upstream.example.invalid/one.png"},{"url":"https://upstream.example.invalid/two.png"}],"usage":{"total_tokens":1}}`
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(payload)), Header: make(http.Header)}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	ctx.Request.Header.Set("X-BeefAPI-Require-Stable-Image", "1")

	usage, apiErr := OpenaiHandlerWithUsage(ctx, &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeImagesGenerations, TokenGroup: "workbuddy", ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI}}, response)
	require.Nil(t, usage)
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusFailedDependency, apiErr.StatusCode)
	require.True(t, types.IsSkipRetryError(apiErr))
	require.Empty(t, deadlines)
	require.Zero(t, store.PutCalls)
	require.Zero(t, store.GetCalls)
	require.Empty(t, recorder.Body.String())
}

func TestOpenaiHandlerWithUsageStableContractSkipsSettlementWhenClientWriteFails(t *testing.T) {
	keyring, err := service.NewDeliveryKeyringForTest(bytes.Repeat([]byte{0x58}, 32), nil)
	require.NoError(t, err)
	delivery := service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{Mode: service.ImageDeliveryModeR2Redirect, Store: service.NewInMemoryObjectStore(), Keyring: keyring, DeliveryBaseURL: "https://images.example.invalid"})
	restore := service.SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"data":[{"b64_json":"` + validPNGBase64(t) + `"}],"usage":{"total_tokens":1}}`)), Header: make(http.Header)}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	writeErr := errors.New("write tcp: broken pipe")
	ctx.Writer = failingImageResponseWriter{ResponseWriter: ctx.Writer, writeErr: writeErr}
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	ctx.Request.Header.Set("X-BeefAPI-Require-Stable-Image", "1")

	usage, apiErr := OpenaiHandlerWithUsage(ctx, &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeImagesGenerations, TokenGroup: "workbuddy", ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI}}, response)
	require.Nil(t, usage)
	require.NotNil(t, apiErr)
	require.Equal(t, 499, apiErr.StatusCode)
	require.Equal(t, service.RelayErrorCodeClientDisconnected, apiErr.GetErrorCode())
	require.Contains(t, apiErr.RawError(), "broken pipe")
	require.ErrorIs(t, apiErr, writeErr)
	require.True(t, service.IsClientDisconnectRelayError(ctx, apiErr))
	require.True(t, types.IsSkipRetryError(apiErr))
	require.False(t, types.IsRecordErrorLog(apiErr))
}

func TestStableImageDeliveryWriteErrorPreservesUnknownWriterFailure(t *testing.T) {
	cause := errors.New("response writer rejected body")
	apiErr := stableImageDeliveryWriteError(cause)
	require.ErrorIs(t, apiErr, cause)
	require.Equal(t, service.RelayErrorCodeClientDisconnected, apiErr.GetErrorCode())
	require.True(t, types.IsSkipRetryError(apiErr))
	require.False(t, types.IsRecordErrorLog(apiErr))
}

func TestOpenaiHandlerWithUsageOrdinaryClientPreservesURLWhenR2PutFails(t *testing.T) {
	setStableServerAddress(t)
	keyring, err := service.NewDeliveryKeyringForTest(bytes.Repeat([]byte{0x49}, 32), nil)
	require.NoError(t, err)
	imageBytes := validPNGBytes(t)
	delivery := service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{Mode: service.ImageDeliveryModeR2Redirect, Keyring: keyring, DeliveryBaseURL: "https://images.example.invalid", DownloadURL: func(context.Context, string, int64) ([]byte, string, error) { return imageBytes, "image/png", nil }})
	restore := service.SetImageDeliveryForTest(delivery)
	t.Cleanup(restore)
	payload := `{"data":[{"url":"https://upstream.example.invalid/result.png"}],"usage":{"total_tokens":1}}`
	response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(payload)), Header: make(http.Header)}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	usage, apiErr := OpenaiHandlerWithUsage(ctx, &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeImagesGenerations, TokenGroup: "default", ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI}}, response)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	require.JSONEq(t, payload, recorder.Body.String())
	require.EqualValues(t, 1, delivery.SnapshotMetrics().Fallbacks)
}

func setStableServerAddress(t *testing.T) {
	t.Helper()
	previousAddress := system_setting.ServerAddress
	system_setting.ServerAddress = "https://beefapi.example.invalid"
	t.Cleanup(func() { system_setting.ServerAddress = previousAddress })
}

func TestDirectImageResponseSkipsAllLegacyMediaAndRejectsSupplierBase64(t *testing.T) {
	t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "false")
	downloads := 0
	t.Cleanup(service.SetImageDeliveryForTest(service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{Mode: service.ImageDeliveryModeR2Redirect, DownloadURL: func(context.Context, string, int64) ([]byte, string, error) {
		downloads++
		t.Fatal("direct response must not use the legacy media path")
		return nil, "", nil
	}})))
	for _, body := range []string{`{"data":[{"url":"https://provider.example/img","name":"layer","z_index":2}],"usage":{"total_tokens":3},"unknown":true}`, `{"data":[{"b64_json":"AA=="}],"usage":{"total_tokens":3}}`} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
		c.Request.Header.Set(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
		usage, err := OpenaiHandlerWithUsage(c, &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeImagesGenerations, ChannelMeta: &relaycommon.ChannelMeta{}}, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)})
		if strings.Contains(body, "b64_json") {
			require.Nil(t, usage)
			require.NotNil(t, err)
			require.True(t, types.IsSkipRetryError(err))
			require.Empty(t, recorder.Body.String())
		} else {
			require.Nil(t, err)
			require.NotNil(t, usage)
			require.JSONEq(t, body, recorder.Body.String())
		}
	}
	require.Zero(t, downloads)
}

func TestOpenaiHandlerChannelDirectDeliverySkipsCOSStabilization(t *testing.T) {
	setStableServerAddress(t)
	imageBytes := validPNGBytes(t)
	keyring, err := service.NewDeliveryKeyringForTest(bytes.Repeat([]byte{0x44}, 32), nil)
	require.NoError(t, err)
	const upstreamURL = "https://dashscope-a717.oss-accelerate.aliyuncs.com/direct-image.png"
	payload := `{"created":1784300000,"data":[{"url":"` + upstreamURL + `"}],"usage":{"total_tokens":1}}`

	t.Run("channel direct skips stabilization and echoes direct", func(t *testing.T) {
		store := service.NewInMemoryObjectStore()
		delivery := service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{
			Mode:    service.ImageDeliveryModeR2Redirect,
			Store:   store,
			Keyring: keyring,
			DownloadURL: func(context.Context, string, int64) ([]byte, string, error) {
				t.Fatal("channel direct delivery must not download or stabilize upstream image")
				return nil, "", nil
			},
		})
		t.Cleanup(service.SetImageDeliveryForTest(delivery))
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
		info := &relaycommon.RelayInfo{
			RelayMode: relayconstant.RelayModeImagesGenerations,
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:    constant.ChannelTypeOpenAI,
				ChannelSetting: dto.ChannelSettings{MediaDeliveryMode: dto.MediaDeliveryModeDirect},
			},
		}
		usage, apiErr := OpenaiHandlerWithUsage(ctx, info, &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(payload)),
			Header:     make(http.Header),
		})
		require.Nil(t, apiErr)
		require.NotNil(t, usage)
		require.True(t, info.DirectImageDelivery)
		require.Equal(t, service.ImageDeliveryPreferenceDirect, recorder.Header().Get(service.DirectImageDeliveryHeader))
		require.JSONEq(t, payload, recorder.Body.String())
		require.Zero(t, store.PutCalls)
	})

	t.Run("explicit managed header overrides channel direct back to proxy URL", func(t *testing.T) {
		store := service.NewInMemoryObjectStore()
		delivery := service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{
			Mode:    service.ImageDeliveryModeR2Redirect,
			Store:   store,
			Keyring: keyring,
			DownloadURL: func(context.Context, string, int64) ([]byte, string, error) {
				return imageBytes, "image/png", nil
			},
		})
		t.Cleanup(service.SetImageDeliveryForTest(delivery))
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
		ctx.Request.Header.Set(service.DirectImageDeliveryHeader, service.ImageDeliveryPreferenceManaged)
		info := &relaycommon.RelayInfo{
			RelayMode: relayconstant.RelayModeImagesGenerations,
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:    constant.ChannelTypeOpenAI,
				ChannelSetting: dto.ChannelSettings{MediaDeliveryMode: dto.MediaDeliveryModeDirect},
			},
		}
		usage, apiErr := OpenaiHandlerWithUsage(ctx, info, &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(payload)),
			Header:     make(http.Header),
		})
		require.Nil(t, apiErr)
		require.NotNil(t, usage)
		require.False(t, info.DirectImageDelivery)
		require.Equal(t, service.ImageDeliveryPreferenceManaged, recorder.Header().Get(service.DirectImageDeliveryHeader))
		require.Contains(t, recorder.Body.String(), "https://beefapi.example.invalid/v1/images/proxy?t=")
		require.Equal(t, 1, store.PutCalls)
	})
}
