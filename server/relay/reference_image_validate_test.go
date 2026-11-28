package relay

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func seedanceTestSpec() ratio_setting.VideoModelSpec {
	spec := ratio_setting.VideoTemplate("seedance")
	spec.ID, spec.Label = "seedance-2.0-fast", "Seedance"
	spec.SourceGroup = "seedance"
	spec.Resolutions = []string{"720p"}
	spec.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 1, Input: 1}}}
	return spec
}

func falH3TestSpec(id string) ratio_setting.VideoModelSpec {
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
	spec.ID = id
	spec.Label = "MiniMax H3"
	spec.SourceGroup = "企业"
	spec.Resolutions = []string{"768p"}
	spec.Images.Max = 9
	spec.Pricing = ratio_setting.VideoPricing{
		Mode:                "seconds",
		Rates:               map[string]ratio_setting.VideoRate{"768p": {Output: 1}},
		FreeReferenceImages: 5,
	}
	if id != ratio_setting.FalH3BaseModel {
		spec.Pricing.FreeReferenceImages = 0
		spec.Pricing.FalReference = &ratio_setting.FalReferencePricing{USDCNY: 7.2, ReserveUSD: 1}
	}
	return spec
}

func installTestVideoCatalog(t *testing.T, specs ...ratio_setting.VideoModelSpec) {
	t.Helper()
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	m := make(map[string]ratio_setting.VideoModelSpec, len(specs))
	for _, s := range specs {
		m[s.ID] = s
	}
	raw, err := common.Marshal(m)
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
}

func TestSeedanceInlineImageDimensions(t *testing.T) {
	spec := seedanceTestSpec()
	installTestVideoCatalog(t, spec)
	for _, tc := range []struct {
		w, h int
		want string
	}{
		{384, 216, "高度不符合要求"},
		{299, 300, "宽度不符合要求"},
		{300, 300, ""},
		{6000, 2400, ""},
		{6001, 2400, "宽度不符合要求"},
		{300, 751, "宽高比不符合要求"},
	} {
		t.Run(fmt.Sprintf("%dx%d", tc.w, tc.h), func(t *testing.T) {
			var encoded bytes.Buffer
			require.NoError(t, png.Encode(&encoded, image.NewGray(image.Rect(0, 0, tc.w, tc.h))))
			body, err := common.Marshal(map[string]any{"content": []any{map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(encoded.Bytes())}}}})
			require.NoError(t, err)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")
			info := &relaycommon.RelayInfo{OriginModelName: spec.ID, UsingGroup: spec.SourceGroup, WalletMarket: "enterprise"}
			err = validateInlineVideoReferenceImageDimensions(c, info)
			if tc.want == "" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				var prepErr *relaycommon.ReferenceAssetPrepError
				require.ErrorAs(t, err, &prepErr)
				require.Equal(t, 1, prepErr.Ordinal)
				zh := relaycommon.FormatReferenceAssetPrepError(c, info, prepErr)
				require.Contains(t, zh, "第 1 张参考图（@图片1）")
				require.Contains(t, zh, tc.want)
				require.Contains(t, zh, "本次未扣费")
			}
		})
	}
}

// minimalPNGHeader returns a tiny valid PNG IHDR header with arbitrary
// width/height so tests can simulate >8000x8000 images without huge allocations.
func minimalPNGHeader(w, h uint32) []byte {
	buf := make([]byte, 0, 33)
	buf = append(buf, 0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n')
	buf = append(buf, 0, 0, 0, 13, 'I', 'H', 'D', 'R')
	var dims [8]byte
	binary.BigEndian.PutUint32(dims[0:4], w)
	binary.BigEndian.PutUint32(dims[4:8], h)
	buf = append(buf, dims[:]...)
	// bit depth 8, color type 2 (RGB), compression 0, filter 0, interlace 0
	buf = append(buf, 8, 2, 0, 0, 0)
	var crc [4]byte
	binary.BigEndian.PutUint32(crc[:], crc32.ChecksumIEEE(buf[12:29]))
	buf = append(buf, crc[:]...)
	return buf
}

func TestValidateInlineReferenceImageDimensionsNeverProbesRemoteURLs(t *testing.T) {
	h3Spec := falH3TestSpec(ratio_setting.FalH3BaseModel)
	seedanceSpec := seedanceTestSpec()
	installTestVideoCatalog(t, h3Spec, seedanceSpec)

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(minimalPNGHeader(9000, 6000))
	}))
	defer srv.Close()
	cleanup := relaycommon.SetReferenceImageProbeClientForTest(srv.Client())
	defer cleanup()

	for _, tc := range []struct {
		name    string
		payload map[string]any
		info    *relaycommon.RelayInfo
	}{
		{
			name: "fal h3 remote URLs bypass pre-send probe",
			payload: map[string]any{
				"model":                h3Spec.ID,
				"reference_image_urls": []string{srv.URL + "/a.png", srv.URL + "/b.png"},
			},
			info: &relaycommon.RelayInfo{OriginModelName: h3Spec.ID, UsingGroup: h3Spec.SourceGroup, WalletMarket: "enterprise"},
		},
		{
			name: "seedance remote URLs bypass pre-send probe",
			payload: map[string]any{
				"model": seedanceSpec.ID,
				"content": []any{
					map[string]any{"type": "image_url", "image_url": map[string]any{"url": srv.URL + "/a.png"}},
				},
			},
			info: &relaycommon.RelayInfo{OriginModelName: seedanceSpec.ID, UsingGroup: seedanceSpec.SourceGroup, WalletMarket: "enterprise"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := common.Marshal(tc.payload)
			require.NoError(t, err)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")
			require.NoError(t, validateInlineVideoReferenceImageDimensions(c, tc.info))
		})
	}
	require.Equal(t, int32(0), hits.Load(), "happy-path pre-send validation must perform zero outbound HTTP probes")
}

