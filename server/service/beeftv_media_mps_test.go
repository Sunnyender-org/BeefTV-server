package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/tencentmps"
	"github.com/stretchr/testify/require"
)

type fakeMPSServerState struct {
	mu           sync.Mutex
	requests     []recordedMPSRequest
	taskDetails  map[string]map[string]any
	submitFail   bool
	submitSeq    int
	failSubmitOn int // 1-based call count to fail
	store        *mediaMockSyncStore
}

type recordedMPSRequest struct {
	Action  string
	Headers http.Header
	Body    map[string]any
}

func newFakeMPSServer(t *testing.T, store *mediaMockSyncStore) (*httptest.Server, *fakeMPSServerState) {
	t.Helper()
	state := &fakeMPSServerState{
		taskDetails: map[string]map[string]any{},
		store:       store,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		action := r.Header.Get("X-TC-Action")

		state.mu.Lock()
		state.requests = append(state.requests, recordedMPSRequest{
			Action:  action,
			Headers: r.Header.Clone(),
			Body:    body,
		})
		state.mu.Unlock()

		// Verify required TC3 headers
		if !strings.HasPrefix(r.Header.Get("Authorization"), "TC3-HMAC-SHA256 ") ||
			r.Header.Get("X-TC-Version") != tencentmps.APIVersion ||
			r.Header.Get("X-TC-Timestamp") == "" ||
			r.Header.Get("X-TC-Region") == "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"Response":{"Error":{"Code":"AuthFailure.SignatureFailure","Message":"missing TC3 headers"}}}`))
			return
		}

		switch action {
		case "EditMedia", "ProcessMedia":
			state.mu.Lock()
			state.submitSeq++
			seq := state.submitSeq
			shouldFail := state.submitFail || (state.failSubmitOn > 0 && seq == state.failSubmitOn)
			state.mu.Unlock()
			if shouldFail {
				_, _ = w.Write([]byte(`{"Response":{"RequestId":"req_fail","Error":{"Code":"FailedOperation.InvalidParameter","Message":"mock upstream reject"}}}`))
				return
			}
			taskID := fmt.Sprintf("mps-task-%d", seq)
			// Pre-populate default output paths if store is attached
			if outPath, _ := body["OutputObjectPath"].(string); outPath != "" {
				state.store.SetObject(strings.TrimPrefix(outPath, "/"), 1024)
			}
			if mp, ok := body["MediaProcessTask"].(map[string]any); ok {
				if tset, ok := mp["TranscodeTaskSet"].([]any); ok {
					for _, item := range tset {
						if m, ok := item.(map[string]any); ok {
							if op, _ := m["OutputObjectPath"].(string); op != "" {
								state.store.SetObject(strings.TrimPrefix(op, "/"), 2048)
							}
						}
					}
				}
			}
			_, _ = fmt.Fprintf(w, `{"Response":{"TaskId":%q,"RequestId":"req_%d"}}`, taskID, seq)
		case "DescribeTaskDetail":
			tid, _ := body["TaskId"].(string)
			state.mu.Lock()
			respObj, exists := state.taskDetails[tid]
			state.mu.Unlock()
			if !exists {
				_, _ = fmt.Fprintf(w, `{"Response":{"TaskType":"EditMediaTask","Status":"PROCESSING","EditMediaTask":{"TaskId":%q,"Status":"PROCESSING","Progress":50}}}`, tid)
				return
			}
			encoded, _ := json.Marshal(map[string]any{"Response": respObj})
			_, _ = w.Write(encoded)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, state
}

func setupBeefTVMediaTestEnv(t *testing.T) (*mediaMockSyncStore, *fakeMPSServerState, *model.BeefTVTeam) {
	t.Helper()
	setupCloudSyncSpacesTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserWallet{}, &model.Channel{}, &model.BeefTVMediaJob{}, &model.BeefTVMediaMonthlyUsage{}))

	prevUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500_000
	t.Cleanup(func() { common.QuotaPerUnit = prevUnit })

	// User 1 = Free, User 2 = Pro, User 3 = Studio Team Owner
	for _, u := range []model.User{
		{Id: 1, Username: "free_u", DisplayName: "Free", AffCode: "a1", Status: common.UserStatusEnabled},
		{Id: 2, Username: "pro_u", DisplayName: "Pro", AffCode: "a2", Status: common.UserStatusEnabled},
		{Id: 3, Username: "studio_u", DisplayName: "Studio", AffCode: "a3", Status: common.UserStatusEnabled},
		{Id: 4, Username: "studio_m", DisplayName: "Member", AffCode: "a4", Status: common.UserStatusEnabled},
	} {
		require.NoError(t, model.DB.Create(&u).Error)
	}
	// Grant enterprise wallet balance: User 2 = 100 CNY (50_000_000 quota)
	require.NoError(t, model.IncreaseUserQuotaForMarket(2, model.WalletMarketEnterprise, 50_000_000))

	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.FixedZone("CST", 8*3600))
	restoreNow := SetCloudSyncNowForTest(func() time.Time { return now })
	t.Cleanup(restoreNow)

	// Grant Pro to User 2
	_, err := model.AdminGrantBeefTVMembership(model.BeefTVAdminGrantParams{
		OwnerType:    model.BeefTVMembershipOwnerUser,
		UserID:       2,
		PlanCode:     model.BeefTVPlanPro,
		DurationDays: 30,
	}, now)
	require.NoError(t, err)

	// Create Studio team owned by User 3 with member User 4
	team, _, err := model.CreateBeefTVTeamForAdmin(3, "Studio Media Team", 5, 30, now)
	require.NoError(t, err)
	_, code, err := model.CreateBeefTVTeamInvite(model.BeefTVCreateInviteParams{
		TeamPublicID:     team.PublicID,
		ActorUserID:      3,
		Role:             model.BeefTVTeamRoleMember,
		CloudSyncEnabled: true,
	}, now)
	require.NoError(t, err)
	_, _, err = model.AcceptBeefTVTeamInvite(code, 4, now)
	require.NoError(t, err)
	// Fund team shared pool with 100 CNY (50_000_000 quota)
	require.NoError(t, model.DB.Model(&model.BeefTVTeam{}).Where("id = ?", team.ID).Update("quota", 50_000_000).Error)

	mockStore := newMediaMockSyncStore()
	restoreStore := SetCloudSyncStoreForTest(mockStore, &CloudSyncConfig{
		AccessMode:            CloudSyncAccessModeOpen,
		DefaultQuotaBytes:     50 << 30,
		MaxBlobBytes:          500 << 20,
		MaxCanvasesPerUser:    200,
		MaxCanvasJSONBytes:    256 << 20,
		TrashRetentionSeconds: 86400,
	})
	t.Cleanup(restoreStore)

	srv, state := newFakeMPSServer(t, mockStore)
	seedBeefTVMediaMPSChannelForTest(t, 77, srv.URL)

	return mockStore, state, team
}

