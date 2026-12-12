package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func viduCreditsServer(t *testing.T, status int, body string) (*httptest.Server, *string) {
	t.Helper()
	var gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path != "/v2/credits" || r.URL.Query().Get("show_detail") != "true" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server, &gotAuth
}

func TestFetchViduCreditsUsesTokenAuthAndParsesPackages(t *testing.T) {
	server, gotAuth := viduCreditsServer(t, http.StatusOK, `{"packages":[{"credit_amount_int64":"200000000","credit_remain_int64":"12345678"},{"credit_amount_int64":"100000000000","credit_remain_int64":"100000000000"}]}`)

	channel := &model.Channel{Type: constant.ChannelTypeDoubaoVideo, Key: "vda_test"}
	response, err := fetchViduCredits(channel, server.URL, "vda_test")
	require.NoError(t, err)
	require.Equal(t, "Token vda_test", *gotAuth)

	balance, err := viduCreditsCNY(response, time.Now())
	require.NoError(t, err)
	require.InDelta(t, 100012.345678, balance, 1e-9)
}

func TestViduCreditsCNYAcceptsNumericFields(t *testing.T) {
	response, err := fetchViduCreditsResponse(t, `{"packages":[{"credit_remain":200000000},{"credit_remain":500}]}`)
	require.NoError(t, err)
	balance, err := viduCreditsCNY(response, time.Now())
	require.NoError(t, err)
	require.InDelta(t, 200.0005, balance, 1e-9)
}

func TestViduCreditsCNYEmptyPackagesIsZero(t *testing.T) {
	balance, err := viduCreditsCNY(ViduCreditsResponse{}, time.Now())
	require.NoError(t, err)
	require.Zero(t, balance)
}

func TestViduCreditsCNYPrefersInt64Field(t *testing.T) {
	response := ViduCreditsResponse{Packages: []ViduCreditPackage{{CreditRemain64: "2000000", CreditRemain: 999}}}
	balance, err := viduCreditsCNY(response, time.Now())
	require.NoError(t, err)
	require.InDelta(t, 2, balance, 1e-9)
}

func TestViduCreditsCNYToleratesPackagesWithoutCredits(t *testing.T) {
	response := ViduCreditsResponse{Packages: []ViduCreditPackage{{}, {CreditRemain64: "3000000"}}}
	balance, err := viduCreditsCNY(response, time.Now())
	require.NoError(t, err)
	require.InDelta(t, 3, balance, 1e-9)
}

func TestViduCreditsCNYRejectsWhenNoPackageReportsCredits(t *testing.T) {
	_, err := viduCreditsCNY(ViduCreditsResponse{Packages: []ViduCreditPackage{{}, {}}}, time.Now())
	require.Error(t, err)
}

func TestViduCreditsCNYAcceptsSpaceSeparatedExpiry(t *testing.T) {
	now := time.Date(2026, 12, 13, 1, 0, 0, 0, time.UTC)
	response := ViduCreditsResponse{Packages: []ViduCreditPackage{
		{CreditRemain64: "1000000", ValidTo: "2026-12-14 00:00:00"},
	}}
	balance, err := viduCreditsCNY(response, now)
	require.NoError(t, err)
	require.InDelta(t, 1, balance, 1e-9)
}

func TestViduCreditsCNYIgnoresExpiredPackages(t *testing.T) {
	now := time.Date(2026, 12, 13, 1, 0, 0, 0, time.UTC)
	response := ViduCreditsResponse{Packages: []ViduCreditPackage{
		{CreditRemain64: "1000000", ValidTo: now.Add(-time.Hour).Format(time.RFC3339)},
		{CreditRemain64: "2000000", ValidTo: now.Add(time.Hour).Format(time.RFC3339)},
	}}
	balance, err := viduCreditsCNY(response, now)
	require.NoError(t, err)
	require.InDelta(t, 2, balance, 1e-9)
}

func TestViduCreditsCNYRejectsInvalidPackages(t *testing.T) {
	_, err := viduCreditsCNY(ViduCreditsResponse{Packages: []ViduCreditPackage{{}}}, time.Now())
	require.Error(t, err)

	_, err = viduCreditsCNY(ViduCreditsResponse{Packages: []ViduCreditPackage{{CreditRemain64: "-1"}}}, time.Now())
	require.Error(t, err)

	_, err = viduCreditsCNY(ViduCreditsResponse{Packages: []ViduCreditPackage{{CreditRemain64: "abc"}}}, time.Now())
	require.Error(t, err)
}

func TestFetchViduCreditsRejectsMissingOrNullPackages(t *testing.T) {
	server, _ := viduCreditsServer(t, http.StatusOK, `{"other":1}`)
	_, err := fetchViduCredits(&model.Channel{Type: constant.ChannelTypeDoubaoVideo}, server.URL, "vda_test")
	require.Error(t, err)

	nullServer, _ := viduCreditsServer(t, http.StatusOK, `{"packages":null}`)
	_, err = fetchViduCredits(&model.Channel{Type: constant.ChannelTypeDoubaoVideo}, nullServer.URL, "vda_test")
	require.Error(t, err)
}

func TestFetchViduCreditsReturnsErrorForNonOKAndInvalidJSON(t *testing.T) {
	server, _ := viduCreditsServer(t, http.StatusUnauthorized, `{}`)
	_, err := fetchViduCredits(&model.Channel{Type: constant.ChannelTypeDoubaoVideo}, server.URL, "vda_test")
	require.Error(t, err)

	bad, _ := viduCreditsServer(t, http.StatusOK, `not-json`)
	_, err = fetchViduCredits(&model.Channel{Type: constant.ChannelTypeDoubaoVideo}, bad.URL, "vda_test")
	require.Error(t, err)
}

func fetchViduCreditsResponse(t *testing.T, body string) (ViduCreditsResponse, error) {
	t.Helper()
	server, _ := viduCreditsServer(t, http.StatusOK, body)
	return fetchViduCredits(&model.Channel{Type: constant.ChannelTypeDoubaoVideo}, server.URL, "vda_test")
}

func TestUpdateChannelViduBalanceStoresCNY(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	previousDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = previousDB })

	server, _ := viduCreditsServer(t, http.StatusOK, `{"packages":[{"credit_remain_int64":"2500000"}]}`)
	channel := &model.Channel{Name: "vidu-balance", Type: constant.ChannelTypeDoubaoVideo, Status: common.ChannelStatusEnabled, Key: "vda_test"}
	baseURL := server.URL
	channel.BaseURL = &baseURL
	require.NoError(t, db.Create(channel).Error)

	balance, err := updateChannelViduBalance(channel)
	require.NoError(t, err)
	require.InDelta(t, 2.5, balance, 1e-9)

	var fresh model.Channel
	require.NoError(t, db.First(&fresh, channel.Id).Error)
	require.InDelta(t, 2.5, fresh.Balance, 1e-9)
	require.Greater(t, fresh.BalanceUpdatedTime, int64(0))
}