func TestReactiveAttributionPinpointsOversizedSlotOnlyOnDimensionRejection(t *testing.T) {
	h3Spec := falH3TestSpec(ratio_setting.FalH3BaseModel)
	installTestVideoCatalog(t, h3Spec)

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/ok.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(minimalPNGHeader(1920, 1080))
		case "/huge.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(minimalPNGHeader(8640, 5760))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	cleanup := relaycommon.SetReferenceImageProbeClientForTest(srv.Client())
	defer cleanup()

	body, err := common.Marshal(map[string]any{
		"model": h3Spec.ID,
		"reference_image_urls": []string{
			srv.URL + "/ok.png",
			srv.URL + "/ok.png",
			srv.URL + "/ok.png",
			srv.URL + "/huge.png",
			srv.URL + "/ok.png",
			srv.URL + "/ok.png",
			srv.URL + "/ok.png",
		},
	})
	require.NoError(t, err)

	makeCtx := func() *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		return c
	}
	zhInfo := &relaycommon.RelayInfo{OriginModelName: h3Spec.ID, UsingGroup: h3Spec.SourceGroup, WalletMarket: "enterprise"}

	// Non-dimension, non-reference-image, and ambiguous bare rejections must trigger zero HTTP probes.
	for _, nonDim := range []string{
		`{"detail":"prompt blocked by moderation"}`,
		`{"detail":"output resolution must be at most 1920x1080"}`,
		`{"detail":"reference video resolution must be at most 1920x1080"}`,
		`{"detail":[{"loc":["body","reference_video_urls",0],"msg":"Width must be between 300px and 6000px","type":"value_error"}]}`,
		`{"detail":[{"loc":["body","resolution"],"msg":"Error validating image, resolution must be at most 1920x1080","type":"value_error"}]}`,
		`{"error":{"message":"Width must be between 300px and 6000px"}}`,
	} {
		msg, attributed := attributeVideoReferenceImageDimensionRejection(makeCtx(), zhInfo, []byte(nonDim))
		require.False(t, attributed, "input=%s", nonDim)
		require.Empty(t, msg)
	}
	require.Equal(t, int32(0), hits.Load(), "non-reference-image rejections must not probe remote images")

	// Already-attributed upstream errors localize with zero HTTP probing.
	alreadySlotted := []byte(`{"detail":"reference image #4: resolution must be at most 8000x8000"}`)
	slottedMsg, attributed := attributeVideoReferenceImageDimensionRejection(makeCtx(), zhInfo, alreadySlotted)
	require.True(t, attributed)
	require.Contains(t, slottedMsg, "第 4 张参考图（@图片4）")
	require.Contains(t, slottedMsg, "8000×8000")
	require.Contains(t, slottedMsg, "本次未扣费")
	require.Equal(t, int32(0), hits.Load(), "already-attributed upstream error must not probe remote images")

	// FastAPI detail[].loc with explicit 0-based array index pinpoints slot #4 with zero HTTP probing.
	locIndexed422 := []byte(`{"detail":[{"loc":["body","reference_image_urls",3],"msg":"Error validating image, resolution must be at most 8000x8000","type":"value_error"}]}`)
	locMsg, attributed := attributeVideoReferenceImageDimensionRejection(makeCtx(), zhInfo, locIndexed422)
	require.True(t, attributed)
	require.Contains(t, locMsg, "第 4 张参考图（@图片4）")
	require.Contains(t, locMsg, "8000×8000")
	require.Contains(t, locMsg, "本次未扣费")
	require.Equal(t, int32(0), hits.Load(), "indexed FastAPI reference_image_urls loc must not probe remote images")

	// Combined generic error.message + FastAPI detail array still inspects detail[] and pinpoints slot #4.
	fal422 := []byte(`{"error":{"message":"Validation error"},"detail":[{"loc":["body","reference_image_urls"],"msg":"Error validating image, resolution must be at most 8000x8000","type":"value_error"}]}`)
	zhMsg, attributed := attributeVideoReferenceImageDimensionRejection(makeCtx(), zhInfo, fal422)
	require.True(t, attributed)
	require.Contains(t, zhMsg, "第 4 张参考图（@图片4）")
	require.Contains(t, zhMsg, "8640×5760")
	require.Contains(t, zhMsg, "8000×8000")
	require.Contains(t, zhMsg, "本次未扣费")
	require.Equal(t, int32(2), hits.Load(), "deduplicated reactive probe should fetch /ok.png and /huge.png once each")

	enInfo := &relaycommon.RelayInfo{OriginModelName: h3Spec.ID, UsingGroup: h3Spec.SourceGroup, WalletMarket: "global"}
	enMsg, attributed := attributeVideoReferenceImageDimensionRejection(makeCtx(), enInfo, fal422)
	require.True(t, attributed)
	require.Contains(t, enMsg, "Reference image #4 (@image4)")
	require.Contains(t, enMsg, "8640x5760")
	require.Contains(t, enMsg, "8000x8000")
}

