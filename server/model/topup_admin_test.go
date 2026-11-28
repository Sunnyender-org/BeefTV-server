package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestAdminTopUpsUserEnrichmentAndSearch(t *testing.T) {
	truncateTables(t)

	alice := User{
		Id:          9101,
		Username:    "AliceCreator",
		DisplayName: "Alice Studio",
		Email:       "alice@example.com",
		Password:    "x",
		AffCode:     "alice9101",
	}
	bob := User{
		Id:          9102,
		Username:    "BobEditor",
		DisplayName: "Bob Lab",
		Email:       "bob@example.com",
		Password:    "x",
		AffCode:     "bob9102",
	}
	require.NoError(t, DB.Create(&alice).Error)
	require.NoError(t, DB.Create(&bob).Error)

	orders := []*TopUp{
		{
			UserId:        alice.Id,
			TradeNo:       "ENT_ALICE_001",
			ProductType:   TopUpProductTypeEnterpriseCredit,
			Amount:        50,
			Money:         50,
			PaymentMethod: "wxpay",
			Status:        common.TopUpStatusSuccess,
		},
		{
			UserId:        alice.Id,
			TradeNo:       "DOM_ALICE_002",
			ProductType:   "",
			Amount:        20,
			Money:         20,
			PaymentMethod: "alipay",
			Status:        common.TopUpStatusPending,
		},
		{
			UserId:        bob.Id,
			TradeNo:       "ENT_BOB_003",
			ProductType:   TopUpProductTypeEnterpriseCredit,
			Amount:        100,
			Money:         100,
			PaymentMethod: "alipay",
			Status:        common.TopUpStatusSuccess,
		},
	}
	for _, o := range orders {
		require.NoError(t, DB.Create(o).Error)
	}

	// PopulateTopUpUsers fills username/email in batch for admin listing.
	all, total, err := GetAllTopUps(&common.PageInfo{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.EqualValues(t, 3, total)
	PopulateTopUpUsers(all)
	byTrade := map[string]*TopUp{}
	for _, item := range all {
		byTrade[item.TradeNo] = item
	}
	require.Equal(t, "AliceCreator", byTrade["ENT_ALICE_001"].Username)
	require.Equal(t, "alice@example.com", byTrade["ENT_ALICE_001"].Email)
	require.Equal(t, "BobEditor", byTrade["ENT_BOB_003"].Username)
	require.Equal(t, "bob@example.com", byTrade["ENT_BOB_003"].Email)

	// Search by username (case-insensitive) respects market scope.
	found, foundTotal, err := SearchAllTopUps("alicecreator", &common.PageInfo{Page: 1, PageSize: 10}, WalletMarketEnterprise)
	require.NoError(t, err)
	require.EqualValues(t, 1, foundTotal)
	require.Len(t, found, 1)
	require.Equal(t, "ENT_ALICE_001", found[0].TradeNo)

	// Search by email across all markets returns both of Alice's orders.
	found, foundTotal, err = SearchAllTopUps("ALICE@EXAMPLE.COM", &common.PageInfo{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.EqualValues(t, 2, foundTotal)

	// Search by numeric user_id finds Bob's order.
	found, foundTotal, err = SearchAllTopUps("9102", &common.PageInfo{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.EqualValues(t, 1, foundTotal)
	require.Equal(t, "ENT_BOB_003", found[0].TradeNo)

	// Search by trade_no (case-insensitive) respects market scope.
	found, foundTotal, err = SearchAllTopUps("dom_alice", &common.PageInfo{Page: 1, PageSize: 10}, WalletMarketEnterprise)
	require.NoError(t, err)
	require.EqualValues(t, 0, foundTotal)
	require.Empty(t, found)

	found, foundTotal, err = SearchAllTopUps("dom_alice", &common.PageInfo{Page: 1, PageSize: 10}, WalletMarketDomestic)
	require.NoError(t, err)
	require.EqualValues(t, 1, foundTotal)
	require.Equal(t, "DOM_ALICE_002", found[0].TradeNo)
}
