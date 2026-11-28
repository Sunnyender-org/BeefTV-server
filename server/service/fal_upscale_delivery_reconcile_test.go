package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func historicalUpscaleFixture(t *testing.T) (func(string, time.Duration) *model.Task, *atomic.Int32) {
	t.Helper()
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
	base := seedUpscaleDeliveryTask(t, "image")
	base.Status = model.TaskStatusFailure
	require.NoError(t, base.Update())
	var ids []int64
	t.Cleanup(func() {
		model.DB.Where("task_id IN ?", ids).Delete(&model.ImageTransfer{})
		model.DB.Where("task_id IN ?", ids).Delete(&model.VideoDelivery{})
	})
	calls := &atomic.Int32{}
	previous := http.DefaultTransport
	http.DefaultTransport = falInvoiceFixtureTransport(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, errors.New("historical discovery must not use network")
	})
	t.Cleanup(func() { http.DefaultTransport = previous })
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		calls.Add(1)
		return nil
	}
	return func(media string, age time.Duration) *model.Task {
		t.Helper()
		task := *base
		// Deliberate gaps exercise keyset discovery rather than ID arithmetic.
		task.ID = base.ID + int64(10*(len(ids)+1))
		task.TaskID = fmt.Sprintf("historical-upscale-%d", task.ID)
		task.Action, task.Status, task.Progress = "upscale_"+media, model.TaskStatusSuccess, "100%"
		task.FinishTime = time.Now().Add(-age).Unix()
		task.SubmitTime = task.FinishTime - 60
		task.PrivateData.ResultURL = "https://v3.fal.media/" + task.TaskID
		task.PrivateData.BillingState = model.TaskBillingSettled
		task.Data = []byte(`{"original_result":true}`)
		require.NoError(t, model.DB.Create(&task).Error)
		ids = append(ids, task.ID)
		return &task
	}, calls
}

func requireUpscaleOutboxCount(t *testing.T, task *model.Task, expected int64) {
	t.Helper()
	var rows int64
	if IsFalUpscaleImage(task) {
		require.NoError(t, model.DB.Model(&model.ImageTransfer{}).Where("task_id = ?", task.ID).Count(&rows).Error)
	} else {
		require.NoError(t, model.DB.Model(&model.VideoDelivery{}).Where("task_id = ?", task.ID).Count(&rows).Error)
	}
	require.Equal(t, expected, rows)
}

func TestFalUpscaleHistoricalDiscoveryRepairsReadOnlyPendingWithoutBilling(t *testing.T) {
	create, calls := historicalUpscaleFixture(t)
	imageTask, videoTask := create("image", 2*time.Hour), create("video", 2*time.Hour)
	imageTask.PrivateData.BillingState = "" // Missing invoice does not block storage.
	require.NoError(t, imageTask.Update())
	wallet, token, logs := atomicWalletQuota(t, imageTask, model.WalletMarketEnterprise), getTokenRemainQuota(t, imageTask.PrivateData.TokenId), countLogs(t)
	for _, task := range []*model.Task{imageTask, videoTask} {
		for i := 0; i < 2; i++ {
			receipt := FalUpscaleReceipt(context.Background(), task)
			require.Equal(t, "in_progress", receipt["status"])
			require.Equal(t, "pending", receipt["delivery_status"])
			require.Empty(t, receipt["result_url"])
		}
		requireUpscaleOutboxCount(t, task, 0)
	}
	before := time.Now().Unix()
	next, err := reconcileHistoricalFalUpscaleDeliveries(context.Background(), 0, 250)
	require.NoError(t, err)
	require.Equal(t, videoTask.ID, next)
	var imageRow model.ImageTransfer
	var videoRow model.VideoDelivery
	require.NoError(t, model.DB.Where("task_id = ?", imageTask.ID).First(&imageRow).Error)
	require.NoError(t, model.DB.Where("task_id = ?", videoTask.ID).First(&videoRow).Error)
	require.Equal(t, imageTask.FinishTime, imageRow.CreatedAt)
	require.Equal(t, imageTask.FinishTime+int64(ImageReceiptRetention/time.Second), imageRow.ExpiresAt)
	require.Equal(t, "fal-upscale:"+imageTask.TaskID, imageRow.RequestID)
	require.Equal(t, imageTask.PrivateData.ResultURL, imageRow.SourceURL)
	require.Equal(t, videoTask.PrivateData.ResultURL, videoRow.SourceURL)
	require.GreaterOrEqual(t, videoRow.Deadline, before+3600, "a historical two-hour-old result still receives its first transfer attempt")
	require.LessOrEqual(t, videoRow.Deadline, time.Now().Unix()+3600)
	for i := 0; i < 2; i++ {
		_, err = reconcileHistoricalFalUpscaleDeliveries(context.Background(), 0, 250)
		require.NoError(t, err)
	}
	var sameImage model.ImageTransfer
	var sameVideo model.VideoDelivery
	require.NoError(t, model.DB.Where("task_id = ?", imageTask.ID).First(&sameImage).Error)
	require.NoError(t, model.DB.Where("task_id = ?", videoTask.ID).First(&sameVideo).Error)
	require.Equal(t, imageRow, sameImage)
	require.Equal(t, videoRow, sameVideo)
	for _, original := range []*model.Task{imageTask, videoTask} {
		requireUpscaleOutboxCount(t, original, 1)
		stored := readTask(t, original.ID)
		require.Equal(t, original.Quota, stored.Quota)
		require.Equal(t, original.Data, stored.Data)
		require.Equal(t, original.PrivateData.BillingState, stored.PrivateData.BillingState)
		require.Equal(t, original.GetUpstreamTaskID(), stored.GetUpstreamTaskID())
		if IsFalUpscaleImage(original) {
			require.Equal(t, original.PrivateData, stored.PrivateData)
		} else {
			require.Equal(t, "pending", stored.PrivateData.VideoDeliveryState)
			stored.PrivateData.VideoDeliveryState = original.PrivateData.VideoDeliveryState
			require.Equal(t, original.PrivateData, stored.PrivateData)
		}
	}
	require.Equal(t, wallet, atomicWalletQuota(t, imageTask, model.WalletMarketEnterprise))
	require.Equal(t, token, getTokenRemainQuota(t, imageTask.PrivateData.TokenId))
	require.Equal(t, logs, countLogs(t))
	require.Zero(t, calls.Load())
}

