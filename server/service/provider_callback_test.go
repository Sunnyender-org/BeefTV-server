package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestProviderCallbackParseAllEnvelopes(t *testing.T) {
	cases := []struct {
		name      string
		body      string
		upstream  string
		status    string
		ctxToken  string
		challenge string
		eventType string
	}{
		{
			name:     "volcengine_byteplus",
			body:     `{"id":"cgt-2026-abc","status":"succeeded","object":"video.generation"}`,
			upstream: "cgt-2026-abc",
			status:   "succeeded",
		},
		{
			name:     "kling_nested_data",
			body:     `{"code":0,"message":"ok","data":{"task_id":"kling-task-9","task_status":"succeed"}}`,
			upstream: "kling-task-9",
			status:   "succeed",
		},
		{
			name:     "vidu_state",
			body:     `{"task_id":"vidu-task-3","state":"success"}`,
			upstream: "vidu-task-3",
			status:   "success",
		},
		{
			name:     "hailuo_numeric_task_id",
			body:     `{"task_id":987654321,"status":"Success"}`,
			upstream: "987654321",
			status:   "Success",
		},
		{
			name:      "minimax_challenge_handshake",
			body:      `{"challenge":"mm-verify-token-42"}`,
			challenge: "mm-verify-token-42",
		},
		{
			name:     "fal_queue_webhook",
			body:     `{"request_id":"fal-req-77","status":"OK","payload":{"video":{"url":"https://fal.media/out.mp4"}}}`,
			upstream: "fal-req-77",
			status:   "OK",
		},
		{
			name:      "vod_aigc_video_complete_push_without_event_handle",
			body:      `{"EventType":"AigcVideoTaskComplete","AigcVideoCompleteEvent":{"TaskId":"1400000001-AigcVideoTask-abc","Status":"FINISH","SessionContext":"beefapi:v1:task_1:0:sig"}}`,
			upstream:  "1400000001-AigcVideoTask-abc",
			status:    "FINISH",
			ctxToken:  "beefapi:v1:task_1:0:sig",
			eventType: "AigcVideoTaskComplete",
		},
		{
			name:      "vod_aigc_image_complete_push_without_event_handle",
			body:      `{"EventType":"AigcImageTaskComplete","AigcImageCompleteEvent":{"TaskId":"1400000001-AigcImageTask-xyz","Status":"FINISH","SessionContext":"beefapi:v1:task_img:0:sig"}}`,
			upstream:  "1400000001-AigcImageTask-xyz",
			status:    "FINISH",
			ctxToken:  "beefapi:v1:task_img:0:sig",
			eventType: "AigcImageTaskComplete",
		},
		{
			name:      "vod_scene_aigc_image_complete_event",
			body:      `{"EventType":"SceneAigcImageCompleteEvent","SceneAigcImageCompleteEvent":{"TaskId":"1400000001-SceneAigcImage-1","Status":"FINISH","SessionContext":"ctx-scene"}}`,
			upstream:  "1400000001-SceneAigcImage-1",
			status:    "FINISH",
			ctxToken:  "ctx-scene",
			eventType: "SceneAigcImageCompleteEvent",
		},
		{
			name:      "vod_process_media_by_mps_complete_event",
			body:      `{"EventType":"ProcessMediaByMPSComplete","ProcessMediaByMPSCompleteEvent":{"TaskId":"1400000001-MPS-9","Status":"FINISH"}}`,
			upstream:  "1400000001-MPS-9",
			status:    "FINISH",
			eventType: "ProcessMediaByMPSComplete",
		},
		{
			name:      "mps_workflow_task_event_sdk_envelope",
			body:      `{"EventType":"WorkflowTask","SessionContext":"beefapi:v1:task_mps:0:sig","WorkflowTaskEvent":{"TaskId":"mps-wf-88","Status":"FINISH"}}`,
			upstream:  "mps-wf-88",
			status:    "FINISH",
			ctxToken:  "beefapi:v1:task_mps:0:sig",
			eventType: "WorkflowTask",
		},
		{
			name:      "mps_schedule_task_event_sdk_envelope",
			body:      `{"EventType":"ScheduleTask","SessionContext":"beefapi:v1:task_sched:0:sig","ScheduleTaskEvent":{"TaskId":"mps-sched-99","Status":"FINISH"}}`,
			upstream:  "mps-sched-99",
			status:    "FINISH",
			ctxToken:  "beefapi:v1:task_sched:0:sig",
			eventType: "ScheduleTask",
		},
		{
			name:      "multi_object_selects_only_declared_event_type",
			body:      `{"EventType":"AigcImageTaskComplete","AigcVideoCompleteEvent":{"TaskId":"wrong-video-id","Status":"PROCESSING","SessionContext":"wrong-ctx"},"AigcImageCompleteEvent":{"TaskId":"right-image-id","Status":"FINISH","SessionContext":"right-ctx"}}`,
			upstream:  "right-image-id",
			status:    "FINISH",
			ctxToken:  "right-ctx",
			eventType: "AigcImageTaskComplete",
		},
		{
			name:      "vod_aigc_video_complete_legacy_task_key",
			body:      `{"EventType":"AigcVideoTaskComplete","AigcVideoTask":{"TaskId":"vod-vid-1","Status":"FINISH","SessionContext":"beefapi:v1:task_1:0:sig"}}`,
			upstream:  "vod-vid-1",
			status:    "FINISH",
			ctxToken:  "beefapi:v1:task_1:0:sig",
			eventType: "AigcVideoTaskComplete",
		},
		{
			name:      "vod_aigc_image_complete_legacy_task_key",
			body:      `{"EventType":"AigcImageTaskComplete","AigcImageTask":{"TaskId":"vod-img-2","Status":"FINISH","SessionContext":"ctx-img"}}`,
			upstream:  "vod-img-2",
			status:    "FINISH",
			ctxToken:  "ctx-img",
			eventType: "AigcImageTaskComplete",
		},
		{
			name:      "vod_procedure_changed",
			body:      `{"EventType":"ProcedureStateChanged","ProcedureStateChangeEvent":{"TaskId":"vod-proc-3","Status":"FINISH","SessionContext":"ctx-proc"}}`,
			upstream:  "vod-proc-3",
			status:    "FINISH",
			ctxToken:  "ctx-proc",
			eventType: "ProcedureStateChanged",
		},
		{
			name:      "vod_non_task_event",
			body:      `{"EventType":"UploadMediaComplete","UploadMediaCompleteEvent":{"FileId":"file-1"}}`,
			eventType: "UploadMediaComplete",
		},
		{
			name:     "mps_workflow_task",
			body:     `{"WorkflowTask":{"TaskId":"mps-wf-8","Status":"FINISH"},"SessionContext":"ctx-mps"}`,
			upstream: "mps-wf-8",
			status:   "FINISH",
			ctxToken: "ctx-mps",
		},
		{
			name:     "untyped_vod_process_media_by_mps_complete_event",
			body:     `{"ProcessMediaByMPSCompleteEvent":{"TaskId":"untyped-mps-1","Status":"FINISH"}}`,
			upstream: "untyped-mps-1",
			status:   "FINISH",
		},
		{
			name:     "untyped_vod_scene_aigc_image_complete_event",
			body:     `{"SceneAigcImageCompleteEvent":{"TaskId":"untyped-scene-1","Status":"FINISH","SessionContext":"ctx-untyped-scene"}}`,
			upstream: "untyped-scene-1",
			status:   "FINISH",
			ctxToken: "ctx-untyped-scene",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev, err := ParseProviderCallbackPayload([]byte(tc.body))
			require.NoError(t, err)
			require.Equal(t, tc.upstream, ev.UpstreamID)
			require.Equal(t, tc.status, ev.Status)
			require.Equal(t, tc.ctxToken, ev.SessionContext)
			require.Equal(t, tc.challenge, ev.Challenge)
			require.Equal(t, tc.eventType, ev.EventType)
		})
	}

	_, err := ParseProviderCallbackPayload([]byte(`not-json`))
	require.Error(t, err)
	require.True(t, IsActionableProviderCallbackEventType("AigcVideoTaskComplete"))
	require.True(t, IsActionableProviderCallbackEventType("AigcImageTaskComplete"))
	require.True(t, IsActionableProviderCallbackEventType("ProcessMediaByMPSComplete"))
	require.True(t, IsActionableProviderCallbackEventType("ScheduleTask"))
	require.False(t, IsActionableProviderCallbackEventType("UploadMediaComplete"))
	require.False(t, IsActionableProviderCallbackEventType("AigcAudioTaskComplete"))
	require.False(t, IsActionableProviderCallbackEventType("WorkflowStateChanged"))
}

