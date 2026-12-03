package tencent

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestMidjourneyVODFourResultsAndNoReplay(t *testing.T) {
	service.InitHttpClient()
	var pixels bytes.Buffer
	require.NoError(t, png.Encode(&pixels, image.NewRGBA(image.Rect(0, 0, 2, 2))))
	restore := service.SetImageDeliveryForTest(service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{
		Mode: service.ImageDeliveryModeR2Redirect,
		DownloadURL: func(context.Context, string, int64) ([]byte, string, error) {
			return pixels.Bytes(), "image/png", nil
		},
	}))
	defer restore()
	for _, tc := range []struct {
		count  int
		format string
	}{{4, "url"}, {2, "url"}, {5, "url"}, {4, "b64_json"}} {
		t.Run(string(rune('0'+tc.count))+tc.format, func(t *testing.T) {
			count := tc.count
			submits := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Header.Get("X-TC-Action") {
				case "CreateAigcImageTask":
					submits++
					var req map[string]any
					require.NoError(t, common.DecodeJson(r.Body, &req))
					require.Equal(t, "MJ", req["ModelName"])
					require.Equal(t, "v8.2", req["ModelVersion"])
					require.Equal(t, map[string]any{"StorageMode": "Temporary"}, req["OutputConfig"])
					io.WriteString(w, `{"Response":{"TaskId":"original-mj"}}`)
				case "DescribeTaskDetail":
					files := []map[string]string{}
					for i := 0; i < count; i++ {
						files = append(files, map[string]string{"FileUrl": "https://example.com/image.png"})
					}
					body, _ := common.Marshal(map[string]any{"Response": map[string]any{"AigcImageTask": map[string]any{"Status": "FINISH", "ErrCode": 0, "Output": map[string]any{"FileInfos": files}}}})
					w.Write(body)
				default:
					t.Error("unexpected action")
				}
			}))
			defer srv.Close()
			info := vodTestInfo(srv.URL)
			info.UpstreamModelName = "vod/MJ/v8.2"
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
			a := &VODImageAdaptor{}
			a.Init(info)
			a.pollInterval = time.Millisecond
			converted, err := a.ConvertImageRequest(c, info, dto.ImageRequest{Prompt: "a cube --ar 1:1", N: common.GetPointer(uint(4)), Size: "1024x1024", ResponseFormat: tc.format, OutputFormat: []byte(`"png"`)})
			require.NoError(t, err)
			body, err := common.Marshal(converted)
			require.NoError(t, err)
			res, err := a.DoRequest(c, info, strings.NewReader(string(body)))
			require.NoError(t, err)
			normalized, apiErr := a.NormalizeImageResponse(c, res.(*http.Response), info)
			if count == 4 {
				require.Nil(t, apiErr)
				var response dto.ImageResponse
				require.NoError(t, common.DecodeJson(normalized.Body, &response))
				require.Len(t, response.Data, 4)
				if tc.format == "b64_json" {
					for _, result := range response.Data {
						require.Equal(t, base64.StdEncoding.EncodeToString(pixels.Bytes()), result.B64Json)
					}
				}
				require.Equal(t, 4.0, info.PriceData.OtherRatios["n"])
			} else {
				require.NotNil(t, apiErr)
				require.True(t, types.IsSkipRetryError(apiErr))
				require.Nil(t, normalized)
			}
			require.Equal(t, 1, submits)
		})
	}
}

func TestMidjourneyVODAdmissionAndOverrideProtection(t *testing.T) {
	info := vodTestInfo("http://127.0.0.1:1")
	info.UpstreamModelName = "vod/MJ/v8.2"
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
	for _, req := range []dto.ImageRequest{
		{Prompt: "cube", N: common.GetPointer(uint(1))},
		{Prompt: "cube --repeat 9"},
		{Prompt: "cube --r 4"},
		{Prompt: "cube--repeat 4"},
		{Prompt: "cube --v 7"},
		{Prompt: "cube　－－version\u00a07"},
		{Prompt: "cube --niji 6"},
		{Prompt: "cube --turbo"},
		{Prompt: "cube --fast"},
		{Prompt: "cube --relax"},
		{Prompt: "cube", Size: "1824x1024"},
		{Prompt: "cube", Quality: "high"},
		{Prompt: "cube", Mask: []byte(`"https://example.com/mask.png"`)},
	} {
		a := &VODImageAdaptor{}
		a.Init(info)
		_, err := a.ConvertImageRequest(c, info, req)
		require.Error(t, err, "expected rejection for req=%+v", req)
	}

	// Frozen 1K pricing must reject a mutated 2K selection, and missing ImagePricing must fail closed on 2K (--hd).
	mismatchInfo := vodTestInfo("http://127.0.0.1:1")
	mismatchInfo.UpstreamModelName = "vod/MJ/v8.2"
	mismatchInfo.PriceData.ImagePricing = &types.ImagePricing{Model: "midjourney-v8.2", Quality: "standard", Resolution: "1K", OutputCount: 4}
	aMismatch := &VODImageAdaptor{}
	aMismatch.Init(mismatchInfo)
	_, err := aMismatch.ConvertImageRequest(c, mismatchInfo, dto.ImageRequest{Prompt: "cube --hd"})
	require.Error(t, err)

	aUnfrozenHD := &VODImageAdaptor{}
	aUnfrozenHD.Init(info)
	_, err = aUnfrozenHD.ConvertImageRequest(c, info, dto.ImageRequest{Prompt: "cube --hd"})
	require.Error(t, err, "2K --hd must fail closed when ImagePricing is nil")

	a := &VODImageAdaptor{}
	a.Init(info)
	converted, err := a.ConvertImageRequest(c, info, dto.ImageRequest{Prompt: "cube"})
	require.NoError(t, err)
	body, err := common.Marshal(converted)
	require.NoError(t, err)
	for _, replacement := range []string{"cube --hd", "cube --v 7", "cube --turbo"} {
		_, err := a.DoRequest(c, info, strings.NewReader(strings.Replace(string(body), `"Prompt":"cube"`, `"Prompt":"`+replacement+`"`, 1)))
		require.Error(t, err)
		require.NotContains(t, err.Error(), "connection refused")
	}
}

