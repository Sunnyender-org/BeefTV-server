package relay

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

type faceTestProvider struct {
	server *httptest.Server
	mu     sync.Mutex
	bodies []string
}

func newFaceTestProvider(t *testing.T, id, mode string, httpStatus int) *faceTestProvider {
	p := &faceTestProvider{}
	p.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			body, _ := io.ReadAll(r.Body)
			p.mu.Lock()
			p.bodies = append(p.bodies, string(body))
			p.mu.Unlock()
			if httpStatus != 0 {
				w.WriteHeader(httpStatus)
				fmt.Fprintf(w, `{"error":{"code":"%s","message":"provider rejected reference"}}`, mode)
				return
			}
			fmt.Fprintf(w, `{"id":"%s"}`, id)
			return
		}
		if mode != "success" {
			fmt.Fprintf(w, `{"id":"%s","model":"seedance-2.5","status":"failed","error":{"code":"%s","message":"provider rejected reference"}}`, id, mode)
			return
		}
		fmt.Fprintf(w, `{"id":"%s","model":"seedance-2.5","status":"succeeded","content":{"video_url":"https://example.test/result.mp4"},"usage":{"total_tokens":100}}`, id)
	}))
	t.Cleanup(p.server.Close)
	return p
}
func (p *faceTestProvider) calls() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.bodies...)
}

