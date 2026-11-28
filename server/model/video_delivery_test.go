package model

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func deliveryDB(t *testing.T) *gorm.DB {
	t.Helper()
	var dialector gorm.Dialector = sqlite.Open(":memory:")
	dsn := os.Getenv("VIDEO_DELIVERY_TEST_DSN")
	if dsn != "" {
		require.Contains(t, dsn, "127.0.0.1")
		require.Contains(t, dsn, "video_delivery_test")
		oldSQLite, oldMySQL, oldPG := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL
		t.Cleanup(func() { common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = oldSQLite, oldMySQL, oldPG })
		common.UsingSQLite = false
		if strings.HasPrefix(dsn, "postgres://") {
			dialector = postgres.Open(dsn)
			common.UsingPostgreSQL = true
			common.UsingMySQL = false
		} else {
			dialector = mysql.Open(dsn)
			common.UsingMySQL = true
			common.UsingPostgreSQL = false
		}
	}
	db, err := gorm.Open(dialector, &gorm.Config{})
	require.NoError(t, err)
	if dsn != "" {
		require.NoError(t, db.Migrator().DropTable(&VideoDelivery{}, &Task{}, &User{}))
	}
	sql, err := db.DB()
	require.NoError(t, err)
	sql.SetMaxOpenConns(1)
	t.Cleanup(func() { sql.Close() })
	require.NoError(t, db.AutoMigrate(&Task{}, &VideoDelivery{}))
	return db
}
func TestVideoDeliveryDurableLeaseAndFencing(t *testing.T) {
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
	db := deliveryDB(t)
	task := Task{TaskID: "video-test", Platform: constant.TaskPlatform("54"), Status: TaskStatusSuccess, UserId: 42, Quota: 123, Properties: Properties{OriginModelName: "seedance-2.0-mini"}, PrivateData: TaskPrivateData{ResultURL: "https://video.example/v.mp4", BillingState: TaskBillingSettled}}
	require.NoError(t, db.Create(&task).Error)
	require.NoError(t, enqueueVideoDelivery(db, &task))
	require.NoError(t, enqueueVideoDelivery(db, &task))
	var count int64
	require.NoError(t, db.Model(&VideoDelivery{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	now := time.Now().Unix()
	first, err := ClaimVideoDelivery(db, now)
	require.NoError(t, err)
	require.NotNil(t, first)
	absent, err := ClaimVideoDelivery(db, now)
	require.NoError(t, err)
	require.Nil(t, absent)
	// The old seven-minute lease must not admit a second writer while the
	// original worker is still retrieving or uploading a slow video.
	absent, err = ClaimVideoDelivery(db, now+421)
	require.NoError(t, err)
	require.Nil(t, absent)
	var leased VideoDelivery
	require.NoError(t, db.First(&leased, first.ID).Error)
	require.Equal(t, now+int64((VideoDeliveryAttemptTimeout+time.Minute)/time.Second), leased.LeaseUntil)
	recovered, err := ClaimVideoDelivery(db, leased.LeaseUntil+1)
	require.NoError(t, err)
	require.NotNil(t, recovered)
	require.Error(t, CompleteVideoDelivery(db, first, 12))
	require.NoError(t, CompleteVideoDelivery(db, recovered, 12))
	var got Task
	require.NoError(t, db.First(&got, task.ID).Error)
	require.Equal(t, 123, got.Quota)
	require.Equal(t, TaskBillingSettled, got.PrivateData.BillingState)
	require.Equal(t, recovered.ObjectKey, got.PrivateData.ResultObjectKey)
	require.Error(t, CompleteVideoDelivery(db, recovered, 12))
}
func TestVideoDeliveryRollbackAndFailureDoNotModifyBilling(t *testing.T) {
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
	db := deliveryDB(t)
	task := Task{TaskID: "video-rollback", Platform: constant.TaskPlatform("54"), Status: TaskStatusSuccess, Properties: Properties{OriginModelName: "seedance-2.0-mini"}, PrivateData: TaskPrivateData{ResultURL: "https://video.example/v.mp4"}}
	require.NoError(t, db.Create(&task).Error)
	tx := db.Begin()
	working := task
	require.NoError(t, enqueueVideoDelivery(tx, &working))
	require.NoError(t, tx.Rollback().Error)
	var n int64
	require.NoError(t, db.Model(&VideoDelivery{}).Count(&n).Error)
	require.Zero(t, n)
	require.NoError(t, enqueueVideoDelivery(db, &task))
	now := time.Now().Unix()
	job, err := ClaimVideoDelivery(db, now)
	require.NoError(t, err)
	require.NoError(t, RetryVideoDelivery(db, job, now, "network"))
	var saved VideoDelivery
	require.NoError(t, db.First(&saved, job.ID).Error)
	require.Equal(t, "pending", saved.State)
	require.Empty(t, saved.LeaseID)
	next, err := ClaimVideoDelivery(db, now+5)
	require.NoError(t, err)
	require.NotNil(t, next)
	require.NoError(t, RetryVideoDelivery(db, next, job.Deadline, "transfer_retry"))
	require.NoError(t, db.First(&saved, job.ID).Error)
	require.Equal(t, "failed", saved.State)
	require.Equal(t, "network", saved.LastError, "deadline transition with generic transfer_retry must preserve the real prior last_error")
}

func TestVideoDeliveryEnqueuesInTerminalBillingTransaction(t *testing.T) {
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
	db := deliveryDB(t)
	require.NoError(t, db.AutoMigrate(&User{}))
	user := User{Username: "video-owner"}
	require.NoError(t, db.Create(&user).Error)
	task := Task{TaskID: "billing-outbox", UserId: user.Id, Platform: constant.TaskPlatform("54"), Status: TaskStatusQueued, Properties: Properties{OriginModelName: "seedance-2.0-mini"}, PrivateData: TaskPrivateData{WalletMarket: WalletMarketDomestic}}
	require.NoError(t, db.Create(&task).Error)
	finish := task
	finish.Status = TaskStatusSuccess
	finish.PrivateData.ResultURL = "https://video.example/v.mp4"
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		result, err := CompleteTaskBillingWithDB(tx, &finish, TaskStatusQueued, 0, false)
		if err == nil {
			require.True(t, result.Won)
		}
		return err
	}))
	var jobs int64
	require.NoError(t, db.Model(&VideoDelivery{}).Count(&jobs).Error)
	require.EqualValues(t, 1, jobs)
	var committed Task
	require.NoError(t, db.First(&committed, task.ID).Error)
	require.Equal(t, TaskBillingSettled, committed.PrivateData.BillingState)
	task2 := task
	task2.ID = 0
	task2.TaskID = "billing-outbox-failure"
	require.NoError(t, db.Create(&task2).Error)
	require.NoError(t, db.Migrator().DropTable(&VideoDelivery{}))
	fail := task2
	fail.Status = TaskStatusSuccess
	fail.PrivateData.ResultURL = "https://video.example/v.mp4"
	require.Error(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := CompleteTaskBillingWithDB(tx, &fail, TaskStatusQueued, 0, false)
		return err
	}))
	var unchanged Task
	require.NoError(t, db.First(&unchanged, task2.ID).Error)
	require.EqualValues(t, TaskStatusQueued, unchanged.Status)
	require.Empty(t, unchanged.PrivateData.BillingState)
}

