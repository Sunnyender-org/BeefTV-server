package controller

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestBuildUpstreamBalanceAlertSiteGroupsSameNewAPIAccount(t *testing.T) {
	baseURL := "https://upstream.example.com/"
	settings := dto.ChannelOtherSettings{
		UpstreamType:        "new-api",
		UpstreamAccessToken: "same-account-token",
		UpstreamUserID:      123,
	}
	settingsJSON, _ := common.Marshal(settings)

	first := &model.Channel{
		Id:            1,
		Type:          1,
		Name:          "first",
		BaseURL:       &baseURL,
		OtherSettings: string(settingsJSON),
	}
	second := &model.Channel{
		Id:            2,
		Type:          1,
		Name:          "second",
		BaseURL:       &baseURL,
		OtherSettings: string(settingsJSON),
	}

	firstSite := buildUpstreamBalanceAlertSite(first)
	secondSite := buildUpstreamBalanceAlertSite(second)
	assert.Equal(t, firstSite.Key, secondSite.Key)
	assert.Equal(t, "https://upstream.example.com", firstSite.Site)
	assert.Equal(t, "new-api", firstSite.UpstreamType)
	assert.Equal(t, "new-api user_id=123", firstSite.AccountLabel)
	assert.Contains(t, firstSite.Label, "user_id=123")
}

func TestBuildUpstreamBalanceAlertSiteSeparatesDifferentNewAPIAccounts(t *testing.T) {
	baseURL := "https://upstream.example.com/"
	firstSettings := dto.ChannelOtherSettings{
		UpstreamType:        "new-api",
		UpstreamAccessToken: "first-account-token",
		UpstreamUserID:      123,
	}
	secondSettings := dto.ChannelOtherSettings{
		UpstreamType:        "new-api",
		UpstreamAccessToken: "second-account-token",
		UpstreamUserID:      456,
	}
	firstSettingsJSON, _ := common.Marshal(firstSettings)
	secondSettingsJSON, _ := common.Marshal(secondSettings)

	first := &model.Channel{
		Id:            1,
		Type:          1,
		Name:          "first",
		BaseURL:       &baseURL,
		OtherSettings: string(firstSettingsJSON),
	}
	second := &model.Channel{
		Id:            2,
		Type:          1,
		Name:          "second",
		BaseURL:       &baseURL,
		OtherSettings: string(secondSettingsJSON),
	}

	assert.NotEqual(t, buildUpstreamBalanceAlertSite(first).Key, buildUpstreamBalanceAlertSite(second).Key)
}

func TestBuildUpstreamBalanceAlertSiteLabelsTokenFallbackWithoutSecret(t *testing.T) {
	baseURL := "https://upstream.example.com/"
	settings := dto.ChannelOtherSettings{
		UpstreamType:        "new-api",
		UpstreamAccessToken: "secret-account-token",
	}
	settingsJSON, _ := common.Marshal(settings)

	channel := &model.Channel{
		Id:            1,
		Type:          1,
		Name:          "fallback",
		BaseURL:       &baseURL,
		OtherSettings: string(settingsJSON),
	}

	site := buildUpstreamBalanceAlertSite(channel)
	assert.Contains(t, site.Key, "token:")
	assert.Contains(t, site.AccountLabel, "token ")
	assert.NotContains(t, site.AccountLabel, "secret-account-token")
	assert.NotContains(t, site.Label, "secret-account-token")
}

func TestShouldSendUpstreamBalanceAlertSuppressesDuplicateSite(t *testing.T) {
	_, _, _, _, prevSuppress := common.GetChannelBalanceAlertConfigSnapshot()
	common.SetChannelBalanceAlertSuppressSeconds(100)
	t.Cleanup(func() { common.SetChannelBalanceAlertSuppressSeconds(prevSuppress) })
	channelUpstreamBalanceAlertState.Lock()
	channelUpstreamBalanceAlertState.lastNotifiedAt = make(map[string]int64)
	channelUpstreamBalanceAlertState.lastNotifiedLoaded = true
	channelUpstreamBalanceAlertState.Unlock()

	assert.True(t, shouldSendUpstreamBalanceAlert("site-a", 1000))
	assert.False(t, shouldSendUpstreamBalanceAlert("site-a", 1050))
	assert.True(t, shouldSendUpstreamBalanceAlert("site-a", 1101))
}

func TestShouldSendUpstreamBalanceAlertLoadsPersistentSuppression(t *testing.T) {
	_, _, _, _, prevSuppress := common.GetChannelBalanceAlertConfigSnapshot()
	common.SetChannelBalanceAlertSuppressSeconds(100)
	t.Cleanup(func() { common.SetChannelBalanceAlertSuppressSeconds(prevSuppress) })

	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = make(map[string]string)
	}
	prevValue, hadPrev := common.OptionMap[channelUpstreamBalanceAlertLastNotifiedOptionKey]
	common.OptionMap[channelUpstreamBalanceAlertLastNotifiedOptionKey] = `{"site-a":1000}`
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		if hadPrev {
			common.OptionMap[channelUpstreamBalanceAlertLastNotifiedOptionKey] = prevValue
		} else {
			delete(common.OptionMap, channelUpstreamBalanceAlertLastNotifiedOptionKey)
		}
		common.OptionMapRWMutex.Unlock()
	})

	channelUpstreamBalanceAlertState.Lock()
	channelUpstreamBalanceAlertState.lastNotifiedAt = make(map[string]int64)
	channelUpstreamBalanceAlertState.lastNotifiedLoaded = false
	channelUpstreamBalanceAlertState.Unlock()

	assert.False(t, shouldSendUpstreamBalanceAlert("site-a", 1050))
	assert.True(t, shouldSendUpstreamBalanceAlert("site-a", 1101))
}