func TestMidjourneyVODAspectRatioPresetsAndPromptNormalization(t *testing.T) {
	info1K := vodTestInfo("http://127.0.0.1:1")
	info1K.UpstreamModelName = "vod/MJ/v8.2"
	info2K := vodTestInfo("http://127.0.0.1:1")
	info2K.UpstreamModelName = "vod/MJ/v8.2"
	info2K.PriceData.ImagePricing = &types.ImagePricing{Model: "midjourney-v8.2", Quality: "standard", Resolution: "2K", OutputCount: 4}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)

	presets := dto.MidjourneyV82SizePresets()
	require.Len(t, presets, 30)
	for _, preset := range presets {
		want := "a red cube"
		if preset.Ratio != "1:1" {
			want += " --ar " + preset.Ratio
		}
		targetInfo := info1K
		candidates := []string{preset.Size, preset.Ratio}
		if preset.Tier == "2k" {
			want += " --hd"
			targetInfo = info2K
			candidates = []string{preset.Size}
		}
		for _, candidate := range candidates {
			a := &VODImageAdaptor{}
			a.Init(targetInfo)
			converted, err := a.ConvertImageRequest(c, targetInfo, dto.ImageRequest{Prompt: "a red cube", Size: candidate})
			require.NoError(t, err, "candidate=%q", candidate)
			body, ok := converted.(map[string]any)
			require.True(t, ok)
			require.Equal(t, want, body["Prompt"], "candidate=%q", candidate)
		}
	}

	for _, tc := range []struct {
		size    string
		quality string
		prompt  string
		want    string
		hd      bool
	}{
		{"1456x816", "", "a red cube --ar 16:9", "a red cube --ar 16:9", false},
		{"1456x816", "", "a red cube --aspect=16:9 cinematic", "a red cube cinematic --ar 16:9", false},
		{"1456x816", "", "a red cube　－－ar 16:9 --ar 16:9", "a red cube --ar 16:9", false},
		{"1456x816", "", "a red cube \u2013\u2013ar\u202816:9", "a red cube --ar 16:9", false},
		{"1456x816", "", "sci-fi explorer — ultra detailed --artist style", "sci-fi explorer — ultra detailed --artist style --ar 16:9", false},
		{"", "", "a red cube --ar 21:9", "a red cube --ar 21:9", false},
		{"21:9", "", "a red cube", "a red cube --ar 21:9", false},
		{"", "", "a red cube \u2212\u2212ar\u008516:9", "a red cube --ar 16:9", false},
		{"auto", "", "a red cube --ar 16:9", "a red cube --ar 16:9", false},
		{"1024x1024", "", "a red cube --ar 16:9 --hd --p m1234 --q 2 --raw --s 500", "a red cube --ar 16:9 --hd --p m1234 --q 2 --raw --s 500", true},
		{"1456x816", "", "a red cube --ar 1:1", "a red cube --ar 1:1", false},
		{"1456x816", "hd", "a red cube", "a red cube --ar 16:9 --hd", true},
		{"2048x2048", "", "a red cube --ar 16:9 --no blurry", "a red cube --ar 16:9 --no blurry --hd", true},
		{"4:5", "", "a red cube", "a red cube --ar 4:5", false},
		{"5:4", "hd", "a red cube", "a red cube --ar 5:4 --hd", true},
		{"9:21", "", "a red cube", "a red cube --ar 9:21", false},
		{"1440x3376", "", "a red cube", "a red cube --ar 9:21 --hd", true},
		{"3376x1440", "", "a red cube", "a red cube --ar 21:9 --hd", true},
		{"3360x1440", "", "a red cube", "a red cube --ar 21:9 --hd", true},
		{"16:10", "", "a red cube", "a red cube --ar 16:10", false},
		{"16:10", "hd", "a red cube", "a red cube --ar 16:10 --hd", true},
	} {
		targetInfo := info1K
		if tc.hd {
			targetInfo = info2K
		}
		a := &VODImageAdaptor{}
		a.Init(targetInfo)
		converted, err := a.ConvertImageRequest(c, targetInfo, dto.ImageRequest{Prompt: tc.prompt, Size: tc.size, Quality: tc.quality})
		require.NoError(t, err, "size=%q quality=%q prompt=%q", tc.size, tc.quality, tc.prompt)
		body, ok := converted.(map[string]any)
		require.True(t, ok)
		require.Equal(t, tc.want, body["Prompt"], "size=%q quality=%q prompt=%q", tc.size, tc.quality, tc.prompt)
	}

	for _, tc := range []struct {
		size   string
		prompt string
	}{
		{"", "a red cube --ar 16:9 --ar 1:1"},
		{"1456x816", "--ar 16:9"},
		{"", "--ar 16:9"},
		{"", "a red cube --ar"},
		{"", "a red cube --ar   "},
		{"", "a red cube --ar 0:9"},
		{"", "a red cube --ar wide"},
		{"1824x1024", "a red cube"},
	} {
		a := &VODImageAdaptor{}
		a.Init(info1K)
		_, err := a.ConvertImageRequest(c, info1K, dto.ImageRequest{Prompt: tc.prompt, Size: tc.size})
		require.Error(t, err, "expected error for size=%q prompt=%q", tc.size, tc.prompt)
	}
}

