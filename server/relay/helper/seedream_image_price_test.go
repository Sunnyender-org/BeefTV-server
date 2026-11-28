package helper

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestSeedreamReservesGroupMaximumAndProReferencesFromExistingPricebook(t *testing.T) {
	old := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(old)) })
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(`{"seedream-4-5-251128/standard/2K":{"fixed_cny":0.0813768},"dola-seedream-5-0-pro-260628/standard/1K":{"fixed_cny":0.0915489},"dola-seedream-5-0-pro-260628/standard/2K":{"fixed_cny":0.1830978},"dola-seedream-5-0-pro-260628/reference":{"fixed_cny":0.00610326},"dola-seedream-5-5-261028/standard/1K":{"fixed_cny":0.0406884},"dola-seedream-5-5-261028/standard/2K":{"fixed_cny":0.0712047},"dola-seedream-5-5-261028/layers/1K":{"fixed_cny":0.0406884},"dola-seedream-5-5-261028/layers/2K":{"fixed_cny":0.0712047},"dola-seedream-5-5-261028/reference":{"fixed_cny":0.01627536}}`))
	for _, tc := range []struct {
		body          string
		amount        float64
		quota         int
		outputs, refs int
	}{
		{`{"model":"seedream-4-5-251128","prompt":"three views","size":"4K","sequential_image_generation":"auto","sequential_image_generation_options":{"max_images":3}}`, .2441304, 122065, 3, 0},
		{`{"model":"dola-seedream-5-0-pro-260628","prompt":"blend","size":"1.5K","image":["https://a","https://b","https://c"]}`, .10375542, 51878, 1, 2},
		{`{"model":"dola-seedream-5-5-261028","prompt":"edit one","size":"1.5K","image":"https://a"}`, .05696376, 28482, 1, 1},
		{`{"model":"dola-seedream-5-5-261028","image":"https://a","layer_decomposition":true,"layer_decomposition_options":{"max_images":10}}`, .72832236, 364161, 10, 1},
	} {
		var r dto.ImageRequest
		require.NoError(t, common.Unmarshal([]byte(tc.body), &r))
		ctx, _ := gin.CreateTestContext(nil)
		info := &relaycommon.RelayInfo{OriginModelName: r.Model, UsingGroup: "workbuddy", Request: &r}
		p, err := ModelPriceHelper(ctx, info, 0, r.GetTokenCountMeta())
		require.NoError(t, err)
		require.Equal(t, tc.quota, p.QuotaToPreConsume)
		require.Equal(t, tc.outputs, p.ImagePricing.OutputCount)
		require.Equal(t, tc.refs, p.ImagePricing.ReferenceCount)
		require.Equal(t, 1.0, p.GroupRatioInfo.GroupRatio)
	}

	// Online Experience passes validated reference counts before loading bytes.
	onlineRefs := 2
	onlineReq := dto.ImageRequest{Model: "dola-seedream-5-5-261028", Prompt: "edit two", Size: "2K", PriceReferenceCount: &onlineRefs}
	ctx, _ := gin.CreateTestContext(nil)
	onlineInfo := &relaycommon.RelayInfo{OriginModelName: onlineReq.Model, UsingGroup: "workbuddy", Request: &onlineReq}
	p, err := ModelPriceHelper(ctx, onlineInfo, 0, onlineReq.GetTokenCountMeta())
	require.NoError(t, err)
	require.Equal(t, 2, p.ImagePricing.ReferenceCount)
	require.Equal(t, 51878, p.QuotaToPreConsume)
}
