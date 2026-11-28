package model

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// The batch contract leans on three database behaviours that must hold on every
// supported engine: the unique (batch_id, item_index) position, one atomic
// funding decision for the whole batch, and a capacity check that counts every
// video of the request. Dialect DSNs come from the environment; without them the
// test skips instead of pretending SQLite proves the others.
func TestVideoBatchExternalDialects(t *testing.T) {
	tests := []struct {
		name       string
		dsnEnv     string
		dialector  func(string) gorm.Dialector
		usingMySQL bool
		usingPG    bool
	}{
		{
			name:       "mysql",
			dsnEnv:     "VIDEO_BATCH_TEST_MYSQL_DSN",
			dialector:  func(dsn string) gorm.Dialector { return mysql.Open(dsn) },
			usingMySQL: true,
		},
		{
			name:      "postgres",
			dsnEnv:    "VIDEO_BATCH_TEST_POSTGRES_DSN",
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

			previousDB, previousLogDB := DB, LOG_DB
			previousSQLite, previousMySQL, previousPG := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL
			previousRedis := common.RedisEnabled
			DB, LOG_DB = db, db
			common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = false, test.usingMySQL, test.usingPG
			common.RedisEnabled = false
			t.Cleanup(func() {
				DB, LOG_DB = previousDB, previousLogDB
				common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = previousSQLite, previousMySQL, previousPG
				common.RedisEnabled = previousRedis
				_ = sqlDB.Close()
			})

			require.NoError(t, db.Migrator().DropTable(
				&VideoBatchItem{}, &VideoBatch{}, &VideoSubmission{}, &VideoAdmissionGate{},
				&Task{}, &Token{}, &UserWallet{}, &Channel{}, &User{},
			))
			require.NoError(t, db.AutoMigrate(
				&User{}, &Channel{}, &Token{}, &UserWallet{}, &Task{},
				&VideoSubmission{}, &VideoAdmissionGate{}, &VideoBatch{}, &VideoBatchItem{},
			))
			require.NoError(t, db.Create(&User{Id: 1, Username: "dialect-owner", Quota: 5000}).Error)
			require.NoError(t, db.Create(&Channel{Id: 254, Type: 63, Name: "dialect-video", Key: "dialect-provider", Status: 1}).Error)

			// 1. One position per (batch, index), enforced by the database.
			batch := VideoBatch{ID: "batch-dialect", SubmissionID: "sub-dialect", UserID: 1, Market: WalletMarketDomestic, RequestedCount: 2}
			items := []VideoBatchItem{{ItemIndex: 0, PublicTaskID: "task-zero"}, {ItemIndex: 1, PublicTaskID: "task-one"}}
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return CreateVideoBatchWithDB(tx, &batch, items) }))
			duplicate := VideoBatchItem{BatchID: batch.ID, ItemIndex: 0, PublicTaskID: "task-dup", CreatedAt: time.Now().Unix()}
			require.Error(t, db.Create(&duplicate).Error, "the same position cannot be written twice")

			// 2. A short funding source refuses the whole batch and leaves nothing.
			ctx := context.Background()
			submission := &VideoSubmission{ID: "sub-dialect-short", RequestHash: "hash", UserID: 1, TokenID: 9, Market: WalletMarketDomestic, PublicTaskID: "task-short-0"}
			token := Token{Id: 9, UserId: 1, Key: "dialect-token", Status: common.TokenStatusEnabled, SiteScope: WalletMarketDomestic, RemainQuota: 9000}
			require.NoError(t, db.Create(&token).Error)
			won, err := ClaimVideoSubmission(ctx, submission)
			require.NoError(t, err)
			require.True(t, won)
			require.NoError(t, AdmitVideoBatchSubmission(ctx, submission, 254, 2, 0, 0))

			shortTasks := dialectBatchTasks(submission.PublicTaskID, 2, 3000)
			shortItems := dialectBatchItems(shortTasks)
			shortBatch := &VideoBatch{ID: "batch-dialect-short", SubmissionID: submission.ID, RequestedCount: 2}
			err = ReserveVideoBatch(ctx, submission.ID, shortBatch, shortTasks, shortItems, "wallet_only", "")
			require.ErrorIs(t, err, ErrInsufficientWalletQuota)
			var user User
			require.NoError(t, db.First(&user, 1).Error)
			require.Equal(t, 5000, user.Quota, "a refused batch moves no money")
			var tasks, batches, storedItems int64
			require.NoError(t, db.Model(&Task{}).Count(&tasks).Error)
			require.NoError(t, db.Model(&VideoBatch{}).Where("id = ?", shortBatch.ID).Count(&batches).Error)
			require.NoError(t, db.Model(&VideoBatchItem{}).Where("batch_id = ?", shortBatch.ID).Count(&storedItems).Error)
			require.Zero(t, tasks)
			require.Zero(t, batches)
			require.Zero(t, storedItems)

			// 3. The same submission then funds both positions in one transaction.
			fundedTasks := dialectBatchTasks(submission.PublicTaskID, 2, 1000)
			fundedItems := dialectBatchItems(fundedTasks)
			fundedBatch := &VideoBatch{ID: "batch-dialect-funded", SubmissionID: submission.ID, RequestedCount: 2}
			require.NoError(t, ReserveVideoBatch(ctx, submission.ID, fundedBatch, fundedTasks, fundedItems, "wallet_only", ""))
			require.NoError(t, db.First(&user, 1).Error)
			require.Equal(t, 3000, user.Quota, "the batch is drawn once")
			var accepted int64
			require.NoError(t, db.Model(&VideoBatchItem{}).Where("batch_id = ? AND task_id > 0", fundedBatch.ID).Count(&accepted).Error)
			require.EqualValues(t, 2, accepted, "both positions point at their own task")

			// 4. Capacity counts the whole request: one free slot cannot accept two.
			full := &VideoSubmission{ID: "sub-dialect-capacity", RequestHash: "hash", UserID: 1, TokenID: 9, Market: WalletMarketDomestic, PublicTaskID: "task-cap-0"}
			won, err = ClaimVideoSubmission(ctx, full)
			require.NoError(t, err)
			require.True(t, won)
			require.ErrorIs(t, AdmitVideoBatchSubmission(ctx, full, 254, 2, 0, 0, 3), ErrVideoCapacity, "two videos do not fit in one free slot")
			require.NoError(t, AdmitVideoBatchSubmission(ctx, full, 254, 2, 0, 0, 4), "two videos fit when both slots are free")
		})
	}
}

func dialectBatchTasks(primary string, count, quota int) []*Task {
	tasks := make([]*Task, 0, count)
	for i := 0; i < count; i++ {
		public := fmt.Sprintf("task-dialect-%d", i)
		if i == 0 {
			public = primary
		}
		tasks = append(tasks, &Task{
			TaskID: public, Platform: "63", UserId: 1, ChannelId: 254, Quota: quota,
			Status: TaskStatusNotStart, SubmitTime: time.Now().Unix(), Progress: "0%",
			Properties:  Properties{OriginModelName: "seedance-2.0-fast"},
			PrivateData: TaskPrivateData{TokenId: 9, WalletMarket: WalletMarketDomestic},
		})
	}
	return tasks
}

func dialectBatchItems(tasks []*Task) []VideoBatchItem {
	items := make([]VideoBatchItem, 0, len(tasks))
	for i, task := range tasks {
		items = append(items, VideoBatchItem{ItemIndex: i, PublicTaskID: task.TaskID})
	}
	return items
}