type stubVideoStatusAdaptor struct {
	channel.TaskAdaptor
	status int
	body   string
}

func (s *stubVideoStatusAdaptor) DoRequest(*gin.Context, *relaycommon.RelayInfo, io.Reader) (*http.Response, error) {
	return &http.Response{
		StatusCode: s.status,
		Body:       io.NopCloser(strings.NewReader(s.body)),
	}, nil
}

func TestSendReservedVideoTaskBodyReactiveAttributionGatesAndRefundSignal(t *testing.T) {
	h3Spec := falH3TestSpec(ratio_setting.FalH3BaseModel)
	installTestVideoCatalog(t, h3Spec)

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/ok.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(minimalPNGHeader(1280, 720))
		case "/huge.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(minimalPNGHeader(8640, 5760))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	cleanup := relaycommon.SetReferenceImageProbeClientForTest(srv.Client())
	defer cleanup()

	reqBody, err := common.Marshal(map[string]any{
		"model":                h3Spec.ID,
		"reference_image_urls": []string{srv.URL + "/ok.png", srv.URL + "/huge.png"},
	})
	require.NoError(t, err)
	fal422Body := `{"detail":[{"loc":["body","reference_image_urls"],"msg":"Error validating image, resolution must be at most 8000x8000","type":"value_error"}]}`

	makeCtx := func() *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader(reqBody))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request.Host = "beefapi.com"
		c.Set(common.RequestIdKey, "req-reactive-1")
		return c
	}
	info := &relaycommon.RelayInfo{OriginModelName: h3Spec.ID, UsingGroup: h3Spec.SourceGroup, WalletMarket: "enterprise", ChannelMeta: &relaycommon.ChannelMeta{}}

	// 1. Non-video-reference platforms skip reactive attribution with zero probes.
	for _, excludedPlatform := range []constant.TaskPlatform{
		constant.TaskPlatformFalUpscale,
		constant.TaskPlatformManagedAudio,
		constant.TaskPlatformSuno,
	} {
		c := makeCtx()
		_, taskErr := SendReservedVideoTaskBody(c, info, &stubVideoStatusAdaptor{status: http.StatusUnprocessableEntity, body: fal422Body}, excludedPlatform, bytes.NewReader(reqBody))
		require.NotNil(t, taskErr)
		require.NotEqual(t, "invalid_reference_media", taskErr.Code, "platform=%s", excludedPlatform)
		require.True(t, c.GetBool("video_submission_rejected"))
	}
	require.Equal(t, int32(0), hits.Load(), "excluded platforms must perform zero reference-image probes")

	// 2. Deferred and batch dispatchers carry reordered provider bodies: skip probing and localize ceiling without guessing a slot (even when upstream carries text ordinal).
	for _, flagKey := range []string{videoSubmitDeferredDispatchKey, service.VideoBatchDispatchContextKey} {
		for _, body := range []string{fal422Body, `{"detail":"reference image #1: resolution must be at most 8000x8000"}`} {
			c := makeCtx()
			c.Set(flagKey, true)
			_, taskErr := SendReservedVideoTaskBody(c, info, &stubVideoStatusAdaptor{status: http.StatusUnprocessableEntity, body: body}, constant.TaskPlatform("fal"), bytes.NewReader(reqBody))
			require.NotNil(t, taskErr)
			require.Equal(t, "invalid_reference_media", taskErr.Code)
			require.Contains(t, taskErr.Message, "8000×8000")
			require.NotContains(t, taskErr.Message, "@图片")
			require.True(t, c.GetBool("video_submission_rejected"))
		}
		textOnlyBody := []byte(`{"model":"` + h3Spec.ID + `","prompt":"hello"}`)
		textCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
		textCtx.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader(textOnlyBody))
		textCtx.Request.Header.Set("Content-Type", "application/json")
		textCtx.Set(flagKey, true)
		_, textErr := SendReservedVideoTaskBody(textCtx, info, &stubVideoStatusAdaptor{status: http.StatusUnprocessableEntity, body: fal422Body}, constant.TaskPlatform("fal"), bytes.NewReader(textOnlyBody))
		require.NotNil(t, textErr)
		require.NotEqual(t, "invalid_reference_media", textErr.Code)
	}
	require.Equal(t, int32(0), hits.Load(), "deferred/batch dispatch must not probe provider-native bodies")

	// 3. Sync Fal H3 422 sets video_submission_rejected (refund guarantee), pinpoints slot #2, and survives PresentRelayErrorForUser.
	syncCtx := makeCtx()
	_, taskErr := SendReservedVideoTaskBody(syncCtx, info, &stubVideoStatusAdaptor{status: http.StatusUnprocessableEntity, body: fal422Body}, constant.TaskPlatform("fal"), bytes.NewReader(reqBody))
	require.NotNil(t, taskErr)
	require.Equal(t, "invalid_reference_media", taskErr.Code)
	require.True(t, syncCtx.GetBool("video_submission_rejected"))
	require.Contains(t, taskErr.Message, "第 2 张参考图（@图片2）")
	require.Contains(t, taskErr.Message, "8640×5760")
	require.Contains(t, taskErr.Message, "本次未扣费")

	presented := types.NewErrorWithStatusCode(fmt.Errorf("%s", taskErr.Message), types.ErrorCode(taskErr.Code), taskErr.StatusCode)
	service.PresentRelayErrorForUser(syncCtx, presented)
	require.Contains(t, presented.Error(), "第 2 张参考图（@图片2）")
	require.Contains(t, presented.Error(), "本次未扣费")
	require.Equal(t, int32(2), hits.Load())

	// 4. English/global already-attributed width & aspect errors keep @image2 and no-charge copy intact through PresentRelayErrorForUser.
	enInfo := &relaycommon.RelayInfo{OriginModelName: h3Spec.ID, UsingGroup: h3Spec.SourceGroup, WalletMarket: "global", ChannelMeta: &relaycommon.ChannelMeta{}}
	for _, tc := range []struct {
		name     string
		upstream string
		want     string
	}{
		{
			name:     "english width range",
			upstream: `{"detail":"reference image #2: Width must be between 300px and 6000px"}`,
			want:     "width must be between 300 px and 6000 px",
		},
		{
			name:     "english aspect range",
			upstream: `{"detail":"reference image #2: Aspect ratio must be between 0.4 and 2.5"}`,
			want:     "aspect ratio must be between 0.4 and 2.5",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			enCtx := makeCtx()
			enCtx.Request.Host = "global.beefapi.com"
			_, enErr := SendReservedVideoTaskBody(enCtx, enInfo, &stubVideoStatusAdaptor{status: http.StatusUnprocessableEntity, body: tc.upstream}, constant.TaskPlatform("fal"), bytes.NewReader(reqBody))
			require.NotNil(t, enErr)
			require.Equal(t, "invalid_reference_media", enErr.Code)
			presentedEn := types.NewErrorWithStatusCode(fmt.Errorf("%s", enErr.Message), types.ErrorCode(enErr.Code), enErr.StatusCode)
			service.PresentRelayErrorForUser(enCtx, presentedEn)
			require.Contains(t, presentedEn.Error(), "Reference image #2 (@image2)")
			require.Contains(t, presentedEn.Error(), tc.want)
			require.Contains(t, presentedEn.Error(), "no video generation was submitted")
		})
	}
	require.Equal(t, int32(2), hits.Load(), "already-attributed English width/aspect errors must perform zero extra probes")

	// 5. Role/auxiliary arrays (frame_images) and mixed images_list + reference_image_urls must not use direct loc shortcut and must probe canonical order.
	framePayload, err := common.Marshal(map[string]any{
		"model": h3Spec.ID,
		"frame_images": []any{
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": srv.URL + "/huge.png"}, "frame_type": "reference_image"},
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": srv.URL + "/ok.png"}, "frame_type": "first_frame"},
		},
	})
	require.NoError(t, err)
	frameCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	frameCtx.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader(framePayload))
	frameCtx.Request.Header.Set("Content-Type", "application/json")
	frameLoc422 := []byte(`{"detail":[{"loc":["body","frame_images",0],"msg":"Error validating image, resolution must be at most 8000x8000","type":"value_error"}]}`)
	frameMsg, attributed := attributeVideoReferenceImageDimensionRejection(frameCtx, info, frameLoc422)
	require.True(t, attributed)
	require.Contains(t, frameMsg, "第 2 张参考图（@图片2）", "first_frame is canonical slot 1, so oversized reference_image must be reported as slot 2")

	mixedPayload, err := common.Marshal(map[string]any{
		"model":                h3Spec.ID,
		"images_list":          []string{srv.URL + "/ok.png"},
		"reference_image_urls": []string{srv.URL + "/huge.png"},
	})
	require.NoError(t, err)
	mixedCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	mixedCtx.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader(mixedPayload))
	mixedCtx.Request.Header.Set("Content-Type", "application/json")
	mixedLoc422 := []byte(`{"detail":[{"loc":["body","reference_image_urls",0],"msg":"Error validating image, resolution must be at most 8000x8000","type":"value_error"}]}`)
	mixedMsg, attributed := attributeVideoReferenceImageDimensionRejection(mixedCtx, info, mixedLoc422)
	require.True(t, attributed)
	require.Contains(t, mixedMsg, "第 2 张参考图（@图片2）", "images_list precedes reference_image_urls in canonical order")

	// 6. Unanchored @image1 in a URL/prompt echo must NOT shortcut to slot #1; reactive probe still identifies slot #2.
	unanchored := []byte(`{"detail":"Error validating image https://cdn.example/@image1.png, resolution must be at most 8000x8000"}`)
	unanchoredMsg, attributed := attributeVideoReferenceImageDimensionRejection(makeCtx(), info, unanchored)
	require.True(t, attributed)
	require.Contains(t, unanchoredMsg, "第 2 张参考图（@图片2）")
}

