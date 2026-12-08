package service

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupTokenHubMagiRoutingDB(t *testing.T, channels ...model.Channel) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))

	prevDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = prevDB })

	for i := range channels {
		ch := channels[i]
		require.NoError(t, db.Create(&ch).Error)
		prio := int64(0)
		if ch.Priority != nil {
			prio = *ch.Priority
		}
		ab := model.Ability{
			Group:     "企业",
			Model:     ratio_setting.SandAIMagi2Model,
			ChannelId: ch.Id,
			Enabled:   ch.Status == common.ChannelStatusEnabled,
			Priority:  &prio,
			Weight:    10,
		}
		require.NoError(t, db.Create(&ab).Error)
	}
}

func tokenHubMagiTestGinCtx(body string) *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	return c
}

func TestTokenHubMagi2RoutingCapabilityGate(t *testing.T) {
	prevCatalog := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(prevCatalog)) })
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadSandAIMagi2)
	spec.Pricing.Rates = map[string]ratio_setting.VideoRate{"1080p": {Output: 0.5}}
	rawCat, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(rawCat)))

	mapping := `{"magi-2":"custom-model-magi-v2"}`
	prio90 := int64(90)
	prio10 := int64(10)
	tokenHubCh := &model.Channel{
		Id:           405,
		Type:         constant.ChannelTypeTencent,
		Status:       common.ChannelStatusEnabled,
		Key:          "sk-tokenhub-test",
		Group:        "企业",
		Models:       "magi-2",
		ModelMapping: &mapping,
		Priority:     &prio90,
	}
	vodCh := &model.Channel{
		Id:           406,
		Type:         constant.ChannelTypeTencent,
		Status:       common.ChannelStatusEnabled,
		Key:          "vod|123|id|secret",
		Group:        "企业",
		Models:       "magi-2",
		ModelMapping: &mapping,
	}
	sandBase := "https://api.sandai.cn"
	sandCh := &model.Channel{
		Id:       540,
		Type:     constant.ChannelTypeSandAI,
		Status:   common.ChannelStatusEnabled,
		Key:      "sk-sandai-test",
		Group:    "企业",
		BaseURL:  &sandBase,
		Models:   "magi-2",
		Priority: &prio10,
	}

	t.Run("VOD channel is always rejected for MAGI-2", func(t *testing.T) {
		setupTokenHubMagiRoutingDB(t, *tokenHubCh, *sandCh)
		c := tokenHubMagiTestGinCtx(`{"model":"magi-2","prompt":"海风轻拂"}`)
		require.False(t, VideoChannelAllowsRequest(c, "企业", "magi-2", vodCh))
	})

	t.Run("mixed TokenHub + Sand AI routes Sand AI-only requests off TokenHub", func(t *testing.T) {
		setupTokenHubMagiRoutingDB(t, *tokenHubCh, *sandCh)
		for _, tc := range []struct {
			name    string
			body    string
			allowed bool
		}{
			{
				name:    "text to video allowed on TokenHub",
				body:    `{"model":"magi-2","prompt":"海风轻拂"}`,
				allowed: true,
			},
			{
				name:    "reference image HTTPS with prompt allowed on TokenHub",
				body:    `{"model":"magi-2","prompt":"海风轻拂","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://93.184.216.34/a.png"}}]}`,
				allowed: true,
			},
			{
				name:    "watermark false allowed on TokenHub",
				body:    `{"model":"magi-2","prompt":"海风轻拂","watermark":false}`,
				allowed: true,
			},
			{
				name:    "watermark true routes to Sand AI",
				body:    `{"model":"magi-2","prompt":"海风轻拂","watermark":true}`,
				allowed: false,
			},
			{
				name:    "first_frame routes to Sand AI",
				body:    `{"model":"magi-2","prompt":"海风轻拂","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://93.184.216.34/a.png"}}]}`,
				allowed: false,
			},
			{
				name:    "unroled single image defaults to keyframe and routes to Sand AI",
				body:    `{"model":"magi-2","prompt":"海风轻拂","content":[{"type":"image_url","image_url":{"url":"https://93.184.216.34/a.png"}}]}`,
				allowed: false,
			},
			{
				name:    "direct image_url routes to Sand AI",
				body:    `{"model":"magi-2","prompt":"海风轻拂","image_url":"https://93.184.216.34/a.png"}`,
				allowed: false,
			},
			{
				name:    "empty prompt routes to Sand AI",
				body:    `{"model":"magi-2","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://93.184.216.34/a.png"}}]}`,
				allowed: false,
			},
			{
				name:    "inline base64 data URI routes to Sand AI",
				body:    `{"model":"magi-2","prompt":"海风轻拂","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"data:image/png;base64,iVBORw0KGgo="}}]}`,
				allowed: false,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c := tokenHubMagiTestGinCtx(tc.body)
				require.Equal(t, tc.allowed, VideoChannelAllowsRequest(c, "企业", "magi-2", tokenHubCh))
				require.True(t, VideoChannelAllowsRequest(c, "企业", "magi-2", sandCh))
			})
		}
	})

	t.Run("TokenHub-only group allows entry so adaptor returns actionable 400", func(t *testing.T) {
		setupTokenHubMagiRoutingDB(t, *tokenHubCh)
		for _, body := range []string{
			`{"model":"magi-2","prompt":"海风","watermark":true}`,
			`{"model":"magi-2","prompt":"海风","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://93.184.216.34/a.png"}}]}`,
			`{"model":"magi-2","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://93.184.216.34/a.png"}}]}`,
		} {
			c := tokenHubMagiTestGinCtx(body)
			require.True(t, VideoChannelAllowsRequest(c, "企业", "magi-2", tokenHubCh))
		}
	})

	t.Run("disabled or cooling Sand AI channel does not trigger fallback skip", func(t *testing.T) {
		disabledSand := *sandCh
		disabledSand.Status = common.ChannelStatusManuallyDisabled
		setupTokenHubMagiRoutingDB(t, *tokenHubCh, disabledSand)
		c := tokenHubMagiTestGinCtx(`{"model":"magi-2","prompt":"海风","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://93.184.216.34/a.png"}}]}`)
		require.True(t, VideoChannelAllowsRequest(c, "企业", "magi-2", tokenHubCh))

		coolingSand := *sandCh
		coolingSand.CooldownUntil = common.GetTimestamp() + 300
		setupTokenHubMagiRoutingDB(t, *tokenHubCh, coolingSand)
		cCool := tokenHubMagiTestGinCtx(`{"model":"magi-2","prompt":"海风","watermark":true}`)
		require.True(t, VideoChannelAllowsRequest(cCool, "企业", "magi-2", tokenHubCh))
	})

	t.Run("overseas Sand AI accepts first_frame fallback but not watermark fallback", func(t *testing.T) {
		overseasBase := "https://api.sand.ai"
		overseasSand := *sandCh
		overseasSand.BaseURL = &overseasBase
		setupTokenHubMagiRoutingDB(t, *tokenHubCh, overseasSand)

		cFrame := tokenHubMagiTestGinCtx(`{"model":"magi-2","prompt":"海风","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://93.184.216.34/a.png"}}]}`)
		require.False(t, VideoChannelAllowsRequest(cFrame, "企业", "magi-2", tokenHubCh))

		cWM := tokenHubMagiTestGinCtx(`{"model":"magi-2","prompt":"海风","watermark":true}`)
		require.True(t, VideoChannelAllowsRequest(cWM, "企业", "magi-2", tokenHubCh))
	})
}

func TestTokenHubTencentMaasDomesticSourceAndNumericProviderError(t *testing.T) {
	require.True(t, isDomesticMediaSourceURL("https://files.tokenhub.tencentmaas.com/magi/out.mp4?sig=1"))

	code, msg := videoProviderErrorFields(`{"code":1300,"message":"Trigger the platform strategy","request_id":"req_1"}`)
	require.Equal(t, "1300", code)
	require.Equal(t, "Trigger the platform strategy", msg)

	code, msg = videoProviderErrorFields(`{"error":{"code":1201,"message":"Invalid parameters"}}`)
	require.Equal(t, "1201", code)
	require.Equal(t, "Invalid parameters", msg)
}
