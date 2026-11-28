package model

import (
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"sync"
	"testing"
)

func testerUser(t *testing.T) *User {
	t.Helper()
	truncateTables(t)
	require.NoError(t, DB.AutoMigrate(&GlobalTesterClaim{}, &GlobalTesterGrant{}))
	t.Cleanup(func() { DB.Exec("DELETE FROM global_tester_grants"); DB.Exec("DELETE FROM global_tester_claims") })
	u := &User{Username: common.GetUUID(), Status: common.UserStatusEnabled, Quota: 777, UsedQuota: 999}
	require.NoError(t, DB.Create(u).Error)
	require.NoError(t, DB.Create(&UserWallet{UserID: u.Id, Market: WalletMarketGlobal, Quota: 321, UsedQuota: 9 * TesterUnit}).Error)
	return u
}
func TestGlobalTesterLifecycleAndIsolation(t *testing.T) {
	u := testerUser(t)
	require.NoError(t, ApplyGlobalTester(u.Id, 1, "enroll"))
	require.NoError(t, ApplyGlobalTester(u.Id, 1, "enroll"))
	v, e := GetGlobalTester(u.Id)
	require.NoError(t, e)
	require.Equal(t, 10, v.Granted)
	require.Zero(t, v.Spent)
	for _, x := range []struct{ used, target int }{{7, 10}, {8, 10}, {24, 10}, {25, 10}, {50, 10}, {100, 10}} {
		require.NoError(t, DB.Model(&UserWallet{}).Where("user_id = ?", u.Id).Update("used_quota", (9+x.used)*TesterUnit).Error)
		require.NoError(t, ApplyGlobalTester(u.Id, 0, "settle"))
		v, e = GetGlobalTester(u.Id)
		require.NoError(t, e)
		require.Equal(t, x.target, v.Granted)
	}
	require.NoError(t, ApplyGlobalTester(u.Id, 1, "settle"))
	var domestic User
	require.NoError(t, DB.First(&domestic, u.Id).Error)
	require.Equal(t, 777, domestic.Quota)
	require.Equal(t, 999, domestic.UsedQuota)
	wallet, e := GetUserWalletForMarket(u.Id, WalletMarketGlobal)
	require.NoError(t, e)
	require.Equal(t, 321+10*TesterUnit, wallet.Quota)
	require.Len(t, v.Records, 1)
}
func TestGlobalTesterConcurrentEnrollmentAndSettlement(t *testing.T) {
	u := testerUser(t)
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- ApplyGlobalTester(u.Id, 1, "enroll") }()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		require.NoError(t, e)
	}
	v, e := GetGlobalTester(u.Id)
	require.NoError(t, e)
	require.Equal(t, 10, v.Granted)
	require.Len(t, v.Records, 1)
}
func TestGlobalTesterPauseResumeAndRollback(t *testing.T) {
	u := testerUser(t)
	require.NoError(t, ApplyGlobalTester(u.Id, 1, "enroll"))
	require.NoError(t, ApplyGlobalTester(u.Id, 1, "pause"))
	require.NoError(t, DB.Model(&UserWallet{}).Where("user_id = ?", u.Id).Update("used_quota", 59*TesterUnit).Error)
	require.NoError(t, ApplyGlobalTester(u.Id, 0, "settle"))
	v, _ := GetGlobalTester(u.Id)
	require.Equal(t, 10, v.Granted)
	require.NoError(t, ApplyGlobalTester(u.Id, 1, "resume"))
	v, e := GetGlobalTester(u.Id)
	require.NoError(t, e)
	require.Equal(t, 10, v.Granted)
	require.False(t, v.Paused)
	require.False(t, v.Pending)
}
func TestGlobalTesterInitialGrantRollback(t *testing.T) {
	u := testerUser(t)
	require.NoError(t, DB.Callback().Create().Before("gorm:create").Register("tester_fail_grant", func(tx *gorm.DB) {
		if tx.Statement.Table == "global_tester_grants" {
			tx.AddError(errors.New("injected record failure"))
		}
	}))
	t.Cleanup(func() { DB.Callback().Create().Remove("tester_fail_grant") })
	require.Error(t, ApplyGlobalTester(u.Id, 1, "enroll"))
	v, e := GetGlobalTester(u.Id)
	require.NoError(t, e)
	require.False(t, v.Enrolled)
	wallet, e := GetUserWalletForMarket(u.Id, WalletMarketGlobal)
	require.NoError(t, e)
	require.Equal(t, 321, wallet.Quota)
}
func TestGlobalTesterHistoricalGrantsRetained(t *testing.T) {
	for _, count := range []int{1, 2, 3, 4} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			u := testerUser(t)
			total := 0
			for i := 0; i < count; i++ {
				total += testerGrants[i]
				require.NoError(t, DB.Create(&GlobalTesterGrant{UserID: u.Id, Tier: i, Quota: testerGrants[i] * TesterUnit}).Error)
			}
			require.NoError(t, DB.Create(&GlobalTesterClaim{UserID: u.Id, Granted: total * TesterUnit}).Error)
			require.NoError(t, DB.Model(&UserWallet{}).Where("user_id = ?", u.Id).Updates(map[string]interface{}{"quota": total * TesterUnit, "used_quota": 100 * TesterUnit}).Error)
			for _, action := range []string{"settle", "enroll", "pause", "resume", "settle"} {
				require.NoError(t, ApplyGlobalTester(u.Id, 1, action))
			}
			v, e := GetGlobalTester(u.Id)
			require.NoError(t, e)
			require.Equal(t, total, v.Granted)
			require.Len(t, v.Records, count)
			require.False(t, v.Pending)
			wallet, e := GetUserWalletForMarket(u.Id, WalletMarketGlobal)
			require.NoError(t, e)
			require.Equal(t, total*TesterUnit, wallet.Quota)
		})
	}
}

func TestGlobalTesterInviteValidation(t *testing.T) {
	for _, u := range []string{"", DefaultTesterInvite, "https://discord.com/invite/AbC123"} {
		require.NoError(t, ValidateTesterInvite(u))
	}
	for _, u := range []string{"http://discord.gg/x", "https://evil.com/a", "https://discord.gg/", "https://discord.gg/a/b", "https://discord.gg@evil.com/x", "https://discord.gg/x?next=evil", "https://discord.gg:443/x"} {
		require.Error(t, ValidateTesterInvite(u), u)
	}
}