func TestReactiveAttributionCanonicalShapesAndFallback(t *testing.T) {
	spec := seedanceTestSpec()
	h3Spec := falH3TestSpec(ratio_setting.FalH3MaxModel)
	installTestVideoCatalog(t, spec, h3Spec)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(minimalPNGHeader(1280, 720))
		case "/seedance-wide.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(minimalPNGHeader(6001, 2400))
		case "/huge.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(minimalPNGHeader(8500, 4000))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	cleanup := relaycommon.SetReferenceImageProbeClientForTest(srv.Client())
	defer cleanup()

	cases := []struct {
		name     string
		payload  map[string]any
		info     *relaycommon.RelayInfo
		upstream string
		wantSlot string
	}{
		{
			name: "metadata.content with first_frame and top-level url fallback",
			payload: map[string]any{
				"model": h3Spec.ID,
				"metadata": map[string]any{
					"content": []any{
						map[string]any{"type": "first_frame", "url": srv.URL + "/ok.png"},
						map[string]any{"type": "image_url", "role": "reference_image", "url": srv.URL + "/huge.png"},
					},
				},
			},
			info:     &relaycommon.RelayInfo{OriginModelName: h3Spec.ID, UsingGroup: h3Spec.SourceGroup, WalletMarket: "enterprise"},
			upstream: `{"detail":"Error validating image, resolution must be at most 8000x8000"}`,
			wantSlot: "第 2 张参考图（@图片2）",
		},
		{
			name: "frame_images shape",
			payload: map[string]any{
				"model": h3Spec.ID,
				"frame_images": []any{
					map[string]any{"type": "image_url", "image_url": map[string]any{"url": srv.URL + "/ok.png"}, "frame_type": "first_frame"},
					map[string]any{"type": "image_url", "image_url": map[string]any{"url": srv.URL + "/huge.png"}, "frame_type": "last_frame"},
				},
			},
			info:     &relaycommon.RelayInfo{OriginModelName: h3Spec.ID, UsingGroup: h3Spec.SourceGroup, WalletMarket: "enterprise"},
			upstream: `{"detail":"Error validating image, resolution must be at most 8000x8000"}`,
			wantSlot: "第 2 张参考图（@图片2）",
		},
		{
			name: "mixed image + reference_image_urls matches canonical ordinal",
			payload: map[string]any{
				"model":                h3Spec.ID,
				"image":                srv.URL + "/ok.png",
				"reference_image_urls": []string{srv.URL + "/huge.png"},
			},
			info:     &relaycommon.RelayInfo{OriginModelName: h3Spec.ID, UsingGroup: h3Spec.SourceGroup, WalletMarket: "enterprise"},
			upstream: `{"detail":"Error validating image, resolution must be at most 8000x8000"}`,
			wantSlot: "第 2 张参考图（@图片2）",
		},
		{
			name: "seedance remote URL reactive width attribution with reference media cue",
			payload: map[string]any{
				"model": spec.ID,
				"content": []any{
					map[string]any{"type": "image_url", "image_url": map[string]any{"url": srv.URL + "/ok.png"}},
					map[string]any{"type": "image_url", "image_url": map[string]any{"url": srv.URL + "/seedance-wide.png"}},
				},
			},
			info:     &relaycommon.RelayInfo{OriginModelName: spec.ID, UsingGroup: spec.SourceGroup, WalletMarket: "enterprise"},
			upstream: `{"error":{"message":"素材转换失败: Width must be between 300px and 6000px."}}`,
			wantSlot: "第 2 张参考图（@图片2）",
		},
		{
			name: "doubao real input media fixture attributes offending slot",
			payload: map[string]any{
				"model": spec.ID,
				"content": []any{
					map[string]any{"type": "image_url", "image_url": map[string]any{"url": srv.URL + "/ok.png"}},
					map[string]any{"type": "image_url", "image_url": map[string]any{"url": srv.URL + "/seedance-wide.png"}},
				},
			},
			info:     &relaycommon.RelayInfo{OriginModelName: spec.ID, UsingGroup: spec.SourceGroup, WalletMarket: "enterprise"},
			upstream: `{"error":{"message":"The request failed because the input media cannot be processed: [Width must be between 300px and 6000px.]"}}`,
			wantSlot: "第 2 张参考图（@图片2）",
		},
		{
			name: "first frame image wording matches explicit image cue",
			payload: map[string]any{
				"model": spec.ID,
				"content": []any{
					map[string]any{"type": "image_url", "role": "first_frame", "image_url": map[string]any{"url": srv.URL + "/seedance-wide.png"}},
				},
			},
			info:     &relaycommon.RelayInfo{OriginModelName: spec.ID, UsingGroup: spec.SourceGroup, WalletMarket: "enterprise"},
			upstream: `{"error":{"message":"first frame image width must be between 300px and 6000px"}}`,
			wantSlot: "第 1 张参考图（@图片1）",
		},
		{
			name: "mixed first_frame_url plus reference_image_urls probes instead of trusting prose ordinal",
			payload: map[string]any{
				"model":                h3Spec.ID,
				"first_frame_url":      srv.URL + "/ok.png",
				"reference_image_urls": []string{srv.URL + "/huge.png"},
			},
			info:     &relaycommon.RelayInfo{OriginModelName: h3Spec.ID, UsingGroup: h3Spec.SourceGroup, WalletMarket: "enterprise"},
			upstream: `{"detail":"reference image #1: resolution must be at most 8000x8000"}`,
			wantSlot: "第 2 张参考图（@图片2）",
		},
		{
			name: "top-level content with frame role probes instead of trusting prose ordinal on non-seedance route",
			payload: map[string]any{
				"model": h3Spec.ID,
				"content": []any{
					map[string]any{"type": "image_url", "role": "first_frame", "image_url": map[string]any{"url": srv.URL + "/ok.png"}},
					map[string]any{"type": "image_url", "role": "reference_image", "image_url": map[string]any{"url": srv.URL + "/huge.png"}},
				},
			},
			info:     &relaycommon.RelayInfo{OriginModelName: h3Spec.ID, UsingGroup: h3Spec.SourceGroup, WalletMarket: "enterprise"},
			upstream: `{"detail":"reference image #1: resolution must be at most 8000x8000"}`,
			wantSlot: "第 2 张参考图（@图片2）",
		},
		{
			name: "disagreeing loc index and prose ordinal probes to identify true offender",
			payload: map[string]any{
				"model":                h3Spec.ID,
				"reference_image_urls": []string{srv.URL + "/ok.png", srv.URL + "/huge.png"},
			},
			info:     &relaycommon.RelayInfo{OriginModelName: h3Spec.ID, UsingGroup: h3Spec.SourceGroup, WalletMarket: "enterprise"},
			upstream: `{"detail":[{"loc":["body","reference_image_urls",1],"msg":"reference image #1: resolution must be at most 8000x8000"}]}`,
			wantSlot: "第 2 张参考图（@图片2）",
		},
		{
			name: "unreachable image degrades gracefully to localized ceiling fallback",
			payload: map[string]any{
				"model":                h3Spec.ID,
				"reference_image_urls": []string{srv.URL + "/missing.png"},
			},
			info:     &relaycommon.RelayInfo{OriginModelName: h3Spec.ID, UsingGroup: h3Spec.SourceGroup, WalletMarket: "enterprise"},
			upstream: `{"detail":"Error validating image, resolution must be at most 8000x8000"}`,
			wantSlot: "参考素材分辨率超出上限（最大支持 8000×8000 像素）",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body, err := common.Marshal(tc.payload)
			require.NoError(t, err)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")

			msg, attributed := attributeVideoReferenceImageDimensionRejection(c, tc.info, []byte(tc.upstream))
			require.True(t, attributed)
			require.Contains(t, msg, tc.wantSlot)
			require.Contains(t, msg, "本次未扣费")
		})
	}

	// Negative cases: empty content, generic error on mixed image+video request, or all images within bounds must not misattribute.
	negativeCases := []struct {
		name     string
		payload  map[string]any
		info     *relaycommon.RelayInfo
		upstream string
	}{
		{
			name: "explicit empty content does not blame reference images",
			payload: map[string]any{
				"model":   h3Spec.ID,
				"content": []any{},
				"image":   srv.URL + "/huge.png",
			},
			info:     &relaycommon.RelayInfo{OriginModelName: h3Spec.ID, UsingGroup: h3Spec.SourceGroup, WalletMarket: "enterprise"},
			upstream: `{"detail":"Error validating image, resolution must be at most 8000x8000"}`,
		},
		{
			name: "empty-image sync request ignores upstream text slot ordinal",
			payload: map[string]any{
				"model":  h3Spec.ID,
				"prompt": "text only",
			},
			info:     &relaycommon.RelayInfo{OriginModelName: h3Spec.ID, UsingGroup: h3Spec.SourceGroup, WalletMarket: "enterprise"},
			upstream: `{"detail":"reference image #1: resolution must be at most 8000x8000"}`,
		},
		{
			name: "generic media width error skips attribution when request also has reference video",
			payload: map[string]any{
				"model": spec.ID,
				"content": []any{
					map[string]any{"type": "image_url", "image_url": map[string]any{"url": srv.URL + "/seedance-wide.png"}},
					map[string]any{"type": "video_url", "video_url": map[string]any{"url": srv.URL + "/clip.mp4"}},
				},
			},
			info:     &relaycommon.RelayInfo{OriginModelName: spec.ID, UsingGroup: spec.SourceGroup, WalletMarket: "enterprise"},
			upstream: `{"error":{"message":"素材转换失败: Width must be between 300px and 6000px."}}`,
		},
		{
			name: "generic media width error skips attribution when reference_conditions includes video",
			payload: map[string]any{
				"model": h3Spec.ID,
				"reference_conditions": []any{
					map[string]any{"type": "image", "url": srv.URL + "/seedance-wide.png"},
					map[string]any{"type": "video", "url": srv.URL + "/clip.mp4"},
				},
			},
			info:     &relaycommon.RelayInfo{OriginModelName: h3Spec.ID, UsingGroup: h3Spec.SourceGroup, WalletMarket: "enterprise"},
			upstream: `{"error":{"message":"素材转换失败: Width must be between 300px and 6000px."}}`,
		},
		{
			name: "video first frame wording skips attribution when request also has reference video",
			payload: map[string]any{
				"model": spec.ID,
				"content": []any{
					map[string]any{"type": "image_url", "role": "first_frame", "image_url": map[string]any{"url": srv.URL + "/seedance-wide.png"}},
					map[string]any{"type": "video_url", "video_url": map[string]any{"url": srv.URL + "/clip.mp4"}},
				},
			},
			info:     &relaycommon.RelayInfo{OriginModelName: spec.ID, UsingGroup: spec.SourceGroup, WalletMarket: "enterprise"},
			upstream: `{"error":{"message":"The video first frame width must be between 300px and 6000px"}}`,
		},
		{
			name: "video first frame wording skips attribution when request has no frame-role image",
			payload: map[string]any{
				"model": spec.ID,
				"content": []any{
					map[string]any{"type": "image_url", "role": "reference_image", "image_url": map[string]any{"url": srv.URL + "/seedance-wide.png"}},
				},
			},
			info:     &relaycommon.RelayInfo{OriginModelName: spec.ID, UsingGroup: spec.SourceGroup, WalletMarket: "enterprise"},
			upstream: `{"error":{"message":"The video first frame width must be between 300px and 6000px"}}`,
		},
		{
			name: "video last frame wording skips attribution when request only has first_frame image",
			payload: map[string]any{
				"model": spec.ID,
				"content": []any{
					map[string]any{"type": "image_url", "role": "first_frame", "image_url": map[string]any{"url": srv.URL + "/seedance-wide.png"}},
				},
			},
			info:     &relaycommon.RelayInfo{OriginModelName: spec.ID, UsingGroup: spec.SourceGroup, WalletMarket: "enterprise"},
			upstream: `{"error":{"message":"The video last frame width must be between 300px and 6000px"}}`,
		},
		{
			name: "single images reference array skips video first frame wording",
			payload: map[string]any{
				"model":  h3Spec.ID,
				"images": []string{srv.URL + "/seedance-wide.png"},
			},
			info:     &relaycommon.RelayInfo{OriginModelName: h3Spec.ID, UsingGroup: h3Spec.SourceGroup, WalletMarket: "enterprise"},
			upstream: `{"error":{"message":"The video first frame width must be between 300px and 6000px"}}`,
		},
		{
			name: "first frame keyframe wording does not blame last_frame-only image",
			payload: map[string]any{
				"model": spec.ID,
				"content": []any{
					map[string]any{"type": "image_url", "role": "last_frame", "image_url": map[string]any{"url": srv.URL + "/seedance-wide.png"}},
				},
			},
			info:     &relaycommon.RelayInfo{OriginModelName: spec.ID, UsingGroup: spec.SourceGroup, WalletMarket: "enterprise"},
			upstream: `{"error":{"message":"first frame keyframe width must be between 300px and 6000px"}}`,
		},
		{
			name: "all reference images healthy does not falsely claim dimension violation",
			payload: map[string]any{
				"model":                h3Spec.ID,
				"reference_image_urls": []string{srv.URL + "/ok.png"},
			},
			info:     &relaycommon.RelayInfo{OriginModelName: h3Spec.ID, UsingGroup: h3Spec.SourceGroup, WalletMarket: "enterprise"},
			upstream: `{"detail":"Error validating image, resolution must be at most 8000x8000"}`,
		},
	}
	for _, tc := range negativeCases {
		t.Run(tc.name, func(t *testing.T) {
			body, err := common.Marshal(tc.payload)
			require.NoError(t, err)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")

			msg, attributed := attributeVideoReferenceImageDimensionRejection(c, tc.info, []byte(tc.upstream))
			require.False(t, attributed)
			require.Empty(t, msg)
		})
	}
}