func TestBeefTVMediaEntitlementIsolationAndIdempotency(t *testing.T) {
	mockStore, state, _ := setupBeefTVMediaTestEnv(t)
	ctx := context.Background()

	shaFree := makeSHA("free_vid")
	shaPro := makeSHA("pro_vid")
	require.NoError(t, uploadConfirmBlobForSpace(t, 1, "", mockStore.mockCloudSyncBlobStore, shaFree, 4096))
	require.NoError(t, uploadConfirmBlobForSpace(t, 2, "", mockStore.mockCloudSyncBlobStore, shaPro, 4096))

	// 1. Free user -> 403 web_membership_required
	qFree, err := GetBeefTVMediaQuotaForSpace(ctx, 1, "")
	require.NoError(t, err)
	require.False(t, qFree.Eligible)
	require.Equal(t, 0.0, qFree.IncludedMinutesLimit)

	_, err = CreateBeefTVMediaEditJob(ctx, 1, "", BeefTVMediaEditRequest{
		Operation: model.BeefTVMediaOpCrop,
		SHA256:    shaFree,
		StartTime: mediaFloatPtr(0),
		EndTime:   mediaFloatPtr(10),
	})
	var syncErr *CloudSyncError
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusForbidden, syncErr.HTTPStatus)
	require.Equal(t, "web_membership_required", syncErr.Code)

	// 2. Pro user referencing Free user's blob -> 403 sync_access_denied (zero cross-space SSRF)
	_, err = CreateBeefTVMediaEditJob(ctx, 2, "", BeefTVMediaEditRequest{
		Operation: model.BeefTVMediaOpCrop,
		SHA256:    shaFree,
		StartTime: mediaFloatPtr(0),
		EndTime:   mediaFloatPtr(10),
	})
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusForbidden, syncErr.HTTPStatus)

	// 3. Pro user referencing missing blob -> 404 sync_blob_not_found
	_, err = CreateBeefTVMediaEditJob(ctx, 2, "", BeefTVMediaEditRequest{
		Operation: model.BeefTVMediaOpCrop,
		SHA256:    makeSHA("nonexistent"),
		StartTime: mediaFloatPtr(0),
		EndTime:   mediaFloatPtr(10),
	})
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusNotFound, syncErr.HTTPStatus)

	// 4. Pro user compose with request_id idempotency + cross-user poll 404
	vol := 0.9
	transDur := 1.0
	spd := 1.0
	composeReq := BeefTVMediaComposeRequest{
		RequestID:  "req-compose-001",
		Quality:    model.BeefTVMediaQualityStandard,
		OutputName: "my_cut_01",
		Target: BeefTVMediaComposeTarget{
			Width: 1920, Height: 1080, Fps: 30, Codec: "h264", Container: "mp4",
		},
		Tracks: []BeefTVMediaComposeTrack{{
			Type: "video",
			Items: []BeefTVMediaComposeTrackItem{
				{
					Type:               "video",
					SHA256:             shaPro,
					Duration:           15,
					Speed:              &spd,
					Volume:             &vol,
					Transition:         "crossfade",
					TransitionDuration: &transDur,
				},
				{
					Type:     "video",
					SHA256:   shaPro,
					Duration: 15,
				},
			},
		}},
	}
	job1, err := CreateBeefTVMediaComposeJob(ctx, 2, "", composeReq)
	require.NoError(t, err)
	require.Equal(t, model.BeefTVMediaStatusProcessing, job1.Status)
	require.Equal(t, 0.5, job1.EstimatedMinutes)
	require.Equal(t, 0.5, job1.IncludedMinutesUsed)
	require.Equal(t, int64(0), job1.PreholdQuota)
	require.Len(t, state.requests, 1)
	require.Equal(t, "EditMedia", state.requests[0].Action)
	// Verify FileInfos + official ComposeConfig wire shape
	fileInfos, ok := state.requests[0].Body["FileInfos"].([]any)
	require.True(t, ok)
	require.Len(t, fileInfos, 1)
	_, hasOutputCfg := state.requests[0].Body["OutputConfig"]
	require.False(t, hasOutputCfg)

	// Replay same request_id -> returns same job, NO second MPS call, NO double charge
	jobReplay, err := CreateBeefTVMediaComposeJob(ctx, 2, "", composeReq)
	require.NoError(t, err)
	require.Equal(t, job1.JobID, jobReplay.JobID)
	require.Len(t, state.requests, 1)

	// Conflicting params with same request_id -> 409 idempotency_conflict
	composeReq.OutputName = "different_name"
	_, err = CreateBeefTVMediaComposeJob(ctx, 2, "", composeReq)
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusConflict, syncErr.HTTPStatus)
	require.Equal(t, "idempotency_conflict", syncErr.Code)

	// Cross-user job poll -> 404
	_, err = GetBeefTVMediaJobForSpace(ctx, 1, "", job1.JobID)
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusNotFound, syncErr.HTTPStatus)
}

