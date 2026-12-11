package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestImageDeliveryPreferenceValidation(t *testing.T) {
	newCtx := func(headers ...string) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
		for _, h := range headers {
			c.Request.Header.Add(DirectImageDeliveryHeader, h)
		}
		return c
	}

	pref, err := ImageDeliveryPreference(newCtx())
	require.NoError(t, err)
	require.Empty(t, pref)
	require.False(t, DirectImageDeliveryRequested(newCtx()))

	for _, raw := range []string{"direct", "DIRECT", " Direct "} {
		c := newCtx(raw)
		pref, err = ImageDeliveryPreference(c)
		require.NoError(t, err)
		require.Equal(t, ImageDeliveryPreferenceDirect, pref)
		require.True(t, DirectImageDeliveryRequested(c))
		require.NoError(t, ValidateImageDeliveryPreference(c))
	}

	for _, raw := range []string{"managed", "MANAGED", " managed "} {
		c := newCtx(raw)
		pref, err = ImageDeliveryPreference(c)
		require.NoError(t, err)
		require.Equal(t, ImageDeliveryPreferenceManaged, pref)
		require.False(t, DirectImageDeliveryRequested(c))
		require.NoError(t, ValidateImageDeliveryPreference(c))
	}

	for _, bad := range [][]string{{""}, {"origin"}, {"proxy"}, {"direct", "direct"}, {"direct", "managed"}} {
		c := newCtx(bad...)
		_, err = ImageDeliveryPreference(c)
		require.Error(t, err, "expected error for %v", bad)
		require.Error(t, ValidateImageDeliveryPreference(c))
		require.False(t, DirectImageDeliveryRequested(c))
	}

	managedDirectNoTask := newCtx("direct")
	managedDirectNoTask.Request.Header.Set(MediaProtocolHeader, ManagedMediaProtocolV1)
	require.Error(t, ValidateImageDeliveryPreference(managedDirectNoTask))
	require.False(t, DirectImageDeliveryRequested(managedDirectNoTask))

	managedDirectTask := newCtx("direct")
	managedDirectTask.Request.Header.Set(MediaProtocolHeader, ManagedMediaProtocolV1)
	managedDirectTask.Set(MediaTaskRefContextKey, "seedream-async-direct-01")
	require.NoError(t, ValidateImageDeliveryPreference(managedDirectTask))
	require.True(t, DirectImageDeliveryRequested(managedDirectTask))

	managedExplicit := newCtx("managed")
	managedExplicit.Request.Header.Set(MediaProtocolHeader, ManagedMediaProtocolV1)
	managedExplicit.Set(MediaTaskRefContextKey, "seedream-async-managed-01")
	require.NoError(t, ValidateImageDeliveryPreference(managedExplicit))
	require.False(t, DirectImageDeliveryRequested(managedExplicit))

	gotOpt, optErr := NormalizeImageDeliveryOption(" Direct ")
	require.NoError(t, optErr)
	require.Equal(t, ImageDeliveryPreferenceDirect, gotOpt)
	_, optErr = NormalizeImageDeliveryOption("origin")
	require.Error(t, optErr)
}

func TestIsDirectImageDeliveryBodyAndStream(t *testing.T) {
	prevAddr := system_setting.ServerAddress
	system_setting.ServerAddress = "https://beeftv.app"
	t.Cleanup(func() { system_setting.ServerAddress = prevAddr })

	require.True(t, IsDirectImageDeliveryBody([]byte(`{"data":[{"url":"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/img1.png?X-Tos-Expires=86400"},{"url":"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/img2.png"}]}`)))
	require.False(t, IsDirectImageDeliveryBody([]byte(`{"data":[{"b64_json":"aGVsbG8="}]}`)))
	require.False(t, IsDirectImageDeliveryBody([]byte(`{"data":[{"url":"https://beeftv.app/v1/images/proxy?t=v2.abc"}]}`)))
	require.False(t, IsDirectImageDeliveryBody([]byte(`{"data":[{"url":"https://alias.example/v1/images/proxy/extra?t=v2.abc"}]}`)))
	prevCOS := cosObjectStore
	cosObjectStore = &COSObjectStore{R2ObjectStore: &R2ObjectStore{bucket: "beeftv-media-123456"}}
	t.Cleanup(func() { cosObjectStore = prevCOS })
	require.False(t, IsDirectUpstreamImageURL("https://beeftv-media-123456.cos.ap-guangzhou.myqcloud.com/transient/image/v1/x"))
	require.True(t, IsDirectUpstreamImageURL("https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/img1.png?X-Tos-Expires=86400"))
	require.False(t, IsDirectImageDeliveryBody([]byte(`{"data":[{"url":"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/img1.png"},{"url":"http://insecure.example/img2.png"}]}`)))
	require.False(t, IsDirectImageDeliveryBody([]byte(`{"data":[{"url":"https://127.0.0.1/internal.png"}]}`)))
	require.False(t, IsDirectImageDeliveryBody([]byte(`{"data":[]}`)))
	require.False(t, IsDirectImageDeliveryBody([]byte(`not-json`)))

	directSSE := "event: image_generation.partial_succeeded\n" +
		"data: {\"type\":\"image_generation.partial_succeeded\",\"image_index\":0,\"url\":\"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/layer0.png\"}\n\n" +
		"event: image_generation.completed\n" +
		"data: {\"type\":\"image_generation.completed\",\"usage\":{\"generated_images\":1}}\n\n"
	require.True(t, IsDirectImageDeliveryStream([]byte(directSSE)))

	proxySSE := "event: image_generation.partial_succeeded\n" +
		"data: {\"type\":\"image_generation.partial_succeeded\",\"image_index\":0,\"url\":\"https://beeftv.app/v1/images/proxy?t=v2.abc\"}\n\n"
	require.False(t, IsDirectImageDeliveryStream([]byte(proxySSE)))

	b64SSE := "event: image_generation.partial_succeeded\n" +
		"data: {\"type\":\"image_generation.partial_succeeded\",\"image_index\":0,\"b64_json\":\"abc\"}\n\n"
	require.False(t, IsDirectImageDeliveryStream([]byte(b64SSE)))
}