func TestProviderCallbackSignedSessionContextAndRouteSignature(t *testing.T) {
	t.Cleanup(SetVideoCallbackSigningKeyForTest("provider-callback-test-key"))
	t.Setenv(videoCallbackBaseURLEnv, "https://callback.beefapi.test")

	ctx0 := SignedTaskCallbackContext("task_vod_001", 0)
	require.True(t, strings.HasPrefix(ctx0, TaskCallbackContextPrefix+"task_vod_001:0:"))
	taskID, attempt, ok := ParseSignedTaskCallbackContext(ctx0)
	require.True(t, ok)
	require.Equal(t, "task_vod_001", taskID)
	require.Equal(t, 0, attempt)

	ctx2 := SignedTaskCallbackContext("task_vod_001", 2)
	taskID, attempt, ok = ParseSignedTaskCallbackContext(ctx2)
	require.True(t, ok)
	require.Equal(t, "task_vod_001", taskID)
	require.Equal(t, 2, attempt)

	// Tampered task ID, attempt, or signature must fail verification.
	_, _, ok = ParseSignedTaskCallbackContext(strings.Replace(ctx2, ":2:", ":1:", 1))
	require.False(t, ok)
	_, _, ok = ParseSignedTaskCallbackContext(strings.Replace(ctx2, "task_vod_001", "task_vod_002", 1))
	require.False(t, ok)
	_, _, ok = ParseSignedTaskCallbackContext(ctx2 + "x")
	require.False(t, ok)

	vodURL := ProviderCallbackURL("vod")
	require.True(t, strings.HasPrefix(vodURL, "https://callback.beefapi.test/api/task/provider_callback/vod?sig="), vodURL)
	sig := strings.TrimPrefix(vodURL, "https://callback.beefapi.test/api/task/provider_callback/vod?sig=")
	require.True(t, VerifyProviderCallbackRouteSignature("vod", sig))
	require.True(t, VerifyProviderCallbackRouteSignature("VOD", sig))
	require.False(t, VerifyProviderCallbackRouteSignature("mps", sig))
	require.False(t, VerifyProviderCallbackRouteSignature("vod", sig+"tamper"))

	// VideoBatchItemPayload rewrites VOD SessionContext without adding bogus callback_url.
	frozenVOD := []byte(`{"SubAppId":123,"ModelName":"wand-vega-video","SessionId":"task_vod_001","SessionContext":"` + ctx0 + `"}`)
	rewritten := VideoBatchItemPayload(frozenVOD, "task_vod_002")
	var decoded map[string]any
	require.NoError(t, common.Unmarshal(rewritten, &decoded))
	require.NotContains(t, decoded, "callback_url")
	require.Equal(t, SignedTaskCallbackContext("task_vod_002", 0), decoded["SessionContext"])
}