func TestFalUpscaleHistoricalDiscoverySkipsInvalidRowsAndPagesPastGaps(t *testing.T) {
	create, calls := historicalUpscaleFixture(t)
	var rejected []*model.Task
	for _, media := range []string{"image", "video"} {
		for _, reason := range []string{"hidden", "refunded", "expired", "external", "bad_source", "future", "wrong_action", "already_failed"} {
			task := create(media, 2*time.Hour)
			switch reason {
			case "hidden":
				task.Properties.Deleted = true
			case "refunded":
				task.PrivateData.BillingState = model.TaskBillingRefunded
			case "expired":
				task.FinishTime = time.Now().Add(-ImageReceiptRetention - time.Second).Unix()
			case "external":
				task.PrivateData.ExternalVideoOutput = true
			case "bad_source":
				task.PrivateData.ResultURL = "data:image/png;base64,aW5saW5l"
			case "future":
				task.FinishTime = time.Now().Add(time.Hour).Unix()
			case "wrong_action":
				task.Action = "upscale_unknown"
			case "already_failed":
				task.PrivateData.VideoDeliveryState = "failed"
			}
			require.NoError(t, task.Update())
			rejected = append(rejected, task)
		}
	}
	goodImage, goodVideo := create("image", 3*time.Hour), create("video", 3*time.Hour)
	goodImage.FinishTime = 0 // Legacy rows can only have the original submit time.
	require.NoError(t, goodImage.Update())
	var cursor int64
	pages := 0
	for {
		next, err := reconcileHistoricalFalUpscaleDeliveries(context.Background(), cursor, 2)
		require.NoError(t, err)
		pages++
		if next == 0 {
			break
		}
		require.Greater(t, next, cursor)
		require.Less(t, pages, 20)
		cursor = next
	}
	require.Greater(t, pages, 2)
	for _, task := range rejected {
		requireUpscaleOutboxCount(t, task, 0)
		require.Equal(t, task.PrivateData, readTask(t, task.ID).PrivateData)
	}
	requireUpscaleOutboxCount(t, goodImage, 1)
	requireUpscaleOutboxCount(t, goodVideo, 1)
	var row model.ImageTransfer
	require.NoError(t, model.DB.Where("task_id = ?", goodImage.ID).First(&row).Error)
	require.Equal(t, goodImage.SubmitTime, row.CreatedAt)
	require.Equal(t, goodImage.SubmitTime+int64(ImageReceiptRetention/time.Second), row.ExpiresAt)
	require.Zero(t, calls.Load())
}

func TestFalUpscaleHistoricalDiscoveryNeverResetsExistingOutboxes(t *testing.T) {
	create, calls := historicalUpscaleFixture(t)
	for _, state := range []string{"pending", "failed", "ready", "expired", "cleanup"} {
		imageTask, videoTask := create("image", time.Hour), create("video", time.Hour)
		imageRow, err := prepareFalUpscaleImageTransfer(imageTask)
		require.NoError(t, err)
		imageRow.State, imageRow.LeaseID, imageRow.LeaseUntil = state, "image-old-lease", time.Now().Add(time.Minute).Unix()
		imageRow.ExpiresAt = time.Now().Add(-time.Hour).Unix()
		// Even a conflicting historical identity must prevent a replacement.
		imageRow.ID += "-old"
		require.NoError(t, model.DB.Create(imageRow).Error)
		videoRow := model.VideoDelivery{TaskID: videoTask.ID, ObjectKey: "transient/video/v1/old-object", State: state, Deadline: time.Now().Add(-time.Hour).Unix(), LeaseID: "video-old-lease", LeaseUntil: time.Now().Add(time.Minute).Unix(), SourceURL: videoTask.PrivateData.ResultURL}
		require.NoError(t, model.DB.Create(&videoRow).Error)
		_, err = reconcileHistoricalFalUpscaleDeliveries(context.Background(), 0, 250)
		require.NoError(t, err)
		var sameImage model.ImageTransfer
		var sameVideo model.VideoDelivery
		require.NoError(t, model.DB.Where("task_id = ?", imageTask.ID).First(&sameImage).Error)
		require.NoError(t, model.DB.Where("task_id = ?", videoTask.ID).First(&sameVideo).Error)
		require.Equal(t, *imageRow, sameImage)
		require.Equal(t, videoRow, sameVideo)
		requireUpscaleOutboxCount(t, imageTask, 1)
		requireUpscaleOutboxCount(t, videoTask, 1)
		require.Equal(t, imageTask.PrivateData, readTask(t, imageTask.ID).PrivateData)
		require.Equal(t, videoTask.PrivateData, readTask(t, videoTask.ID).PrivateData)
	}
	require.Zero(t, calls.Load())
}