func TestNormalizeTaskPublicErrorTranslatesMaxResolutionError(t *testing.T) {
	msg, code := relaycommon.NormalizeTaskPublicError("Error validating image, resolution must be at most 8000x8000", "video_generation_failed")
	require.Equal(t, "invalid_reference_media", code)
	require.Contains(t, msg, "8000×8000")
	require.NotContains(t, msg, "本次未扣费")

	for _, nonRefImage := range []string{
		"output resolution must be at most 1920x1080",
		"reference video resolution must be at most 1920x1080",
		"output image resolution must be at most 4096x4096",
	} {
		outMsg, outCode := relaycommon.NormalizeTaskPublicError(nonRefImage, "video_generation_failed")
		require.Equal(t, "video_generation_failed", outCode, "input=%q", nonRefImage)
		require.NotContains(t, outMsg, "参考图", "input=%q", nonRefImage)
	}
}

func TestDecodeReferenceImageConfigBlocksSSRFAndRedirects(t *testing.T) {
	for _, blocked := range []string{
		"http://127.0.0.1:8080/a.png",
		"http://localhost/a.png",
		"http://0.0.0.1/a.png",
		"http://192.0.0.192/latest/meta-data",
		"http://169.254.169.254/latest/meta-data",
		"http://100.64.0.1/internal.png",
		"http://10.0.0.1/private.png",
		"http://93.184.216.34:22/disallowed-port.png",
	} {
		require.Error(t, relaycommon.ValidateReferenceProbeURL(blocked), "expected SSRF/port policy rejection: %s", blocked)
		_, ok := relaycommon.DecodeReferenceImageConfig(context.Background(), blocked)
		require.False(t, ok, "expected SSRF target blocked: %s", blocked)
	}

	client, _, cleanup, err := relaycommon.NewSafeReferenceImageProbeClient()
	require.NoError(t, err)
	defer cleanup()
	tr, ok := client.Transport.(*http.Transport)
	require.True(t, ok)
	require.Nil(t, tr.Proxy)
	redirectReq := &http.Request{URL: &url.URL{Scheme: "http", Host: "127.0.0.1", Path: "/secret.png"}}
	require.Error(t, client.CheckRedirect(redirectReq, []*http.Request{{}}))
	redirectMetadata := &http.Request{URL: &url.URL{Scheme: "http", Host: "192.0.0.192", Path: "/meta"}}
	require.Error(t, client.CheckRedirect(redirectMetadata, []*http.Request{{}}))

	hugeDataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(minimalPNGHeader(9000, 4000))
	cfg, ok := relaycommon.DecodeReferenceImageConfig(context.Background(), hugeDataURL)
	require.True(t, ok)
	require.Equal(t, 9000, cfg.Width)
	require.Equal(t, 4000, cfg.Height)
	h3Bounds, hasH3Bounds := relaycommon.ReferenceImageBoundsForSpec(ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3))
	require.True(t, hasH3Bounds)
	require.Contains(t, relaycommon.CheckReferenceImageDimensions(cfg, h3Bounds), "resolution must be at most 8000x8000")
}