func setupIsolatedPollSchedulerTest(t *testing.T) {
	t.Helper()
	prevDB, prevLogDB := model.DB, model.LOG_DB
	oldCache := common.MemoryCacheEnabled
	oldAdaptor := GetTaskAdaptorFunc
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.Task{},
		&model.User{},
		&model.Token{},
		&model.Log{},
		&model.Channel{},
		&model.UserSubscription{},
		&model.UsageBillingReceipt{},
		&model.AnalyticsUserAttribution{},
		&model.Midjourney{},
		&model.VideoPoll{},
		&model.VideoPollChannel{},
	))
	model.DB = db
	model.LOG_DB = db
	common.MemoryCacheEnabled = false
	t.Cleanup(func() {
		model.DB = prevDB
		model.LOG_DB = prevLogDB
		common.MemoryCacheEnabled = oldCache
		GetTaskAdaptorFunc = oldAdaptor
		ResetChannelCallbackStateForTest()
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	ResetChannelCallbackStateForTest()
}

func TestVideoPollAdaptiveIntervalAndImmediateCallbackWakeup(t *testing.T) {
	setupIsolatedPollSchedulerTest(t)

	seedSchedulerTask(t, 11, "no-cb-task", "https://example.invalid")
	seedSchedulerTask(t, 12, "live-cb-task", "https://example.invalid")
	MarkChannelCallbackObserved(12, time.Now())

	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &schedulerTestAdaptor{
			fetch: func(context.Context, string) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			},
		}
	}
	ctx := context.Background()
	_, err := model.DiscoverVideoPolls(ctx, 0, 10)
	require.NoError(t, err)

	cfg := videoPollConfig{
		Workers:          4,
		PerChannel:       2,
		Interval:         5 * time.Second,
		CallbackInterval: 15 * time.Second,
		Timeout:          time.Second,
		Spacing:          time.Millisecond,
	}

	now := time.Now().UnixMilli()
	jobNoCB, err := model.ClaimVideoPoll(ctx, 11, now, time.Minute, 8, 4, time.Millisecond)
	require.NoError(t, err)
	require.NotNil(t, jobNoCB)
	executeVideoPoll(ctx, cfg, *jobNoCB)

	jobLiveCB, err := model.ClaimVideoPoll(ctx, 12, now, time.Minute, 8, 4, time.Millisecond)
	require.NoError(t, err)
	require.NotNil(t, jobLiveCB)
	executeVideoPoll(ctx, cfg, *jobLiveCB)

	var pollNoCB, pollLiveCB model.VideoPoll
	require.NoError(t, model.DB.First(&pollNoCB, "task_id = ?", jobNoCB.TaskID).Error)
	require.NoError(t, model.DB.First(&pollLiveCB, "task_id = ?", jobLiveCB.TaskID).Error)
	require.Less(t, pollNoCB.NextPollAt-now, int64(8000), "channels without callbacks keep fast 5s polling")
	require.GreaterOrEqual(t, pollLiveCB.NextPollAt-now, int64(15000), "channels with active callbacks relax fallback polling to >=15s")

	// Expired callback observation (>30m later) reverts to fast polling.
	require.False(t, ChannelHasRecentCallback(12, time.Now().Add(31*time.Minute)))

	// Immediate wakeup test: push poll 5 minutes out, run scheduler, then trigger AcceptVideoCallbackTask.
	require.NoError(t, model.DB.Model(&model.VideoPoll{}).Where("task_id = ?", jobLiveCB.TaskID).Update("next_poll_at", time.Now().Add(5*time.Minute).UnixMilli()).Error)
	require.NoError(t, model.DB.Model(&model.VideoPollChannel{}).Where("channel_id = ?", 12).Update("next_start_at", 0).Error)

	var wokenPolls atomic.Int32
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &schedulerTestAdaptor{
			fetch: func(context.Context, string) (*http.Response, error) {
				wokenPolls.Add(1)
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			},
		}
	}

	schedCtx, cancelSched := context.WithCancel(context.Background())
	schedDone := make(chan struct{})
	go func() {
		runVideoPollScheduler(schedCtx, cfg)
		close(schedDone)
	}()
	t.Cleanup(func() {
		cancelSched()
		<-schedDone
	})

	// Let scheduler settle into idle 1s gate first.
	time.Sleep(60 * time.Millisecond)
	require.Zero(t, wokenPolls.Load())

	_, attached, err := AcceptVideoCallbackTask(context.Background(), "live-cb-task", "live-cb-task")
	require.NoError(t, err)
	require.False(t, attached)

	require.Eventually(t, func() bool {
		return wokenPolls.Load() >= 1
	}, 250*time.Millisecond, 10*time.Millisecond, "callback wakeup must dispatch within <=250ms instead of waiting out 5m poll delay or 1s idle gate")

	_, wokeUnknown, err := WakeProviderCallbackByUpstreamID(context.Background(), "unknown_provider", "live-cb-task")
	require.NoError(t, err)
	require.False(t, wokeUnknown, "unsupported static-webhook provider must fail closed")
}