func TestVideoDeliveryHideSchedulesDurableCleanupAndFencesUpload(t *testing.T) {
	db := deliveryDB(t)
	old := DB
	DB = db
	defer func() { DB = old }()
	task := Task{TaskID: "hide-upload", UserId: 42, Status: TaskStatusSuccess, PrivateData: TaskPrivateData{BillingState: TaskBillingSettled, VideoDeliveryState: "pending"}, Quota: 99}
	require.NoError(t, db.Create(&task).Error)
	row := VideoDelivery{TaskID: task.ID, State: "pending", ObjectKey: "transient/video/v1/" + strings.Repeat("2", 32), SourceURL: "https://video.example/x", Deadline: time.Now().Unix() + 60}
	require.NoError(t, db.Create(&row).Error)
	now := time.Now().Unix()
	oldLease, err := ClaimVideoDelivery(db, now)
	require.NoError(t, err)
	won, err := task.HideTaskResult()
	require.NoError(t, err)
	require.True(t, won)
	require.ErrorIs(t, CompleteVideoDelivery(db, oldLease, 12), ErrVideoDeliveryUnavailable)
	var saved VideoDelivery
	require.NoError(t, db.First(&saved, row.ID).Error)
	require.Equal(t, "cleanup", saved.State)
	require.Empty(t, saved.SourceURL)
	noJob, err := ClaimVideoDelivery(db, now)
	require.NoError(t, err)
	require.Nil(t, noJob)
	require.GreaterOrEqual(t, saved.NextAttempt, now+int64(videoDeliveryLeaseDuration/time.Second))
	noJob, err = ClaimVideoDelivery(db, saved.NextAttempt-1)
	require.NoError(t, err)
	require.Nil(t, noJob, "cleanup must wait for the original upload to stop")
	cleanupAt := saved.NextAttempt
	cleanup, err := ClaimVideoDelivery(db, cleanupAt)
	require.NoError(t, err)
	require.NotNil(t, cleanup)
	require.NoError(t, RetryVideoDelivery(db, cleanup, cleanupAt, "cleanup_retry"))
	cleanup, err = ClaimVideoDelivery(db, cleanupAt+40)
	require.NoError(t, err)
	require.NoError(t, CancelVideoDelivery(db, cleanup))
	require.NoError(t, db.First(&saved, row.ID).Error)
	require.Equal(t, "cancelled", saved.State)
	var latest Task
	require.NoError(t, db.First(&latest, task.ID).Error)
	require.Equal(t, 99, latest.Quota)
	require.Equal(t, TaskBillingSettled, latest.PrivateData.BillingState)
}

