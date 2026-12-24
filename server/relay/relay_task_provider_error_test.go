package relay

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type seedanceRejectBilling struct{}

func (*seedanceRejectBilling) Settle(int) error         { return nil }
func (*seedanceRejectBilling) Refund(*gin.Context)      {}
func (*seedanceRejectBilling) NeedsRefund() bool        { return false }
func (*seedanceRejectBilling) IsSettled() bool          { return false }
func (*seedanceRejectBilling) GetPreConsumedQuota() int { return 0 }

// A provider constraint the gateway cannot measure locally (remote reference
// media) must reach the client as one actionable sentence, not as the provider's
// raw JSON envelope.
func TestSeedanceProviderConstraintReachesTheClientAsOneSentence(t *testing.T) {
	oldCatalog := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog)) })
	spec := ratio_setting.VideoTemplate("seedance")
	spec.ID = "seedance-2.0-mini"
	spec.Label = "Seedance 2.0 Mini"
	spec.Resolutions = []string{"480p", "720p"}
	spec.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{
		"480p": {Output: 23.7349, Input: 14.24094}, "720p": {Output: 23.7349, Input: 14.24094},
	}}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))

	service.InitHttpClient()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":"InvalidParameter","message":"The parameter content specified in the request is not valid: the parameter video total duration (seconds) specified in the request must be less than or equal to 15","type":"BadRequest"}}`))
	}))
	defer upstream.Close()

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewBufferString(
		`{"model":"seedance-2.0-mini","prompt":"keep the motion","duration":4,"resolution":"480p","content":[{"type":"video_url","video_url":{"url":"asset://provider_owned_clip"},"role":"reference_video"}]}`))
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "seedance")
	ch := &model.Channel{Id: 343, Type: constant.ChannelTypeDoubaoVideo, Key: "synthetic-key", BaseURL: &upstream.URL, Models: spec.ID, Group: "seedance", Status: 1}
	require.Nil(t, middleware.SetupContextForSelectedChannel(c, ch, spec.ID))
	info := &relaycommon.RelayInfo{UsingGroup: "seedance", OriginModelName: spec.ID, TaskRelayInfo: &relaycommon.TaskRelayInfo{}, Billing: &seedanceRejectBilling{}}

	_, taskErr := RelayTaskSubmit(c, info)
	require.NotNil(t, taskErr)
	require.Equal(t, "video_provider_constraint", taskErr.Code)
	// The localized sentence is for the caller; the provider's own body must stay
	// on the context so the operator-visible task record keeps the original.
	require.Contains(t, c.GetString(service.VideoProviderDiagnosticKey), "video total duration")
	require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
	require.Equal(t, "The reference assets are too long in total: reference video and audio must stay within 15 seconds combined. Shorten or remove some assets and try again", taskErr.Message)
	require.NotContains(t, taskErr.Message, "InvalidParameter")
}