func TestVideoPollCrossReplicaCallbackObservationPersistsViaDatabase(t *testing.T) {
	setupIsolatedPollSchedulerTest(t)

	seedSchedulerTask(t, 15, "cross-replica-cb-task", "https://example.invalid")

	// Simulate Replica B receiving the webhook and persisting LastCallbackAt to VideoPollChannel.
	MarkChannelCallbackObserved(15, time.Now())

	// Simulate Replica A (master scheduler) starting with an empty local sync.Map.
	ResetChannelCallbackStateForTest()

	var chRow model.VideoPollChannel
	require.NoError(t, model.DB.First(&chRow, "channel_id = ?", 15).Error)
	require.Positive(t, chRow.LastCallbackAt)
	require.True(t, ChannelHasRecentCallback(15, time.Now()))

	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &schedulerTestAdaptor{
			fetch: func(context.Context, string) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			},
		}
	}
	ctx := context.Background()
	_, err := model.DiscoverVideoPolls(ctx, 0, 10)
	require.NoError(t, err)

	now := time.Now().UnixMilli()
	job, err := model.ClaimVideoPoll(ctx, 15, now, time.Minute, 8, 4, time.Millisecond)
	require.NoError(t, err)
	require.NotNil(t, job)

	executeVideoPoll(ctx, videoPollConfig{
		Workers:          4,
		PerChannel:       2,
		Interval:         5 * time.Second,
		CallbackInterval: 15 * time.Second,
		Timeout:          time.Second,
		Spacing:          time.Millisecond,
	}, *job)

	var poll model.VideoPoll
	require.NoError(t, model.DB.First(&poll, "task_id = ?", job.TaskID).Error)
	require.GreaterOrEqual(t, poll.NextPollAt-now, int64(15000), "master replica with empty local sync.Map must still read shared DB LastCallbackAt and relax to >=15s")
}

