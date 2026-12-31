package tencent

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTencentImageDirectMappingsAlsoRejectBillableOverrides(t *testing.T) {
	service.InitHttpClient()
	for _, vod := range []bool{false, true} {
		sends := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sends++
			w.WriteHeader(400)
			io.WriteString(w, `{"error":{"message":"fixture rejection"}}`)
		}))
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
		info := tokenHubImageTestInfo("custom-model-og-v2.5-f")
		info.ChannelBaseUrl = server.URL
		info.PriceData = types.PriceData{UsePrice: true, ModelPrice: .1}
		if vod {
			info = vodTestInfo(server.URL)
		}
		a := &DispatchAdaptor{}
		a.Init(info)
		converted, err := a.ConvertImageRequest(ctx, info, dto.ImageRequest{Model: info.OriginModelName, Prompt: "test", Quality: "medium", Size: "1024x1024", Image: []byte(`"https://example/ref.png"`)})
		require.NoError(t, err)
		original, err := common.Marshal(converted)
		require.NoError(t, err)
		changes := []string{"count", "reference"}
		if vod {
			changes = append(changes, "storage", "format")
		}
		for _, change := range changes {
			var body map[string]any
			require.NoError(t, common.Unmarshal(original, &body))
			if vod {
				switch change {
				case "count":
					body["OutputConfig"].(map[string]any)["OutputImageCount"] = 8
				case "reference":
					body["FileInfos"] = []any{}
				case "storage":
					body["OutputConfig"].(map[string]any)["StorageMode"] = "Permanent"
				case "format":
					body["OutputConfig"].(map[string]any)["OutputFormat"] = "jpeg"
				}
			} else if change == "count" {
				body["n"] = 8
			} else {
				body["images"] = []any{}
			}
			encoded, err := common.Marshal(body)
			require.NoError(t, err)
			_, err = a.DoRequest(ctx, info, strings.NewReader(string(encoded)))
			var safe *service.OnlineExperienceSafeChannelRetryError
			require.ErrorAs(t, err, &safe)
		}
		require.Zero(t, sends, "changed billable parameters must fail before submission")
		var body map[string]any
		require.NoError(t, common.Unmarshal(original, &body))
		if vod {
			body["Prompt"] = "updated prompt"
		} else {
			body["prompt"] = "updated prompt"
		}
		encoded, err := common.Marshal(body)
		require.NoError(t, err)
		response, err := a.DoRequest(ctx, info, strings.NewReader(string(encoded)))
		require.NoError(t, err)
		require.Equal(t, 1, sends)
		response.(*http.Response).Body.Close()
		server.Close()
	}
}

func TestTencentImageAllTiersConvertToExactProviderParameters(t *testing.T) {
	for _, tc := range []struct{ public, family, tokenhub string }{
		{"tencent-og-image2", "image2", "custom-model-og-v2"},
		{"tencent-og-image2.5-flare", "image2.5_flare", "custom-model-og-v2.5-f"},
		{"tencent-og-image2.5-sunburst", "image2.5_sunburst", "custom-model-og-v2.5-s"},
	} {
		for _, q := range dto.TencentImageQualities(tc.public) {
			for _, resolution := range []string{"1K", "2K", "4K"} {
				for _, mode := range []string{"text", "reference", "mask"} {
					t.Run(tc.public+"/"+q+"/"+resolution+"/"+mode, func(t *testing.T) {
						r := dto.ImageRequest{Model: tc.public, Prompt: "test", Quality: q, Size: resolution, N: common.GetPointer(uint(1))}
						relayMode := relayconstant.RelayModeImagesGenerations
						if mode != "text" {
							relayMode = relayconstant.RelayModeImagesEdits
							r.Images = []byte(`["https://example/one.png","https://example/two.png"]`)
							r.N = common.GetPointer(uint(2))
						}
						if mode == "mask" {
							r.Mask = []byte(`"https://example/mask.png"`)
						}
						tier, refs, err := r.NormalizeTencentImage()
						require.NoError(t, err)
						p := &types.ImagePricing{Model: tc.public, Quality: q, Size: r.Size, Resolution: tier, ReferenceCount: refs, OutputCount: int(*r.N)}
						ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
						ctx.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
						info := vodTestInfo("https://vod.tencentcloudapi.com")
						info.RelayMode = relayMode
						info.OriginModelName = tc.public
						info.UpstreamModelName = "vod/OG/" + tc.family
						info.PriceData.ImagePricing = p
						a := &VODImageAdaptor{}
						a.Init(info)
						body, err := a.ConvertImageRequest(ctx, info, r)
						require.NoError(t, err)
						wire := body.(map[string]any)
						// Independent expectation table (never calls helper under test).
						wantModel, wantVersion := "OG", tc.family+"_"+q
						if tc.family != "image2" && mode != "mask" {
							variant := "fast"
							if strings.Contains(tc.family, "sunburst") {
								variant = "precise"
							}
							t2iCheaper := (q == "high" && resolution != "1K") || q == "xhigh" || q == "max"
							if mode == "reference" || t2iCheaper {
								wantModel, wantVersion = "wand-vega-image", "2.0-pro-"+variant+"-"+q
							}
						}
						require.Equal(t, wantModel, wire["ModelName"])
						require.Equal(t, wantVersion, wire["ModelVersion"])
						require.Equal(t, resolution, wire["OutputConfig"].(map[string]any)["Resolution"])
						require.Equal(t, r.N, wire["OutputConfig"].(map[string]any)["OutputImageCount"])
						if mode == "text" {
							require.NotContains(t, wire, "FileInfos")
						} else {
							files := wire["FileInfos"].([]map[string]any)
							require.Len(t, files, refs)
							require.Equal(t, "https://example/one.png", files[0]["Url"])
							require.Equal(t, "https://example/two.png", files[1]["Url"])
							if mode == "mask" {
								require.Equal(t, "mask", files[2]["ReferenceType"])
							}
						}
						var ext struct{ AdditionalParameters string }
						require.NoError(t, common.UnmarshalJsonStr(wire["ExtInfo"].(string), &ext))
						require.JSONEq(t, `{"size":"`+r.Size+`"}`, ext.AdditionalParameters)
						info = tokenHubImageTestInfo(tc.tokenhub)
						info.RelayMode = relayMode
						info.OriginModelName = tc.public
						info.PriceData = types.PriceData{UsePrice: true, ModelPrice: .1, ImagePricing: p}
						b := &TokenHubAdaptor{}
						b.Init(info)
						body, err = b.ConvertImageRequest(ctx, info, r)
						require.NoError(t, err)
						wire = body.(map[string]any)
						require.Equal(t, tc.tokenhub, wire["model"])
						require.Equal(t, q, wire["quality"])
						require.Equal(t, r.Size, wire["size"])
						requestURL, err := b.GetRequestURL(info)
						require.NoError(t, err)
						if mode == "text" {
							require.NotContains(t, wire, "images")
							require.True(t, strings.HasSuffix(requestURL, ogImageEndpointPrefix+"generation"))
						} else {
							require.Len(t, wire["images"], 2)
							require.True(t, strings.HasSuffix(requestURL, ogImageEndpointPrefix+"edits"))
						}
						if mode == "mask" {
							require.Equal(t, "https://example/mask.png", wire["mask"].(tokenHubOGImageRef).ImageURL)
						} else {
							require.NotContains(t, wire, "mask")
						}
					})
				}
			}
		}
	}
}

