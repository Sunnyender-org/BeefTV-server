package helper

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestKlingImage40PricingTiersReferencesAndSeries(t *testing.T) {
	oldBook := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook)) })

	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"kling-image-4.0/standard/2K": {"fixed_cny": 0.40},
		"kling-image-4.0/standard/4K": {"fixed_cny": 0.60},
		"kling-image-4.0/standard/8K": {"fixed_cny": 1.00},
		"kling-image-4.0/reference": {"fixed_cny": 0.02}
	}`))

	gin.SetMode(gin.TestMode)
	quote := func(req *dto.ImageRequest) (int, *dto.ImageRequest, error) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
		common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeKlingV4)
		info := &relaycommon.RelayInfo{
			OriginModelName: constant.KlingImage40Model,
			WalletMarket:    model.WalletMarketEnterprise,
			UsingGroup:      ratio_setting.EnterpriseBillingGroup,
			Request:         req,
		}
		price, err := ModelPriceHelper(c, info, 0, nil)
		return price.QuotaToPreConsume, req, err
	}

	// 1. Default 2K, n=1, 0 refs -> ¥0.40
	q, _, err := quote(&dto.ImageRequest{Model: constant.KlingImage40Model, Prompt: "poster"})
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(0.40*common.QuotaPerUnit), q)

	// 2. 8K, n=2, 3 refs -> 2*1.00 + 3*0.02 = ¥2.06 (0 free refs!)
	n2 := uint(2)
	q, _, err = quote(&dto.ImageRequest{
		Model:  constant.KlingImage40Model,
		Prompt: "8k poster",
		Size:   "8K",
		N:      &n2,
		Image:  json.RawMessage(`["https://a.example/1.png","https://a.example/2.png","https://a.example/3.png"]`),
	})
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(2.06*common.QuotaPerUnit), q)

	// 3. Series mode 4K, series_amount=4, 1 ref -> 4*0.60 + 1*0.02 = ¥2.42
	q, _, err = quote(&dto.ImageRequest{
		Model:  constant.KlingImage40Model,
		Prompt: "four storyboard panels",
		Size:   "4K",
		Image:  json.RawMessage(`["https://a.example/char.png"]`),
		Extra: map[string]json.RawMessage{
			"result_type":   json.RawMessage(`"series"`),
			"series_amount": json.RawMessage(`4`),
		},
	})
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(2.42*common.QuotaPerUnit), q)

	// 4. Rejects unsupported 1K tier
	_, _, err = quote(&dto.ImageRequest{Model: constant.KlingImage40Model, Prompt: "bad tier", Size: "1K"})
	require.Error(t, err)

	// 5. Rejects >10 reference images
	_, _, err = quote(&dto.ImageRequest{
		Model:  constant.KlingImage40Model,
		Prompt: "too many refs",
		Image:  json.RawMessage(`["https://a/1","https://a/2","https://a/3","https://a/4","https://a/5","https://a/6","https://a/7","https://a/8","https://a/9","https://a/10","https://a/11"]`),
	})
	require.Error(t, err)

	// 6. Series mode with omitted series_amount defaults to 4 (matching capability default)
	q, _, err = quote(&dto.ImageRequest{
		Model:  constant.KlingImage40Model,
		Prompt: "default series",
		Size:   "2K",
		Extra:  map[string]json.RawMessage{"result_type": json.RawMessage(`"series"`)},
	})
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(1.60*common.QuotaPerUnit), q)

	// 7. Series mode with series_amount="auto" and sequential_image_generation="auto" + n=1 both default to 4
	n1 := uint(1)
	q, _, err = quote(&dto.ImageRequest{
		Model:                     constant.KlingImage40Model,
		Prompt:                    "auto sequential with SDK default n=1",
		Size:                      "2K",
		N:                         &n1,
		SequentialImageGeneration: "auto",
	})
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(1.60*common.QuotaPerUnit), q)

	// 8. HTTP JSON GetAndValidOpenAIImageRequest leaves N unset for Kling series mode
	cJSON, _ := gin.CreateTestContext(httptest.NewRecorder())
	cJSON.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewBufferString(`{"model":"kling-image-4.0","prompt":"series","result_type":"series"}`))
	cJSON.Request.Header.Set("Content-Type", "application/json")
	parsedJSON, err := GetAndValidOpenAIImageRequest(cJSON, relayconstant.RelayModeImagesGenerations)
	require.NoError(t, err)
	selJSON, err := parsedJSON.NormalizeKlingImage()
	require.NoError(t, err)
	require.Equal(t, "series", selJSON.ResultType)
	require.Equal(t, 4, selJSON.MaxOutputs)

	// 9. Multipart /v1/images/edits preserves aspect_ratio, resolution, result_type, series_amount
	var mpBuf bytes.Buffer
	mpWriter := multipart.NewWriter(&mpBuf)
	require.NoError(t, mpWriter.WriteField("model", constant.KlingImage40Model))
	require.NoError(t, mpWriter.WriteField("prompt", "edit series"))
	require.NoError(t, mpWriter.WriteField("resolution", "4K"))
	require.NoError(t, mpWriter.WriteField("aspect_ratio", "16:9"))
	require.NoError(t, mpWriter.WriteField("result_type", "series"))
	require.NoError(t, mpWriter.WriteField("series_amount", "5"))
	require.NoError(t, mpWriter.Close())
	cMP, _ := gin.CreateTestContext(httptest.NewRecorder())
	cMP.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", &mpBuf)
	cMP.Request.Header.Set("Content-Type", mpWriter.FormDataContentType())
	parsedMP, err := GetAndValidOpenAIImageRequest(cMP, relayconstant.RelayModeImagesEdits)
	require.NoError(t, err)
	selMP, err := parsedMP.NormalizeKlingImage()
	require.NoError(t, err)
	require.Equal(t, "4K", selMP.Tier)
	require.Equal(t, "16:9", selMP.AspectRatio)
	require.Equal(t, "series", selMP.ResultType)
	require.Equal(t, 5, selMP.MaxOutputs)

	// 10. Dynamic weighted prompt limit: 0-7 refs allows 21,000 Chinese chars, 8-10 refs caps at 4,200 Chinese chars
	_, _, err = quote(&dto.ImageRequest{Model: constant.KlingImage40Model, Prompt: strings.Repeat("中", 5000)})
	require.NoError(t, err)
	_, _, err = quote(&dto.ImageRequest{Model: constant.KlingImage40Model, Prompt: strings.Repeat("中", 21001)})
	require.Error(t, err)
	eightRefs := json.RawMessage(`["https://a/1","https://a/2","https://a/3","https://a/4","https://a/5","https://a/6","https://a/7","https://a/8"]`)
	_, _, err = quote(&dto.ImageRequest{Model: constant.KlingImage40Model, Prompt: strings.Repeat("中", 4200), Image: eightRefs})
	require.NoError(t, err)
	_, _, err = quote(&dto.ImageRequest{Model: constant.KlingImage40Model, Prompt: strings.Repeat("中", 4201), Image: eightRefs})
	require.Error(t, err)

	// 11. Element references billed at ¥0.02 each and counted toward 10-ref cap
	q, _, err = quote(&dto.ImageRequest{
		Model:  constant.KlingImage40Model,
		Prompt: "combine @image_1 and @hero",
		Size:   "2K",
		Image:  json.RawMessage(`["https://a.example/1.png"]`),
		Extra:  map[string]json.RawMessage{"elements": json.RawMessage(`[{"element_id":"1001","id":"hero"},{"element_id":"1002"}]`)},
	})
	require.NoError(t, err)
	// 0.40 + 3 * 0.02 = 0.46
	require.Equal(t, common.QuotaFromFloat(0.46*common.QuotaPerUnit), q)
}

func TestKlingLongImage40PricingAndValidation(t *testing.T) {
	oldBook := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook)) })

	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"kling-long-image-4.0/webpage/1K": {"fixed_cny": 3.50},
		"kling-long-image-4.0/webpage/2K": {"fixed_cny": 3.80},
		"kling-long-image-4.0/ecommerce_short/1K": {"fixed_cny": 1.50},
		"kling-long-image-4.0/ecommerce_short/2K": {"fixed_cny": 1.80},
		"kling-long-image-4.0/ecommerce_medium/1K": {"fixed_cny": 3.00},
		"kling-long-image-4.0/ecommerce_medium/2K": {"fixed_cny": 3.50},
		"kling-long-image-4.0/ecommerce_long/1K": {"fixed_cny": 5.00},
		"kling-long-image-4.0/ecommerce_long/2K": {"fixed_cny": 5.50},
		"kling-long-image-4.0/reference": {"fixed_cny": 0.02}
	}`))

	gin.SetMode(gin.TestMode)
	quoteLong := func(req *dto.ImageRequest) (int, error) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
		common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeKlingV4)
		info := &relaycommon.RelayInfo{
			OriginModelName: constant.KlingLongImage40Model,
			WalletMarket:    model.WalletMarketEnterprise,
			UsingGroup:      ratio_setting.EnterpriseBillingGroup,
			Request:         req,
		}
		price, err := ModelPriceHelper(c, info, 0, nil)
		return price.QuotaToPreConsume, err
	}

	// Ecommerce short 1K + 2 refs = 1.50 + 0.04 = 1.54
	q, err := quoteLong(&dto.ImageRequest{
		Model:  constant.KlingLongImage40Model,
		Prompt: "coffee machine ecommerce detail",
		Size:   "1K",
		Image:  json.RawMessage(`["https://a.example/1.png","https://a.example/2.png"]`),
		Extra:  map[string]json.RawMessage{"skill": json.RawMessage(`"ecommerce"`), "length": json.RawMessage(`"short"`)},
	})
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(1.54*common.QuotaPerUnit), q)

	// Ecommerce long 2K + 3 refs = 5.50 + 0.06 = 5.56
	q, err = quoteLong(&dto.ImageRequest{
		Model:  constant.KlingLongImage40Model,
		Prompt: "coffee machine long detail",
		Size:   "2K",
		Image:  json.RawMessage(`["https://a.example/1.png","https://a.example/2.png","https://a.example/3.png"]`),
		Extra:  map[string]json.RawMessage{"skill": json.RawMessage(`"ecommerce"`), "length": json.RawMessage(`"long"`)},
	})
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(5.56*common.QuotaPerUnit), q)

	// Webpage 2K + 1 style + 1 subject = 3.80 + 0.04 = 3.84
	q, err = quoteLong(&dto.ImageRequest{
		Model:  constant.KlingLongImage40Model,
		Prompt: "coffee brand website",
		Size:   "2K",
		Extra: map[string]json.RawMessage{
			"skill":               json.RawMessage(`"webpage"`),
			"style_refer_image":   json.RawMessage(`"https://a.example/s.png"`),
			"subject_refer_image": json.RawMessage(`"https://a.example/u.png"`),
		},
	})
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(3.84*common.QuotaPerUnit), q)

	// Rejects ecommerce with 0 refs or 4 refs
	_, err = quoteLong(&dto.ImageRequest{
		Model: constant.KlingLongImage40Model, Prompt: "missing ref",
		Extra: map[string]json.RawMessage{"skill": json.RawMessage(`"ecommerce"`)},
	})
	require.Error(t, err)
	_, err = quoteLong(&dto.ImageRequest{
		Model: constant.KlingLongImage40Model, Prompt: "too many refs",
		Image: json.RawMessage(`["https://a/1","https://a/2","https://a/3","https://a/4"]`),
		Extra: map[string]json.RawMessage{"skill": json.RawMessage(`"ecommerce"`)},
	})
	require.Error(t, err)

	// Rejects webpage with length or refer_image
	_, err = quoteLong(&dto.ImageRequest{
		Model: constant.KlingLongImage40Model, Prompt: "bad webpage",
		Extra: map[string]json.RawMessage{"skill": json.RawMessage(`"webpage"`), "length": json.RawMessage(`"short"`)},
	})
	require.Error(t, err)
	_, err = quoteLong(&dto.ImageRequest{
		Model: constant.KlingLongImage40Model, Prompt: "bad webpage ref",
		Image: json.RawMessage(`["https://a/1"]`),
		Extra: map[string]json.RawMessage{"skill": json.RawMessage(`"webpage"`)},
	})
	require.Error(t, err)

	// Rejects n > 1 and elements
	n2 := uint(2)
	_, err = quoteLong(&dto.ImageRequest{
		Model: constant.KlingLongImage40Model, Prompt: "bad n", N: &n2,
		Extra: map[string]json.RawMessage{"skill": json.RawMessage(`"webpage"`)},
	})
	require.Error(t, err)
	_, err = quoteLong(&dto.ImageRequest{
		Model: constant.KlingLongImage40Model, Prompt: "bad elem",
		Extra: map[string]json.RawMessage{"skill": json.RawMessage(`"webpage"`), "elements": json.RawMessage(`[{"element_id":"123"}]`)},
	})
	require.Error(t, err)
}