func TestVideoPollWorkerPanicContainmentReleasesLeaseAndContinues(t *testing.T) {
	setupIsolatedPollSchedulerTest(t)

	seedSchedulerTask(t, 21, "panic-task", "https://panic.example.invalid")
	seedSchedulerTask(t, 22, "healthy-task", "https://healthy.example.invalid")

	var panicCalls atomic.Int32
	var healthyPolls atomic.Int32
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &schedulerTestAdaptor{
			fetch: func(_ context.Context, base string) (*http.Response, error) {
				if base == "https://panic.example.invalid" {
					panicCalls.Add(1)
					panic("synthetic adaptor nil-pointer panic")
				}
				healthyPolls.Add(1)
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			},
		}
	}

	cfg := videoPollConfig{
		Workers:          1,
		PerChannel:       1,
		Interval:         5 * time.Second,
		CallbackInterval: 15 * time.Second,
		Timeout:          time.Second,
		Spacing:          time.Millisecond,
	}
	schedCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		runVideoPollScheduler(schedCtx, cfg)
		close(done)
	}()

	require.Eventually(t, func() bool {
		return panicCalls.Load() >= 1 && healthyPolls.Load() >= 1
	}, time.Second, 15*time.Millisecond, "panic in one worker must neither crash scheduler nor leak worker capacity")

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("runVideoPollScheduler deadlocked on shutdown after worker panic")
	}

	var panicTask model.Task
	require.NoError(t, model.DB.Where("task_id = ?", "panic-task").First(&panicTask).Error)
	var panicPoll model.VideoPoll
	require.NoError(t, model.DB.Where("task_id = ?", panicTask.ID).First(&panicPoll).Error)
	require.Equal(t, "panic", panicPoll.LastErrorCode)
	require.Empty(t, panicPoll.LeaseID)
	require.Zero(t, panicPoll.LeaseUntil)
}