func TestBeefTVMediaBillingOverageSettleRefundAndASR(t *testing.T) {
	mockStore, state, team := setupBeefTVMediaTestEnv(t)
	ctx := context.Background()

	shaPro := makeSHA("pro_media")
	shaTeam := makeSHA("team_media")
	require.NoError(t, uploadConfirmBlobForSpace(t, 2, "", mockStore.mockCloudSyncBlobStore, shaPro, 8192))
	require.NoError(t, uploadConfirmBlobForSpace(t, 3, team.PublicID, mockStore.mockCloudSyncBlobStore, shaTeam, 8192))

	// Seed User 2's monthly usage at 59.5 / 60.0 included minutes
	require.NoError(t, model.DB.Create(&model.BeefTVMediaMonthlyUsage{
		ScopeType:           model.BeefTVMediaScopePersonal,
		ScopeID:             2,
		UsageMonth:          "2026-12",
		IncludedMinutesUsed: 59.5,
	}).Error)

	// 1. Submit a 2-minute top_speed compose job (0.5 min included + 1.5 min overage @ ¥0.65/min = ¥0.975 = 487,500 quota)
	job, err := CreateBeefTVMediaComposeJob(ctx, 2, "", BeefTVMediaComposeRequest{
		RequestID: "req-overage-1",
		Quality:   model.BeefTVMediaQualityTopSpeed,
		Target:    BeefTVMediaComposeTarget{Width: 1280, Height: 720, Fps: 30, Codec: "h264", Container: "mp4"},
		Tracks: []BeefTVMediaComposeTrack{{
			Type: "video",
			Items: []BeefTVMediaComposeTrackItem{{
				Type:     "video",
				SHA256:   shaPro,
				Duration: 120,
			}},
		}},
	})
	require.NoError(t, err)
	require.Equal(t, 0.5, job.IncludedMinutesUsed)
	require.Equal(t, int64(487_500), job.PreholdQuota)

	walletAfterPrehold, err := model.GetUserWalletForMarket(2, model.WalletMarketEnterprise)
	require.NoError(t, err)
	require.Equal(t, 50_000_000-487_500, walletAfterPrehold.Quota)

	// 2. MPS reports completion with actual duration 60s (1.0 min -> 0.5 included + 0.5 overage = ¥0.325 = 162,500 quota -> 325,000 refunded)
	state.mu.Lock()
	mpsID := state.requests[0].Body["SessionId"].(string)
	_ = mpsID
	outPath := fmt.Sprintf("/sync/mps-out/v1/u2/%s/compose.mp4", job.JobID)
	mockStore.SetObject(strings.TrimPrefix(outPath, "/"), 4096)
	state.taskDetails["mps-task-1"] = map[string]any{
		"TaskType": "EditMediaTask",
		"Status":   "FINISH",
		"EditMediaTask": map[string]any{
			"TaskId": "mps-task-1",
			"Status": "SUCCESS",
			"Output": map[string]any{
				"Path":     outPath,
				"MetaData": map[string]any{"Duration": 60.0},
			},
		},
	}
	state.mu.Unlock()

	polled, err := GetBeefTVMediaJobForSpace(ctx, 2, "", job.JobID)
	require.NoError(t, err)
	require.Equal(t, model.BeefTVMediaStatusSucceeded, polled.Status)
	require.True(t, polled.BillingSettled)
	require.Equal(t, 1.0, polled.ActualMinutes)
	require.Equal(t, int64(162_500), polled.SettledQuota)
	require.Len(t, polled.Outputs, 1)
	require.Contains(t, polled.Outputs[0].DownloadURL, "sync/mps-out/v1/u2/")

	walletAfterSettle, err := model.GetUserWalletForMarket(2, model.WalletMarketEnterprise)
	require.NoError(t, err)
	require.Equal(t, 50_000_000-162_500, walletAfterSettle.Quota)

	// 3. Submit failure refunds prehold & releases included minutes
	state.mu.Lock()
	state.submitFail = true
	state.mu.Unlock()
	_, err = CreateBeefTVMediaEditJob(ctx, 2, "", BeefTVMediaEditRequest{
		RequestID: "req-fail-submit",
		Operation: model.BeefTVMediaOpCrop,
		SHA256:    shaPro,
		StartTime: mediaFloatPtr(0),
		EndTime:   mediaFloatPtr(60),
	})
	require.Error(t, err)
	walletAfterFailSubmit, err := model.GetUserWalletForMarket(2, model.WalletMarketEnterprise)
	require.NoError(t, err)
	require.Equal(t, 50_000_000-162_500, walletAfterFailSubmit.Quota)

	// 4. Async failure on poll refunds once & guards against double-refund
	state.mu.Lock()
	state.submitFail = false
	state.mu.Unlock()
	failJob, err := CreateBeefTVMediaEditJob(ctx, 2, "", BeefTVMediaEditRequest{
		RequestID: "req-fail-poll",
		Operation: model.BeefTVMediaOpCrop,
		SHA256:    shaPro,
		StartTime: mediaFloatPtr(0),
		EndTime:   mediaFloatPtr(60),
	})
	require.NoError(t, err)
	require.Equal(t, int64(75_000), failJob.PreholdQuota) // 1 min * 0.15 * 500k

	state.mu.Lock()
	state.taskDetails[fmt.Sprintf("mps-task-%d", state.submitSeq)] = map[string]any{
		"TaskType": "EditMediaTask",
		"Status":   "FINISH",
		"EditMediaTask": map[string]any{
			"TaskId":  fmt.Sprintf("mps-task-%d", state.submitSeq),
			"Status":  "FAIL",
			"ErrCode": 5001,
			"Message": "transcode failed",
		},
	}
	state.mu.Unlock()

	polledFail1, err := GetBeefTVMediaJobForSpace(ctx, 2, "", failJob.JobID)
	require.NoError(t, err)
	require.Equal(t, model.BeefTVMediaStatusFailed, polledFail1.Status)
	require.True(t, polledFail1.BillingSettled)
	require.Equal(t, int64(0), polledFail1.SettledQuota)

	// Poll again -> no double refund
	polledFail2, err := GetBeefTVMediaJobForSpace(ctx, 2, "", failJob.JobID)
	require.NoError(t, err)
	require.Equal(t, model.BeefTVMediaStatusFailed, polledFail2.Status)

	walletAfterPollRefund, err := model.GetUserWalletForMarket(2, model.WalletMarketEnterprise)
	require.NoError(t, err)
	require.Equal(t, 50_000_000-162_500, walletAfterPollRefund.Quota)

	// 5. Studio Team member ASR transcribe + SRT transcript hydration (via mock store ReadObject + official SubtitlePath URL ignore)
	subContent := "1\n00:00:00,000 --> 00:00:45,000\n欢迎使用 BeefTV\n"
	asrJob, err := CreateBeefTVMediaTranscribeJob(ctx, 4, team.PublicID, BeefTVMediaTranscribeRequest{
		RequestID:       "req-asr-team-1",
		SHA256:          shaTeam,
		OutputName:      "team_sub",
		Language:        "zh_en",
		Format:          "srt",
		DurationSeconds: mediaFloatPtr(90),
	})
	require.NoError(t, err)
	require.Equal(t, model.BeefTVMediaScopeTeam, asrJob.ScopeType)
	require.Equal(t, 1.5, asrJob.IncludedMinutesUsed) // Studio has 300 included mins

	// Verify SmartSubtitlesTask.OutputObjectPath was wired deterministically alongside OutputDir
	lastReq := state.requests[len(state.requests)-1]
	require.Equal(t, "ProcessMedia", lastReq.Action)
	sst, _ := lastReq.Body["SmartSubtitlesTask"].(map[string]any)
	require.Equal(t, fmt.Sprintf("/sync/mps-out/v1/t%d/%s/team_sub.srt", team.ID, asrJob.JobID), sst["OutputObjectPath"])

	asrOutPath := fmt.Sprintf("/sync/mps-out/v1/t%d/%s/team_sub.srt", team.ID, asrJob.JobID)
	mockStore.SetSubtitle(asrOutPath, subContent)
	state.mu.Lock()
	tid := fmt.Sprintf("mps-task-%d", state.submitSeq)
	state.taskDetails[tid] = map[string]any{
		"TaskType": "WorkflowTask",
		"Status":   "FINISH",
		"WorkflowTask": map[string]any{
			"TaskId": tid,
			"Status": "FINISH",
			"SmartSubtitlesTaskResult": []map[string]any{
				{
					"Type": "AsrFullTextRecognition",
					"AsrFullTextTask": map[string]any{
						"Status": "SUCCESS",
						"Output": map[string]any{
							"SubtitlePath": "https://example.com/sub.srt",
							"Path":         asrOutPath,
							"SubtitleInfo": map[string]any{"Path": asrOutPath, "Format": "srt"},
						},
					},
				},
			},
		},
	}
	state.mu.Unlock()

	asrDone, err := GetBeefTVMediaJobForSpace(ctx, 3, team.PublicID, asrJob.JobID)
	require.NoError(t, err)
	require.Equal(t, model.BeefTVMediaStatusSucceeded, asrDone.Status)
	require.InDelta(t, 0.75, asrDone.ActualMinutes, 1e-6) // Fallback duration 45s -> 0.75m when MetaData.Duration is absent
	require.NotNil(t, asrDone.Transcript)
	require.Equal(t, "欢迎使用 BeefTV", asrDone.Transcript.Text)
	require.Len(t, asrDone.Transcript.Segments, 1)
}

