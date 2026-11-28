package model

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// Uses only explicitly supplied disposable test databases, like the existing
// reservation dialect suite. The default invocation exercises local SQLite.
func TestTaskBillingExternalDialects(t *testing.T) {
	for _, test := range []struct {
		name, env string
		open      func(string) gorm.Dialector
	}{
		{"sqlite", "", nil},
		{"mysql", "BILLING_RESERVATION_TEST_MYSQL_DSN", func(dsn string) gorm.Dialector { return mysql.Open(dsn) }},
		{"postgres", "BILLING_RESERVATION_TEST_POSTGRES_DSN", func(dsn string) gorm.Dialector { return postgres.Open(dsn) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			db := DB
			if test.env != "" {
				dsn := strings.TrimSpace(os.Getenv(test.env))
				if dsn == "" {
					t.Skipf("%s not set", test.env)
				}
				var err error
				db, err = gorm.Open(test.open(dsn), &gorm.Config{})
				require.NoError(t, err)
				sqlDB, err := db.DB()
				require.NoError(t, err)
				sqlDB.SetMaxOpenConns(8)
				t.Cleanup(func() { _ = sqlDB.Close() })
			}
			previous, previousLog, redis := DB, LOG_DB, common.RedisEnabled
			previousSQLite, previousMySQL, previousPostgres := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL
			DB, LOG_DB, common.RedisEnabled = db, db, false
			common.UsingSQLite = test.name == "sqlite"
			common.UsingMySQL = test.name == "mysql"
			common.UsingPostgreSQL = test.name == "postgres"
			t.Cleanup(func() {
				DB, LOG_DB, common.RedisEnabled = previous, previousLog, redis
				common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = previousSQLite, previousMySQL, previousPostgres
			})
			require.NoError(t, db.AutoMigrate(&Task{}, &User{}, &UserWallet{}, &Token{}, &UserSubscription{}, &SubscriptionPreConsumeRecord{}))
			t.Run("global-rollback-retry-and-concurrent-replay", func(t *testing.T) {
				user, token, task := taskDialectFixture(t, db)
				callback := "test:task-token-failure"
				require.NoError(t, db.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
					if tx.Statement.Table == "tokens" {
						tx.AddError(errors.New("injected token write failure"))
					}
				}))
				task.Status = TaskStatusFailure
				_, err := CompleteTaskBilling(task, TaskStatusInProgress, 0, true)
				require.NoError(t, db.Callback().Update().Remove(callback))
				require.ErrorContains(t, err, "injected")
				var fresh Task
				require.NoError(t, db.First(&fresh, task.ID).Error)
				require.EqualValues(t, TaskStatusInProgress, fresh.Status)
				global, err := GetUserQuotaForMarket(user.Id, WalletMarketGlobal, true)
				require.NoError(t, err)
				require.Equal(t, 7000, global)
				var wg sync.WaitGroup
				wins := make(chan bool, 8)
				failures := make(chan error, 8)
				for i := 0; i < 8; i++ {
					wg.Add(1)
					go func() {
						defer wg.Done()
						copy := fresh
						copy.Status = TaskStatusFailure
						result, err := CompleteTaskBilling(&copy, TaskStatusInProgress, 0, true)
						wins <- result.Won
						failures <- err
					}()
				}
				wg.Wait()
				close(wins)
				close(failures)
				count := 0
				for won := range wins {
					if won {
						count++
					}
				}
				for err := range failures {
					require.NoError(t, err)
				}
				require.Equal(t, 1, count)
				global, err = GetUserQuotaForMarket(user.Id, WalletMarketGlobal, true)
				require.NoError(t, err)
				require.Equal(t, 10000, global)
				require.NoError(t, db.First(token, token.Id).Error)
				require.Equal(t, 10000, token.RemainQuota)
				require.NoError(t, db.First(user, user.Id).Error)
				require.Equal(t, 10000, user.Quota)
			})
			t.Run("subscription-cross-epoch", func(t *testing.T) {
				user, token, task := taskDialectFixture(t, db)
				sub := &UserSubscription{UserId: user.Id, Status: "active", AmountTotal: 10000, AmountUsed: 3000, EndTime: time.Now().Unix() + 86400}
				require.NoError(t, db.Create(sub).Error)
				requestID := fmt.Sprintf("task-epoch-%d", task.ID)
				record := &SubscriptionPreConsumeRecord{RequestId: requestID, UserId: user.Id, UserSubscriptionId: sub.Id, PreConsumed: 3000, Status: "consumed"}
				require.NoError(t, db.Create(record).Error)
				t.Cleanup(func() { db.Delete(record); db.Delete(sub) })
				task.PrivateData.WalletMarket = WalletMarketDomestic
				require.NoError(t, db.Model(token).Update("site_scope", WalletMarketDomestic).Error)
				task.PrivateData.BillingSource = "subscription"
				task.PrivateData.SubscriptionId = sub.Id
				task.PrivateData.FundingRequestID = requestID
				require.NoError(t, snapshotTaskSubscriptionPeriod(db, task))
				require.NoError(t, task.Update())
				require.NoError(t, db.Model(sub).Updates(map[string]interface{}{"reset_epoch": 1, "amount_used": 1000}).Error)
				task.Status = TaskStatusFailure
				result, err := CompleteTaskBilling(task, TaskStatusInProgress, 0, true)
				require.NoError(t, err)
				require.True(t, result.Won)
				require.Zero(t, result.AppliedDelta)
				require.NoError(t, db.First(sub, sub.Id).Error)
				require.EqualValues(t, 1000, sub.AmountUsed)
				require.NoError(t, db.First(token, token.Id).Error)
				require.Equal(t, 10000, token.RemainQuota)
			})
		})
	}
}

func taskDialectFixture(t *testing.T, db *gorm.DB) (*User, *Token, *Task) {
	t.Helper()
	suffix := fmt.Sprint(time.Now().UnixNano())
	user := &User{Username: "task-dialect-" + suffix, AffCode: "td-" + suffix, Quota: 10000, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(user).Error)
	token := &Token{UserId: user.Id, Key: "task-dialect-token-" + suffix, SiteScope: WalletMarketGlobal, RemainQuota: 7000, UsedQuota: 3000}
	require.NoError(t, db.Create(token).Error)
	wallet := &UserWallet{UserID: user.Id, Market: WalletMarketGlobal, Quota: 7000}
	require.NoError(t, db.Create(wallet).Error)
	task := &Task{TaskID: "task-dialect-" + suffix, UserId: user.Id, Quota: 3000, Status: TaskStatusInProgress,
		PrivateData: TaskPrivateData{TokenId: token.Id, BillingSource: "wallet", WalletMarket: WalletMarketGlobal}}
	require.NoError(t, task.Insert())
	t.Cleanup(func() { db.Delete(task); db.Unscoped().Delete(token); db.Delete(wallet); db.Unscoped().Delete(user) })
	return user, token, task
}