func setupFaceDispatch(t *testing.T, sourceMode string, sourceHTTP, targetHTTP int, models ...string) (*model.Task, *faceTestProvider, *faceTestProvider) {
	t.Helper()
	db := setupVideoBatchDispatchDB(t)
	require.NoError(t, db.AutoMigrate(&model.Ability{}, &model.VideoPoll{}, &model.VideoPollChannel{}, &model.VideoReconciliation{}))
	oldCatalog, oldCache, oldDispatch, oldAdaptor := ratio_setting.VideoCatalogJSON(), common.MemoryCacheEnabled, service.VideoSubmitDispatcher, service.GetTaskAdaptorFunc
	common.MemoryCacheEnabled = false
	service.VideoSubmitDispatcher = nil // Test the durable restart path before sending.
	service.GetTaskAdaptorFunc = func(platform constant.TaskPlatform) service.TaskPollingAdaptor { return GetTaskAdaptor(platform) }
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog))
		common.MemoryCacheEnabled = oldCache
		service.VideoSubmitDispatcher = oldDispatch
		service.GetTaskAdaptorFunc = oldAdaptor
	})
	t.Cleanup(service.SetVideoCallbackSigningKeyForTest("face-test-signing-key"))
	t.Setenv("VIDEO_CALLBACK_BASE_URL", "https://callback.test")
	spec := ratio_setting.VideoTemplate("seedance")
	spec.ID, spec.Label, spec.SourceGroup = "seedance-2.5", "Seedance 2.5", "seedance"
	if len(models) > 0 {
		spec.ID = models[0]
	}
	sourceModel := "doubao-seedance-2-5-260628"
	if spec.ID == "seedance-2.0" {
		sourceModel = "doubao-seedance-2-0-260128"
	}
	spec.Resolutions = []string{"720p"}
	spec.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 1, Input: 1}}}
	catalog, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(catalog)))
	source := newFaceTestProvider(t, "cgt-source", sourceMode, sourceHTTP)
	targetMode := "success"
	if targetHTTP == http.StatusPaymentRequired {
		targetMode = model.SeedanceInsufficientBalanceCode
	}
	target := newFaceTestProvider(t, "cgt-target", targetMode, targetHTTP)
	for _, route := range []struct {
		id       int
		provider *faceTestProvider
		upstream string
		face     bool
		cost     float64
	}{{701, source, sourceModel, false, 70}, {702, target, spec.ID, true, 88}} {
		settings, err := common.Marshal(dto.ChannelSettings{SeedanceRoutes: map[string]dto.SeedanceRouteSettings{spec.ID: {FacesVerified: route.face, PricesCNY: map[string]dto.SeedanceRoutePrice{"720p": {WithoutReferenceVideo: route.cost, WithReferenceVideo: route.cost / 2}}}}})
		require.NoError(t, err)
		mapping, err := common.Marshal(map[string]string{spec.ID: route.upstream})
		require.NoError(t, err)
		s, m := string(settings), string(mapping)
		require.NoError(t, db.Create(&model.Channel{Id: route.id, Type: 54, Status: 1, Key: fmt.Sprintf("provider-key-%d", route.id), BaseURL: &route.provider.server.URL, Models: spec.ID, Group: "seedance", Setting: &s, ModelMapping: &m}).Error)
		require.NoError(t, db.Create(&model.Ability{Group: "seedance", Model: spec.ID, ChannelId: route.id, Enabled: true}).Error)
	}
	row := &model.VideoSubmission{ID: "face-submission", RequestHash: "face-submission", UserID: 1, TokenID: 2, Market: "domestic", PublicTaskID: "task_face_fallback", RequestID: "face-request"}
	won, err := model.ClaimVideoSubmission(context.Background(), row)
	require.NoError(t, err)
	require.True(t, won)
	require.NoError(t, model.AdmitVideoSubmission(context.Background(), row, 701, 0, 0))
	task := &model.Task{TaskID: row.PublicTaskID, Platform: "54", Group: "seedance", ChannelId: 701, UserId: 1, Quota: 100, Status: model.TaskStatusSubmitting, Progress: "0%", SubmitTime: time.Now().Unix(), Properties: model.Properties{OriginModelName: spec.ID, UpstreamModelName: sourceModel}, PrivateData: model.TaskPrivateData{TokenId: 2, WalletMarket: "domestic", BillingContext: &model.TaskBillingContext{PricebookID: "VideoModelCatalog", PricingVersion: "frozen-v1", BillingCurrency: "CNY", OriginModelName: spec.ID, ModelRatio: 2, GroupRatio: 1, PerCallBilling: true, PreConsumed: true}}}
	body, err := common.Marshal(map[string]any{"model": task.Properties.UpstreamModelName, "resolution": "720p", "duration": 5, "generate_audio": false, "callback_url": service.VideoCallbackURL(task.TaskID), "content": []any{map[string]any{"type": "text", "text": "reference portrait"}, map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.test/face.jpg"}}}})
	require.NoError(t, err)
	plan := &model.VideoSubmitPlan{TaskID: task.ID, SubmissionID: row.ID, UserID: 1, TokenID: 2, Market: "domestic", RequestID: row.RequestID, ChannelID: 701, Platform: "54", RoutingGroup: "seedance", ModelName: spec.ID, UpstreamModelName: task.Properties.UpstreamModelName, IsModelMapped: true, RequestPath: "/v1/videos", RequestMethod: "POST", ContentType: "application/json", Payload: body}
	require.NoError(t, model.ReserveVideoTaskWithPlan(context.Background(), row.ID, task, "wallet_only", "", plan))
	return task, source, target
}

func loadFaceTask(t *testing.T, id int64) *model.Task {
	t.Helper()
	var task model.Task
	require.NoError(t, model.DB.First(&task, id).Error)
	return &task
}
func pollFaceTask(t *testing.T, task *model.Task) {
	t.Helper()
	id := task.GetUpstreamTaskID()
	require.NoError(t, service.UpdateVideoTasks(context.Background(), task.Platform, map[int][]string{task.ChannelId: {id}}, map[string]*model.Task{id: task}))
}
func assertFaceBalances(t *testing.T, amount int) {
	t.Helper()
	var user model.User
	var token model.Token
	require.NoError(t, model.DB.First(&user, 1).Error)
	require.NoError(t, model.DB.First(&token, 2).Error)
	require.Equal(t, amount, user.Quota)
	require.Equal(t, amount, token.RemainQuota)
}

func TestSeedanceFaceFallbackSyncAndAsyncPreservesReceiptQuoteAndSingleCharge(t *testing.T) {
	for _, status := range []int{0, 400, 200} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			task, source, target := setupFaceDispatch(t, "InputImageSensitiveContentDetected.PrivacyInformation", status, 0)
			originalID := task.TaskID
			DispatchReservedVideoSubmit(context.Background(), task.ID)
			if status == 0 {
				task = loadFaceTask(t, task.ID)
				pollFaceTask(t, task)
			}
			task = loadFaceTask(t, task.ID)
			require.Equal(t, model.TaskStatusSubmitting, task.Status)
			require.Equal(t, originalID, task.TaskID)
			require.Equal(t, "seedance-2.5", task.Properties.OriginModelName)
			require.Equal(t, 1, task.PrivateData.VideoSubmitAttempt)
			require.Equal(t, 702, task.ChannelId)
			require.Empty(t, target.calls(), "durable plan survives a stopped sender")
			assertFaceBalances(t, 4900)
			frozen := *task.PrivateData.BillingContext
			ids, err := model.UndispatchedVideoSubmitTaskIDs(context.Background(), 8)
			require.NoError(t, err)
			require.Contains(t, ids, task.ID)
			DispatchReservedVideoSubmit(context.Background(), task.ID)
			DispatchReservedVideoSubmit(context.Background(), task.ID)
			require.Len(t, source.calls(), 1)
			require.Len(t, target.calls(), 1)
			require.Contains(t, target.calls()[0], `"model":"seedance-2.5"`)
			require.Contains(t, target.calls()[0], `"generate_audio":false`)
			require.Contains(t, target.calls()[0], "attempt=1")
			task = loadFaceTask(t, task.ID)
			require.Equal(t, &frozen, task.PrivateData.BillingContext)
			pollFaceTask(t, task)
			task = loadFaceTask(t, task.ID)
			require.EqualValues(t, model.TaskStatusSuccess, task.Status)
			require.Equal(t, 100, task.Quota)
			assertFaceBalances(t, 4900)
			var user model.User
			require.NoError(t, model.DB.First(&user, 1).Error)
			require.Equal(t, 1, user.RequestCount)
		})
	}
}