func TestBeefTVMediaSeparateAudioTrimBatchAndConcurrencyRace(t *testing.T) {
	mockStore, state, _ := setupBeefTVMediaTestEnv(t)
	ctx := context.Background()

	shaPro := makeSHA("race_media")
	require.NoError(t, uploadConfirmBlobForSpace(t, 2, "", mockStore.mockCloudSyncBlobStore, shaPro, 4096))

	// 1. separate_audio produces 2 outputs
	sepJob, err := CreateBeefTVMediaEditJob(ctx, 2, "", BeefTVMediaEditRequest{
		RequestID:       "req-sep-1",
		Operation:       model.BeefTVMediaOpSeparateAudio,
		SHA256:          shaPro,
		DurationSeconds: mediaFloatPtr(20),
	})
	require.NoError(t, err)
	state.mu.Lock()
	sepTID := fmt.Sprintf("mps-task-%d", state.submitSeq)
	audioOut := fmt.Sprintf("/sync/mps-out/v1/u2/%s/separate_audio_audio.mp3", sepJob.JobID)
	videoOut := fmt.Sprintf("/sync/mps-out/v1/u2/%s/separate_audio_video.mp4", sepJob.JobID)
	mockStore.SetObject(strings.TrimPrefix(audioOut, "/"), 512)
	mockStore.SetObject(strings.TrimPrefix(videoOut, "/"), 1536)
	state.taskDetails[sepTID] = map[string]any{
		"TaskType": "WorkflowTask",
		"Status":   "FINISH",
		"WorkflowTask": map[string]any{
			"TaskId":   sepTID,
			"Status":   "FINISH",
			"MetaData": map[string]any{"Duration": 20.0},
			"MediaProcessResultSet": []map[string]any{
				{"Type": "Transcode", "TranscodeTask": map[string]any{"Status": "SUCCESS", "Output": map[string]any{"Path": audioOut}}},
				{"Type": "Transcode", "TranscodeTask": map[string]any{"Status": "SUCCESS", "Output": map[string]any{"Path": videoOut}}},
			},
		},
	}
	state.mu.Unlock()
	sepDone, err := GetBeefTVMediaJobForSpace(ctx, 2, "", sepJob.JobID)
	require.NoError(t, err)
	require.Equal(t, model.BeefTVMediaStatusSucceeded, sepDone.Status)
	require.Len(t, sepDone.Outputs, 2)

	// 2. Concurrent submissions competing for remaining included minutes (0.333333 used out of 60 -> 59.666667 left)
	// Seed usage to 59.0 so 1.0 min left; fire 4 concurrent 1.0-min jobs -> total included used MUST stay <= 60.0!
	require.NoError(t, model.DB.Model(&model.BeefTVMediaMonthlyUsage{}).
		Where("scope_type = ? AND scope_id = ?", model.BeefTVMediaScopePersonal, 2).
		Update("included_minutes_used", 59.0).Error)

	var wg sync.WaitGroup
	var errCount atomic.Int32
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, jErr := CreateBeefTVMediaEditJob(ctx, 2, "", BeefTVMediaEditRequest{
				RequestID:       fmt.Sprintf("req-race-%d", idx),
				Operation:       model.BeefTVMediaOpTranscodePlayback,
				SHA256:          shaPro,
				DurationSeconds: mediaFloatPtr(60),
			})
			if jErr != nil && !errors.Is(jErr, context.Canceled) {
				errCount.Add(1)
			}
		}(i)
	}
	wg.Wait()
	require.Zero(t, errCount.Load())

	var usage model.BeefTVMediaMonthlyUsage
	require.NoError(t, model.DB.Where("scope_type = ? AND scope_id = ?", model.BeefTVMediaScopePersonal, 2).First(&usage).Error)
	require.InDelta(t, 60.0, usage.IncludedMinutesUsed, 1e-6)
	require.InDelta(t, 3.0, usage.OverageMinutesUsed, 1e-6)
}