// An unrecognised rejection stays verbatim, so a provider reason the gateway does
// not model is never replaced by an invented one.
func TestSeedanceUnrecognizedProviderRejectionStaysVerbatim(t *testing.T) {
	oldCatalog := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog)) })
	spec := ratio_setting.VideoTemplate("seedance")
	spec.ID = "seedance-2.0-mini"
	spec.Label = "Seedance 2.0 Mini"
	spec.Resolutions = []string{"480p"}
	spec.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"480p": {Output: 23.7349, Input: 14.24094}}}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))

	service.InitHttpClient()
	body := `{"error":{"code":"ContentPolicyViolation","message":"the request was flagged by the provider"}}`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(body))
	}))
	defer upstream.Close()

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewBufferString(
		`{"model":"seedance-2.0-mini","prompt":"x","duration":4,"resolution":"480p"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "seedance")
	ch := &model.Channel{Id: 343, Type: constant.ChannelTypeDoubaoVideo, Key: "synthetic-key", BaseURL: &upstream.URL, Models: spec.ID, Group: "seedance", Status: 1}
	require.Nil(t, middleware.SetupContextForSelectedChannel(c, ch, spec.ID))
	info := &relaycommon.RelayInfo{UsingGroup: "seedance", OriginModelName: spec.ID, TaskRelayInfo: &relaycommon.TaskRelayInfo{}, Billing: &seedanceRejectBilling{}}

	_, taskErr := RelayTaskSubmit(c, info)
	require.NotNil(t, taskErr)
	require.Equal(t, "fail_to_fetch_task", taskErr.Code)
	require.Equal(t, body, taskErr.Message)
}

func TestSeedanceBytePlusRealPersonRejectionLocalizesWithoutLeakingJSONOrRequestID(t *testing.T) {
	oldCatalog := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog)) })
	spec := ratio_setting.VideoTemplate("seedance")
	spec.ID = "seedance-2.5"
	spec.Label = "Seedance 2.5"
	spec.Resolutions = []string{"720p"}
	spec.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 70, Input: 42}}}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))

	service.InitHttpClient()
	const rawBody = `{"error":{"code":"InputSensitiveContentDetected.PrivacyInformation","message":"The request failed because the input may contain a real person. Request id: 021796367830185f6ba3ba09f8d739ff3017972d8947b2eab4f3a","param":"content[2]","type":"BadRequest"}}`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(rawBody))
	}))
	defer upstream.Close()

	for _, tc := range []struct {
		name, market, wantMsg string
	}{
		{
			name:    "zh_enterprise",
			market:  model.WalletMarketEnterprise,
			wantMsg: "参考素材疑似包含真人形象，该模型拒绝生成。请检查并更换参考素材后重新生成。",
		},
		{
			name:    "en_global",
			market:  model.WalletMarketGlobal,
			wantMsg: "Reference media may contain a real person's likeness and was rejected by this model. Please replace the asset and try again",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewBufferString(
				`{"model":"seedance-2.5","prompt":"portrait scene","duration":5,"resolution":"720p"}`))
			c.Request.Header.Set("Content-Type", "application/json")
			applyVideoSiteLanguage(c, tc.market)
			common.SetContextKey(c, constant.ContextKeyUsingGroup, "seedance")
			ch := &model.Channel{Id: 452, Type: constant.ChannelTypeDoubaoVideo, Key: "synthetic-key", BaseURL: &upstream.URL, Models: spec.ID, Group: "seedance", Status: 1}
			require.Nil(t, middleware.SetupContextForSelectedChannel(c, ch, spec.ID))
			info := &relaycommon.RelayInfo{UsingGroup: "seedance", OriginModelName: spec.ID, TaskRelayInfo: &relaycommon.TaskRelayInfo{}, Billing: &seedanceRejectBilling{}}

			_, taskErr := RelayTaskSubmit(c, info)
			require.NotNil(t, taskErr)
			require.Equal(t, "InputSensitiveContentDetected.PrivacyInformation", taskErr.Code)
			require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
			require.Equal(t, tc.wantMsg, taskErr.Message)
			require.NotContains(t, taskErr.Message, "021796367830")
			require.NotContains(t, taskErr.Message, "{")
			require.Equal(t, rawBody, c.GetString(service.VideoProviderDiagnosticKey))
		})
	}
}

type stubArkAudioTaskAdaptor struct {
	channel.TaskAdaptor
	status int
	body   string
}

func (s *stubArkAudioTaskAdaptor) DoRequest(_ *gin.Context, _ *relaycommon.RelayInfo, _ io.Reader) (*http.Response, error) {
	return &http.Response{
		StatusCode: s.status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(s.body)),
	}, nil
}

func TestSendDispatchedVideoTaskBodyArkSeedAudioErrorRouting(t *testing.T) {
	for _, tc := range []struct {
		status       int
		body         string
		wantLocal    bool
		wantCode     string
		wantRejected bool
	}{
		{http.StatusUnauthorized, `{"error":{"message":"invalid api key"}}`, false, "seed_audio_upstream_error", true},
		{http.StatusPaymentRequired, `{"error":{"message":"insufficient balance"}}`, false, "seed_audio_upstream_error", true},
		{http.StatusForbidden, `{"error":{"message":"account suspended"}}`, false, "seed_audio_upstream_error", true},
		{http.StatusInternalServerError, `{"error":{"message":"upstream panic"}}`, false, "seed_audio_upstream_error", false},
		{http.StatusInternalServerError, `{"error":{"code":"InternalServiceError","message":"The service encountered an unexpected internal error. Request id: 021798101430005","param":"","type":"InternalServerError"}}`, false, "seed_audio_upstream_error", true},
		{http.StatusBadGateway, `{"error":{"message":"bad gateway"}}`, false, "seed_audio_upstream_error", false},
		{http.StatusBadRequest, `{"error":{"message":"unsupported format"}}`, true, "seed_audio_rejected", true},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/media/tasks", nil)
		info := &relaycommon.RelayInfo{
			ChannelMeta:   &relaycommon.ChannelMeta{},
			TaskRelayInfo: &relaycommon.TaskRelayInfo{},
		}
		adaptor := &stubArkAudioTaskAdaptor{status: tc.status, body: tc.body}

		_, taskErr := sendDispatchedVideoTaskBody(c, info, adaptor, constant.TaskPlatformArkSeedAudio, strings.NewReader(`{}`))
		require.NotNil(t, taskErr)
		require.Equal(t, tc.wantLocal, taskErr.LocalError, "status=%d", tc.status)
		require.Equal(t, tc.wantCode, taskErr.Code, "status=%d", tc.status)
		require.Equal(t, tc.status, taskErr.StatusCode, "status=%d", tc.status)
		require.Equal(t, tc.wantRejected, c.GetBool("video_submission_rejected"), "status=%d", tc.status)
	}
}