func TestSeedanceFaceFallbackNeverRetriesUnknownPolicyOrUnavailableRoutes(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		status     int
		disable    bool
		want       model.TaskStatus
		balance    int
	}{
		{"policy", "InputImageSensitiveContentDetected.PolicyViolation", 400, false, model.TaskStatusFailure, 5000},
		{"generic", "InputImageSensitiveContentDetected", 400, false, model.TaskStatusFailure, 5000},
		{"output", "OutputVideoSensitiveContentDetected.PrivacyInformation", 400, false, model.TaskStatusFailure, 5000},
		{"unknown500", "InputImageSensitiveContentDetected.PrivacyInformation", 500, false, model.TaskStatusReconciling, 4900},
		{"no-verified-route", "InputImageSensitiveContentDetected.PrivacyInformation", 400, true, model.TaskStatusFailure, 5000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task, source, target := setupFaceDispatch(t, tc.code, tc.status, 0)
			if tc.disable {
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 702).Update("status", 2).Error)
			}
			DispatchReservedVideoSubmit(context.Background(), task.ID)
			task = loadFaceTask(t, task.ID)
			require.Equal(t, tc.want, task.Status)
			require.Zero(t, task.PrivateData.VideoSubmitAttempt)
			require.Len(t, source.calls(), 1)
			require.Empty(t, target.calls())
			assertFaceBalances(t, tc.balance)
		})
	}
}

func TestSeedanceFaceFallbackFailureRefundsOnceAndStalePollCannotOverwrite(t *testing.T) {
	task, source, target := setupFaceDispatch(t, "InputVideoSensitiveContentDetected.PrivacyInformation", 0, 404)
	DispatchReservedVideoSubmit(context.Background(), task.ID)
	old := *loadFaceTask(t, task.ID)
	pollFaceTask(t, &old)
	DispatchReservedVideoSubmit(context.Background(), task.ID)
	task = loadFaceTask(t, task.ID)
	require.EqualValues(t, model.TaskStatusFailure, task.Status)
	assertFaceBalances(t, 5000)
	pollFaceTask(t, &old)
	DispatchReservedVideoSubmit(context.Background(), task.ID)
	require.Len(t, source.calls(), 1)
	require.Len(t, target.calls(), 1)
	task = loadFaceTask(t, task.ID)
	require.EqualValues(t, model.TaskStatusFailure, task.Status)
	assertFaceBalances(t, 5000)
	var refunds int64
	require.NoError(t, model.DB.Model(&model.Log{}).Where("type = ?", model.LogTypeRefund).Count(&refunds).Error)
	require.EqualValues(t, 1, refunds)
}