func TestVideoDeliveryResolvesProtectedSourcesThroughOriginalTask(t *testing.T) {
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
	db := deliveryDB(t)
	for i, source := range []string{"https://video.example/v1/videos/task/content", "https://127.0.0.1/x", "https://video.example@evil.test/x", "http://video.example/x"} {
		task := Task{TaskID: fmt.Sprint("bad-source-", i), Platform: DoubaoVideoTaskPlatform(), Status: TaskStatusSuccess, Properties: Properties{OriginModelName: "seedance-2.0-mini"}, PrivateData: TaskPrivateData{ResultURL: source}}
		require.NoError(t, db.Create(&task).Error)
		require.NoError(t, enqueueVideoDelivery(db, &task))
		require.Equal(t, "pending", task.PrivateData.VideoDeliveryState)
		var job VideoDelivery
		require.NoError(t, db.Where("task_id = ?", task.ID).First(&job).Error)
		require.Empty(t, job.SourceURL)
	}
	var n int64
	require.NoError(t, db.Model(&VideoDelivery{}).Where("state = ?", "pending").Count(&n).Error)
	require.EqualValues(t, 4, n)
}

func TestVideoInvalidSourceRestoresStoredEvidenceWithoutRegeneration(t *testing.T) {
	db := deliveryDB(t)
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
	task := Task{TaskID: "delivery-restore", Platform: DoubaoVideoTaskPlatform(), Status: TaskStatusSuccess, Quota: 2725989, Properties: Properties{OriginModelName: "seedance-2.5"}, PrivateData: TaskPrivateData{ResultURL: "https://new.video.example/original.mp4", UpstreamTaskID: "provider-original", BillingState: TaskBillingSettled}}
	task.Data = []byte(`{"content":{"video_url":"https://new.video.example/original.mp4"}}`)
	require.NoError(t, db.Create(&task).Error)
	// Reproduce a persisted failure from the former hostname allowlist.
	task.PrivateData.ResultURL = ""
	task.PrivateData.VideoDeliveryState = "failed"
	require.NoError(t, db.Model(&Task{}).Where("id = ?", task.ID).Update("private_data", task.PrivateData).Error)
	job := VideoDelivery{TaskID: task.ID, State: "failed", LastError: "invalid_source", ObjectKey: "transient/video/v1/" + strings.Repeat("a", 32)}
	require.NoError(t, db.Create(&job).Error)
	originalKey := job.ObjectKey
	state, err := RetryFailedVideoDelivery(db, task.TaskID)
	require.NoError(t, err)
	require.Equal(t, "pending", state)
	state, err = RetryFailedVideoDelivery(db, task.TaskID)
	require.NoError(t, err)
	require.Equal(t, "pending", state, "repeat recovery must not create another job")
	claim, err := ClaimVideoDelivery(db, time.Now().Unix())
	require.NoError(t, err)
	require.NotNil(t, claim)
	require.Equal(t, "https://new.video.example/original.mp4", claim.SourceURL)
	require.Equal(t, originalKey, claim.ObjectKey)
	require.NoError(t, CompleteVideoDelivery(db, claim, 2625384))
	var current Task
	require.NoError(t, db.First(&current, task.ID).Error)
	require.Equal(t, task.Quota, current.Quota)
	require.Equal(t, TaskBillingSettled, current.PrivateData.BillingState)
	require.Equal(t, "provider-original", current.PrivateData.UpstreamTaskID)
	require.Equal(t, "ready", current.PrivateData.VideoDeliveryState)
	state, err = RetryFailedVideoDelivery(db, task.TaskID)
	require.NoError(t, err)
	require.Equal(t, "ready", state)
	var n int64
	require.NoError(t, db.Model(&VideoDelivery{}).Count(&n).Error)
	require.EqualValues(t, 1, n)
}

