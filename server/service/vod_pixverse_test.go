package service

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupPixVerseGateDB(t *testing.T, ch model.Channel, ability model.Ability) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))
	oldDB := model.DB
	oldCache := common.MemoryCacheEnabled
	model.DB = db
	common.MemoryCacheEnabled = false
	t.Cleanup(func() {
		model.DB = oldDB
		common.MemoryCacheEnabled = oldCache
	})
	require.NoError(t, db.Create(&ch).Error)
	require.NoError(t, db.Create(&ability).Error)
	return db
}

func TestVODPixVerseChannelAllowsRequestGate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	vodMapping := `{"pixverse-v7":"vod/PixVerse/v7"}`
	wrongMapping := `{"pixverse-v7":"vod/Kling/4.5-preview"}`
	vodCh := model.Channel{
		Id:           552,
		Type:         constant.ChannelTypeTencent,
		Status:       common.ChannelStatusEnabled,
		Key:          "vod|1500044236|id|secret",
		Group:        "企业",
		Models:       "pixverse-v7",
		ModelMapping: &vodMapping,
	}
	c := &gin.Context{}
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"pixverse-v7","prompt":"海浪","duration":5,"resolution":"1080p"}`))
	c.Request.Header.Set("Content-Type", "application/json")

	prev := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(prev)) })
	spec := ratio_setting.PixVerseV7Template()
	spec.Pricing = ratio_setting.VideoPricing{
		Mode: "seconds",
		Rates: map[string]ratio_setting.VideoRate{
			"480p":  {Output: 0.188, Input: 0.188},
			"720p":  {Output: 0.3752, Input: 0.3752},
			"1080p": {Output: 0.7512, Input: 0.7512},
			"2k":    {Output: 1.408, Input: 1.408},
		},
	}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))

	require.True(t, isVODPixVerseChannelForModel(&vodCh, "pixverse-v7"))
	require.True(t, ratio_setting.IsVODPixVerseRoute(vodCh.Type, vodCh.Key, "企业", "pixverse-v7"))
	require.False(t, ratio_setting.IsVODPixVerseRoute(vodCh.Type, "sk-tokenhub", "企业", "pixverse-v7"))

	unmapped := vodCh
	unmapped.ModelMapping = nil
	require.False(t, isVODPixVerseChannelForModel(&unmapped, "pixverse-v7"))

	tokenHub := vodCh
	tokenHub.Key = "sk-tokenhub-not-vod"
	require.False(t, isVODPixVerseChannelForModel(&tokenHub, "pixverse-v7"))

	wrong := vodCh
	wrong.ModelMapping = &wrongMapping
	require.False(t, isVODPixVerseChannelForModel(&wrong, "pixverse-v7"))

	other := vodCh
	other.Type = constant.ChannelTypeAli
	require.False(t, isVODPixVerseChannelForModel(&other, "pixverse-v7"))

	// Real channel gate through VideoChannelAllowsRequest.
	ability := model.Ability{Group: "企业", Model: "pixverse-v7", ChannelId: 552, Enabled: true}
	setupPixVerseGateDB(t, vodCh, ability)
	require.True(t, VideoChannelAllowsRequest(c, "企业", "pixverse-v7", &vodCh))
	require.False(t, VideoChannelAllowsRequest(c, "企业", "pixverse-v7", &unmapped))
	require.False(t, VideoChannelAllowsRequest(c, "企业", "pixverse-v7", &tokenHub))
	require.False(t, VideoChannelAllowsRequest(c, "企业", "pixverse-v7", &wrong))
}

func TestPixVerseV7FinalQuotaUsesFrozenRatesAndActualSplit(t *testing.T) {
	prevQPU := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = prevQPU })

	makeTask := func(frozenOut, frozenIn float64) *model.Task {
		return &model.Task{
			TaskID: "task_pix_test",
			Properties: model.Properties{
				OriginModelName:   "pixverse-v7",
				UpstreamModelName: "vod/PixVerse/v7",
			},
			PrivateData: model.TaskPrivateData{
				BillingContext: &model.TaskBillingContext{
					OriginModelName: "pixverse-v7",
					PreConsumed:     true,
					GroupRatio:      1,
					VideoSecondBilling: map[string]any{
						"billing_mode":          "video_seconds",
						"resolution":            "1080p",
						"output_seconds":        frozenOut,
						"input_video_seconds":   frozenIn,
						"output_price_cny":      0.7512,
						"video_input_price_cny": 0.7512,
						"currency":              "CNY",
					},
				},
			},
		}
	}

	t.Run("T2V 60s settles exact output cost", func(t *testing.T) {
		task := makeTask(60, 0)
		out := 60.0
		result := &rc.TaskInfo{Status: model.TaskStatusSuccess, BillingResolution: "1080p", BillableSeconds: out, BillableOutputSeconds: &out}
		quota, receipt, err := pixverseV7FinalQuota(task, result)
		require.NoError(t, err)
		require.InDelta(t, float64(common.QuotaFromFloat(60*0.7512*common.QuotaPerUnit)), float64(quota), 1)
		require.Equal(t, "video_seconds", receipt["billing_mode"])
		require.Equal(t, "1080p", receipt["resolution"])
		require.Equal(t, 60.0, receipt["output_seconds"])
		require.Equal(t, 0.0, receipt["input_video_seconds"])
		require.Equal(t, 60.0, receipt["total_seconds"])
	})

	t.Run("reference video uses actual input seconds instead of 30s reserve", func(t *testing.T) {
		task := makeTask(10, 30)
		out, in := 10.0, 7.0
		result := &rc.TaskInfo{Status: model.TaskStatusSuccess, BillingResolution: "1080p", BillableSeconds: 17, BillableOutputSeconds: &out, BillableInputSeconds: &in}
		quota, receipt, err := pixverseV7FinalQuota(task, result)
		require.NoError(t, err)
		require.InDelta(t, float64(common.QuotaFromFloat(17*0.7512*common.QuotaPerUnit)), float64(quota), 1)
		require.Equal(t, 7.0, receipt["input_video_seconds"])
		require.Equal(t, 17.0, receipt["total_seconds"])
	})

	t.Run("reference video fractional input seconds round up consistently", func(t *testing.T) {
		task := makeTask(10, 30)
		out, in := 10.0, 7.3
		result := &rc.TaskInfo{Status: model.TaskStatusSuccess, BillingResolution: "1080p", BillableSeconds: 17.3, BillableOutputSeconds: &out, BillableInputSeconds: &in}
		quota, receipt, err := pixverseV7FinalQuota(task, result)
		require.NoError(t, err)
		require.InDelta(t, float64(common.QuotaFromFloat(18*0.7512*common.QuotaPerUnit)), float64(quota), 1)
		require.Equal(t, 8.0, receipt["input_video_seconds"])
		require.Equal(t, 18.0, receipt["total_seconds"])
	})

	t.Run("mismatched resolution or output over frozen cap fails closed", func(t *testing.T) {
		task := makeTask(5, 0)
		out := 5.0
		_, _, err := pixverseV7FinalQuota(task, &rc.TaskInfo{Status: model.TaskStatusSuccess, BillingResolution: "2k", BillableOutputSeconds: &out})
		require.Error(t, err)
		over := 6.0
		_, _, err = pixverseV7FinalQuota(task, &rc.TaskInfo{Status: model.TaskStatusSuccess, BillingResolution: "1080p", BillableOutputSeconds: &over})
		require.Error(t, err)
	})
}
