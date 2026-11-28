package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSignVolcengineRequestUsesBillingScopeWithoutExposingSecret(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet, "https://billing.volcengineapi.com/?Version=2022-01-01&Action=QueryBalanceAcct", nil)
	require.NoError(t, err)
	fixedTime := time.Date(2025, 3, 29, 18, 9, 37, 0, time.UTC)

	require.NoError(t, signVolcengineRequest(req, "AKExample", "SKSecret", "billing", "cn-north-1", fixedTime))

	assert.Equal(t, "20250329T180937Z", req.Header.Get("X-Date"))
	authorization := req.Header.Get("Authorization")
	assert.Contains(t, authorization, "HMAC-SHA256 Credential=AKExample/20250329/cn-north-1/billing/request")
	assert.Contains(t, authorization, "SignedHeaders=host;x-date")
	assert.NotContains(t, authorization, "SKSecret")
}

func TestUpdateChannelVolcengineBalanceQueriesAvailableBalance(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	previousDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = previousDB })

	fixedTime := time.Date(2025, 3, 29, 18, 9, 37, 0, time.UTC)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "QueryBalanceAcct", r.URL.Query().Get("Action"))
		assert.Equal(t, "2022-01-01", r.URL.Query().Get("Version"))
		assert.Equal(t, "20250329T180937Z", r.Header.Get("X-Date"))
		assert.Contains(t, r.Header.Get("Authorization"), "Credential=AKExample/")
		assert.NotContains(t, r.Header.Get("Authorization"), "SKSecret")
		_, _ = w.Write([]byte(`{"ResponseMetadata":{"RequestId":"req-1"},"Result":{"AvailableBalance":"77.01"}}`))
	}))
	defer server.Close()

	previousEndpoint := volcengineBalanceEndpoint
	previousNow := volcengineBillingNow
	volcengineBalanceEndpoint = server.URL
	volcengineBillingNow = func() time.Time { return fixedTime }
	t.Cleanup(func() {
		volcengineBalanceEndpoint = previousEndpoint
		volcengineBillingNow = previousNow
	})

	channel := &model.Channel{
		Name:   "volcengine-balance",
		Type:   constant.ChannelTypeVolcEngine,
		Status: common.ChannelStatusEnabled,
	}
	channel.SetOtherSettings(dto.ChannelOtherSettings{
		VolcengineAccessKeyID:     " AKExample ",
		VolcengineSecretAccessKey: " SKSecret ",
	})
	require.NoError(t, db.Create(channel).Error)

	balance, err := updateChannelBalance(channel)
	require.NoError(t, err)
	assert.InDelta(t, 77.01, balance, 0.0001)

	var fresh model.Channel
	require.NoError(t, db.First(&fresh, channel.Id).Error)
	assert.InDelta(t, 77.01, fresh.Balance, 0.0001)
	assert.Greater(t, fresh.BalanceUpdatedTime, int64(0))
}

func TestUpdateChannelVolcengineBalanceRequiresDedicatedCredentials(t *testing.T) {
	channel := &model.Channel{Type: constant.ChannelTypeVolcEngine}

	_, err := updateChannelBalance(channel)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Access Key ID")
}

func TestResolveVolcengineBalanceCredentialsReusesSiblingWithSameArkKey(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	previousDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = previousDB })

	source := &model.Channel{Name: "volcengine-source", Type: constant.ChannelTypeVolcEngine, Key: "shared-ark-key"}
	source.SetOtherSettings(dto.ChannelOtherSettings{
		VolcengineAccessKeyID:     "AKShared",
		VolcengineSecretAccessKey: "SKShared",
	})
	target := &model.Channel{Name: "volcengine-target", Type: constant.ChannelTypeVolcEngine, Key: "shared-ark-key"}
	unrelated := &model.Channel{Name: "volcengine-unrelated", Type: constant.ChannelTypeVolcEngine, Key: "other-ark-key"}
	unrelated.SetOtherSettings(dto.ChannelOtherSettings{
		VolcengineAccessKeyID:     "AKOther",
		VolcengineSecretAccessKey: "SKOther",
	})
	require.NoError(t, db.Create(source).Error)
	require.NoError(t, db.Create(target).Error)
	require.NoError(t, db.Create(unrelated).Error)

	accessKeyID, secretAccessKey, err := resolveVolcengineBalanceCredentials(target)
	require.NoError(t, err)
	assert.Equal(t, "AKShared", accessKeyID)
	assert.Equal(t, "SKShared", secretAccessKey)
}

func TestVolcengineCredentialsArePreservedAndRedacted(t *testing.T) {
	origin := &model.Channel{Type: constant.ChannelTypeVolcEngine}
	origin.SetOtherSettings(dto.ChannelOtherSettings{
		VolcengineAccessKeyID:     "AKStored",
		VolcengineSecretAccessKey: "SKStored",
	})
	patch := &model.Channel{Type: constant.ChannelTypeVolcEngine}
	patch.SetOtherSettings(dto.ChannelOtherSettings{})

	require.NoError(t, prepareChannelUpstreamCredentialsForSave(patch, origin))
	preserved := patch.GetOtherSettings()
	assert.Equal(t, "AKStored", preserved.VolcengineAccessKeyID)
	assert.Equal(t, "SKStored", preserved.VolcengineSecretAccessKey)

	clearChannelInfo(patch)
	redacted := patch.GetOtherSettings()
	assert.Empty(t, redacted.VolcengineAccessKeyID)
	assert.Empty(t, redacted.VolcengineSecretAccessKey)
	assert.NotContains(t, patch.OtherSettings, "AKStored")
	assert.NotContains(t, patch.OtherSettings, "SKStored")
}

func TestCanonicalVolcengineQueryUsesRFC3986Ordering(t *testing.T) {
	values := make(map[string][]string)
	values["Version"] = []string{"2022-01-01"}
	values["Action"] = []string{"Query Balance"}

	query := canonicalVolcengineQuery(values)
	assert.Equal(t, "Action=Query%20Balance&Version=2022-01-01", query)
	assert.False(t, strings.Contains(query, "+"))
}
