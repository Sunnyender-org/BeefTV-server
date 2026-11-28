package relay

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func seedanceReferenceURLTestSpec(t *testing.T) ratio_setting.VideoModelSpec {
	t.Helper()
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	spec := ratio_setting.VideoTemplate("seedance")
	spec.ID, spec.Label, spec.SourceGroup = "seedance-2.0-mini", "Seedance", "seedance"
	spec.Resolutions = []string{"720p"}
	spec.Audios = ratio_setting.VideoReferenceLimits{Max: 3, MaxBytes: 15 << 20, MaxTotalSeconds: 15}
	spec.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 1, Input: 1}}}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
	return spec
}

func seedanceReferenceURLTestContext(t *testing.T, kind, source string) *gin.Context {
	t.Helper()
	body, err := common.Marshal(map[string]any{
		"model": "seedance-2.0-mini", "prompt": "animate", "duration": 4,
		"content": []any{
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "asset://reference_image"}},
			map[string]any{"type": kind, kind: map[string]any{"url": source}},
		},
	})
	require.NoError(t, err)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	return c
}

func TestSeedanceReferenceURLsRejectLocalSourcesForEveryMediaType(t *testing.T) {
	spec := seedanceReferenceURLTestSpec(t)
	for _, kind := range []string{"image_url", "video_url", "audio_url"} {
		for _, source := range []string{
			"http://127.0.0.1:8080/a?token=secret", "https://127.12.3.4/a", "http://localhost/a",
			"http://preview.localhost/a", "https://LOCALHOST.:8080/a", "http://localhost.localdomain/a",
			"https://10.1.2.3/a", "https://172.16.1.2/a", "http://192.168.1.1/a", "http://100.75.124.106/a",
			"http://169.254.169.254/a", "http://0.0.0.0/a", "http://224.0.0.1/a", "http://255.255.255.255/a",
			"http://[::1]/a", "http://[::ffff:127.0.0.1]/a", "http://[fd12::1]/a",
			"http://[fe80::1%25en0]/a", "http://[::]/a", "http://[ff02::1]/a",
		} {
			t.Run(kind+"/"+source, func(t *testing.T) {
				c := seedanceReferenceURLTestContext(t, kind, source)
				err := validateSeedanceReferenceURLs(c, &relaycommon.RelayInfo{OriginModelName: spec.ID, UsingGroup: spec.SourceGroup})
				require.ErrorContains(t, err, "云端服务无法读取")
				require.NotContains(t, err.Error(), source)
				require.NotContains(t, err.Error(), "secret")
			})
		}
	}
}

func TestSeedanceReferenceURLAdmissionPreservesPublicAndOpaqueSources(t *testing.T) {
	spec := seedanceReferenceURLTestSpec(t)
	for _, source := range []string{
		"https://images.example.invalid/a?signature=signed&expires=100", "http://example.invalid/a",
		"https://203.0.113.10/a", "https://[2001:db8::1]/a", "https://localhost.example.invalid/a",
		"https://localhost@public.example.invalid/a", "data:image/png;base64,eA==",
		"data:video/mp4;base64,eA==", "data:audio/wav;base64,eA==", "asset://provider_reference",
	} {
		c := seedanceReferenceURLTestContext(t, "image_url", source)
		info := &relaycommon.RelayInfo{
			OriginModelName: spec.ID, UsingGroup: spec.SourceGroup,
			ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: "http://127.0.0.1:9000"},
		}
		require.NoError(t, validateSeedanceReferenceURLs(c, info), source)
		require.Equal(t, "http://127.0.0.1:9000", info.ChannelBaseUrl)
	}
	// An unrelated local model keeps its existing material contract.
	c := seedanceReferenceURLTestContext(t, "image_url", "http://127.0.0.1/reference")
	require.NoError(t, validateSeedanceReferenceURLs(c, &relaycommon.RelayInfo{OriginModelName: "local-model"}))
}

func TestSeedanceLocalReferenceRejectedBeforeFundingAndProviderCalls(t *testing.T) {
	spec := seedanceReferenceURLTestSpec(t)
	for _, kind := range []string{"image_url", "video_url", "audio_url"} {
		t.Run(kind, func(t *testing.T) {
			db := setupVideoBatchDispatchDB(t)
			upstream := newFakeVideoUpstream(t)
			channel := model.Channel{Id: 343, Type: constant.ChannelTypeDoubaoVideo, Key: "synthetic-key", BaseURL: &upstream.server.URL, Status: 1}
			c := seedanceReferenceURLTestContext(t, kind, "http://127.0.0.1:4000/private?token=secret")
			require.Nil(t, middleware.SetupContextForSelectedChannel(c, &channel, spec.ID))
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, TaskRelayInfo: &relaycommon.TaskRelayInfo{}, UserId: 1, TokenId: 2, OriginModelName: spec.ID, UsingGroup: spec.SourceGroup}
			result, taskErr := RelayTaskSubmit(c, info)
			require.Nil(t, result)
			require.NotNil(t, taskErr)
			require.Equal(t, "invalid_reference_url", taskErr.Code)
			require.True(t, taskErr.LocalError)
			require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
			require.Empty(t, info.PublicTaskID)
			require.Empty(t, upstream.calls(), "neither metadata probes nor provider submits may read the material")
			for _, table := range []any{&model.Task{}, &model.VideoBatch{}, &model.Log{}} {
				var count int64
				require.NoError(t, db.Model(table).Count(&count).Error)
				require.Zero(t, count)
			}
			var user model.User
			var token model.Token
			require.NoError(t, db.First(&user, 1).Error)
			require.NoError(t, db.First(&token, 2).Error)
			require.Equal(t, 5000, user.Quota)
			require.Equal(t, 5000, token.RemainQuota)
		})
	}
}