func TestBeefTVMediaTeamOverageTrimBatchAndCOSStore(t *testing.T) {
	mockStore, state, team := setupBeefTVMediaTestEnv(t)
	ctx := context.Background()

	shaTeam := makeSHA("team_ovg_vid")
	require.NoError(t, uploadConfirmBlobForSpace(t, 3, team.PublicID, mockStore.mockCloudSyncBlobStore, shaTeam, 4096))

	// Seed Studio team usage to 299.5 / 300 included minutes
	require.NoError(t, model.DB.Create(&model.BeefTVMediaMonthlyUsage{
		ScopeType:           model.BeefTVMediaScopeTeam,
		ScopeID:             team.ID,
		UsageMonth:          "2026-12",
		IncludedMinutesUsed: 299.5,
	}).Error)

	// 1. trim_batch with 2 segments totaling 90s (1.5 min -> 0.5 included + 1.0 overage @ ¥0.15/min = 75,000 quota from team pool)
	batchJob, err := CreateBeefTVMediaEditJob(ctx, 4, team.PublicID, BeefTVMediaEditRequest{
		RequestID: "req-team-trimbatch-1",
		Operation: model.BeefTVMediaOpTrimBatch,
		SHA256:    shaTeam,
		Segments: []BeefTVMediaTrimSegment{
			{StartTime: 0, EndTime: 30, OutputName: "part_a"},
			{StartTime: 40, EndTime: 100, OutputName: "part_b"},
		},
	})
	require.NoError(t, err)
	require.Equal(t, 0.5, batchJob.IncludedMinutesUsed)
	require.Equal(t, int64(75_000), batchJob.PreholdQuota)

	teamAfterPrehold, err := model.GetBeefTVTeamByID(team.ID)
	require.NoError(t, err)
	require.Equal(t, int64(50_000_000-75_000), teamAfterPrehold.Quota)

	state.mu.Lock()
	tid1 := fmt.Sprintf("mps-task-%d", state.submitSeq-1)
	tid2 := fmt.Sprintf("mps-task-%d", state.submitSeq)
	out1 := fmt.Sprintf("/sync/mps-out/v1/t%d/%s/part_a.mp4", team.ID, batchJob.JobID)
	out2 := fmt.Sprintf("/sync/mps-out/v1/t%d/%s/part_b.mp4", team.ID, batchJob.JobID)
	mockStore.SetObject(strings.TrimPrefix(out1, "/"), 1000)
	mockStore.SetObject(strings.TrimPrefix(out2, "/"), 2000)
	state.taskDetails[tid1] = map[string]any{
		"TaskType": "EditMediaTask", "Status": "FINISH",
		"EditMediaTask": map[string]any{"TaskId": tid1, "Status": "SUCCESS", "Output": map[string]any{"Path": out1, "MetaData": map[string]any{"Duration": 30.0}}},
	}
	state.taskDetails[tid2] = map[string]any{
		"TaskType": "EditMediaTask", "Status": "FINISH",
		"EditMediaTask": map[string]any{"TaskId": tid2, "Status": "SUCCESS", "Output": map[string]any{"Path": out2, "MetaData": map[string]any{"Duration": 60.0}}},
	}
	state.mu.Unlock()

	batchDone, err := GetBeefTVMediaJobForSpace(ctx, 3, team.PublicID, batchJob.JobID)
	require.NoError(t, err)
	require.Equal(t, model.BeefTVMediaStatusSucceeded, batchDone.Status)
	require.Len(t, batchDone.Outputs, 2)
	require.Equal(t, int64(75_000), batchDone.SettledQuota)

	// 2. Team job fail on poll refunds team pool
	failTeamJob, err := CreateBeefTVMediaEditJob(ctx, 4, team.PublicID, BeefTVMediaEditRequest{
		RequestID: "req-team-fail-1",
		Operation: model.BeefTVMediaOpMerge,
		Clips: []BeefTVMediaMergeClip{
			{SHA256: shaTeam, StartTime: mediaFloatPtr(0), EndTime: mediaFloatPtr(30)},
			{SHA256: shaTeam, StartTime: mediaFloatPtr(30), EndTime: mediaFloatPtr(60)},
		},
	})
	require.NoError(t, err)
	require.Equal(t, int64(75_000), failTeamJob.PreholdQuota)
	state.mu.Lock()
	failTID := fmt.Sprintf("mps-task-%d", state.submitSeq)
	state.taskDetails[failTID] = map[string]any{
		"TaskType": "EditMediaTask", "Status": "FINISH",
		"EditMediaTask": map[string]any{"TaskId": failTID, "Status": "FAIL", "ErrCode": 99, "Message": "team fail"},
	}
	state.mu.Unlock()

	teamFailDone, err := GetBeefTVMediaJobForSpace(ctx, 3, team.PublicID, failTeamJob.JobID)
	require.NoError(t, err)
	require.Equal(t, model.BeefTVMediaStatusFailed, teamFailDone.Status)
	teamAfterRefund, err := model.GetBeefTVTeamByID(team.ID)
	require.NoError(t, err)
	require.Equal(t, int64(50_000_000-75_000), teamAfterRefund.Quota)

	// 3. Verify COSCloudSyncStore direct S3 path for sync/mps-out/v1/... keys
	outKey := fmt.Sprintf("sync/mps-out/v1/t%d/%s/part_a.mp4", team.ID, batchJob.JobID)
	fakeAPI := &fakeCloudSyncS3API{objects: map[string]int64{outKey: 4321}}
	fakePresigner := &fakeCloudSyncPresigner{}
	cosStore := NewCOSCloudSyncStoreWithClients(fakeAPI, fakePresigner, "sync-bucket-1250000000", DefaultCloudSyncMaxBlobBytes)
	exists, sz, headErr := HeadBeefTVMediaOutputObject(ctx, cosStore, outKey)
	require.NoError(t, headErr)
	require.True(t, exists)
	require.Equal(t, int64(4321), sz)
	dlURL, signErr := presignMediaOutputGet(ctx, cosStore, outKey, 5*time.Minute)
	require.NoError(t, signErr)
	require.Contains(t, dlURL, outKey)
	require.NoError(t, DeleteBeefTVMediaOutputObject(ctx, cosStore, outKey))
	require.NoError(t, DeleteBeefTVMediaOutputObject(ctx, cosStore, outKey))
	exists, sz, headErr = HeadBeefTVMediaOutputObject(ctx, cosStore, outKey)
	require.NoError(t, headErr)
	require.False(t, exists)
	require.Zero(t, sz)
	require.Error(t, DeleteBeefTVMediaOutputObject(ctx, cosStore, "sync/blobs/v1/u1/00/"+strings.Repeat("0", 64)))
	require.Error(t, DeleteBeefTVMediaOutputObject(ctx, cosStore, "arbitrary/other/path.mp4"))
}

