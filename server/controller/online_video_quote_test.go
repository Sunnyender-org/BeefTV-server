package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"testing"
)

func TestOnlineMiniQuotePreservesLegacyDiscountAndPricebooks(t *testing.T) {
	db := setupOnlineTaskControllerTestDB(t)
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 1).Update("group", "default").Error)
	cat := ratio_setting.VideoCatalogJSON()
	rat := ratio_setting.ModelRatio2JSONString()
	groups := ratio_setting.GroupRatio2JSONString()
	special := ratio_setting.GroupGroupRatio2JSONString()
	book := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	prices := ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() {
		ratio_setting.UpdateVideoCatalog(cat)
		ratio_setting.UpdateModelRatioByJSONString(rat)
		ratio_setting.UpdateGroupRatioByJSONString(groups)
		ratio_setting.UpdateGroupGroupRatioByJSONString(special)
		ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(book)
		ratio_setting.UpdateModelPriceByJSONString(prices)
	})
	require.NoError(t, ratio_setting.UpdateVideoCatalog("{}"))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString("{}"))
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"seedance-2.0-mini":11.86745}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"seedance":0.8,"workbuddy":9}`))
	require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString("{}"))
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(`{"seedance-2.0-mini":{"input_cny":23.7349,"output_cny":23.7349,"cache_read_cny":0,"cache_write_cny":0}}`))
	for _, tc := range []struct {
		name, group, special string
		rate                 float64
	}{{"domestic", "seedance", "{}", 18.98792}, {"member discount", "seedance", `{"default":{"seedance":0.6}}`, 14.24094}, {"workbuddy", "workbuddy", "{}", 23.7349}} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(tc.special))
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "https://beefapi.com/api/online-experience/video/quote", nil)
			spec, err := service.ResolveOnlineExperienceVideoSpec(ratio_setting.WhatsTokenSeedanceMiniModel, tc.group)
			require.NoError(t, err)
			req := dto.OnlineExperienceTaskSubmitRequest{Model: spec.ID, Group: &tc.group, Operation: constant.TaskActionText2Video, Seconds: common.GetPointer(4), Resolution: common.GetPointer("480p")}
			result, err := prepareOnlineVideoQuote(c, 1, req, spec)
			require.NoError(t, err)
			require.True(t, result.Approximate)
			expected := *model.OfficialVideoSecondCNY(tc.rate, "480p") * 4 * common.QuotaPerUnit
			require.InDelta(t, common.QuotaFromFloat(expected), result.EstimatedQuota, 1)
			_, stored := ratio_setting.ConfiguredVideoModel(spec.ID)
			require.False(t, stored)
			req.Resolution = common.GetPointer("1080p")
			_, err = prepareOnlineVideoQuote(c, 1, req, spec)
			require.ErrorIs(t, err, service.ErrOnlineExperienceVideoParamsUnsupported)
		})
	}
}