func TestSeedanceSuccessfulCheapRouteDoesNotSendBackup(t *testing.T) {
	task, source, target := setupFaceDispatch(t, "success", 0, 0)
	DispatchReservedVideoSubmit(context.Background(), task.ID)
	task = loadFaceTask(t, task.ID)
	pollFaceTask(t, task)
	task = loadFaceTask(t, task.ID)
	require.EqualValues(t, model.TaskStatusSuccess, task.Status)
	require.Zero(t, task.PrivateData.VideoSubmitAttempt)
	require.Len(t, source.calls(), 1)
	require.Empty(t, target.calls())
	assertFaceBalances(t, 4900)
	require.False(t, strings.Contains(source.calls()[0], "attempt=1"))
}

func TestSeedanceFaceFallbackUnbuildableTargetRefundsOriginalFailure(t *testing.T) {
	task, source, target := setupFaceDispatch(t, "InputImageSensitiveContentDetected.PrivacyInformation", 0, 0)
	var channel model.Channel
	require.NoError(t, model.DB.First(&channel, 702).Error)
	settings := channel.GetSetting()
	settings.SeedanceReferenceTransport = map[string]string{"default": "invalid-policy"}
	encoded, err := common.Marshal(settings)
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&channel).Update("setting", string(encoded)).Error)
	DispatchReservedVideoSubmit(context.Background(), task.ID)
	pollFaceTask(t, loadFaceTask(t, task.ID))
	task = loadFaceTask(t, task.ID)
	require.EqualValues(t, model.TaskStatusFailure, task.Status)
	require.Zero(t, task.PrivateData.VideoSubmitAttempt)
	assertFaceBalances(t, 5000)
	require.Len(t, source.calls(), 1)
	require.Empty(t, target.calls(), "an invalid payload never reaches the provider")
}

func TestSeedanceOnlineReservationUsesDurablePlanAndFaceFallback(t *testing.T) {
	original, source, target := setupFaceDispatch(t, "InputImageSensitiveContentDetected.PrivacyInformation", 400, 0)
	ctx := context.Background()
	original.Status = model.TaskStatusFailure
	_, err := model.CompleteTaskBillingContext(ctx, original, model.TaskStatusSubmitting, 0, true)
	require.NoError(t, err)
	require.NoError(t, model.DB.AutoMigrate(&model.OnlineTaskOperation{}))
	placeholder := &model.Task{TaskID: "task_online_face", UserId: 1, Status: model.TaskStatusQueued, PrivateData: model.TaskPrivateData{WalletMarket: model.WalletMarketDomestic}}
	require.NoError(t, model.DB.Create(placeholder).Error)
	createdAt, siteMarket := placeholder.CreatedAt, placeholder.SiteMarket
	require.NoError(t, model.DB.Create(&model.OnlineTaskOperation{TaskID: placeholder.TaskID, UserId: 1, DispatchPhase: model.OnlineTaskDispatchPhaseVideoExecuting}).Error)
	submission := &model.VideoSubmission{ID: placeholder.TaskID, PublicTaskID: placeholder.TaskID, UserID: 1, Market: model.WalletMarketDomestic, State: "submitting", ChannelID: 701}
	require.NoError(t, model.DB.Create(submission).Error)
	var channel model.Channel
	require.NoError(t, model.DB.First(&channel, 701).Error)
	plan := &model.VideoSubmitPlan{SubmissionID: submission.ID, UserID: 1, Market: submission.Market, ModelName: "seedance-2.5", UpstreamModelName: "doubao-seedance-2-5-260628", RoutingGroup: "seedance", ChannelID: 701, Platform: "54", Payload: []byte(`{"model":"doubao-seedance-2-5-260628","prompt":"portrait scene","duration":5,"resolution":"720p"}`)}
	c, cancel := newVideoSubmitRelayContext(ctx, plan, submission, &channel, placeholder, channel.Key, 0, true)
	defer cancel()
	c.Set(service.OnlineVideoExistingTaskKey, placeholder.ID)
	info, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	require.NoError(t, err)
	info.InitChannelMeta(c)
	applyVideoSubmitPlanToRelayInfo(info, plan, nil)
	info.PublicTaskID, info.PriceData.Quota, info.Action = placeholder.TaskID, 100, constant.TaskActionGenerate
	info.PriceData.ModelRatio, info.PriceData.GroupRatioInfo.GroupRatio = 2, 1
	info.UserSetting.BillingPreference = "wallet_only"
	result, taskErr := deferReservedVideoSubmit(c, info, plan.Payload, "54")
	require.Nil(t, taskErr)
	require.True(t, result.Deferred)
	require.Equal(t, placeholder.ID, result.ReservedTaskID)
	var reserved model.VideoSubmitPlan
	require.NoError(t, model.DB.First(&reserved, "task_id = ?", placeholder.ID).Error)
	require.Zero(t, reserved.TokenID)
	require.Empty(t, source.calls())
	DispatchReservedVideoSubmit(ctx, placeholder.ID)
	task := loadFaceTask(t, placeholder.ID)
	require.Equal(t, 1, task.PrivateData.VideoSubmitAttempt)
	DispatchReservedVideoSubmit(ctx, placeholder.ID)
	task = loadFaceTask(t, placeholder.ID)
	require.Equal(t, placeholder.TaskID, task.TaskID)
	require.Equal(t, createdAt, task.CreatedAt)
	require.Equal(t, siteMarket, task.SiteMarket)
	require.Equal(t, 100, task.Quota)
	require.Zero(t, task.PrivateData.TokenId)
	require.Len(t, source.calls(), 1)
	require.Len(t, target.calls(), 1)
	var user model.User
	var token model.Token
	require.NoError(t, model.DB.First(&user, 1).Error)
	require.NoError(t, model.DB.First(&token, 2).Error)
	require.Equal(t, 4900, user.Quota)
	require.Equal(t, 5000, token.RemainQuota, "online holds do not touch API tokens")
}

