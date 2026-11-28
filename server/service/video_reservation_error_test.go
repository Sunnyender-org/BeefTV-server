package service

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestVideoReservationErrorSeparatesWalletTokenAndSubscription(t *testing.T) {
	db := setupVideoBatchLogDB(t)
	require.NoError(t, db.AutoMigrate(&model.UserWallet{}))
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "owner", Quota: 99999999}).Error)
	require.NoError(t, db.Create(&model.UserWallet{UserID: 1, Market: model.WalletMarketEnterprise, Quota: 10000000}).Error)
	require.NoError(t, db.Create(&model.Token{Id: 2, UserId: 1, Key: "synthetic", RemainQuota: 500000}).Error)
	// A different user's token must never become the available balance.
	require.NoError(t, db.Create(&model.Token{Id: 3, UserId: 3, Key: "other-synthetic", RemainQuota: 99999999}).Error)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/videos", nil)
	info := &relaycommon.RelayInfo{UserId: 1, TokenId: 2, WalletMarket: model.WalletMarketEnterprise}
	for _, tc := range []struct {
		err            error
		reason, source string
		available      *int
	}{
		{model.ErrInsufficientWalletQuota, "wallet_quota_insufficient", "wallet", common.GetPointer(10000000)},
		{model.ErrTokenQuotaInsufficient, "token_quota_insufficient", "token", common.GetPointer(500000)},
		{model.ErrNoActiveSubscription, "subscription_inactive", "subscription", nil},
		{model.ErrSubscriptionQuotaInsufficient, "subscription_quota_insufficient", "subscription", nil},
	} {
		response := VideoReservationTaskError(c, info, tc.err, 12000000)
		require.Equal(t, http.StatusPaymentRequired, response.StatusCode)
		require.Equal(t, "video_reservation_failed", response.Code)
		require.Equal(t, "insufficient balance for this video request", response.Message)
		details := response.Data.(*VideoReservationDetails)
		require.Equal(t, tc.reason, details.Reason)
		require.Equal(t, tc.source, details.FundingSource)
		require.Equal(t, tc.available, details.AvailableQuota)
		require.Equal(t, "CNY", details.Currency)
		require.Equal(t, 24.0, *details.RequiredAmount)
	}
	info.TokenId = 3
	details := VideoReservationTaskError(c, info, model.ErrTokenQuotaInsufficient, 100).Data.(*VideoReservationDetails)
	require.Nil(t, details.AvailableQuota)
	require.Nil(t, details.AvailableAmount)
	response := VideoReservationTaskError(c, info, errors.New("private database error"), 100)
	require.Equal(t, http.StatusServiceUnavailable, response.StatusCode)
	require.Nil(t, response.Data)
	require.NotContains(t, response.Message, "private database")
	var wallet model.UserWallet
	require.NoError(t, db.Where("user_id = ? AND market = ?", 1, model.WalletMarketEnterprise).First(&wallet).Error)
	require.Equal(t, 10000000, wallet.Quota, "diagnostics must not mutate funds")
}