func TestBeefTVMediaNearStorageLimitSettlesAndValidationNits(t *testing.T) {
	mockStore, state, _ := setupBeefTVMediaTestEnv(t)
	ctx := context.Background()

	// Set tight storage limit (10,000 bytes) and upload a 9,000-byte blob (1,000 bytes headroom)
	restoreTight := SetCloudSyncStoreForTest(mockStore, &CloudSyncConfig{
		AccessMode:            CloudSyncAccessModeOpen,
		DefaultQuotaBytes:     10_000,
		MaxBlobBytes:          500 << 20,
		MaxCanvasesPerUser:    200,
		MaxCanvasJSONBytes:    256 << 20,
		TrashRetentionSeconds: 86400,
	})
	defer restoreTight()
	// Update Pro membership StorageLimitBytes? For test, remove membership plan storage override or use UserOverride:
	require.NoError(t, model.DB.Model(&model.BeefTVMembershipPlan{}).Where("code = ?", model.BeefTVPlanPro).Update("storage_limit_bytes", 10_000).Error)

	shaPro := makeSHA("near_limit_vid")
	require.NoError(t, uploadConfirmBlobForSpace(t, 2, "", mockStore.mockCloudSyncBlobStore, shaPro, 9_000))

	// Nit #1: negative start_time on separate_audio / label fails with 400 pre-hold
	var syncErr *CloudSyncError
	_, err := CreateBeefTVMediaEditJob(ctx, 2, "", BeefTVMediaEditRequest{
		Operation: model.BeefTVMediaOpSeparateAudio,
		SHA256:    shaPro,
		StartTime: mediaFloatPtr(-1),
	})
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusBadRequest, syncErr.HTTPStatus)
	require.Len(t, state.requests, 0)

	// Nit #2: duplicate segment output_name on trim_batch fails with 400 pre-hold
	_, err = CreateBeefTVMediaEditJob(ctx, 2, "", BeefTVMediaEditRequest{
		Operation: model.BeefTVMediaOpTrimBatch,
		SHA256:    shaPro,
		Segments: []BeefTVMediaTrimSegment{
			{StartTime: 0, EndTime: 5, OutputName: "dup_seg"},
			{StartTime: 5, EndTime: 10, OutputName: "dup_seg"},
		},
	})
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusBadRequest, syncErr.HTTPStatus)
	require.Len(t, state.requests, 0)

	// Blocking #1: Submit while 9,000 < 10,000; MPS outputs 4,000 bytes (9,000 + 4,000 > 10,000).
	// Polling MUST still settle & succeed without stranding!
	job, err := CreateBeefTVMediaEditJob(ctx, 2, "", BeefTVMediaEditRequest{
		RequestID: "req-near-limit-1",
		Operation: model.BeefTVMediaOpCrop,
		SHA256:    shaPro,
		StartTime: mediaFloatPtr(0),
		EndTime:   mediaFloatPtr(30),
	})
	require.NoError(t, err)

	state.mu.Lock()
	tid := fmt.Sprintf("mps-task-%d", state.submitSeq)
	outPath := fmt.Sprintf("/sync/mps-out/v1/u2/%s/crop.mp4", job.JobID)
	mockStore.SetObject(strings.TrimPrefix(outPath, "/"), 4_000)
	state.taskDetails[tid] = map[string]any{
		"TaskType": "EditMediaTask", "Status": "FINISH",
		"EditMediaTask": map[string]any{
			"TaskId": tid, "Status": "SUCCESS",
			"Output": map[string]any{
				"Path":     outPath,
				"MetaData": map[string]any{"Duration": 30.0},
			},
		},
	}
	state.mu.Unlock()

	settled, err := GetBeefTVMediaJobForSpace(ctx, 2, "", job.JobID)
	require.NoError(t, err)
	require.Equal(t, model.BeefTVMediaStatusSucceeded, settled.Status)
	require.True(t, settled.BillingSettled)

	// Pre-submit check rejects when readyBytes >= StorageLimitBytes
	shaExtra := makeSHA("fill_limit")
	require.NoError(t, uploadConfirmBlobForSpace(t, 2, "", mockStore.mockCloudSyncBlobStore, shaExtra, 1_000))
	_, err = CreateBeefTVMediaEditJob(ctx, 2, "", BeefTVMediaEditRequest{
		Operation: model.BeefTVMediaOpCrop,
		SHA256:    shaPro,
		StartTime: mediaFloatPtr(0),
		EndTime:   mediaFloatPtr(10),
	})
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusRequestEntityTooLarge, syncErr.HTTPStatus)
	require.Equal(t, "sync_quota_exceeded", syncErr.Code)
}

func TestBeefTVMediaLabelComposeStartTimeAndStaleQueuedRecovery(t *testing.T) {
	mockStore, state, _ := setupBeefTVMediaTestEnv(t)
	ctx := context.Background()

	shaPro := makeSHA("label_start_vid")
	require.NoError(t, uploadConfirmBlobForSpace(t, 2, "", mockStore.mockCloudSyncBlobStore, shaPro, 4096))

	// 1. convertComposeTracks: negative start_time fails 400; start_time without track_start_time maps to SourceMedia.StartTime; conflicting start_time & source_start_time fails 400
	var syncErr *CloudSyncError
	_, err := CreateBeefTVMediaComposeJob(ctx, 2, "", BeefTVMediaComposeRequest{
		Target: BeefTVMediaComposeTarget{Width: 1280, Height: 720, Fps: 30, Codec: "h264", Container: "mp4"},
		Tracks: []BeefTVMediaComposeTrack{{
			Type: "video",
			Items: []BeefTVMediaComposeTrackItem{{
				Type: "video", SHA256: shaPro, StartTime: -1.0, Duration: 5,
			}},
		}},
	})
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusBadRequest, syncErr.HTTPStatus)

	_, err = CreateBeefTVMediaComposeJob(ctx, 2, "", BeefTVMediaComposeRequest{
		Target: BeefTVMediaComposeTarget{Width: 1280, Height: 720, Fps: 30, Codec: "h264", Container: "mp4"},
		Tracks: []BeefTVMediaComposeTrack{{
			Type: "video",
			Items: []BeefTVMediaComposeTrackItem{{
				Type: "video", SHA256: shaPro, StartTime: 1.5, SourceStartTime: 2.5, Duration: 5,
			}},
		}},
	})
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusBadRequest, syncErr.HTTPStatus)

	composeJob, err := CreateBeefTVMediaComposeJob(ctx, 2, "", BeefTVMediaComposeRequest{
		RequestID: "req-start-map-1",
		Target:    BeefTVMediaComposeTarget{Width: 1280, Height: 720, Fps: 30, Codec: "h264", Container: "mp4"},
		Tracks: []BeefTVMediaComposeTrack{{
			Type: "video",
			Items: []BeefTVMediaComposeTrackItem{{
				Type: "video", SHA256: shaPro, StartTime: 3.0, Duration: 5,
			}},
		}},
	})
	require.NoError(t, err)
	require.Equal(t, model.BeefTVMediaStatusProcessing, composeJob.Status)
	cc, _ := state.requests[len(state.requests)-1].Body["ComposeConfig"].(map[string]any)
	tracks, _ := cc["Tracks"].([]any)
	firstTrack, _ := tracks[0].(map[string]any)
	items, _ := firstTrack["Items"].([]any)
	vidObj, _ := items[0].(map[string]any)["Video"].(map[string]any)
	srcMedia, _ := vidObj["SourceMedia"].(map[string]any)
	require.Equal(t, "3s", srcMedia["StartTime"])
	require.Equal(t, "8s", srcMedia["EndTime"])

	// 2. operation=label validation (empty label_text -> 400, mov -> 400) & ComposeConfig dispatch (Video + Title track)
	_, err = CreateBeefTVMediaEditJob(ctx, 2, "", BeefTVMediaEditRequest{
		Operation: model.BeefTVMediaOpLabel,
		SHA256:    shaPro,
	})
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusBadRequest, syncErr.HTTPStatus)

	_, err = CreateBeefTVMediaEditJob(ctx, 2, "", BeefTVMediaEditRequest{
		Operation: model.BeefTVMediaOpLabel,
		SHA256:    shaPro,
		Container: "mov",
		LabelText: "BeefTV Title",
	})
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusBadRequest, syncErr.HTTPStatus)

	labelJob, err := CreateBeefTVMediaEditJob(ctx, 2, "", BeefTVMediaEditRequest{
		RequestID:       "req-label-compose-1",
		Operation:       model.BeefTVMediaOpLabel,
		SHA256:          shaPro,
		LabelText:       "第 1 集",
		DurationSeconds: mediaFloatPtr(12),
	})
	require.NoError(t, err)
	require.Equal(t, model.BeefTVMediaStatusProcessing, labelJob.Status)
	labelReq := state.requests[len(state.requests)-1]
	require.Equal(t, "EditMedia", labelReq.Action)
	labelCC, _ := labelReq.Body["ComposeConfig"].(map[string]any)
	require.NotNil(t, labelCC)
	labelTracks, _ := labelCC["Tracks"].([]any)
	require.Len(t, labelTracks, 2)
	titleTrack, _ := labelTracks[1].(map[string]any)
	require.Equal(t, "Title", titleTrack["Type"])

	// 3. Stale queued job (> 120s without MPSTaskID) recovers via failAndRefund on poll, and cancelled ctx settles cleanly via WithoutCancel
	staleJob := model.BeefTVMediaJob{
		PublicID:            "mjob_stalequeued123",
		UserID:              2,
		TeamID:              0,
		ScopeType:           model.BeefTVMediaScopePersonal,
		ScopeID:             2,
		Operation:           model.BeefTVMediaOpCrop,
		Quality:             model.BeefTVMediaQualityStandard,
		Status:              model.BeefTVMediaStatusQueued,
		MPSTaskID:           "",
		BillingMonth:        "2026-12",
		EstimatedMinutes:    1.0,
		IncludedMinutesUsed: 1.0,
		PreholdQuota:        75_000,
		CreatedAt:           cloudSyncNow().Unix() - 180,
		UpdatedAt:           cloudSyncNow().Unix() - 180,
	}
	require.NoError(t, model.DB.Create(&staleJob).Error)

	recovered, err := GetBeefTVMediaJobForSpace(ctx, 2, "", staleJob.PublicID)
	require.NoError(t, err)
	require.Equal(t, model.BeefTVMediaStatusFailed, recovered.Status)
	require.Equal(t, "mps_submit_interrupted", recovered.ErrorCode)
	require.True(t, recovered.BillingSettled)
	walletAfterRecovery, err := model.GetUserWalletForMarket(2, model.WalletMarketEnterprise)
	require.NoError(t, err)
	require.Equal(t, 50_075_000, walletAfterRecovery.Quota)

	// Cancelled caller context still commits detached markJobSubmitted & settleSucceededBeefTVMediaJob
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	space, _, _, allowance, err := resolveBeefTVMediaSpace(ctx, 2, "")
	require.NoError(t, err)
	cancelJob, _, err := preholdBeefTVMediaJob(ctx, mediaPreholdParams{
		UserID:       2,
		Space:        space,
		AllowanceMin: allowance,
		Operation:    model.BeefTVMediaOpCrop,
		Quality:      model.BeefTVMediaQualityStandard,
		EstSeconds:   30,
		RateCNY:      BeefTVMediaEditCNYPerMin,
	})
	require.NoError(t, err)
	require.NoError(t, markJobSubmitted(cancelCtx, cancelJob.ID, "mps-detached-1", beefTVMediaJobMeta{SubTaskIDs: []string{"mps-detached-1"}}))
	settledDetached, err := settleSucceededBeefTVMediaJob(cancelCtx, space, allowance, cancelJob.ID, 30, []BeefTVMediaOutputBlob{{ObjectKey: fmt.Sprintf("sync/mps-out/v1/u2/%s/out.mp4", cancelJob.PublicID), SizeBytes: 128, MimeType: "video/mp4"}}, nil)
	require.NoError(t, err)
	require.Equal(t, model.BeefTVMediaStatusSucceeded, settledDetached.Status)
	require.True(t, settledDetached.BillingSettled)
}

