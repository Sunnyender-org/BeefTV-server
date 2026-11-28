package service

import (
	"context"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type cleanupR2Store struct {
	loopTransferStore
	deletes atomic.Int32
}

func (s *cleanupR2Store) Delete(context.Context, string) error {
	s.deletes.Add(1)
	return nil
}

type failingCOSCleanup struct{ deletes atomic.Int32 }

func (*failingCOSCleanup) PutObject(context.Context, *s3.PutObjectInput, ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	return nil, fmt.Errorf("cleanup must not upload")
}
func (*failingCOSCleanup) HeadObject(context.Context, *s3.HeadObjectInput, ...func(*s3.Options)) (*s3.HeadObjectOutput, error) {
	return nil, fmt.Errorf("cleanup must not read metadata")
}
func (s *failingCOSCleanup) DeleteObject(context.Context, *s3.DeleteObjectInput, ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	s.deletes.Add(1)
	return nil, fmt.Errorf("temporary COS deletion failure")
}

func TestCOSCleanupFailureNeverRecreatesArchivedVideo(t *testing.T) {
	for _, deleted := range []bool{false, true} {
		t.Run(fmt.Sprintf("deleted=%t", deleted), func(t *testing.T) {
			t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
			t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "true")
			t.Setenv("VIDEO_TRANSFER_CONCURRENCY", "1")
			db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
			require.NoError(t, err)
			sql, err := db.DB()
			require.NoError(t, err)
			sql.SetMaxOpenConns(1)
			defer sql.Close()
			require.NoError(t, db.AutoMigrate(&model.Task{}, &model.VideoDelivery{}))
			oldDB, oldMaster := model.DB, common.IsMasterNode
			model.DB, common.IsMasterNode = db, true
			defer func() { model.DB, common.IsMasterNode = oldDB, oldMaster }()
			r2 := &cleanupR2Store{}
			defer SetManagedVideoObjectStoreForTest(r2)()
			cos := &failingCOSCleanup{}
			defer SetCOSVideoStoreForTest(NewCOSVideoStoreWithClients(cos, nil, "bucket"))()
			task := model.Task{TaskID: "cleanup-original", Status: model.TaskStatusSuccess, Quota: 123,
				Properties: model.Properties{Deleted: deleted}, PrivateData: model.TaskPrivateData{BillingState: model.TaskBillingSettled}}
			require.NoError(t, db.Create(&task).Error)
			key := "transient/video/v1/1234567890abcdef1234567890abcdef"
			job := model.VideoDelivery{TaskID: task.ID, State: "cleanup", COSState: "pending", ObjectKey: key,
				SourceURL: "https://bucket.tos-cn-beijing.volces.com/original.mp4", Deadline: time.Now().Unix() + 60}
			require.NoError(t, db.Create(&job).Error)
			stop := StartVideoDelivery()
			defer stop()
			require.Eventually(t, func() bool {
				var current model.VideoDelivery
				return db.First(&current, job.ID).Error == nil && current.LastError == "cleanup_retry" && current.LeaseID == ""
			}, 5*time.Second, 50*time.Millisecond)
			stop()
			require.NoError(t, db.First(&job, job.ID).Error)
			require.Equal(t, "cleanup", job.State)
			require.Equal(t, key, job.ObjectKey)
			require.Greater(t, job.NextAttempt, time.Now().Unix())
			require.EqualValues(t, 1, r2.deletes.Load())
			require.EqualValues(t, 1, cos.deletes.Load())
			require.Zero(t, r2.calls.Load(), "a cleanup failure must never transfer the source again")
			var original model.Task
			require.NoError(t, db.First(&original, task.ID).Error)
			require.Equal(t, task.PrivateData, original.PrivateData)
			require.Equal(t, task.Quota, original.Quota)
		})
	}
}

type loopTransferStore struct {
	ObjectStore
	calls   atomic.Int32
	active  atomic.Int32
	peak    atomic.Int32
	ready   sync.Map
	budgets chan time.Duration
}

func (s *loopTransferStore) PresignPut(context.Context, string, time.Duration) (string, error) {
	return "", nil
}
func (s *loopTransferStore) Head(_ context.Context, key string) (ObjectMeta, error) {
	if _, ok := s.ready.Load(key); !ok {
		return ObjectMeta{}, fmt.Errorf("object not found")
	}
	return ObjectMeta{SizeBytes: 12}, nil
}
func (s *loopTransferStore) Delete(context.Context, string) error { return nil }