func TestSeedanceFaceFallbackBatchPositionsKeepOneReservationEach(t *testing.T) {
	old, source, target := setupFaceDispatch(t, "InputImageSensitiveContentDetected.PrivacyInformation", 400, 0)
	ctx := context.Background()
	old.Status = model.TaskStatusFailure
	result, err := model.CompleteTaskBillingContext(ctx, old, model.TaskStatusSubmitting, 0, true)
	require.NoError(t, err)
	require.True(t, result.Won)
	var originalPlan model.VideoSubmitPlan
	require.NoError(t, model.DB.First(&originalPlan, "task_id = ?", old.ID).Error)
	row := &model.VideoSubmission{ID: "face-batch-sub", RequestHash: "face-batch-sub", UserID: 1, TokenID: 2, Market: "domestic", PublicTaskID: "task_batch_first"}
	won, err := model.ClaimVideoSubmission(ctx, row)
	require.NoError(t, err)
	require.True(t, won)
	require.NoError(t, model.AdmitVideoBatchSubmission(ctx, row, 701, 2, 0, 0))
	batch := &model.VideoBatch{ID: model.GenerateVideoBatchID(), UserID: 1, TokenID: 2, Market: "domestic", SubmissionID: row.ID, RequestedCount: 2, ChannelID: 701, Platform: "54", RoutingGroup: "seedance", ModelName: "seedance-2.5", Payload: originalPlan.Payload}
	var tasks []*model.Task
	var items []model.VideoBatchItem
	for i, public := range []string{row.PublicTaskID, "task_batch_second"} {
		task := &model.Task{TaskID: public, Platform: "54", Group: "seedance", ChannelId: 701, UserId: 1, Quota: 100, Status: model.TaskStatusSubmitting, Progress: "0%", SubmitTime: time.Now().Unix(), Properties: old.Properties, PrivateData: model.TaskPrivateData{TokenId: 2, WalletMarket: "domestic", BillingContext: old.PrivateData.BillingContext}}
		tasks = append(tasks, task)
		items = append(items, model.VideoBatchItem{ItemIndex: i, PublicTaskID: public})
	}
	require.NoError(t, model.ReserveVideoBatch(ctx, row.ID, batch, tasks, items, "wallet_only", ""))
	DispatchVideoBatch(ctx, batch.ID)
	require.Len(t, source.calls(), 2)
	require.Empty(t, target.calls())
	assertFaceBalances(t, 4800)
	_, storedItems, err := model.GetVideoBatchBySubmission(ctx, row.ID)
	require.NoError(t, err)
	for _, item := range storedItems {
		task := loadFaceTask(t, item.TaskID)
		require.Equal(t, 1, task.PrivateData.VideoSubmitAttempt)
		DispatchReservedVideoSubmit(ctx, task.ID)
		DispatchReservedVideoSubmit(ctx, task.ID)
		task = loadFaceTask(t, task.ID)
		pollFaceTask(t, task)
		task = loadFaceTask(t, task.ID)
		require.EqualValues(t, model.TaskStatusSuccess, task.Status)
		require.Equal(t, item.PublicTaskID, task.TaskID)
	}
	DispatchVideoBatch(ctx, batch.ID)
	require.Len(t, source.calls(), 2)
	require.Len(t, target.calls(), 2)
	assertFaceBalances(t, 4800)
	for _, item := range storedItems {
		var stored model.VideoBatchItem
		require.NoError(t, model.DB.First(&stored, item.ID).Error)
		require.NotZero(t, stored.AcceptedAt)
	}
}