func TestShouldUseDirectImageDeliveryChannelModeAndOverrides(t *testing.T) {
	newCtx := func(header string, managedProtocol bool, taskRef string) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
		if header != "" {
			c.Request.Header.Set(DirectImageDeliveryHeader, header)
		}
		if managedProtocol {
			c.Request.Header.Set(MediaProtocolHeader, ManagedMediaProtocolV1)
		}
		if taskRef != "" {
			c.Set(MediaTaskRefContextKey, taskRef)
		}
		return c
	}

	directInfo := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelSetting: dto.ChannelSettings{MediaDeliveryMode: dto.MediaDeliveryModeDirect},
		},
	}
	cosInfo := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelSetting: dto.ChannelSettings{MediaDeliveryMode: dto.MediaDeliveryModeCOS},
		},
	}

	require.True(t, ShouldUseDirectImageDelivery(newCtx("", false, ""), directInfo))
	require.True(t, ShouldUseDirectImageDelivery(newCtx("", true, "task-ref-1"), directInfo))
	require.False(t, ShouldUseDirectImageDelivery(newCtx("managed", false, ""), directInfo))
	require.False(t, ShouldUseDirectImageDelivery(newCtx("managed", true, "task-ref-1"), directInfo))
	require.False(t, ShouldUseDirectImageDelivery(newCtx("", true, ""), directInfo))
	require.False(t, ShouldUseDirectImageDelivery(newCtx("", false, ""), cosInfo))

	b64Info := *directInfo
	b64Info.Request = &dto.ImageRequest{ResponseFormat: "b64_json"}
	require.False(t, ShouldUseDirectImageDelivery(newCtx("", false, ""), &b64Info))
	require.False(t, ShouldUseSeedreamDirectImageDelivery(newCtx("direct", false, ""), &b64Info))

	// GIF and SVG outputs also honor channel direct delivery and explicit direct opt-in.
	for _, fmtName := range []string{"gif", "svg", "GIF", "SVG"} {
		nrInfo := *directInfo
		nrInfo.Request = &dto.ImageRequest{OutputFormat: json.RawMessage(`"` + fmtName + `"`)}
		require.True(t, ShouldUseDirectImageDelivery(newCtx("", false, ""), &nrInfo), fmtName)
		require.True(t, ShouldUseSeedreamDirectImageDelivery(newCtx("direct", false, ""), &nrInfo), fmtName)
		require.False(t, ShouldUseDirectImageDelivery(newCtx("managed", false, ""), &nrInfo), fmtName)
	}

	// WorkBuddy stable-image contract blocks direct delivery on every adapter.
	wbCtx := newCtx("", false, "")
	wbCtx.Request.Header.Set("X-BeefAPI-Require-Stable-Image", "1")
	wbInfo := *directInfo
	wbInfo.TokenGroup = "workbuddy"
	require.False(t, ShouldUseDirectImageDelivery(wbCtx, &wbInfo))
	wbDirectCtx := newCtx("direct", false, "")
	wbDirectCtx.Request.Header.Set("X-BeefAPI-Require-Stable-Image", "1")
	require.False(t, ShouldUseSeedreamDirectImageDelivery(wbDirectCtx, &wbInfo))

	// Mixed url + b64_json arrays are rejected as pure direct bodies.
	require.False(t, IsDirectImageDeliveryBody([]byte(`{"data":[{"url":"https://store.vod-qcloud.com/a.png"},{"b64_json":"aGVsbG8="}]}`)))
}
