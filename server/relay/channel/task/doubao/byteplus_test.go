package doubao

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestBytePlusMappedRequestKeepsPublicPrice(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	spec := seedanceTokenSpec("seedance-2.5", []string{"480p", "720p", "1080p"}, map[string]ratio_setting.VideoRate{
		"480p": {Output: 70, Input: 42}, "720p": {Output: 70, Input: 42}, "1080p": {Output: 77, Input: 46},
	})
	spec.SourceGroup = "seedance"
	saveSeedanceCatalog(t, spec)
	for _, reference := range []bool{false, true} {
		request := map[string]any{"model": spec.ID, "prompt": "cube", "duration": 4, "resolution": "1080p", "generate_audio": false}
		if reference {
			request["content"] = []map[string]any{{"type": "video_url", "video_url": map[string]any{"url": "https://example.test/ref.mp4"}, "role": "reference_video"}}
		}
		info := &relaycommon.RelayInfo{OriginModelName: spec.ID, UsingGroup: "seedance", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "dreamina-seedance-2-5-260628", IsModelMapped: true}}
		got, factor := seedanceRecordedSubmit(t, request, info)
		require.Equal(t, "dreamina-seedance-2-5-260628", got.Model)
		require.NotNil(t, got.GenerateAudio)
		require.False(t, bool(*got.GenerateAudio))
		want := 77.0 / spec.Pricing.BaseTokenPrice()
		if reference {
			want = 46.0 / spec.Pricing.BaseTokenPrice()
		}
		require.InDelta(t, want, factor, 1e-9)
	}
}

func TestBytePlusSuccessRequiresUsage(t *testing.T) {
	a := &TaskAdaptor{}
	for _, name := range ModelList {
		if relaycommon.BytePlusSeedanceFamily(name) == "" {
			continue
		}
		for _, usage := range []map[string]int{nil, {"completion_tokens": 40594, "total_tokens": 40594}} {
			raw, err := common.Marshal(map[string]any{"id": "provider-original", "model": name, "status": "succeeded", "usage": usage, "content": map[string]string{"video_url": "https://example.test/out.mp4"}})
			require.NoError(t, err)
			got, err := a.ParseTaskResult(raw)
			if usage == nil {
				require.ErrorContains(t, err, "missing billable token usage")
			} else {
				require.NoError(t, err)
				require.Equal(t, 40594, got.TotalTokens)
				require.Equal(t, "provider-original", got.TaskID)
			}
		}
	}
}

func TestBytePlusSuccessRequiresUsageWhenResponseModelChanges(t *testing.T) {
	a := &TaskAdaptor{baseURL: "https://ark.ap-southeast.bytepluses.com"}
	for _, responseModel := range []string{"seedance-2.5", "", "dreamina-seedance-2-5-unverified"} {
		t.Run(responseModel, func(t *testing.T) {
			for _, usage := range []map[string]int{nil, {"completion_tokens": 40594}} {
				raw, err := common.Marshal(map[string]any{"id": "provider-original", "model": responseModel, "status": "succeeded", "usage": usage, "content": map[string]string{"video_url": "https://example.test/out.mp4"}})
				require.NoError(t, err)
				got, err := a.ParseTaskResult(raw)
				if usage == nil {
					require.ErrorContains(t, err, "missing billable token usage")
				} else {
					require.NoError(t, err)
					require.Equal(t, 40594, got.TotalTokens)
				}
			}
		})
	}
}

func TestBytePlusUsageGuardPreservesLegacyProviders(t *testing.T) {
	raw, err := common.Marshal(map[string]any{"id": "legacy-task", "model": "doubao-seedance-1-0-pro-250528", "status": "succeeded", "content": map[string]string{"video_url": "https://example.test/out.mp4"}})
	require.NoError(t, err)
	for _, base := range []string{"https://ark.cn-beijing.volces.com", "https://www.whatstoken.ai"} {
		a := &TaskAdaptor{baseURL: base}
		_, err := a.ParseTaskResult(raw)
		require.NoError(t, err, base)
	}
}