func TestResolvePlanCloudMediaEntitlementDBOverride(t *testing.T) {
	_, _, _ = setupBeefTVMediaTestEnv(t)
	ctx := context.Background()

	require.NoError(t, model.DB.Exec("UPDATE beeftv_membership_plans SET web_access_enabled = 1, monthly_cloud_export_minutes = 15 WHERE code = ?", model.BeefTVPlanFree).Error)
	require.NoError(t, model.DB.Exec("UPDATE beeftv_membership_plans SET web_access_enabled = 1, monthly_cloud_export_minutes = 120 WHERE code = ?", model.BeefTVPlanPro).Error)

	freeQuota, err := GetBeefTVMediaQuotaForSpace(ctx, 1, "")
	require.NoError(t, err)
	require.True(t, freeQuota.Eligible)
	require.Equal(t, 15.0, freeQuota.IncludedMinutesLimit)

	proQuota, err := GetBeefTVMediaQuotaForSpace(ctx, 2, "")
	require.NoError(t, err)
	require.True(t, proQuota.Eligible)
	require.Equal(t, 120.0, proQuota.IncludedMinutesLimit)

	// Disabling Pro web_access_enabled fails closed on both GetQuota and resolveBeefTVMediaSpace (no Pro default fallback).
	require.NoError(t, model.DB.Exec("UPDATE beeftv_membership_plans SET web_access_enabled = 0 WHERE code = ?", model.BeefTVPlanPro).Error)
	proDisabledQuota, err := GetBeefTVMediaQuotaForSpace(ctx, 2, "")
	require.NoError(t, err)
	require.False(t, proDisabledQuota.Eligible)
	_, _, _, _, err = resolveBeefTVMediaSpace(ctx, 2, "")
	var syncErr *CloudSyncError
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusForbidden, syncErr.HTTPStatus)
}

