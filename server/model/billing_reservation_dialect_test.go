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

func TestBillingReservationExternalDialects(t *testing.T) {
	tests := []struct {
		name       string
		dsnEnv     string
		dialector  func(string) gorm.Dialector
		usingMySQL bool
		usingPG    bool
	}{
		{
			name:       "mysql",
			dsnEnv:     "BILLING_RESERVATION_TEST_MYSQL_DSN",
			dialector:  func(dsn string) gorm.Dialector { return mysql.Open(dsn) },
			usingMySQL: true,
		},
		{
			name:      "postgres",
			dsnEnv:    "BILLING_RESERVATION_TEST_POSTGRES_DSN",
			dialector: func(dsn string) gorm.Dialector { return postgres.Open(dsn) },
			usingPG:   true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dsn := strings.TrimSpace(os.Getenv(test.dsnEnv))
			if dsn == "" {
				t.Skipf("%s not set", test.dsnEnv)
			}
			db, err := gorm.Open(test.dialector(dsn), &gorm.Config{})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(5)

			previousDB := DB
			previousLogDB := LOG_DB
			previousSQLite := common.UsingSQLite
			previousMySQL := common.UsingMySQL
			previousPostgreSQL := common.UsingPostgreSQL
			previousRedisEnabled := common.RedisEnabled
			DB = db
			LOG_DB = db
			common.UsingSQLite = false
			common.UsingMySQL = test.usingMySQL
			common.UsingPostgreSQL = test.usingPG
			common.RedisEnabled = false
			t.Cleanup(func() {
				DB = previousDB
				LOG_DB = previousLogDB
				common.UsingSQLite = previousSQLite
				common.UsingMySQL = previousMySQL
				common.UsingPostgreSQL = previousPostgreSQL
				common.RedisEnabled = previousRedisEnabled
				_ = sqlDB.Close()
			})

			require.NoError(t, db.AutoMigrate(
				&User{},
				&Token{},
				&SubscriptionPreConsumeRecord{},
				&UsageBillingReceipt{},
				&SubscriptionPlan{},
				&UserSubscription{},
				&UserSubscriptionAlertState{},
				&BillingReservation{},
				&BillingReservationAllocation{},
				&OnlineTaskBillingLedger{},
			))

			suffix := fmt.Sprintf("%s-%d", test.name, time.Now().UnixNano())
			checkCursorTurnConcurrentRefund(t, db, suffix)
			user := &User{
				Username: "billing-dialect-" + suffix,
				AffCode:  "bd-" + suffix,
				Quota:    0,
				Status:   1,
			}
			require.NoError(t, db.Create(user).Error)
			plan := &SubscriptionPlan{
				Title:            "billing dialect plan",
				DurationUnit:     SubscriptionDurationMonth,
				DurationValue:    1,
				Enabled:          true,
				TotalAmount:      100,
				QuotaResetPeriod: SubscriptionResetDaily,
			}
			require.NoError(t, db.Create(plan).Error)
			InvalidateSubscriptionPlanCache(plan.Id)
			now := time.Now().Unix()
			first := &UserSubscription{
				UserId: user.Id, PlanId: plan.Id, AmountTotal: 100, AmountUsed: 97,
				StartTime: now - 3600, EndTime: now + 86400, Status: "active",
				LastResetTime: now - 3600, NextResetTime: now + 3600,
			}
			second := &UserSubscription{
				UserId: user.Id, PlanId: plan.Id, AmountTotal: 100, AmountUsed: 96,
				StartTime: now - 3600, EndTime: now + 172800, Status: "active",
				LastResetTime: now - 3600, NextResetTime: now + 3600,
			}
			require.NoError(t, db.Create(first).Error)
			require.NoError(t, db.Create(second).Error)

			requestID := fmt.Sprintf("billing-%s-%d", test.name, time.Now().UnixNano())
			reservation, err := ReserveBillingReservation(BillingReservationRequest{
				RequestId:    requestID,
				UserId:       user.Id,
				ModelName:    "test-model",
				Preference:   "subscription_only",
				ConsumeOrder: "expires_first",
				Amount:       5,
			})
			require.NoError(t, err)
			require.Len(t, reservation.Allocations, 2)
			settled, err := SettleBillingReservation(requestID, 4)
			require.NoError(t, err)
			require.Equal(t, BillingReservationStateSettled, settled.State)
			require.EqualValues(t, 4, settled.SubscriptionSettled)

			concurrentUser := &User{
				Username: "billing-concurrent-" + suffix,
				AffCode:  "bc-" + suffix,
				Quota:    3,
				Status:   1,
			}
			require.NoError(t, db.Create(concurrentUser).Error)
			concurrentFirst := &UserSubscription{
				UserId: concurrentUser.Id, PlanId: plan.Id, AmountTotal: 100, AmountUsed: 97,
				StartTime: now - 3600, EndTime: now + 86400, Status: "active",
				LastResetTime: now - 3600, NextResetTime: now + 3600,
			}
			concurrentSecond := &UserSubscription{
				UserId: concurrentUser.Id, PlanId: plan.Id, AmountTotal: 100, AmountUsed: 98,
				StartTime: now - 3600, EndTime: now + 172800, Status: "active",
				LastResetTime: now - 3600, NextResetTime: now + 3600,
			}
			require.NoError(t, db.Create(concurrentFirst).Error)
			require.NoError(t, db.Create(concurrentSecond).Error)

			concurrentErrors := make([]error, 3)
			var waitGroup sync.WaitGroup
			waitGroup.Add(len(concurrentErrors))
			for index := range concurrentErrors {
				go func(requestIndex int) {
					defer waitGroup.Done()
					_, concurrentErrors[requestIndex] = ReserveBillingReservation(BillingReservationRequest{
						RequestId:    fmt.Sprintf("billing-%s-concurrent-%d-%d", test.name, time.Now().UnixNano(), requestIndex),
						UserId:       concurrentUser.Id,
						ModelName:    "test-model",
						Preference:   "subscription_first",
						ConsumeOrder: "expires_first",
						Amount:       4,
					})
				}(index)
			}
			waitGroup.Wait()
			successCount := 0
			insufficientCount := 0
			for _, concurrentErr := range concurrentErrors {
				switch {
				case concurrentErr == nil:
					successCount++
				case errors.Is(concurrentErr, ErrSubscriptionQuotaInsufficient):
					insufficientCount++
				default:
					require.NoError(t, concurrentErr)
				}
			}
			require.Equal(t, 2, successCount)
			require.Equal(t, 1, insufficientCount)
			require.NoError(t, db.First(concurrentFirst, concurrentFirst.Id).Error)
			require.NoError(t, db.First(concurrentSecond, concurrentSecond.Id).Error)
			require.EqualValues(t, 100, concurrentFirst.AmountUsed)
			require.EqualValues(t, 100, concurrentSecond.AmountUsed)
			require.NoError(t, db.First(concurrentUser, concurrentUser.Id).Error)
			require.Equal(t, 0, concurrentUser.Quota)
			var concurrentReservationCount int64
			require.NoError(t, db.Model(&BillingReservation{}).
				Where("user_id = ?", concurrentUser.Id).
				Count(&concurrentReservationCount).Error)
			require.EqualValues(t, 2, concurrentReservationCount)

			idempotentUser := &User{
				Username: "billing-idempotent-" + suffix,
				AffCode:  "bi-" + suffix,
				Quota:    0,
				Status:   1,
			}
			require.NoError(t, db.Create(idempotentUser).Error)
			idempotentSubscription := &UserSubscription{
				UserId: idempotentUser.Id, PlanId: plan.Id, AmountTotal: 10, AmountUsed: 0,
				StartTime: now - 3600, EndTime: now + 86400, Status: "active",
				LastResetTime: now - 3600, NextResetTime: now + 3600,
			}
			require.NoError(t, db.Create(idempotentSubscription).Error)
			idempotentRequestID := fmt.Sprintf("billing-%s-idempotent-%d", test.name, time.Now().UnixNano())
			idempotentResults := make([]*BillingReservation, 2)
			idempotentErrors := make([]error, 2)
			waitGroup.Add(len(idempotentErrors))
			for index := range idempotentErrors {
				go func(requestIndex int) {
					defer waitGroup.Done()
					idempotentResults[requestIndex], idempotentErrors[requestIndex] = ReserveBillingReservation(BillingReservationRequest{
						RequestId:    idempotentRequestID,
						UserId:       idempotentUser.Id,
						ModelName:    "test-model",
						Preference:   "subscription_only",
						ConsumeOrder: "expires_first",
						Amount:       4,
					})
				}(index)
			}
			waitGroup.Wait()
			require.NoError(t, idempotentErrors[0])
			require.NoError(t, idempotentErrors[1])
			require.Equal(t, idempotentResults[0].Id, idempotentResults[1].Id)
			require.NoError(t, db.First(idempotentSubscription, idempotentSubscription.Id).Error)
			require.EqualValues(t, 4, idempotentSubscription.AmountUsed)
			var idempotentReservationCount int64
			require.NoError(t, db.Model(&BillingReservation{}).
				Where("request_id = ?", idempotentRequestID).
				Count(&idempotentReservationCount).Error)
			require.EqualValues(t, 1, idempotentReservationCount)

			cleanupRequestID := fmt.Sprintf("billing-%s-cleanup-%d", test.name, time.Now().UnixNano())
			oldTimestamp := common.GetTimestamp() - 3600
			cleanupReservation := &BillingReservation{
				RequestId:             cleanupRequestID,
				UserId:                concurrentUser.Id,
				State:                 BillingReservationStateSettled,
				FundingSource:         "subscription",
				BillingPreference:     "subscription_first",
				SubscriptionOrder:     "expires_first",
				CandidateSnapshotJSON: "[]",
				UpdatedAt:             oldTimestamp,
			}
			require.NoError(t, db.Create(cleanupReservation).Error)
			require.NoError(t, db.Model(&BillingReservation{}).
				Where("id = ?", cleanupReservation.Id).
				Update("updated_at", oldTimestamp).Error)
			cleanupLedger := &OnlineTaskBillingLedger{
				TaskID:                      cleanupRequestID,
				UserId:                      concurrentUser.Id,
				State:                       OnlineTaskBillingStateSettled,
				FundingSource:               OnlineTaskFundingSourceSubscription,
				BillingPreference:           "subscription_first",
				BillingReservationRequestId: cleanupRequestID,
				PricingSnapshotJSON:         "{}",
				UsageLogState:               OnlineTaskUsageLogStatePending,
			}
			require.NoError(t, db.Create(cleanupLedger).Error)
			deleted, err := CleanupBillingReservations(60)
			require.NoError(t, err)
			require.EqualValues(t, 0, deleted)
			require.NoError(t, db.Model(&OnlineTaskBillingLedger{}).
				Where("id = ?", cleanupLedger.ID).
				Update("usage_log_state", OnlineTaskUsageLogStateEmitted).Error)
			deleted, err = CleanupBillingReservations(60)
			require.NoError(t, err)
			require.EqualValues(t, 1, deleted)
		})
	}
}