func TestVideoDeliveryRecoveryRejectsUnsafeStates(t *testing.T) {
	for _, scenario := range []string{"deleted", "generation_failed", "leased", "cleanup", "external", "object_exists", "private_source"} {
		t.Run(scenario, func(t *testing.T) {
			db := deliveryDB(t)
			task := Task{TaskID: "recovery-negative", Platform: DoubaoVideoTaskPlatform(), Status: TaskStatusSuccess, PrivateData: TaskPrivateData{VideoDeliveryState: "failed", BillingState: TaskBillingSettled}, Data: []byte(`{"content":{"video_url":"https://video.example/video.mp4"}}`)}
			job := VideoDelivery{State: "failed", LastError: "invalid_source", ObjectKey: "original-key"}
			switch scenario {
			case "deleted":
				task.Properties.Deleted = true
			case "generation_failed":
				task.Status = TaskStatusFailure
			case "leased":
				job.LeaseUntil = time.Now().Unix() + 100
			case "cleanup":
				job.State = "cleanup"
			case "external":
				task.PrivateData.ExternalVideoOutput = true
			case "object_exists":
				task.PrivateData.ResultObjectKey = "already-saved"
			case "private_source":
				task.Data = []byte(`{"content":{"video_url":"https://127.0.0.1/video.mp4"}}`)
			}
			require.NoError(t, db.Create(&task).Error)
			job.TaskID = task.ID
			require.NoError(t, db.Create(&job).Error)
			_, err := RetryFailedVideoDelivery(db, task.TaskID)
			require.Error(t, err)
			var after VideoDelivery
			require.NoError(t, db.First(&after, job.ID).Error)
			require.Equal(t, job.State, after.State)
			require.Equal(t, job.SourceURL, after.SourceURL)
		})
	}
}

func TestVideoDeliveryAcceptsProviderDomainsWithoutConfiguration(t *testing.T) {
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
	// Stale deployment configuration must not re-enable the old allowlist.
	t.Setenv("VIDEO_SOURCE_HOSTS", "obsolete.example")
	db := deliveryDB(t)
	for i, host := range []string{"ark-acg-cn-beijing.tos-cn-beijing.volces.com", "media-assets-1250000001.cos.accelerate.myqcloud.com", "media-assets-1250000001.cos.ap-guangzhou.myqcloud.com", "new-provider-cdn.example"} {
		source := "https://" + host + "/video.mp4?signature=fixture"
		require.True(t, allowedDeliverySource(source))
		task := Task{TaskID: fmt.Sprint("provider-domain-", i), Platform: DoubaoVideoTaskPlatform(), Status: TaskStatusSuccess, Properties: Properties{OriginModelName: "seedance-2.0"}, PrivateData: TaskPrivateData{ResultURL: source}}
		require.NoError(t, db.Create(&task).Error)
		require.NoError(t, enqueueVideoDelivery(db, &task))
		require.Equal(t, "pending", task.PrivateData.VideoDeliveryState)
		var job VideoDelivery
		require.NoError(t, db.Where("task_id = ?", task.ID).First(&job).Error)
		require.Equal(t, source, job.SourceURL)
	}
}

func TestVideoDeliverySourceURLGuards(t *testing.T) {
	for _, source := range []string{"http://cdn.example/video.mp4", "https://user@cdn.example/v.mp4", "https://cdn.example:8443/v.mp4", "https://cdn.example/v.mp4#fragment", "https://cdn.example/v1/videos/task/content", "https://cdn.example/%76%31/videos/task/content", "https://127.0.0.1/x", "https://127.1/x", "https://2130706433/x", "https://0x7f000001/x", "https://[::1]/x", "https://10.0.0.1/x", "https://169.254.169.254/x", "https://localhost/x", "https://storage.localhost/x", "https://storage.local/x", "https://metadata.google.internal/x", "https://storage.lan/x", "https://storage.home/x", "https:///x", "not-a-url"} {
		require.False(t, allowedDeliverySource(source), source)
	}
}