func TestFalUpscaleHistoricalDiscoveryRunsInBothSchedulerModes(t *testing.T) {
	for _, imagesOnly := range []bool{false, true} {
		t.Run(fmt.Sprint(imagesOnly), func(t *testing.T) {
			create, calls := historicalUpscaleFixture(t)
			imageTask, videoTask := create("image", 2*time.Hour), create("video", 2*time.Hour)
			// The old invoice poll is already terminal, or never existed.
			require.NoError(t, model.DB.Create(&model.VideoPoll{TaskID: imageTask.ID, ChannelID: imageTask.ChannelId, Active: false}).Error)
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() {
				defer close(done)
				runVideoPollScheduler(ctx, videoPollConfig{Workers: 1, PerChannel: 1, Interval: time.Second, Timeout: time.Second, ImagesOnly: imagesOnly})
			}()
			t.Cleanup(func() { cancel(); <-done })
			require.Eventually(t, func() bool {
				var images, videos int64
				return model.DB.Model(&model.ImageTransfer{}).Where("task_id = ?", imageTask.ID).Count(&images).Error == nil && model.DB.Model(&model.VideoDelivery{}).Where("task_id = ?", videoTask.ID).Count(&videos).Error == nil && images == 1 && videos == 1
			}, 3*time.Second, 20*time.Millisecond)
			cancel()
			<-done
			require.Zero(t, calls.Load())
			var poll model.VideoPoll
			require.NoError(t, model.DB.Where("task_id = ?", imageTask.ID).First(&poll).Error)
			require.False(t, poll.Active)
		})
	}
}

func TestFalUpscaleHistoricalDiscoveryResumesAfterPartialTimeout(t *testing.T) {
	// A timeout can discard SQLite's connection; use a durable local fixture
	// so the process-global :memory: test database cannot disappear with it.
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "discovery.db")), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.ImageTransfer{}, &model.VideoDelivery{}))
	previous := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = previous
		sql, _ := db.DB()
		sql.Close()
	})
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
	var tasks []*model.Task
	for i, media := range []string{"image", "image", "video"} {
		task := &model.Task{TaskID: fmt.Sprintf("timeout-original-%d", i), Platform: constant.TaskPlatformFalUpscale, Action: "upscale_" + media, Status: model.TaskStatusSuccess, FinishTime: time.Now().Add(-2 * time.Hour).Unix(), PrivateData: model.TaskPrivateData{ResultURL: "https://v3.fal.media/original-result", BillingState: model.TaskBillingSettled}}
		require.NoError(t, db.Create(task).Error)
		tasks = append(tasks, task)
	}
	first, slow, last := tasks[0], tasks[1], tasks[2]
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	const callback = "test:fal-upscale-discovery-timeout"
	reachedSlow := false
	require.NoError(t, model.DB.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
		if task, ok := tx.Statement.Dest.(*model.Task); ok && task.ID == slow.ID {
			reachedSlow = true
			<-ctx.Done()
		}
	}))
	t.Cleanup(func() { model.DB.Callback().Query().Remove(callback) })
	next, err := reconcileHistoricalFalUpscaleDeliveries(ctx, 0, 250)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.True(t, reachedSlow)
	require.Equal(t, first.ID, next, "a partial page must retain the completed prefix")
	require.NoError(t, model.DB.Callback().Query().Remove(callback))
	requireUpscaleOutboxCount(t, first, 1)
	requireUpscaleOutboxCount(t, slow, 0)
	requireUpscaleOutboxCount(t, last, 0)
	// A query failure before reading a page must also preserve its input cursor.
	cancelled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	unchanged, err := reconcileHistoricalFalUpscaleDeliveries(cancelled, next, 250)
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, next, unchanged)
	next, err = reconcileHistoricalFalUpscaleDeliveries(context.Background(), next, 250)
	require.NoError(t, err)
	require.Equal(t, last.ID, next)
	requireUpscaleOutboxCount(t, first, 1)
	requireUpscaleOutboxCount(t, slow, 1)
	requireUpscaleOutboxCount(t, last, 1)
	next, err = reconcileHistoricalFalUpscaleDeliveries(context.Background(), next, 250)
	require.NoError(t, err)
	require.Zero(t, next, "only an empty successful page wraps to the beginning")
}