func TestRedactVideoResponseBodyStripsInternalCallbackSecrets(t *testing.T) {
	restoreKey := SetVideoCallbackSigningKeyForTest("redact-test-signing-key")
	defer restoreKey()
	t.Setenv("VIDEO_CALLBACK_BASE_URL", "https://gateway.example.test")

	signedURL := VideoCallbackURL("task_secret_1")
	providerURL := ProviderCallbackURL("vod")
	signedCtx := SignedTaskCallbackContext("task_secret_1", 0)
	require.NotEmpty(t, signedURL)
	require.NotEmpty(t, providerURL)
	require.NotEmpty(t, signedCtx)

	// (a) Wrapped Response + top-level AigcVideoTask / WorkflowTask without outer Response.
	vodBody := []byte(`{"Response":{"SessionContext":"` + signedCtx + `","AigcVideoTask":{"TaskId":"vod-1","Status":"FINISH","SessionContext":"` + signedCtx + `"}}}`)
	redactedVOD := string(RedactVideoResponseBody(vodBody))
	require.NotContains(t, redactedVOD, signedCtx)
	require.NotContains(t, redactedVOD, "beefapi:v1:")
	require.Contains(t, redactedVOD, "vod-1")

	topLevelTasks := []byte(`{"AigcVideoTask":{"TaskId":"vod-top-1","SessionContext":"` + signedCtx + `","NotifyUrl":"` + providerURL + `"},"WorkflowTask":{"TaskId":"mps-top-1","session_context":"` + signedCtx + `","notify_url":"` + providerURL + `"}}`)
	redactedTop := string(RedactVideoResponseBody(topLevelTasks))
	require.NotContains(t, redactedTop, signedCtx)
	require.NotContains(t, redactedTop, providerURL)
	require.NotContains(t, redactedTop, ProviderCallbackPath)
	require.Contains(t, redactedTop, "vod-top-1")
	require.Contains(t, redactedTop, "mps-top-1")

	// (b) snake_case callback_url + camelCase callbackUrl at arbitrary array/object depth.
	arkBody := []byte(`{"id":"cgt-1","status":"succeeded","callback_url":"` + signedURL + `","data":{"items":[{"id":"item-1","callbackUrl":"` + signedURL + `"}]}}`)
	redactedArk := string(RedactVideoResponseBody(arkBody))
	require.NotContains(t, redactedArk, signedURL)
	require.NotContains(t, redactedArk, VideoCallbackPath)
	require.Contains(t, redactedArk, "cgt-1")
	require.Contains(t, redactedArk, "item-1")

	// (c) fal_webhook field and fal_webhook query parameter inside status/response URLs.
	falStatusURL := "https://queue.fal.run/fal-ai/minimax/requests/req-9/status?fal_webhook=" + url.QueryEscape(signedURL) + "&logs=1"
	falBody := []byte(`{"request_id":"req-9","status":"IN_PROGRESS","fal_webhook":"` + signedURL + `","status_url":"` + falStatusURL + `"}`)
	redactedFal := string(RedactVideoResponseBody(falBody))
	require.NotContains(t, redactedFal, "fal_webhook")
	require.NotContains(t, redactedFal, VideoCallbackPath)
	require.NotContains(t, redactedFal, url.QueryEscape(VideoCallbackPath))
	require.Contains(t, redactedFal, "https://queue.fal.run/fal-ai/minimax/requests/req-9/status?logs=1")

	// (d) updateVideoSingleTask parsedNewAPI envelope scrubs nested Task.Data before persisting.
	setupIsolatedPollSchedulerTest(t)
	seedSchedulerTask(t, 31, "newapi-upstream-1", "https://example.invalid")
	var newAPITask model.Task
	require.NoError(t, model.DB.Where("task_id = ?", "newapi-upstream-1").First(&newAPITask).Error)
	innerData := []byte(`{"id":"newapi-upstream-1","callbackUrl":"` + signedURL + `","SessionContext":"` + signedCtx + `","status_url":"` + falStatusURL + `"}`)
	envelopeBytes, err := common.Marshal(dto.TaskResponse[model.Task]{
		Code: "success",
		Data: model.Task{
			TaskID:   "newapi-upstream-1",
			Status:   model.TaskStatusInProgress,
			Progress: "40%",
			Data:     innerData,
		},
	})
	require.NoError(t, err)

	var ch model.Channel
	require.NoError(t, model.DB.First(&ch, 31).Error)
	adaptor := &schedulerTestAdaptor{
		fetch: func(context.Context, string) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(envelopeBytes)))}, nil
		},
	}
	require.NoError(t, updateVideoSingleTask(context.Background(), adaptor, &ch, "newapi-upstream-1", map[string]*model.Task{"newapi-upstream-1": &newAPITask}))

	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, newAPITask.ID).Error)
	persistedData := string(persisted.Data)
	require.NotContains(t, persistedData, signedURL)
	require.NotContains(t, persistedData, signedCtx)
	require.NotContains(t, persistedData, "fal_webhook")
	require.NotContains(t, persistedData, VideoCallbackPath)
	require.Contains(t, persistedData, "newapi-upstream-1")

	// Customer-supplied callback URLs and SessionContext remain intact.
	customerBody := []byte(`{"id":"cgt-2","status":"succeeded","callback_url":"https://customer.example/hook","SessionContext":"customer-own-context"}`)
	redactedCustomer := string(RedactVideoResponseBody(customerBody))
	require.Contains(t, redactedCustomer, "https://customer.example/hook")
	require.Contains(t, redactedCustomer, "customer-own-context")
}

