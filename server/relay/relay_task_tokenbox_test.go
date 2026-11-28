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
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type tokenBoxTestBilling struct{}

func (*tokenBoxTestBilling) Settle(int) error         { return nil }
func (*tokenBoxTestBilling) Refund(*gin.Context)      {}
func (*tokenBoxTestBilling) NeedsRefund() bool        { return false }
func (*tokenBoxTestBilling) IsSettled() bool          { return false }
func (*tokenBoxTestBilling) GetPreConsumedQuota() int { return 0 }

func TestTokenBoxSubmissionNormalizesAndIgnoresLegacyFlatPricePatch(t *testing.T) {
	submitTokenBoxSeedance(t, ratio_setting.TokenBoxVideoGroup, ratio_setting.TokenBoxVideoGroup)
}

// WorkBuddy requests arrive with using group "workbuddy" and land on the same
// TokenBox channel (which also carries the public seedance group). They must
// be validated and priced by the second exactly like the dedicated group, not
// fall through to the legacy flat per-task patch or the WorkBuddy pricebook.
func TestWorkBuddySeedanceSubmissionIsBilledByTheSecond(t *testing.T) {
	submitTokenBoxSeedance(t, ratio_setting.WorkBuddyCNYPricebookGroup, "workbuddy,"+ratio_setting.TokenBoxVideoGroup)
}

// An "auto" token routed onto the seedance group must still be priced by the
// second; the distributor stores the resolved group in ContextKeyAutoGroup.
func TestAutoGroupSeedanceSubmissionIsBilledByTheSecond(t *testing.T) {
	info := submitTokenBoxSeedance(t, "auto", ratio_setting.TokenBoxVideoGroup, func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyAutoGroup, ratio_setting.TokenBoxVideoGroup)
	})
	require.Equal(t, ratio_setting.TokenBoxVideoGroup, info.UsingGroup)
}

func submitTokenBoxSeedance(t *testing.T, usingGroup string, channelGroups string, prepare ...func(*gin.Context)) *relaycommon.RelayInfo {
	old := constant.TaskPricePatches
	constant.TaskPricePatches = []string{ratio_setting.TokenBoxVideoModel}
	t.Cleanup(func() { constant.TaskPricePatches = old })
	service.InitHttpClient()
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		require.Equal(t, "/v1/videos", r.URL.Path)
		require.Equal(t, "Bearer synthetic-key", r.Header.Get("Authorization"))
		var body map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &body))
		require.EqualValues(t, 4, body["duration"])
		require.Equal(t, "720p", body["resolution"])
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"upstream-task","status":"queued"}`))
	}))
	defer upstream.Close()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewBufferString(`{"model":"doubao-seedance-2-0-260128","prompt":"cup","seconds":"4"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, usingGroup)
	for _, fn := range prepare {
		fn(c)
	}
	ch := &model.Channel{Id: 303, Type: constant.ChannelTypeOpenAI, Key: "synthetic-key", BaseURL: &upstream.URL, Models: ratio_setting.TokenBoxVideoModel, Group: channelGroups, Status: 1}
	require.Nil(t, middleware.SetupContextForSelectedChannel(c, ch, ratio_setting.TokenBoxVideoModel))
	info := &relaycommon.RelayInfo{UsingGroup: usingGroup, OriginModelName: ratio_setting.TokenBoxVideoModel, TaskRelayInfo: &relaycommon.TaskRelayInfo{}, Billing: &tokenBoxTestBilling{}}
	result, taskErr := RelayTaskSubmit(c, info)
	require.Nil(t, taskErr)
	require.Equal(t, 1, calls)
	require.Equal(t, "upstream-task", result.UpstreamTaskID)
	require.Equal(t, 2376000, result.Quota, "4s x 720p x 1.188 CNY/s")
	require.True(t, info.PriceData.UsePrice)
	require.Equal(t, 1.0, info.PriceData.GroupRatioInfo.GroupRatio)
	require.Equal(t, ratio_setting.TokenBoxVideoPriceOptionKey, c.GetString("pricebook_id"))
	require.Equal(t, "CNY", c.GetString("billing_currency"))
	return info
}
