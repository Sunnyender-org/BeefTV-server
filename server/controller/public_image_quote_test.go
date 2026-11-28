package controller

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestPublicImageQuoteChargesOnlyDispatchedReferenceArtifacts(t *testing.T) {
	previous := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(previous)) })
	for _, name := range []string{"gpt-image-2", "gpt-image-2.5", "gpt-image-2.5-flare", "gpt-image-2.5-sunburst"} {
		t.Run(name, func(t *testing.T) {
			prices := map[string]any{name + "/low/1K": map[string]float64{"fixed_cny": .35}, name + "/reference": map[string]float64{"fixed_cny": .15}}
			configure := func() {
				data, err := common.Marshal(prices)
				require.NoError(t, err)
				require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(string(data)))
			}
			configure()
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest("POST", "http://localhost/api/online/image/quote", nil)
			request := dto.OnlineExperienceTaskSubmitRequest{Model: name, Operation: "edit", Prompt: "test", Quality: common.GetPointer("low"), SourceArtifactID: common.GetPointer("first"), SourceArtifactIDs: []string{"first", "second"}, N: common.GetPointer(uint(1))}
			price, err := quoteOnlineExperienceImageTask(ctx, &model.User{Id: 1, Group: "default"}, request, "workbuddy")
			require.NoError(t, err)
			require.Equal(t, 2, price.ImagePricing.ReferenceCount)
			require.Equal(t, common.QuotaFromFloat(.65*common.QuotaPerUnit), price.QuotaToPreConsume)
			delete(prices, name+"/reference")
			configure()
			_, err = quoteOnlineExperienceImageTask(ctx, &model.User{Id: 1, Group: "default"}, request, "workbuddy")
			require.Error(t, err, "missing reference price must fail during quote, before precharge or dispatch")
			request.Operation = "generate"
			price, err = quoteOnlineExperienceImageTask(ctx, &model.User{Id: 1, Group: "default"}, request, "workbuddy")
			require.NoError(t, err)
			require.Zero(t, price.ImagePricing.ReferenceCount, "lineage parents are not dispatched references")
			require.Equal(t, common.QuotaFromFloat(.35*common.QuotaPerUnit), price.QuotaToPreConsume)
		})
	}
}
