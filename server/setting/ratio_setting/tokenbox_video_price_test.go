package ratio_setting

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestTokenBoxPricingDoesNotChangeTokenSpace(t *testing.T) {
	_, ok := ResolveTokenBoxVideoPrice(TokenBoxVideoModel, "seedance-tokenspace")
	require.False(t, ok)
	_, ok = ResolveTokenBoxVideoPrice("unknown", TokenBoxVideoGroup)
	require.False(t, ok)
	r, err := SeedanceTokenPriceRatio(TokenBoxVideoModel, "1080p", true)
	require.NoError(t, err)
	require.Equal(t, 31.0/46, r)
}

func TestWorkBuddySeedanceUsesTokenBoxPerSecondPricing(t *testing.T) {
	require.True(t, IsTokenBoxVideoRoute(TokenBoxVideoGroup, TokenBoxVideoModel))
	require.True(t, IsTokenBoxVideoRoute(WorkBuddyCNYPricebookGroup, TokenBoxVideoModel))
	require.False(t, IsTokenBoxVideoRoute(WorkBuddyCNYPricebookGroup, GrokVideo15Model), "other WorkBuddy video models keep their ladder pricing")
	require.False(t, IsTokenBoxVideoRoute("seedance-tokenspace", TokenBoxVideoModel))
	require.False(t, IsTokenBoxVideoRoute("default", TokenBoxVideoModel))

	wb, ok := ResolveTokenBoxVideoPrice(TokenBoxVideoModel, WorkBuddyCNYPricebookGroup)
	require.True(t, ok)
	direct, ok := ResolveTokenBoxVideoPrice(TokenBoxVideoModel, TokenBoxVideoGroup)
	require.True(t, ok)
	require.Equal(t, direct, wb, "WorkBuddy sells Seedance at the same CNY/second as the TokenBox group")
}

func TestTokenBoxPriceUpdateIsValidatedBeforePublication(t *testing.T) {
	original := TokenBoxVideoPriceJSON()
	t.Cleanup(func() { require.NoError(t, UpdateTokenBoxVideoPrice(original)) })
	for _, s := range []string{`null`, `{}`, `{"unknown":{}}`, `{"":{"output_720p_cny":1,"output_1080p_cny":1,"input_720p_cny":1,"input_1080p_cny":1}}`, `{" ":{"output_720p_cny":1,"output_1080p_cny":1,"input_720p_cny":1,"input_1080p_cny":1}}`, `{" doubao-seedance-2-0-260128":{"output_720p_cny":1,"output_1080p_cny":1,"input_720p_cny":1,"input_1080p_cny":1}}`, `{"doubao-seedance-2-0-260128":{"output_720p_cny":0}}`} {
		require.Error(t, UpdateTokenBoxVideoPrice(s))
		require.JSONEq(t, original, TokenBoxVideoPriceJSON())
	}
	// The table may list more than one per-second model; each entry is validated on its own.
	require.NoError(t, UpdateTokenBoxVideoPrice(`{"doubao-seedance-2-0-260128":{"output_720p_cny":2,"output_1080p_cny":3,"input_720p_cny":0.4,"input_1080p_cny":0.7},"doubao-seedance-2-5-260628":{"output_720p_cny":3,"output_1080p_cny":4,"input_720p_cny":0.5,"input_1080p_cny":0.8}}`))
	p, ok := ResolveTokenBoxVideoPrice(TokenBoxVideoModel, TokenBoxVideoGroup)
	require.True(t, ok)
	cost, err := p.Cost("720p", 4, 5)
	require.NoError(t, err)
	require.InDelta(t, 3.6, cost, 1e-9, "(4 output + 5 input) seconds at the with-video rate 0.4")
	second, ok := ResolveTokenBoxVideoPrice("doubao-seedance-2-5-260628", TokenBoxVideoGroup)
	require.True(t, ok)
	require.Equal(t, 3.0, second.Output720p)
}

func TestTokenBoxCostFollowsUpstreamWithVideoInputRule(t *testing.T) {
	// Production table: upstream per-second token price × 0.8 (16:9, 24fps).
	p := TokenBoxVideoPrice{Output720p: 0.79488, Output1080p: 1.98288, Input720p: 0.48384, Input1080p: 1.20528}

	cost, err := p.Cost("720p", 5, 0)
	require.NoError(t, err)
	require.InDelta(t, 5*0.79488, cost, 1e-9, "no reference video: output seconds at the output rate")

	// Upstream lists 720p, 5s output with a 2–4s input at ¥5.44 = 9s × ¥0.6048.
	// Ours is exactly 80% of that, and a 1s input still bills the 4s floor.
	for _, input := range []int{1, 4} {
		cost, err = p.Cost("720p", 5, input)
		require.NoError(t, err)
		require.InDelta(t, 0.8*5.4432, cost, 1e-6)
	}

	cost, err = p.Cost("720p", 4, 5)
	require.NoError(t, err)
	require.InDelta(t, 9*0.48384, cost, 1e-9, "inputs above the floor bill their measured seconds")

	cost, err = p.Cost("1080p", 5, 15)
	require.NoError(t, err)
	require.InDelta(t, 0.8*30.1320, cost, 1e-6, "upstream 1080p 5s output + 15s input lists ¥30.13")

	_, err = p.Cost("720p", 4, 16)
	require.Error(t, err)
	_, err = p.Cost("480p", 4, 0)
	require.Error(t, err)
}

func TestWhatsTokenMiniNeverUsesTokenBoxSeconds(t *testing.T) {
	for _, group := range []string{TokenBoxVideoGroup, WorkBuddyCNYPricebookGroup, "bflabs"} {
		require.False(t, IsTokenBoxVideoRoute(group, WhatsTokenSeedanceMiniModel))
		_, ok := ResolveTokenBoxVideoPrice(WhatsTokenSeedanceMiniModel, group)
		require.False(t, ok)
	}
}