func TestCheckReferenceImageDimensionsPartialAndOneSidedBounds(t *testing.T) {
	zhInfo := &relaycommon.RelayInfo{WalletMarket: "enterprise"}
	enInfo := &relaycommon.RelayInfo{WalletMarket: "global"}

	maxAndAspect := relaycommon.ReferenceImageBounds{MaxWidth: 8000, MaxHeight: 8000, MinAspect: 0.5, MaxAspect: 2.0}
	require.Contains(t, relaycommon.CheckReferenceImageDimensions(image.Config{Width: 1000, Height: 100}, maxAndAspect), "Aspect ratio must be between 0.5 and 2")
	require.Empty(t, relaycommon.CheckReferenceImageDimensions(image.Config{Width: 1000, Height: 600}, maxAndAspect))

	for _, tc := range []struct {
		name   string
		cfg    image.Config
		bounds relaycommon.ReferenceImageBounds
		wantZH string
		wantEN string
	}{
		{
			name:   "min-only width",
			cfg:    image.Config{Width: 200, Height: 600},
			bounds: relaycommon.ReferenceImageBounds{MinWidth: 300},
			wantZH: "宽度需不低于 300 像素",
			wantEN: "width must be at least 300 px",
		},
		{
			name:   "min-only height",
			cfg:    image.Config{Width: 600, Height: 200},
			bounds: relaycommon.ReferenceImageBounds{MinHeight: 300},
			wantZH: "高度需不低于 300 像素",
			wantEN: "height must be at least 300 px",
		},
		{
			name:   "max-only width",
			cfg:    image.Config{Width: 5000, Height: 600},
			bounds: relaycommon.ReferenceImageBounds{MaxWidth: 4096},
			wantZH: "宽度需不超过 4096 像素",
			wantEN: "width must be at most 4096 px",
		},
		{
			name:   "min-only aspect",
			cfg:    image.Config{Width: 100, Height: 400},
			bounds: relaycommon.ReferenceImageBounds{MinAspect: 0.5},
			wantZH: "宽高比需不低于 0.5",
			wantEN: "aspect ratio must be at least 0.5",
		},
		{
			name:   "max-only aspect",
			cfg:    image.Config{Width: 500, Height: 100},
			bounds: relaycommon.ReferenceImageBounds{MaxAspect: 2.0},
			wantZH: "宽高比需不超过 2",
			wantEN: "aspect ratio must be at most 2",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := relaycommon.CheckReferenceImageDimensions(tc.cfg, tc.bounds)
			require.NotEmpty(t, raw)
			require.NotContains(t, raw, "and 0px")
			prepErr := &relaycommon.ReferenceAssetPrepError{Kind: "image", Ordinal: 2, Err: fmt.Errorf("%s", raw)}
			zh := relaycommon.FormatReferenceAssetPrepError(nil, zhInfo, prepErr)
			require.Contains(t, zh, "第 2 张参考图（@图片2）")
			require.Contains(t, zh, tc.wantZH)
			require.Contains(t, zh, "本次未扣费")
			require.NotContains(t, zh, "未通过上游素材校验")
			en := relaycommon.FormatReferenceAssetPrepError(nil, enInfo, prepErr)
			require.Contains(t, en, tc.wantEN)
		})
	}
}