func TestBeefTVMediaReviewHardening(t *testing.T) {
	store, mpsState, team := setupBeefTVMediaTestEnv(t)
	ctx := context.Background()

	// 1. Validation & range/name fixes
	_, err := estimateEditSeconds(model.BeefTVMediaOpSeparateAudio, BeefTVMediaEditRequest{
		Operation: model.BeefTVMediaOpSeparateAudio,
		SHA256:    strings.Repeat("a", 64),
		StartTime: mediaFloatPtr(2),
	})
	require.Error(t, err)

	_, err = estimateEditSeconds(model.BeefTVMediaOpTranscodePlayback, BeefTVMediaEditRequest{
		Operation: model.BeefTVMediaOpTranscodePlayback,
		SHA256:    strings.Repeat("a", 64),
		EndTime:   mediaFloatPtr(10),
	})
	require.Error(t, err)

	_, err = estimateEditSeconds(model.BeefTVMediaOpLabel, BeefTVMediaEditRequest{
		Operation: model.BeefTVMediaOpLabel,
		SHA256:    strings.Repeat("a", 64),
		LabelText: "Title",
	})
	require.Error(t, err)

	segs, err := buildTrimBatchSegments("u2", "mjob_trim64", strings.Repeat("a", 64), "mp4", []BeefTVMediaTrimSegment{
		{StartTime: 0, EndTime: 5},
		{StartTime: 5, EndTime: 10},
	})
	require.NoError(t, err)
	require.Len(t, segs, 2)
	require.NotEqual(t, segs[0].OutputObjectPath, segs[1].OutputObjectPath)
	require.False(t, isValidBeefTVMediaOutputKey("sync/mps-out/v1/u2/mjob_123/../bad.mp4"))

	// 2. Processing timeout >2h fails & refunds via background reconciler without client GET poll
	beforeWallet, err := model.GetUserWalletForMarket(2, model.WalletMarketEnterprise)
	require.NoError(t, err)
	timedOutJob := model.BeefTVMediaJob{
		PublicID:            "mjob_timeout1",
		UserID:              2,
		ScopeType:           model.BeefTVMediaScopePersonal,
		ScopeID:             2,
		Operation:           model.BeefTVMediaOpCrop,
		Quality:             model.BeefTVMediaQualityStandard,
		Status:              model.BeefTVMediaStatusProcessing,
		MPSTaskID:           "mps-timeout-1",
		BillingMonth:        "2026-12",
		EstimatedMinutes:    1.0,
		IncludedMinutesUsed: 0,
		PreholdQuota:        75_000,
		CreatedAt:           cloudSyncNow().Unix() - 3*3600,
		UpdatedAt:           cloudSyncNow().Unix() - 3*3600,
	}
	require.NoError(t, model.DB.Create(&timedOutJob).Error)
	RunBeefTVMediaReconcilerOnce(ctx)
	var afterJob model.BeefTVMediaJob
	require.NoError(t, model.DB.Where("public_id = ?", "mjob_timeout1").First(&afterJob).Error)
	require.Equal(t, model.BeefTVMediaStatusFailed, afterJob.Status)
	require.Equal(t, "mps_task_timeout", afterJob.ErrorCode)
	require.True(t, afterJob.BillingSettled)
	afterWallet, err := model.GetUserWalletForMarket(2, model.WalletMarketEnterprise)
	require.NoError(t, err)
	require.Equal(t, beforeWallet.Quota+75_000, afterWallet.Quota)

	if team != nil {
		teamTimeoutJob := model.BeefTVMediaJob{
			PublicID:         "mjob_team_timeout1",
			UserID:           99999, // departed/removed team member
			TeamID:           team.ID,
			ScopeType:        model.BeefTVMediaScopeTeam,
			ScopeID:          team.ID,
			Operation:        model.BeefTVMediaOpCrop,
			Quality:          model.BeefTVMediaQualityStandard,
			Status:           model.BeefTVMediaStatusProcessing,
			MPSTaskID:        "mps-team-timeout-1",
			BillingMonth:     "2026-12",
			EstimatedMinutes: 1.0,
			PreholdQuota:     75_000,
			CreatedAt:        cloudSyncNow().Unix() - 3*3600,
			UpdatedAt:        cloudSyncNow().Unix() - 3*3600,
		}
		require.NoError(t, model.DB.Create(&teamTimeoutJob).Error)
		RunBeefTVMediaReconcilerOnce(ctx)
		var afterTeamJob model.BeefTVMediaJob
		require.NoError(t, model.DB.Where("public_id = ?", "mjob_team_timeout1").First(&afterTeamJob).Error)
		require.Equal(t, model.BeefTVMediaStatusFailed, afterTeamJob.Status)
		require.Equal(t, "mps_task_timeout", afterTeamJob.ErrorCode)
		require.True(t, afterTeamJob.BillingSettled)
	}

	// 3. Channel pinning prefers job.ChannelID rather than a newer channel & rejects unknown channel
	var pinnedCh model.Channel
	require.NoError(t, model.DB.Where("type = ?", constant.ChannelTypeTencent).First(&pinnedCh).Error)
	cfg, err := resolveBeefTVMediaMPSConfigForChannel(ctx, pinnedCh.Id)
	require.NoError(t, err)
	require.Equal(t, pinnedCh.Id, cfg.ChannelID)
	_, err = resolveBeefTVMediaMPSConfigForChannel(ctx, 999999)
	require.Error(t, err)

	// 4. Oversized subtitle (>4MiB) degrades inline transcript gracefully via real GetBeefTVMediaJobForSpace and still settles Outputs
	space, _, _, allowance, err := resolveBeefTVMediaSpace(ctx, 2, "")
	require.NoError(t, err)
	subJob, _, err := preholdBeefTVMediaJob(ctx, mediaPreholdParams{
		UserID:       2,
		Space:        space,
		AllowanceMin: allowance,
		Operation:    model.BeefTVMediaOpTranscribe,
		Quality:      model.BeefTVMediaQualityStandard,
		EstSeconds:   60,
		RateCNY:      BeefTVMediaTranscribeCNYPerMin,
		Meta:         beefTVMediaJobMeta{ChannelID: pinnedCh.Id, Format: "srt", Language: "zh"},
	})
	require.NoError(t, err)
	subKey := fmt.Sprintf("sync/mps-out/v1/u2/%s/big.srt", subJob.PublicID)
	store.SetSubtitle(subKey, strings.Repeat("A", beefTVMediaSubtitleReadCap+128))
	require.NoError(t, model.DB.Model(&model.BeefTVMediaJob{}).Where("id = ?", subJob.ID).Update("channel_id", pinnedCh.Id).Error)
	require.NoError(t, markJobSubmitted(ctx, subJob.ID, "mps-sub-oversize", beefTVMediaJobMeta{
		ChannelID:       pinnedCh.Id,
		SubTaskIDs:      []string{"mps-sub-oversize"},
		ExpectedOutputs: []string{subKey},
		Format:          "srt",
		Language:        "zh",
	}))
	mpsState.mu.Lock()
	mpsState.taskDetails["mps-sub-oversize"] = map[string]any{
		"TaskType": "WorkflowTask",
		"Status":   "FINISH",
		"WorkflowTask": map[string]any{
			"TaskId":   "mps-sub-oversize",
			"Status":   "FINISH",
			"MetaData": map[string]any{"Duration": 45.0},
			"SmartSubtitlesTaskResult": []map[string]any{
				{
					"Type": "AsrFullTextRecognition",
					"AsrFullTextTask": map[string]any{
						"Status": "SUCCESS",
						"Output": map[string]any{
							"Path":         "/" + subKey,
							"SubtitlePath": "/" + subKey,
						},
					},
				},
			},
		},
	}
	mpsState.mu.Unlock()

	subResp, err := GetBeefTVMediaJobForSpace(ctx, 2, "", subJob.PublicID)
	require.NoError(t, err)
	require.Equal(t, model.BeefTVMediaStatusSucceeded, subResp.Status)
	require.True(t, subResp.BillingSettled)
	require.Nil(t, subResp.Transcript)
	require.Len(t, subResp.Outputs, 1)
	require.Equal(t, subKey, subResp.Outputs[0].ObjectKey)
}

func mediaFloatPtr(v float64) *float64 { return &v }