func TestMidjourneyVODReferenceFileInfoOmitsVideoOnlyFields(t *testing.T) {
	info := vodTestInfo("http://127.0.0.1:1")
	info.UpstreamModelName = "vod/MJ/v8.2"
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/images/edits", nil)

	t.Run("URL reference", func(t *testing.T) {
		a := &VODImageAdaptor{}
		a.Init(info)
		converted, err := a.ConvertImageRequest(c, info, dto.ImageRequest{
			Prompt: "a red cube",
			Size:   "4:5",
			Image:  []byte(`"https://example.com/ref.png"`),
		})
		require.NoError(t, err)
		body, ok := converted.(map[string]any)
		require.True(t, ok)
		files, ok := body["FileInfos"].([]map[string]any)
		require.True(t, ok)
		require.Len(t, files, 1)
		require.Equal(t, map[string]any{"Type": "Url", "Url": "https://example.com/ref.png"}, files[0])
	})

	t.Run("base64 reference uploaded via COS", func(t *testing.T) {
		a := &VODImageAdaptor{}
		a.Init(info)
		a.uploadReference = func(_ context.Context, data []byte) (string, error) {
			require.Equal(t, []byte("png-bytes"), data)
			return "https://cos.example.com/uploaded.png", nil
		}
		encoded := base64.StdEncoding.EncodeToString([]byte("png-bytes"))
		converted, err := a.ConvertImageRequest(c, info, dto.ImageRequest{
			Prompt: "a red cube",
			Image:  []byte(`"data:image/png;base64,` + encoded + `"`),
		})
		require.NoError(t, err)
		body, ok := converted.(map[string]any)
		require.True(t, ok)
		files, ok := body["FileInfos"].([]map[string]any)
		require.True(t, ok)
		require.Len(t, files, 1)
		require.Equal(t, map[string]any{"Type": "Url", "Url": "https://cos.example.com/uploaded.png"}, files[0])
	})
}

func TestVODSignatureUsesBodyHostActionAndExplicitCredential(t *testing.T) {
	sign := func(host, action, body string) string {
		req := httptest.NewRequest("POST", host, strings.NewReader(body))
		require.NoError(t, SignVODRequest(req, "vod|123|id|secret", action, []byte(body), 1792210000))
		return req.Header.Get("Authorization")
	}
	base := sign("https://vod.tencentcloudapi.com/", "CreateAigcVideoTask", `{"Duration":2}`)
	require.NotEqual(t, base, sign("https://vod.tencentcloudapi.com/", "DescribeTaskDetail", `{"Duration":2}`))
	require.NotEqual(t, base, sign("https://vod.tencentcloudapi.com/", "CreateAigcVideoTask", `{"Duration":3}`))
	require.NotEqual(t, base, sign("https://custom.example/", "CreateAigcVideoTask", `{"Duration":2}`))
	for _, key := range []string{"tokenhub-token", "123|id|secret", "vod|0|id|secret"} {
		req := httptest.NewRequest("POST", "https://vod.tencentcloudapi.com/", nil)
		require.Error(t, SignVODRequest(req, key, "DescribeTaskDetail", nil, 1))
	}
}