func TestBytePlusIntermediateCallbacksMarkChannelAliveWithoutWastedImmediatePoll(t *testing.T) {
	setupIsolatedPollSchedulerTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoBatchItem{}, &model.VideoReconciliation{}))
	ResetChannelCallbackStateForTest()
	t.Cleanup(ResetChannelCallbackStateForTest)

	// 1. An already-accepted BytePlus task receives "queued" and "running" webhooks:
	//    it must mark the channel callback-active (relaxing idle polls to 15s) WITHOUT
	//    pulling NextPollAt forward for a wasted GET poll, then wake immediately on "succeeded".
	seedSchedulerTask(t, 452, "cgt-byteplus-accepted", "https://ark.ap-southeast.bytepluses.com")
	var accepted model.Task
	require.NoError(t, model.DB.Where("task_id = ?", "cgt-byteplus-accepted").First(&accepted).Error)
	futurePollAt := time.Now().Add(2 * time.Minute).UnixMilli()
	require.NoError(t, model.DB.Create(&model.VideoPoll{
		TaskID: accepted.ID, ChannelID: 452, NextPollAt: futurePollAt, Active: true,
	}).Error)

	for _, status := range []string{"queued", "running"} {
		ctx := model.WithVideoCallbackStatus(context.Background(), status)
		_, attached, err := AcceptVideoCallbackTask(ctx, accepted.TaskID, "cgt-byteplus-accepted")
		require.NoError(t, err)
		require.False(t, attached)
		require.True(t, ChannelHasRecentCallback(452, time.Now()))

		var poll model.VideoPoll
		require.NoError(t, model.DB.First(&poll, "task_id = ?", accepted.ID).Error)
		require.Equal(t, futurePollAt, poll.NextPollAt, "intermediate %q webhook must not trigger a redundant immediate GET poll", status)
	}

	// Terminal "succeeded" webhook immediately pulls NextPollAt to now.
	doneCtx := model.WithVideoCallbackStatus(context.Background(), "succeeded")
	_, attached, err := AcceptVideoCallbackTask(doneCtx, accepted.TaskID, "cgt-byteplus-accepted")
	require.NoError(t, err)
	require.False(t, attached)
	var wokenPoll model.VideoPoll
	require.NoError(t, model.DB.First(&wokenPoll, "task_id = ?", accepted.ID).Error)
	require.Less(t, wokenPoll.NextPollAt, futurePollAt, "terminal succeeded webhook must wake VideoPoll immediately")

	// 2. A task whose synchronous create response was lost (TaskStatusSubmitting)
	//    MUST still be rescued immediately even by an early "queued" webhook!
	submitting := &model.Task{
		TaskID:    "task_byteplus_lost_create",
		Platform:  "54",
		UserId:    1,
		ChannelId: 452,
		Quota:     200,
		Status:    model.TaskStatusSubmitting,
		Progress:  "0%",
	}
	require.NoError(t, model.DB.Create(submitting).Error)
	queuedCtx := model.WithVideoCallbackStatus(context.Background(), "queued")
	rescued, didAttach, err := AcceptVideoCallbackTask(queuedCtx, submitting.TaskID, "cgt-byteplus-rescued")
	require.NoError(t, err)
	require.True(t, didAttach)
	require.Equal(t, "cgt-byteplus-rescued", rescued.PrivateData.UpstreamTaskID)

	// 3. VOD WAITING, fal IN_QUEUE, and Vidu created are also treated as intermediate.
	for _, interStatus := range []string{"WAITING", "IN_QUEUE", "created", "NOT_START"} {
		var before model.VideoPoll
		require.NoError(t, model.DB.First(&before, "task_id = ?", accepted.ID).Error)
		farFuture := time.Now().Add(3 * time.Minute).UnixMilli()
		require.NoError(t, model.DB.Model(&model.VideoPoll{}).Where("task_id = ?", accepted.ID).Update("next_poll_at", farFuture).Error)
		interCtx := model.WithVideoCallbackStatus(context.Background(), interStatus)
		_, _, err := AcceptVideoCallbackTask(interCtx, accepted.TaskID, "cgt-byteplus-accepted")
		require.NoError(t, err)
		var after model.VideoPoll
		require.NoError(t, model.DB.First(&after, "task_id = ?", accepted.ID).Error)
		require.Equal(t, farFuture, after.NextPollAt, "intermediate status %q must not force immediate GET poll", interStatus)
	}

	// 4. Channel 455 durable sync_image lost-create response is rescued via signed SessionContext!
	imgTask := &model.Task{
		TaskID:    "task_vod_455_lost_create",
		Platform:  constant.TaskPlatformSyncImage,
		UserId:    1,
		ChannelId: 455,
		Quota:     100,
		Status:    model.TaskStatusInProgress,
		Progress:  "0%",
		PrivateData: model.TaskPrivateData{
			ImageRecovery: &model.ImageRecovery{SubAppID: 123, ModelName: "OG", OutputCount: 1},
		},
	}
	require.NoError(t, model.DB.Create(imgTask).Error)
	require.NoError(t, model.DB.Create(&model.VideoPoll{
		TaskID: imgTask.ID, ChannelID: 455, NextPollAt: time.Now().Add(5 * time.Minute).UnixMilli(), Active: true,
	}).Error)

	finishImgCtx := model.WithVideoCallbackStatus(context.Background(), "FINISH")
	rescuedImg, imgAttached, err := AcceptVideoCallbackTask(finishImgCtx, imgTask.TaskID, "vod-img-task-455")
	require.NoError(t, err)
	require.True(t, imgAttached)
	require.Equal(t, "vod-img-task-455", rescuedImg.PrivateData.UpstreamTaskID)
	var imgPoll model.VideoPoll
	require.NoError(t, model.DB.First(&imgPoll, "task_id = ?", imgTask.ID).Error)
	require.LessOrEqual(t, imgPoll.NextPollAt, time.Now().UnixMilli()+1000, "rescued VOD image task must wake VideoPoll immediately")
}