func TestSeedanceBytePlusGenericRealPersonFallbackAndFailurePersistence(t *testing.T) {
	const (
		code    = "InputSensitiveContentDetected.PrivacyInformation"
		rawBody = `{"error":{"code":"InputSensitiveContentDetected.PrivacyInformation","message":"The request failed because the input may contain a real person. Request id: 021796367830185f6ba3ba09f8d739ff3017972d8947b2eab4f3a","param":"content[2]","type":"BadRequest"}}`
		wantZH  = "参考素材疑似包含真人形象，该模型拒绝生成。请检查并更换参考素材后重新生成。"
	)

	t.Run("triggers_face_fallback_when_verified_backup_exists", func(t *testing.T) {
		task, source, target := setupFaceDispatch(t, code, http.StatusBadRequest, 0)
		DispatchReservedVideoSubmit(context.Background(), task.ID)
		task = loadFaceTask(t, task.ID)
		require.Equal(t, model.TaskStatusSubmitting, task.Status)
		require.Equal(t, 1, task.PrivateData.VideoSubmitAttempt)
		require.Equal(t, 702, task.ChannelId)

		DispatchReservedVideoSubmit(context.Background(), task.ID)
		require.Len(t, source.calls(), 1)
		require.Len(t, target.calls(), 1)
		pollFaceTask(t, loadFaceTask(t, task.ID))
		task = loadFaceTask(t, task.ID)
		require.EqualValues(t, model.TaskStatusSuccess, task.Status)
	})

	t.Run("persists_clean_localized_fail_reason_and_code_without_backup", func(t *testing.T) {
		task, _, _ := setupFaceDispatch(t, code, http.StatusBadRequest, 0)
		// Replace source channel URL with a server returning the exact BytePlus 400 JSON body.
		bpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(rawBody))
		}))
		t.Cleanup(bpServer.Close)
		require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 701).Update("base_url", bpServer.URL).Error)
		require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 702).Update("status", 2).Error)

		DispatchReservedVideoSubmit(context.Background(), task.ID)
		failed := loadFaceTask(t, task.ID)
		require.EqualValues(t, model.TaskStatusFailure, failed.Status)
		require.Equal(t, wantZH, failed.FailReason)
		require.NotContains(t, failed.FailReason, "021796367830")
		require.NotContains(t, failed.FailReason, "{")
		require.Equal(t, wantZH, failed.PublicFailReason())
		require.Equal(t, code, failed.PrivateData.FailureErrorCode)
		require.Equal(t, rawBody, failed.PrivateData.VideoSubmissionDiagnostic)
		assertFaceBalances(t, 5000)

		// Managed video projection exposes both the structured code and clean localized copy.
		caller := service.MediaTaskCaller{UserID: 1, TokenID: 2, Market: model.WalletMarketDomestic, Lang: "zh-CN"}
		subID := service.VideoSubmissionIdentity(caller, "video/bp-real-person")
		require.NoError(t, model.DB.Model(&model.VideoSubmission{}).Where("id = ?", "face-submission").Update("id", subID).Error)
		failed.PrivateData.VideoSubmissionID = subID
		require.NoError(t, failed.Update())

		out, err := service.ResolveManagedVideoTask(context.Background(), caller, "video/bp-real-person")
		require.NoError(t, err)
		require.Equal(t, "failed", out.Status)
		require.NotNil(t, out.Error)
		require.Equal(t, code, out.Error.Reason)
		require.Equal(t, wantZH, out.Error.Message)
		require.Equal(t, wantZH, out.Error.UserMessage)
		require.NotContains(t, out.Error.Message, "021796367830")
	})
}