func TestTencentImageOverridesCannotChangePaidInputsOrTier(t *testing.T) {
	for _, vod := range []bool{true, false} {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
		r := dto.ImageRequest{Model: "tencent-og-image2.5-flare", Prompt: "test", Quality: "max", Size: "2K", Images: []byte(`["https://example/ref.png"]`)}
		tier, refs, err := r.NormalizeTencentImage()
		require.NoError(t, err)
		p := &types.ImagePricing{Model: r.Model, Quality: r.Quality, Size: r.Size, Resolution: tier, ReferenceCount: refs, OutputCount: 1}
		info := tokenHubImageTestInfo("custom-model-og-v2.5-f")
		info.OriginModelName = r.Model
		info.PriceData = types.PriceData{UsePrice: true, ModelPrice: 4.4, ImagePricing: p}
		a := &DispatchAdaptor{}
		if vod {
			info.ApiKey = "vod|123|test-id|test-secret"
			info.ChannelBaseUrl = "https://vod.tencentcloudapi.com"
			info.UpstreamModelName = "vod/OG/image2.5_flare"
		}
		a.Init(info)
		converted, err := a.ConvertImageRequest(ctx, info, r)
		require.NoError(t, err)
		original, err := common.Marshal(converted)
		require.NoError(t, err)
		for _, change := range []string{"quality", "size", "count", "reference"} {
			var body map[string]any
			require.NoError(t, common.Unmarshal(original, &body))
			if vod {
				switch change {
				case "quality":
					body["ModelVersion"] = "image2.5_flare_low"
				case "size":
					body["ExtInfo"] = `{"AdditionalParameters":"{\"size\":\"1024x1024\"}"}`
				case "count":
					body["OutputConfig"].(map[string]any)["OutputImageCount"] = 8
				case "reference":
					body["FileInfos"] = []any{}
				}
			} else {
				switch change {
				case "quality":
					body["quality"] = "low"
				case "size":
					body["size"] = "1024x1024"
				case "count":
					body["n"] = 8
				case "reference":
					body["images"] = []any{map[string]string{"image_url": "https://example/other.png"}}
				}
			}
			encoded, err := common.Marshal(body)
			require.NoError(t, err)
			_, err = a.DoRequest(ctx, info, strings.NewReader(string(encoded)))
			var safe *service.OnlineExperienceSafeChannelRetryError
			require.ErrorAs(t, err, &safe, change)
			require.Empty(t, service.GetSyncImageUpstreamIdentity(ctx).TaskID)
		}
		bad := r
		bad.Quality = "low"
		_, err = a.ConvertImageRequest(ctx, info, bad)
		require.Error(t, err, "a fallback channel cannot silently lower quality")
	}
}