func TestParseVideoCatalogImageDimensionLimitValidation(t *testing.T) {
	makeCatalog := func(mutate func(*ratio_setting.VideoModelSpec)) string {
		spec := seedanceTestSpec()
		mutate(&spec)
		raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
		require.NoError(t, err)
		return string(raw)
	}

	for _, tc := range []struct {
		name   string
		mutate func(*ratio_setting.VideoModelSpec)
	}{
		{"negative minWidth", func(s *ratio_setting.VideoModelSpec) { s.Images.MinWidth = -1 }},
		{"minWidth > maxWidth", func(s *ratio_setting.VideoModelSpec) { s.Images.MinWidth = 5000; s.Images.MaxWidth = 4000 }},
		{"minHeight > maxHeight", func(s *ratio_setting.VideoModelSpec) { s.Images.MinHeight = 5000; s.Images.MaxHeight = 4000 }},
		{"negative minAspect", func(s *ratio_setting.VideoModelSpec) { s.Images.MinAspect = -0.5 }},
		{"minAspect > maxAspect", func(s *ratio_setting.VideoModelSpec) { s.Images.MinAspect = 2.5; s.Images.MaxAspect = 0.4 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ratio_setting.ParseVideoCatalog(makeCatalog(tc.mutate))
			require.Error(t, err)
		})
	}

	rows, err := ratio_setting.ParseVideoCatalog(makeCatalog(func(s *ratio_setting.VideoModelSpec) {
		s.Images.MinWidth = 0
		s.Images.MinHeight = 0
		s.Images.MaxWidth = 4096
		s.Images.MaxHeight = 4096
		s.Images.MinAspect = 0
		s.Images.MaxAspect = 0
	}))
	require.NoError(t, err)
	minW, maxW, minH, maxH, minA, maxA, ok := rows["seedance-2.0-fast"].EffectiveImageDimensionBounds()
	require.True(t, ok)
	require.Equal(t, 0, minW)
	require.Equal(t, 4096, maxW)
	require.Equal(t, 0, minH)
	require.Equal(t, 4096, maxH)
	require.Equal(t, 0.0, minA)
	require.Equal(t, 0.0, maxA)
}