func (s *loopTransferStore) TransferVideo(ctx context.Context, j *model.VideoDelivery) (int64, error) {
	if s.budgets != nil {
		if deadline, ok := ctx.Deadline(); ok {
			s.budgets <- time.Until(deadline)
		}
	}
	n := s.active.Add(1)
	defer s.active.Add(-1)
	for p := s.peak.Load(); n > p; p = s.peak.Load() {
		if s.peak.CompareAndSwap(p, n) {
			break
		}
	}
	call := s.calls.Add(1)
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-time.After(50 * time.Millisecond):
	}
	if call == 1 {
		return 0, fmt.Errorf("temporary transfer failure")
	}
	s.ready.Store(j.ObjectKey, true)
	return 12, nil
}
func TestVideoDeliveryLoopRecoversWithoutClientQueries(t *testing.T) {
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
	t.Setenv("VIDEO_TRANSFER_CONCURRENCY", "2")
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sql, err := db.DB()
	require.NoError(t, err)
	sql.SetMaxOpenConns(1)
	defer sql.Close()
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.VideoDelivery{}))
	oldDB, oldMaster := model.DB, common.IsMasterNode
	model.DB, common.IsMasterNode = db, true
	defer func() { model.DB, common.IsMasterNode = oldDB, oldMaster }()
	store := &loopTransferStore{budgets: make(chan time.Duration, 4)}
	restore := SetManagedVideoObjectStoreForTest(store)
	defer restore()
	for i := 0; i < 3; i++ {
		task := model.Task{TaskID: fmt.Sprint("loop-", i), Status: model.TaskStatusSuccess, Quota: 123, PrivateData: model.TaskPrivateData{BillingState: model.TaskBillingSettled}}
		require.NoError(t, db.Create(&task).Error)
		require.NoError(t, db.Create(&model.VideoDelivery{TaskID: task.ID, State: "pending", Deadline: time.Now().Unix() + 60, ObjectKey: fmt.Sprint("test-key-", i), SourceURL: "https://source.example/video.mp4"}).Error)
	}
	stop := StartVideoDelivery()
	defer stop()
	require.Eventually(t, func() bool {
		var n int64
		return db.Model(&model.VideoDelivery{}).Where("state = ?", "ready").Count(&n).Error == nil && n == 3
	}, 15*time.Second, 100*time.Millisecond)
	require.EqualValues(t, 4, store.calls.Load())
	for i := 0; i < 4; i++ {
		budget := <-store.budgets
		require.Greater(t, budget, 11*time.Minute, "source download must leave time for the storage upload")
		require.LessOrEqual(t, budget, model.VideoDeliveryAttemptTimeout)
	}
	require.LessOrEqual(t, store.peak.Load(), int32(2))
	var tasks []model.Task
	require.NoError(t, db.Find(&tasks).Error)
	for _, task := range tasks {
		require.Equal(t, 123, task.Quota)
		require.Equal(t, model.TaskBillingSettled, task.PrivateData.BillingState)
		require.NotEmpty(t, task.PrivateData.ResultObjectKey)
	}
}

type blockingTransferStore struct {
	loopTransferStore
	started chan struct{}
}