func TestShouldRefreshUpstreamBalanceForRelayErrorUsesRawError(t *testing.T) {
	err := types.NewErrorWithStatusCode(
		errors.New("预扣费额度失败, 用户剩余额度: $0.01, 需要预扣费额度: $0.10"),
		types.ErrorCodeBadResponseStatusCode,
		http.StatusForbidden,
	)
	err.SetMessage("渠道拥挤，正在为你切换至其他渠道，请稍后重试。")

	assert.True(t, shouldRefreshUpstreamBalanceForRelayError(err))
}

func TestShouldRefreshUpstreamBalanceForRelayErrorIgnoresGenericRateLimit(t *testing.T) {
	err := types.NewErrorWithStatusCode(
		errors.New("rate limit reached for requests per minute"),
		types.ErrorCodeBadResponseStatusCode,
		http.StatusTooManyRequests,
	)

	assert.False(t, shouldRefreshUpstreamBalanceForRelayError(err))
}

func TestShouldTriggerUpstreamBalanceEventRefreshSuppressesSite(t *testing.T) {
	channelUpstreamBalanceAlertState.Lock()
	channelUpstreamBalanceAlertState.lastEventRefreshAt = make(map[string]int64)
	channelUpstreamBalanceAlertState.Unlock()

	assert.True(t, shouldTriggerUpstreamBalanceEventRefresh("site-a", 1000))
	assert.False(t, shouldTriggerUpstreamBalanceEventRefresh("site-a", 1200))
	assert.True(t, shouldTriggerUpstreamBalanceEventRefresh("site-a", 1301))
}

func TestNormalizeChannelBalanceAlertIntervalMinutesUsesAllowedSet(t *testing.T) {
	for _, minutes := range common.ChannelBalanceAlertAllowedIntervalMinutes {
		normalized, err := normalizeChannelBalanceAlertIntervalMinutes(minutes)
		require.NoError(t, err)
		assert.Equal(t, minutes, normalized)
	}

	normalized, err := normalizeChannelBalanceAlertIntervalMinutes(0)
	require.NoError(t, err)
	assert.Equal(t, channelUpstreamBalanceAlertDefaultIntervalMinutes, normalized)

	_, err = normalizeChannelBalanceAlertIntervalMinutes(7)
	require.Error(t, err)
}

func TestRunAllChannelsBalanceRefreshRejectsConcurrentRun(t *testing.T) {
	channelUpstreamBalanceAlertTaskRunning.Store(true)
	t.Cleanup(func() { channelUpstreamBalanceAlertTaskRunning.Store(false) })

	err := runAllChannelsBalanceRefresh(false)
	require.ErrorIs(t, err, errChannelUpstreamBalanceRefreshRunning)
}

func TestUpdateAllChannelsBalanceManualCheckDoesNotMarkAlertNotified(t *testing.T) {
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	prevDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = prevDB })
	require.NoError(t, db.AutoMigrate(&model.Channel{}))

	prevEnabled, _, prevThreshold, _, _ := common.GetChannelBalanceAlertConfigSnapshot()
	prevQuotaPerUnit := common.QuotaPerUnit
	common.SetChannelBalanceAlertEnabled(true)
	common.SetChannelBalanceAlertThreshold(10)
	common.QuotaPerUnit = 500000
	t.Cleanup(func() {
		common.SetChannelBalanceAlertEnabled(prevEnabled)
		common.SetChannelBalanceAlertThreshold(prevThreshold)
		common.QuotaPerUnit = prevQuotaPerUnit
	})
	channelUpstreamBalanceAlertState.Lock()
	channelUpstreamBalanceAlertState.lastNotifiedAt = make(map[string]int64)
	channelUpstreamBalanceAlertState.lastNotifiedLoaded = true
	channelUpstreamBalanceAlertState.Unlock()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/user/self", r.URL.Path)
		assert.Equal(t, "upstream-token", r.Header.Get("Authorization"))
		assert.Equal(t, "42", r.Header.Get("New-Api-User"))
		_, _ = w.Write([]byte(`{"success":true,"data":{"quota":500000}}`))
	}))
	defer srv.Close()

	settings := dto.ChannelOtherSettings{
		UpstreamType:        "new-api",
		UpstreamAccessToken: "upstream-token",
		UpstreamUserID:      42,
	}
	settingsJSON, err := common.Marshal(settings)
	require.NoError(t, err)
	channel := model.Channel{
		Type:          1,
		Name:          "low-balance-upstream",
		Status:        common.ChannelStatusEnabled,
		BaseURL:       &srv.URL,
		OtherSettings: string(settingsJSON),
	}
	require.NoError(t, db.Create(&channel).Error)

	require.NoError(t, updateAllChannelsBalance(false))

	channelUpstreamBalanceAlertState.Lock()
	defer channelUpstreamBalanceAlertState.Unlock()
	assert.Empty(t, channelUpstreamBalanceAlertState.lastNotifiedAt)
}
