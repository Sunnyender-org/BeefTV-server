package helper

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestPublicImageTiersAreMarketOwnedAndFailClosedWhenIncomplete(t *testing.T) {
	previous := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(previous)) })
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{"gpt-image-2":{"fixed_cny":0.35},"gpt-image-2/low/1K":{"fixed_cny":0.35},"gpt-image-2/high/4K":{"fixed_cny":7.3},"gpt-image-2/reference":{"fixed_cny":0.15},"gpt-image-2.5-flare":{"fixed_cny":0.5},"gpt-image-2.5-flare/medium/1K":{"fixed_cny":0.5}}`))
	for _, tc := range []struct {
		model, quality, size string
		refs                 bool
		want                 float64
		fail                 bool
	}{
		{"gpt-image-2", "auto", "1K", false, .35, false},
		{"gpt-image-2", "high", "4K", true, 7.45, false},
		{"gpt-image-2", "medium", "2K", false, 0, true},
		{"gpt-image-2.5-flare", "auto", "1K", false, .5, false},
		{"gpt-image-2.5-flare", "auto", "auto", false, .5, false},
	} {
		r := &dto.ImageRequest{Model: tc.model, Quality: tc.quality, Size: tc.size}
		if tc.refs {
			r.Image = []byte(`"https://example/reference.png"`)
		}
		c, _ := gin.CreateTestContext(nil)
		p, err := ModelPriceHelper(c, &relaycommon.RelayInfo{OriginModelName: r.Model, Request: r, WalletMarket: model.WalletMarketEnterprise, UsingGroup: "member"}, 0, r.GetTokenCountMeta())
		if tc.fail {
			require.Error(t, err)
			continue
		}
		require.NoError(t, err)
		require.NotNil(t, p.ImagePricing)
		require.Equal(t, common.QuotaFromFloat(tc.want*common.QuotaPerUnit), p.QuotaToPreConsume)
		require.Equal(t, tc.model, p.ImagePricing.Model)
		if tc.model == "gpt-image-2.5-flare" {
			require.Equal(t, "auto", r.Quality)
			require.Equal(t, "medium", p.ImagePricing.Quality)
		}
		if tc.size == "auto" {
			require.Equal(t, "auto", r.Size)
			require.Equal(t, "auto", p.ImagePricing.Size)
			require.Equal(t, "1K", p.ImagePricing.Resolution)
		}
	}
}