func (s *blockingTransferStore) waitCancel(ctx context.Context) error {
	select {
	case s.started <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return ctx.Err()
}

func (s *blockingTransferStore) TransferVideo(ctx context.Context, _ *model.VideoDelivery) (int64, error) {
	return 0, s.waitCancel(ctx)
}

func (s *blockingTransferStore) Delete(ctx context.Context, _ string) error {
	return s.waitCancel(ctx)
}

func (s *blockingTransferStore) Head(ctx context.Context, _ string) (ObjectMeta, error) {
	return ObjectMeta{}, s.waitCancel(ctx)
}

func TestVideoDeliveryStopReleasesInFlightLease(t *testing.T) {
	for _, tc := range []struct {
		name     string
		state    string
		cosState string
	}{
		{name: "pending", state: "pending"},
		{name: "cleanup", state: "cleanup"},
		{name: "ready_cos_copy", state: "ready", cosState: "pending"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
			t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "true")
			t.Setenv("VIDEO_TRANSFER_CONCURRENCY", "1")
			db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
			require.NoError(t, err)
			sql, err := db.DB()
			require.NoError(t, err)
			sql.SetMaxOpenConns(1)
			defer sql.Close()
			require.NoError(t, db.AutoMigrate(&model.Task{}, &model.VideoDelivery{}))
			oldDB, oldMaster := model.DB, common.IsMasterNode
			model.DB, common.IsMasterNode = db, true
			defer func() { model.DB, common.IsMasterNode = oldDB, oldMaster }()

			store := &blockingTransferStore{started: make(chan struct{}, 1)}
			defer SetManagedVideoObjectStoreForTest(store)()
			cos := &failingCOSCleanup{}
			defer SetCOSVideoStoreForTest(NewCOSVideoStoreWithClients(cos, nil, "bucket"))()

			key := "transient/video/v1/1234567890abcdef1234567890abcdef"
			task := model.Task{
				TaskID:      "shutdown-lease-" + tc.name,
				Status:      model.TaskStatusSuccess,
				Quota:       123,
				PrivateData: model.TaskPrivateData{BillingState: model.TaskBillingSettled, ResultObjectKey: key},
			}
			if tc.state == "pending" {
				task.PrivateData.ResultObjectKey = ""
			}
			require.NoError(t, db.Create(&task).Error)
			job := model.VideoDelivery{
				TaskID:    task.ID,
				State:     tc.state,
				COSState:  tc.cosState,
				Deadline:  time.Now().Unix() + 3600,
				ObjectKey: key,
				SourceURL: "https://source.example/video.mp4",
			}
			require.NoError(t, db.Create(&job).Error)

			stop := StartVideoDelivery()
			select {
			case <-store.started:
			case <-time.After(5 * time.Second):
				stop()
				t.Fatal("timed out waiting for video delivery worker to claim job")
			}
			stop()

			var current model.VideoDelivery
			require.NoError(t, db.First(&current, job.ID).Error)
			require.Equal(t, tc.state, current.State)
			require.Empty(t, current.LeaseID, "graceful stop must release the in-flight DB lease so replacement workers do not wait 13 minutes")
			require.Zero(t, current.LeaseUntil)
			if tc.state == "ready" {
				require.Equal(t, "pending", current.COSState)
				require.Equal(t, 1, current.COSAttempts)
			} else {
				require.Equal(t, 1, current.Attempts)
			}
		})
	}
}

func TestVideoDeliveryCompletionTimeoutStillReleasesLease(t *testing.T) {
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
	t.Setenv("VIDEO_TRANSFER_CONCURRENCY", "1")
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sql, err := db.DB()
	require.NoError(t, err)
	sql.SetMaxOpenConns(1)
	defer sql.Close()
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.VideoDelivery{}))
	oldDB, oldMaster := model.DB, common.IsMasterNode
	model.DB, common.IsMasterNode = db, true
	defer func() { model.DB, common.IsMasterNode = oldDB, oldMaster }()

	store := &loopTransferStore{}
	store.calls.Store(1) // make the first TransferVideo call succeed immediately
	defer SetManagedVideoObjectStoreForTest(store)()

	var finishCalls atomic.Int32
	oldFinishCtx := videoDeliveryFinishContext
	videoDeliveryFinishContext = func() (context.Context, context.CancelFunc) {
		if finishCalls.Add(1) == 1 {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx, func() {}
		}
		return oldFinishCtx()
	}
	defer func() { videoDeliveryFinishContext = oldFinishCtx }()

	task := model.Task{TaskID: "completion-timeout-lease", Status: model.TaskStatusSuccess, Quota: 123, PrivateData: model.TaskPrivateData{BillingState: model.TaskBillingSettled}}
	require.NoError(t, db.Create(&task).Error)
	job := model.VideoDelivery{TaskID: task.ID, State: "pending", Deadline: time.Now().Unix() + 3600, ObjectKey: "transient/video/v1/1234567890abcdef1234567890abcdef", SourceURL: "https://source.example/video.mp4"}
	require.NoError(t, db.Create(&job).Error)

	stop := StartVideoDelivery()
	defer stop()
	require.Eventually(t, func() bool {
		var current model.VideoDelivery
		return db.First(&current, job.ID).Error == nil && current.Attempts == 1 && current.LeaseID == "" && current.LeaseUntil == 0 && current.LastError == "transfer_retry"
	}, 5*time.Second, 20*time.Millisecond)
}
