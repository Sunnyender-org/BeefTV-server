package router

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

const (
	onlineTaskRouteModel       = "gpt-image-2"
	onlineTaskRouteMemberGroup = "member"
	onlineTaskRouteUserID      = 7101
	onlineTaskRouteOtherUserID = 7102
)

type onlineTaskSubmitResponse struct {
	TaskID     string `json:"task_id"`
	Status     string `json:"status"`
	PollURL    string `json:"poll_url"`
	ArtifactID string `json:"artifact_id"`
	Replayed   bool   `json:"replayed"`
}

type onlineTaskStateResponse struct {
	TaskID       string `json:"task_id"`
	Type         string `json:"type"`
	Status       string `json:"status"`
	Progress     string `json:"progress"`
	ArtifactID   string `json:"artifact_id"`
	ErrorCode    string `json:"error_code"`
	ErrorMessage string `json:"error_message"`
	UpdatedAt    int64  `json:"updated_at"`
}

type onlineTaskRouteFixture struct {
	t           *testing.T
	db          *gorm.DB
	engine      *gin.Engine
	users       map[int]*model.User
	cookies     map[int][]*http.Cookie
	storeDir    string
	upstream    *httptest.Server
	upstreamHit atomic.Int64
}

type onlineTaskLifecycle struct {
	Task      model.Task
	Operation model.OnlineTaskOperation
	Artifact  model.Artifact
	Payload   model.OnlineTaskPayload
	Ledger    model.OnlineTaskBillingLedger
}

func TestOnlineExperienceTaskSubmitRequiresAuthenticatedV3Rollout(t *testing.T) {
	tests := []struct {
		name          string
		authenticated bool
		rollout       operation_setting.OnlineExperienceSetting
		hardOff       string
		key           string
		body          []byte
		wantStatus    int
		wantCode      string
	}{
		{
			name:          "user auth is mandatory",
			authenticated: false,
			rollout: operation_setting.OnlineExperienceSetting{
				Mode: operation_setting.OnlineExperienceModeOn,
			},
			key:        "idem-auth-required-0001",
			body:       onlineTaskRequestBody(t, "auth required", nil),
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:          "rollout off fails closed",
			authenticated: true,
			rollout: operation_setting.OnlineExperienceSetting{
				Mode:           operation_setting.OnlineExperienceModeOff,
				RolloutVersion: "stage2b-off",
			},
			key:        "idem-rollout-off-0001",
			body:       onlineTaskRequestBody(t, "rollout off", nil),
			wantStatus: http.StatusNotFound,
			wantCode:   "ONLINE_EXPERIENCE_NOT_AVAILABLE",
		},
		{
			name:          "hard off overrides rollout on",
			authenticated: true,
			rollout: operation_setting.OnlineExperienceSetting{
				Mode:           operation_setting.OnlineExperienceModeOn,
				RolloutVersion: "stage2b-on-but-hard-off",
			},
			hardOff:    "true",
			key:        "idem-hard-off-000001",
			body:       onlineTaskRequestBody(t, "hard off", nil),
			wantStatus: http.StatusNotFound,
			wantCode:   "ONLINE_EXPERIENCE_NOT_AVAILABLE",
		},
		{
			name:          "short idempotency key is invalid",
			authenticated: true,
			rollout: operation_setting.OnlineExperienceSetting{
				Mode:           operation_setting.OnlineExperienceModeOn,
				RolloutVersion: "stage2b-invalid-key",
			},
			key:        "too-short",
			body:       onlineTaskRequestBody(t, "invalid key", nil),
			wantStatus: http.StatusBadRequest,
		},
		{
			name:          "invalid typed operation is rejected",
			authenticated: true,
			rollout: operation_setting.OnlineExperienceSetting{
				Mode:           operation_setting.OnlineExperienceModeOn,
				RolloutVersion: "stage2b-invalid-body",
			},
			key: "idem-invalid-body-0001",
			body: onlineTaskRequestBody(t, "invalid operation", map[string]any{
				"operation": "delete",
			}),
			wantStatus: http.StatusBadRequest,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fixture := setupOnlineTaskRouteFixture(t)
			restoreOnlineExperienceRouteSetting(t, test.rollout)
			t.Setenv("ONLINE_EXPERIENCE_HARD_OFF", test.hardOff)
			quotaBefore := fixture.userQuota(onlineTaskRouteUserID)

			userID := 0
			if test.authenticated {
				userID = onlineTaskRouteUserID
			}
			recorder := fixture.request(http.MethodPost, "/api/online/tasks", userID, test.key, test.body)

			require.Equal(t, test.wantStatus, recorder.Code, recorder.Body.String())
			if test.wantCode != "" {
				require.Equal(t, test.wantCode, onlineTaskErrorCode(t, recorder.Body.Bytes()))
			}
			fixture.requireLifecycleCounts(0)
			require.Equal(t, quotaBefore, fixture.userQuota(onlineTaskRouteUserID))
			require.Zero(t, fixture.upstreamHit.Load())
		})
	}
}

func TestOnlineExperienceTaskSubmitValidatesServerCapabilityWithoutMutation(t *testing.T) {
	tests := []struct {
		name string
		body []byte
	}{
		{
			name: "operation must be declared by one eligible channel",
			body: onlineTaskRequestBody(t, "unsupported edit", map[string]any{
				"operation": "edit",
				"model":     "image-generate-only",
			}),
		},
		{
			name: "requested group cannot expand authenticated eligibility",
			body: onlineTaskRequestBody(t, "foreign group", map[string]any{
				"model": "gpt-image-staff",
				"group": "staff-only",
			}),
		},
		{
			name: "unknown requested group is not silently replaced",
			body: onlineTaskRequestBody(t, "wrong group", map[string]any{
				"group": "not-a-member-group",
			}),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fixture := setupOnlineTaskRouteFixture(t)
			enableOnlineTaskRouteV3(t)
			quotaBefore := fixture.userQuota(onlineTaskRouteUserID)

			recorder := fixture.request(
				http.MethodPost,
				"/api/online/tasks",
				onlineTaskRouteUserID,
				"idem-capability-000001",
				test.body,
			)

			require.Equal(t, http.StatusUnprocessableEntity, recorder.Code, recorder.Body.String())
			require.Equal(t, "ONLINE_CAPABILITY_UNAVAILABLE", onlineTaskErrorCode(t, recorder.Body.Bytes()))
			fixture.requireLifecycleCounts(0)
			require.Equal(t, quotaBefore, fixture.userQuota(onlineTaskRouteUserID))
			require.Zero(t, fixture.upstreamHit.Load())
		})
	}
}

func TestOnlineExperienceTaskSubmitRejectsForeignSourceArtifactWithoutMutation(t *testing.T) {
	fixture := setupOnlineTaskRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	foreignArtifact, err := model.CreateArtifact(&model.Artifact{
		UserId:     onlineTaskRouteOtherUserID,
		Type:       model.ArtifactTypeImage,
		MimeType:   "image/png",
		Filename:   "foreign.png",
		StorageKey: "foreign/foreign.png",
		SizeBytes:  10,
		Status:     model.ArtifactStatusReady,
	})
	require.NoError(t, err)
	quotaBefore := fixture.userQuota(onlineTaskRouteUserID)

	recorder := fixture.request(
		http.MethodPost,
		"/api/online/tasks",
		onlineTaskRouteUserID,
		"idem-foreign-source-0001",
		onlineTaskRequestBody(t, "edit a foreign artifact", map[string]any{
			"operation":          "edit",
			"source_artifact_id": foreignArtifact.PublicID,
		}),
	)

	require.Equal(t, http.StatusUnprocessableEntity, recorder.Code, recorder.Body.String())
	require.Equal(t, "SOURCE_ARTIFACT_UNAVAILABLE", onlineTaskErrorCode(t, recorder.Body.Bytes()))
	require.Zero(t, fixture.countRows(&model.Task{}))
	require.Zero(t, fixture.countRows(&model.OnlineTaskOperation{}))
	require.Zero(t, fixture.countRows(&model.OnlineTaskPayload{}))
	require.Zero(t, fixture.countRows(&model.OnlineTaskBillingLedger{}))
	require.Equal(t, int64(1), fixture.countRows(&model.Artifact{}))
	require.Equal(t, quotaBefore, fixture.userQuota(onlineTaskRouteUserID))
	require.Zero(t, fixture.upstreamHit.Load())
}

func TestOnlineExperienceTaskSubmitRejectsForeignMessageReferenceWithoutMutation(t *testing.T) {
	fixture := setupOnlineTaskRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	foreignSession, err := model.CreateChatSession(onlineTaskRouteOtherUserID, "foreign session", onlineTaskRouteModel)
	require.NoError(t, err)
	foreignMessage, err := model.CreateChatMessage(&model.ChatMessage{
		SessionPublicID: foreignSession.PublicID,
		UserId:          onlineTaskRouteOtherUserID,
		Role:            "assistant",
		Status:          model.ChatMessageStatusCompleted,
		Model:           onlineTaskRouteModel,
		Content:         "foreign message",
	})
	require.NoError(t, err)
	quotaBefore := fixture.userQuota(onlineTaskRouteUserID)

	recorder := fixture.request(
		http.MethodPost,
		"/api/online/tasks",
		onlineTaskRouteUserID,
		"idem-foreign-message-0001",
		onlineTaskRequestBody(t, "do not attach a foreign message", map[string]any{
			"message_id": foreignMessage.PublicID,
		}),
	)

	require.Equal(t, http.StatusUnprocessableEntity, recorder.Code, recorder.Body.String())
	require.Equal(t, "SOURCE_ARTIFACT_UNAVAILABLE", onlineTaskErrorCode(t, recorder.Body.Bytes()))
	fixture.requireLifecycleCounts(0)
	require.Equal(t, quotaBefore, fixture.userQuota(onlineTaskRouteUserID))
	require.Zero(t, fixture.upstreamHit.Load())
}

func TestOnlineExperienceTaskSubmitPersistsLifecycleAndFundingBeforeAccepted(t *testing.T) {
	t.Run("wallet", func(t *testing.T) {
		fixture := setupOnlineTaskRouteFixture(t)
		enableOnlineTaskRouteV3(t)
		prompt := "stage2b wallet durable prompt"
		quotaBefore := fixture.userQuota(onlineTaskRouteUserID)

		recorder := fixture.request(
			http.MethodPost,
			"/api/online/tasks",
			onlineTaskRouteUserID,
			"idem-wallet-submit-0001",
			onlineTaskRequestBody(t, prompt, nil),
		)
		response := requireOnlineTaskAccepted(t, recorder)
		lifecycle := fixture.loadLifecycle(response.TaskID)

		require.False(t, response.Replayed)
		require.Equal(t, response.ArtifactID, lifecycle.Artifact.PublicID)
		require.Equal(t, onlineTaskRouteUserID, lifecycle.Task.UserId)
		require.Equal(t, string(model.TaskStatusQueued), string(lifecycle.Task.Status))
		require.Equal(t, onlineTaskRouteUserID, lifecycle.Operation.UserId)
		require.Equal(t, lifecycle.Task.TaskID, lifecycle.Operation.TaskID)
		require.Equal(t, lifecycle.Artifact.PublicID, lifecycle.Operation.ArtifactPublicID)
		require.Equal(t, onlineTaskRouteUserID, lifecycle.Artifact.UserId)
		require.Equal(t, lifecycle.Task.TaskID, lifecycle.Artifact.TaskID)
		require.Equal(t, model.ArtifactStatusUploading, lifecycle.Artifact.Status)
		require.Equal(t,
			fmt.Sprintf("%d/%s/result", onlineTaskRouteUserID, lifecycle.Artifact.PublicID),
			lifecycle.Artifact.StorageKey,
		)
		require.EqualValues(t, service.GeneratedArtifactReservationBytes(model.ArtifactTypeImage), lifecycle.Artifact.SizeBytes)
		require.Equal(t, onlineTaskRouteUserID, lifecycle.Payload.UserId)
		require.Equal(t, lifecycle.Task.TaskID, lifecycle.Payload.TaskID)
		require.Contains(t, lifecycle.Payload.PayloadJSON, prompt)
		require.Equal(t, onlineTaskRouteUserID, lifecycle.Ledger.UserId)
		require.Equal(t, lifecycle.Task.TaskID, lifecycle.Ledger.TaskID)
		require.Equal(t, "reserved", lifecycle.Ledger.State)
		require.Equal(t, service.BillingSourceWallet, lifecycle.Ledger.FundingSource)
		require.Greater(t, lifecycle.Ledger.ReservedQuota, int64(0))
		require.Equal(t, lifecycle.Ledger.ReservedQuota, lifecycle.Ledger.WalletReserved)
		require.Zero(t, lifecycle.Ledger.SubscriptionReserved)
		require.Equal(t, quotaBefore-int(lifecycle.Ledger.ReservedQuota), fixture.userQuota(onlineTaskRouteUserID))
		require.EqualValues(t, lifecycle.Ledger.ReservedQuota, lifecycle.Task.Quota)
		require.Zero(t, lifecycle.Task.PrivateData.TokenId)
		require.Zero(t, fixture.upstreamHit.Load(), "submit must not synchronously call the image upstream")
	})

	t.Run("subscription", func(t *testing.T) {
		fixture := setupOnlineTaskRouteFixture(t)
		enableOnlineTaskRouteV3(t)
		fixture.setBillingPreference(onlineTaskRouteUserID, "subscription_only")
		subscription := fixture.createActiveSubscription(onlineTaskRouteUserID, 5_000_000)
		prompt := "stage2b subscription durable prompt"
		walletBefore := fixture.userQuota(onlineTaskRouteUserID)

		recorder := fixture.request(
			http.MethodPost,
			"/api/online/tasks",
			onlineTaskRouteUserID,
			"idem-sub-submit-0000001",
			onlineTaskRequestBody(t, prompt, nil),
		)
		response := requireOnlineTaskAccepted(t, recorder)
		lifecycle := fixture.loadLifecycle(response.TaskID)

		require.Equal(t, "reserved", lifecycle.Ledger.State)
		require.Equal(t, service.BillingSourceSubscription, lifecycle.Ledger.FundingSource)
		require.Greater(t, lifecycle.Ledger.ReservedQuota, int64(0))
		require.Zero(t, lifecycle.Ledger.WalletReserved)
		require.Equal(t, lifecycle.Ledger.ReservedQuota, lifecycle.Ledger.SubscriptionReserved)
		require.Equal(t, subscription.Id, lifecycle.Ledger.SubscriptionId)
		require.Equal(t, lifecycle.Task.TaskID, lifecycle.Ledger.SubscriptionRequestId)
		require.Equal(t, walletBefore, fixture.userQuota(onlineTaskRouteUserID))
		reloadedSubscription := fixture.getSubscription(subscription.Id)
		require.Equal(t, lifecycle.Ledger.ReservedQuota, reloadedSubscription.AmountUsed)
		var records int64
		require.NoError(t, fixture.db.Model(&model.SubscriptionPreConsumeRecord{}).
			Where("request_id = ?", lifecycle.Ledger.SubscriptionRequestId).
			Count(&records).Error)
		require.Equal(t, int64(1), records)
		require.Zero(t, lifecycle.Task.PrivateData.TokenId)
		require.Zero(t, fixture.upstreamHit.Load())
	})
}

func TestOnlineExperienceTaskSubmitIdempotencyIsUserScopedAndHashBound(t *testing.T) {
	fixture := setupOnlineTaskRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	key := "idem-user-scoped-000001"
	prompt := "canonical idempotent request"
	bodyWithIgnoredOwnerGuesses := onlineTaskRequestBody(t, prompt, map[string]any{
		"user_id":    onlineTaskRouteOtherUserID,
		"channel_id": 999999,
	})
	quotaOneBefore := fixture.userQuota(onlineTaskRouteUserID)

	firstRecorder := fixture.request(http.MethodPost, "/api/online/tasks", onlineTaskRouteUserID, key, bodyWithIgnoredOwnerGuesses)
	first := requireOnlineTaskAccepted(t, firstRecorder)
	require.False(t, first.Replayed)
	firstLifecycle := fixture.loadLifecycle(first.TaskID)

	reorderedBody := []byte(fmt.Sprintf(
		"{\n  \"quality\":\"auto\", \"size\":\"1024x1024\", \"n\":1, \"prompt\":%q, \"model\":%q, \"operation\":\"generate\", \"group\":%q\n}",
		prompt,
		onlineTaskRouteModel,
		onlineTaskRouteMemberGroup,
	))
	replayRecorder := fixture.request(http.MethodPost, "/api/online/tasks", onlineTaskRouteUserID, key, reorderedBody)
	replay := requireOnlineTaskAccepted(t, replayRecorder)
	require.True(t, replay.Replayed)
	require.Equal(t, first, onlineTaskSubmitResponse{
		TaskID:     replay.TaskID,
		Status:     replay.Status,
		PollURL:    replay.PollURL,
		ArtifactID: replay.ArtifactID,
		Replayed:   false,
	})
	require.Equal(t, quotaOneBefore-int(firstLifecycle.Ledger.ReservedQuota), fixture.userQuota(onlineTaskRouteUserID))

	conflictRecorder := fixture.request(
		http.MethodPost,
		"/api/online/tasks",
		onlineTaskRouteUserID,
		key,
		onlineTaskRequestBody(t, prompt+" changed", nil),
	)
	require.Equal(t, http.StatusConflict, conflictRecorder.Code, conflictRecorder.Body.String())
	require.Equal(t, "IDEMPOTENCY_CONFLICT", onlineTaskErrorCode(t, conflictRecorder.Body.Bytes()))

	quotaTwoBefore := fixture.userQuota(onlineTaskRouteOtherUserID)
	otherRecorder := fixture.request(http.MethodPost, "/api/online/tasks", onlineTaskRouteOtherUserID, key, reorderedBody)
	other := requireOnlineTaskAccepted(t, otherRecorder)
	require.False(t, other.Replayed)
	require.NotEqual(t, first.TaskID, other.TaskID)
	otherLifecycle := fixture.loadLifecycle(other.TaskID)
	require.Equal(t, onlineTaskRouteOtherUserID, otherLifecycle.Task.UserId)
	require.Equal(t, onlineTaskRouteOtherUserID, otherLifecycle.Operation.UserId)
	require.Equal(t, onlineTaskRouteOtherUserID, otherLifecycle.Artifact.UserId)
	require.Equal(t, onlineTaskRouteOtherUserID, otherLifecycle.Payload.UserId)
	require.Equal(t, onlineTaskRouteOtherUserID, otherLifecycle.Ledger.UserId)
	require.Equal(t, quotaTwoBefore-int(otherLifecycle.Ledger.ReservedQuota), fixture.userQuota(onlineTaskRouteOtherUserID))

	fixture.requireLifecycleCounts(2)
	fixture.requireTaskHiddenFromUser(first.TaskID, first.ArtifactID, onlineTaskRouteOtherUserID)
	fixture.requireTaskHiddenFromUser(other.TaskID, other.ArtifactID, onlineTaskRouteUserID)
	require.Zero(t, fixture.upstreamHit.Load())
}

func TestOnlineExperienceTaskSubmitReplaySurvivesMutableValidationChanges(t *testing.T) {
	fixture := setupOnlineTaskRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	key := "idem-mutable-replay-0001"
	body := onlineTaskRequestBody(t, "stable replay after capability drift", nil)
	quotaBefore := fixture.userQuota(onlineTaskRouteUserID)

	first := requireOnlineTaskAccepted(t, fixture.request(
		http.MethodPost,
		"/api/online/tasks",
		onlineTaskRouteUserID,
		key,
		body,
	))
	lifecycle := fixture.loadLifecycle(first.TaskID)
	quotaAfterFirst := fixture.userQuota(onlineTaskRouteUserID)
	require.Equal(t, quotaBefore-int(lifecycle.Ledger.ReservedQuota), quotaAfterFirst)

	// A retry after the response was lost must return the committed task even
	// if capability and current pricing have since changed. These validations
	// apply only to a first submission, not to an idempotent readback.
	require.NoError(t, fixture.db.Model(&model.Channel{}).Where("id = ?", 1).Update("status", common.ChannelStatusManuallyDisabled).Error)
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{}`))

	replay := requireOnlineTaskAccepted(t, fixture.request(
		http.MethodPost,
		"/api/online/tasks",
		onlineTaskRouteUserID,
		key,
		body,
	))
	require.True(t, replay.Replayed)
	require.Equal(t, first.TaskID, replay.TaskID)
	require.Equal(t, first.ArtifactID, replay.ArtifactID)
	require.Equal(t, quotaAfterFirst, fixture.userQuota(onlineTaskRouteUserID))
	fixture.requireLifecycleCounts(1)

	conflict := fixture.request(
		http.MethodPost,
		"/api/online/tasks",
		onlineTaskRouteUserID,
		key,
		onlineTaskRequestBody(t, "different request after capability drift", nil),
	)
	require.Equal(t, http.StatusConflict, conflict.Code, conflict.Body.String())
	require.Equal(t, "IDEMPOTENCY_CONFLICT", onlineTaskErrorCode(t, conflict.Body.Bytes()))
	require.Equal(t, quotaAfterFirst, fixture.userQuota(onlineTaskRouteUserID))
}

func TestOnlineExperienceTaskSubmitRollsBackLifecycleAndFundingOnInsertFailure(t *testing.T) {
	tables := []string{
		"tasks",
		"artifacts",
		"online_task_payloads",
		"online_task_billing_ledgers",
		"online_task_operations",
	}
	for _, table := range tables {
		t.Run("wallet_"+table, func(t *testing.T) {
			fixture := setupOnlineTaskRouteFixture(t)
			enableOnlineTaskRouteV3(t)
			quotaBefore := fixture.userQuota(onlineTaskRouteUserID)
			fixture.failInsertsInto(table)

			recorder := fixture.request(
				http.MethodPost,
				"/api/online/tasks",
				onlineTaskRouteUserID,
				"idem-rollback-wallet-01",
				onlineTaskRequestBody(t, "rollback wallet sentinel", nil),
			)

			require.Equal(t, http.StatusInternalServerError, recorder.Code, recorder.Body.String())
			require.NotContains(t, recorder.Body.String(), "injected-stage2b")
			fixture.requireLifecycleCounts(0)
			require.Equal(t, quotaBefore, fixture.userQuota(onlineTaskRouteUserID))
			require.Zero(t, fixture.upstreamHit.Load())
		})
	}

	t.Run("subscription_ledger", func(t *testing.T) {
		fixture := setupOnlineTaskRouteFixture(t)
		enableOnlineTaskRouteV3(t)
		fixture.setBillingPreference(onlineTaskRouteUserID, "subscription_only")
		subscription := fixture.createActiveSubscription(onlineTaskRouteUserID, 5_000_000)
		fixture.failInsertsInto("online_task_billing_ledgers")

		recorder := fixture.request(
			http.MethodPost,
			"/api/online/tasks",
			onlineTaskRouteUserID,
			"idem-rollback-sub-00001",
			onlineTaskRequestBody(t, "rollback subscription sentinel", nil),
		)

		require.Equal(t, http.StatusInternalServerError, recorder.Code, recorder.Body.String())
		fixture.requireLifecycleCounts(0)
		require.Zero(t, fixture.getSubscription(subscription.Id).AmountUsed)
		var preconsumeRecords int64
		require.NoError(t, fixture.db.Model(&model.SubscriptionPreConsumeRecord{}).Count(&preconsumeRecords).Error)
		require.Zero(t, preconsumeRecords)
		require.Zero(t, fixture.upstreamHit.Load())
	})
}

func TestOnlineExperienceTaskSubmitRedactsPublicStateResponseAndLogs(t *testing.T) {
	fixture := setupOnlineTaskRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	promptSecret := "PROMPT_SECRET_STAGE2B_7ab62e"
	headerSecret := "AUTH_SECRET_STAGE2B_d93f1c"
	providerSecret := "PROVIDER_SECRET_STAGE2B_52a0c8"
	require.NoError(t, fixture.db.Model(&model.Channel{}).Where("id = ?", 1).Update("key", providerSecret).Error)
	var gormCaptured bytes.Buffer
	loggedDB := fixture.db.Session(&gorm.Session{Logger: gormlogger.New(
		log.New(&gormCaptured, "", 0),
		gormlogger.Config{LogLevel: gormlogger.Info, Colorful: false},
	)})
	fixture.db = loggedDB
	model.DB = loggedDB
	model.LOG_DB = loggedDB

	var captured bytes.Buffer
	common.LogWriterMu.Lock()
	previousWriter := gin.DefaultWriter
	previousErrorWriter := gin.DefaultErrorWriter
	gin.DefaultWriter = io.MultiWriter(previousWriter, &captured)
	gin.DefaultErrorWriter = io.MultiWriter(previousErrorWriter, &captured)
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultWriter = previousWriter
		gin.DefaultErrorWriter = previousErrorWriter
		common.LogWriterMu.Unlock()
	})

	body := onlineTaskRequestBody(t, promptSecret, map[string]any{
		"user_id":       onlineTaskRouteOtherUserID,
		"channel_id":    1,
		"authorization": headerSecret,
		"provider_headers": map[string]any{
			"X-Provider-Key": providerSecret,
		},
		"file_bytes": providerSecret,
	})
	request := fixture.newRequest(http.MethodPost, "/api/online/tasks", onlineTaskRouteUserID, "idem-redaction-0000001", body)
	request.Header.Set("X-Provider-Authorization", headerSecret)
	recorder := httptest.NewRecorder()
	fixture.engine.ServeHTTP(recorder, request)
	response := requireOnlineTaskAccepted(t, recorder)
	lifecycle := fixture.loadLifecycle(response.TaskID)

	failurePromptSecret := "PROMPT_FAILURE_SECRET_STAGE2B_18b08c"
	fixture.failInsertsInto("online_task_payloads")
	failureRecorder := fixture.request(
		http.MethodPost,
		"/api/online/tasks",
		onlineTaskRouteUserID,
		"idem-redaction-failure-01",
		onlineTaskRequestBody(t, failurePromptSecret, nil),
	)
	require.Equal(t, http.StatusInternalServerError, failureRecorder.Code, failureRecorder.Body.String())

	require.Contains(t, lifecycle.Payload.PayloadJSON, promptSecret)
	require.NotContains(t, lifecycle.Payload.PayloadJSON, headerSecret)
	require.NotContains(t, lifecycle.Payload.PayloadJSON, providerSecret)
	require.Empty(t, lifecycle.Task.Properties.Input)
	require.Empty(t, lifecycle.Task.PrivateData.Key)

	publicTask, err := common.Marshal(lifecycle.Task)
	require.NoError(t, err)
	publicOperation, err := common.Marshal(lifecycle.Operation)
	require.NoError(t, err)
	publicArtifact, err := common.Marshal(lifecycle.Artifact)
	require.NoError(t, err)
	publicLedger, err := common.Marshal(lifecycle.Ledger)
	require.NoError(t, err)
	var logs []model.Log
	require.NoError(t, fixture.db.Find(&logs).Error)
	publicLogs, err := common.Marshal(logs)
	require.NoError(t, err)
	publicSurfaces := []string{
		recorder.Body.String(),
		string(publicTask),
		string(lifecycle.Task.Data),
		string(publicOperation),
		string(publicArtifact),
		lifecycle.Artifact.MetadataJSON,
		string(publicLedger),
		lifecycle.Ledger.PricingSnapshotJSON,
		string(publicLogs),
		captured.String(),
		gormCaptured.String(),
		failureRecorder.Body.String(),
	}
	for _, surface := range publicSurfaces {
		require.NotContains(t, surface, promptSecret)
		require.NotContains(t, surface, failurePromptSecret)
		require.NotContains(t, surface, headerSecret)
		require.NotContains(t, surface, providerSecret)
	}
}

func TestOnlineExperienceTaskGetIsReadOnlyForDurableSubmission(t *testing.T) {
	fixture := setupOnlineTaskRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	recorder := fixture.request(
		http.MethodPost,
		"/api/online/tasks",
		onlineTaskRouteUserID,
		"idem-read-only-get-0001",
		onlineTaskRequestBody(t, "get must remain read only", nil),
	)
	response := requireOnlineTaskAccepted(t, recorder)

	require.NoError(t, fixture.db.Model(&model.Task{}).
		Where("task_id = ?", response.TaskID).
		Updates(map[string]any{
			"status":     model.TaskStatusSuccess,
			"progress":   "100%",
			"updated_at": int64(1_800_000_001),
		}).Error)
	before := fixture.loadLifecycle(response.TaskID)
	quotaBefore := fixture.userQuota(onlineTaskRouteUserID)
	logCountBefore := fixture.countRows(&model.Log{})
	filesBefore := countOnlineTaskRouteFiles(t, fixture.storeDir)

	for i := 0; i < 2; i++ {
		getRecorder := fixture.request(http.MethodGet, "/api/online/tasks/"+response.TaskID, onlineTaskRouteUserID, "", nil)
		require.Equal(t, http.StatusOK, getRecorder.Code, getRecorder.Body.String())
		require.Equal(t, "private, no-store", getRecorder.Header().Get("Cache-Control"))
		var envelope struct {
			Success bool `json:"success"`
			Data    struct {
				Status     string `json:"status"`
				ArtifactID string `json:"artifact_id"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(getRecorder.Body.Bytes(), &envelope))
		require.True(t, envelope.Success)
		require.Equal(t, "in_progress", envelope.Data.Status, "GET must not report success before the placeholder Artifact is ready")
		require.Empty(t, envelope.Data.ArtifactID)
	}
	fixture.requireTaskHiddenFromUser(response.TaskID, response.ArtifactID, onlineTaskRouteOtherUserID)

	after := fixture.loadLifecycle(response.TaskID)
	require.Equal(t, before, after)
	require.Equal(t, quotaBefore, fixture.userQuota(onlineTaskRouteUserID))
	require.Equal(t, logCountBefore, fixture.countRows(&model.Log{}))
	require.Equal(t, filesBefore, countOnlineTaskRouteFiles(t, fixture.storeDir))
	require.Zero(t, fixture.upstreamHit.Load())
}

func TestOnlineExperienceTaskGetStaysTerminalAfterReadyArtifactIsDeleted(t *testing.T) {
	fixture := setupOnlineTaskRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	accepted := requireOnlineTaskAccepted(t, fixture.request(
		http.MethodPost,
		"/api/online/tasks",
		onlineTaskRouteUserID,
		"idem-deleted-artifact-0001",
		onlineTaskRequestBody(t, "deleted artifact remains terminal", nil),
	))
	now := common.GetTimestamp()
	require.NoError(t, fixture.db.Model(&model.Task{}).Where("task_id = ?", accepted.TaskID).Updates(map[string]any{
		"status":      model.TaskStatusSuccess,
		"progress":    "100%",
		"finish_time": now,
		"updated_at":  now,
	}).Error)
	require.NoError(t, fixture.db.Model(&model.OnlineTaskOperation{}).Where("task_id = ?", accepted.TaskID).Updates(map[string]any{
		"dispatch_phase": model.OnlineTaskDispatchPhaseTerminal,
		"updated_at":     now,
	}).Error)
	require.NoError(t, fixture.db.Model(&model.Artifact{}).Where("public_id = ?", accepted.ArtifactID).Updates(map[string]any{
		"status":     model.ArtifactStatusReady,
		"updated_at": now,
	}).Error)

	deleteRecorder := fixture.request(http.MethodDelete, "/api/artifacts/"+accepted.ArtifactID, onlineTaskRouteUserID, "", nil)
	require.Equal(t, http.StatusOK, deleteRecorder.Code, deleteRecorder.Body.String())
	var deleteEnvelope struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(deleteRecorder.Body.Bytes(), &deleteEnvelope))
	require.True(t, deleteEnvelope.Success)
	afterDelete := fixture.loadLifecycle(accepted.TaskID)

	for i := 0; i < 2; i++ {
		state := requireOnlineTaskState(t, fixture.request(http.MethodGet, "/api/online/tasks/"+accepted.TaskID, onlineTaskRouteUserID, "", nil))
		require.Equal(t, "success", state.Status)
		require.Equal(t, "100%", state.Progress)
		require.Empty(t, state.ArtifactID)
		require.Empty(t, state.ErrorCode)
	}
	require.Equal(t, afterDelete, fixture.loadLifecycle(accepted.TaskID), "GET after deletion must remain pure and terminal")
}

func TestOnlineExperienceTaskGetRedactsDurableSnapshotErrors(t *testing.T) {
	fixture := setupOnlineTaskRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	response := requireOnlineTaskAccepted(t, fixture.request(
		http.MethodPost,
		"/api/online/tasks",
		onlineTaskRouteUserID,
		"idem-get-redaction-00001",
		onlineTaskRequestBody(t, "get snapshot error must stay private", nil),
	))
	require.NoError(t, fixture.db.Where("task_id = ?", response.TaskID).Delete(&model.OnlineTaskBillingLedger{}).Error)

	getRecorder := fixture.request(http.MethodGet, "/api/online/tasks/"+response.TaskID, onlineTaskRouteUserID, "", nil)
	require.Equal(t, http.StatusOK, getRecorder.Code, getRecorder.Body.String())
	require.Equal(t, "private, no-store", getRecorder.Header().Get("Cache-Control"))
	var envelope struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(getRecorder.Body.Bytes(), &envelope))
	require.False(t, envelope.Success)
	require.Equal(t, "任务状态暂不可用，请稍后重试。", envelope.Message)
	require.NotContains(t, getRecorder.Body.String(), "record not found")
	require.Zero(t, fixture.upstreamHit.Load())
}

func TestOnlineExperienceTaskCancelQueuedReturnsStableIdempotentState(t *testing.T) {
	fixture := setupOnlineTaskRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	quotaBefore := fixture.userQuota(onlineTaskRouteUserID)
	accepted := requireOnlineTaskAccepted(t, fixture.request(
		http.MethodPost,
		"/api/online/tasks",
		onlineTaskRouteUserID,
		"idem-cancel-queued-0001",
		onlineTaskRequestBody(t, "cancel queued task", nil),
	))
	require.Less(t, fixture.userQuota(onlineTaskRouteUserID), quotaBefore)

	cancelPath := "/api/online/tasks/" + accepted.TaskID + "/cancel"
	firstRecorder := fixture.request(http.MethodPost, cancelPath, onlineTaskRouteUserID, "", nil)
	first := requireOnlineTaskState(t, firstRecorder)
	require.Equal(t, "private, no-store", firstRecorder.Header().Get("Cache-Control"))
	require.Equal(t, "Cookie, New-Api-User", firstRecorder.Header().Get("Vary"))
	require.Equal(t, accepted.TaskID, first.TaskID)
	require.Equal(t, "generate", first.Type)
	require.Equal(t, "cancelled", first.Status)
	require.Equal(t, "100%", first.Progress)
	require.Empty(t, first.ArtifactID)
	require.Equal(t, "cancelled", first.ErrorCode)
	require.Equal(t, "任务已取消。", first.ErrorMessage)
	require.NotZero(t, first.UpdatedAt)
	require.Equal(t, quotaBefore, fixture.userQuota(onlineTaskRouteUserID))

	secondRecorder := fixture.request(http.MethodPost, cancelPath, onlineTaskRouteUserID, "", nil)
	second := requireOnlineTaskState(t, secondRecorder)
	require.Equal(t, first, second)
	require.Equal(t, quotaBefore, fixture.userQuota(onlineTaskRouteUserID))

	getRecorder := fixture.request(http.MethodGet, "/api/online/tasks/"+accepted.TaskID, onlineTaskRouteUserID, "", nil)
	require.Equal(t, first, requireOnlineTaskState(t, getRecorder))
	require.Zero(t, fixture.upstreamHit.Load())
}

func TestOnlineExperienceTaskCancelRequiresAuthenticationAndOwner(t *testing.T) {
	fixture := setupOnlineTaskRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	accepted := requireOnlineTaskAccepted(t, fixture.request(
		http.MethodPost,
		"/api/online/tasks",
		onlineTaskRouteUserID,
		"idem-cancel-owner-00001",
		onlineTaskRequestBody(t, "owner scoped cancellation", nil),
	))
	cancelPath := "/api/online/tasks/" + accepted.TaskID + "/cancel"
	before := fixture.loadLifecycle(accepted.TaskID)
	ownerQuotaBefore := fixture.userQuota(onlineTaskRouteUserID)

	unauthenticated := fixture.request(http.MethodPost, cancelPath, 0, "", nil)
	require.Equal(t, http.StatusUnauthorized, unauthenticated.Code, unauthenticated.Body.String())

	foreign := fixture.request(http.MethodPost, cancelPath, onlineTaskRouteOtherUserID, "", nil)
	require.Equal(t, http.StatusOK, foreign.Code, foreign.Body.String())
	require.Equal(t, "private, no-store", foreign.Header().Get("Cache-Control"))
	var envelope struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(foreign.Body.Bytes(), &envelope))
	require.False(t, envelope.Success)
	require.Equal(t, "任务不存在", envelope.Message)
	require.NotContains(t, foreign.Body.String(), accepted.TaskID)
	require.NotContains(t, foreign.Body.String(), accepted.ArtifactID)
	require.Equal(t, before, fixture.loadLifecycle(accepted.TaskID))
	require.Equal(t, ownerQuotaBefore, fixture.userQuota(onlineTaskRouteUserID))
	require.Zero(t, fixture.upstreamHit.Load())
}

func TestOnlineExperienceTaskCancelRunningReturnsCancellingUntilTerminal(t *testing.T) {
	fixture := setupOnlineTaskRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	accepted := requireOnlineTaskAccepted(t, fixture.request(
		http.MethodPost,
		"/api/online/tasks",
		onlineTaskRouteUserID,
		"idem-cancel-running-0001",
		onlineTaskRequestBody(t, "cancel running task", nil),
	))
	now := common.GetTimestamp()
	require.NoError(t, fixture.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.OnlineTaskOperation{}).Where("task_id = ?", accepted.TaskID).Updates(map[string]any{
			"dispatch_phase":   model.OnlineTaskDispatchPhaseExecuting,
			"lease_owner":      "route-running-worker",
			"lease_token":      "route-running-token",
			"lease_version":    int64(1),
			"lease_expires_at": now + 600,
			"claim_count":      1,
			"updated_at":       now,
		}).Error; err != nil {
			return err
		}
		return tx.Model(&model.Task{}).Where("task_id = ?", accepted.TaskID).Updates(map[string]any{
			"status":     model.TaskStatusInProgress,
			"channel_id": 1,
			"start_time": now,
			"progress":   "1%",
			"updated_at": now,
		}).Error
	}))
	quotaWhileReserved := fixture.userQuota(onlineTaskRouteUserID)
	cancelPath := "/api/online/tasks/" + accepted.TaskID + "/cancel"

	firstRecorder := fixture.request(http.MethodPost, cancelPath, onlineTaskRouteUserID, "", nil)
	first := requireOnlineTaskState(t, firstRecorder)
	require.Equal(t, "cancelling", first.Status)
	require.Equal(t, "1%", first.Progress)
	require.Empty(t, first.ArtifactID)
	require.Empty(t, first.ErrorCode)
	require.Empty(t, first.ErrorMessage)
	require.NotZero(t, first.UpdatedAt)

	second := requireOnlineTaskState(t, fixture.request(http.MethodPost, cancelPath, onlineTaskRouteUserID, "", nil))
	require.Equal(t, first, second)
	getState := requireOnlineTaskState(t, fixture.request(http.MethodGet, "/api/online/tasks/"+accepted.TaskID, onlineTaskRouteUserID, "", nil))
	require.Equal(t, first, getState)

	lifecycle := fixture.loadLifecycle(accepted.TaskID)
	require.Equal(t, model.OnlineTaskDispatchPhaseExecuting, lifecycle.Operation.DispatchPhase)
	require.NotZero(t, lifecycle.Operation.CancelRequestedAt)
	require.Equal(t, model.TaskStatus(model.TaskStatusInProgress), lifecycle.Task.Status)
	require.Equal(t, model.OnlineTaskBillingStateReserved, lifecycle.Ledger.State)
	require.Equal(t, quotaWhileReserved, fixture.userQuota(onlineTaskRouteUserID))
	require.Zero(t, fixture.upstreamHit.Load())
}

func TestOnlineExperienceTaskCancelTerminalStatesAreIdempotentAndRedacted(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		fixture := setupOnlineTaskRouteFixture(t)
		enableOnlineTaskRouteV3(t)
		accepted := requireOnlineTaskAccepted(t, fixture.request(
			http.MethodPost,
			"/api/online/tasks",
			onlineTaskRouteUserID,
			"idem-cancel-success-0001",
			onlineTaskRequestBody(t, "terminal success", nil),
		))
		now := int64(1_900_000_101)
		require.NoError(t, fixture.db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Model(&model.OnlineTaskOperation{}).Where("task_id = ?", accepted.TaskID).Updates(map[string]any{
				"dispatch_phase":   model.OnlineTaskDispatchPhaseTerminal,
				"lease_owner":      "",
				"lease_token":      "",
				"lease_expires_at": int64(0),
				"updated_at":       now,
			}).Error; err != nil {
				return err
			}
			if err := tx.Model(&model.Task{}).Where("task_id = ?", accepted.TaskID).Updates(map[string]any{
				"status":      model.TaskStatusSuccess,
				"progress":    "100%",
				"finish_time": now,
				"updated_at":  now,
			}).Error; err != nil {
				return err
			}
			if err := tx.Model(&model.Artifact{}).Where("task_id = ?", accepted.TaskID).Updates(map[string]any{
				"status":     model.ArtifactStatusReady,
				"size_bytes": int64(16),
				"updated_at": now,
			}).Error; err != nil {
				return err
			}
			return tx.Model(&model.OnlineTaskBillingLedger{}).Where("task_id = ?", accepted.TaskID).Updates(map[string]any{
				"state":       model.OnlineTaskBillingStateSettled,
				"version":     int64(1),
				"terminal_at": now,
				"updated_at":  now,
			}).Error
		}))
		before := fixture.loadLifecycle(accepted.TaskID)
		beforeQuota := fixture.userQuota(onlineTaskRouteUserID)

		cancelState := requireOnlineTaskState(t, fixture.request(http.MethodPost, "/api/online/tasks/"+accepted.TaskID+"/cancel", onlineTaskRouteUserID, "", nil))
		require.Equal(t, "success", cancelState.Status)
		require.Equal(t, accepted.ArtifactID, cancelState.ArtifactID)
		require.Empty(t, cancelState.ErrorCode)
		require.Empty(t, cancelState.ErrorMessage)
		require.Equal(t, cancelState, requireOnlineTaskState(t, fixture.request(http.MethodGet, "/api/online/tasks/"+accepted.TaskID, onlineTaskRouteUserID, "", nil)))
		require.Equal(t, before, fixture.loadLifecycle(accepted.TaskID))
		require.Equal(t, beforeQuota, fixture.userQuota(onlineTaskRouteUserID))
	})

	t.Run("failure", func(t *testing.T) {
		fixture := setupOnlineTaskRouteFixture(t)
		enableOnlineTaskRouteV3(t)
		accepted := requireOnlineTaskAccepted(t, fixture.request(
			http.MethodPost,
			"/api/online/tasks",
			onlineTaskRouteUserID,
			"idem-cancel-failure-0001",
			onlineTaskRequestBody(t, "terminal failure", nil),
		))
		const rawSecret = "RAW_UPSTREAM_CANCEL_SECRET Authorization: Bearer provider-secret"
		now := int64(1_900_000_202)
		require.NoError(t, fixture.db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Model(&model.OnlineTaskOperation{}).Where("task_id = ?", accepted.TaskID).Updates(map[string]any{
				"dispatch_phase": model.OnlineTaskDispatchPhaseTerminal,
				"error_code":     "upstream_failed",
				"error_message":  rawSecret,
				"updated_at":     now,
			}).Error; err != nil {
				return err
			}
			if err := tx.Model(&model.Task{}).Where("task_id = ?", accepted.TaskID).Updates(map[string]any{
				"status":      model.TaskStatusFailure,
				"progress":    "100%",
				"fail_reason": rawSecret,
				"finish_time": now,
				"updated_at":  now,
			}).Error; err != nil {
				return err
			}
			if err := tx.Model(&model.Artifact{}).Where("task_id = ?", accepted.TaskID).Updates(map[string]any{
				"status":     model.ArtifactStatusFailed,
				"updated_at": now,
			}).Error; err != nil {
				return err
			}
			return tx.Model(&model.OnlineTaskBillingLedger{}).Where("task_id = ?", accepted.TaskID).Updates(map[string]any{
				"state":       model.OnlineTaskBillingStateRefunded,
				"version":     int64(1),
				"terminal_at": now,
				"updated_at":  now,
			}).Error
		}))
		before := fixture.loadLifecycle(accepted.TaskID)
		beforeQuota := fixture.userQuota(onlineTaskRouteUserID)

		recorder := fixture.request(http.MethodPost, "/api/online/tasks/"+accepted.TaskID+"/cancel", onlineTaskRouteUserID, "", nil)
		cancelState := requireOnlineTaskState(t, recorder)
		require.Equal(t, "failure", cancelState.Status)
		require.Empty(t, cancelState.ArtifactID)
		require.Equal(t, "upstream_failed", cancelState.ErrorCode)
		require.Equal(t, "任务处理失败，请稍后重试。", cancelState.ErrorMessage)
		require.NotContains(t, recorder.Body.String(), rawSecret)
		require.NotContains(t, recorder.Body.String(), "provider-secret")
		require.Equal(t, cancelState, requireOnlineTaskState(t, fixture.request(http.MethodGet, "/api/online/tasks/"+accepted.TaskID, onlineTaskRouteUserID, "", nil)))
		require.Equal(t, before, fixture.loadLifecycle(accepted.TaskID))
		require.Equal(t, beforeQuota, fixture.userQuota(onlineTaskRouteUserID))
	})
}

func TestOnlineExperienceTaskSubmitConcurrentReplayCreatesOneLifecycle(t *testing.T) {
	fixture := setupOnlineTaskRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	const requestCount = 12
	key := "idem-concurrent-0000001"
	body := onlineTaskRequestBody(t, "concurrent idempotency", nil)
	quotaBefore := fixture.userQuota(onlineTaskRouteUserID)
	start := make(chan struct{})
	responses := make(chan *httptest.ResponseRecorder, requestCount)
	var waitGroup sync.WaitGroup

	for i := 0; i < requestCount; i++ {
		waitGroup.Add(1)
		go func() {
			defer waitGroup.Done()
			<-start
			responses <- fixture.request(http.MethodPost, "/api/online/tasks", onlineTaskRouteUserID, key, body)
		}()
	}
	close(start)
	waitGroup.Wait()
	close(responses)

	taskIDs := make(map[string]int)
	nonReplayed := 0
	for recorder := range responses {
		response := requireOnlineTaskAccepted(t, recorder)
		taskIDs[response.TaskID]++
		if !response.Replayed {
			nonReplayed++
		}
	}
	require.Len(t, taskIDs, 1)
	require.Equal(t, 1, nonReplayed)
	var taskID string
	for id := range taskIDs {
		taskID = id
	}
	lifecycle := fixture.loadLifecycle(taskID)
	fixture.requireLifecycleCounts(1)
	require.Equal(t, quotaBefore-int(lifecycle.Ledger.ReservedQuota), fixture.userQuota(onlineTaskRouteUserID))
	require.Zero(t, fixture.upstreamHit.Load())
}

func TestOnlineExperienceTaskRouteWorkerPersistsAndDownloadsFixedArtifact(t *testing.T) {
	fixture := setupOnlineTaskRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	accepted := requireOnlineTaskAccepted(t, fixture.request(
		http.MethodPost,
		"/api/online/tasks",
		onlineTaskRouteUserID,
		"idem-route-worker-0001",
		onlineTaskRequestBody(t, "route to durable worker", nil),
	))
	imageBytes := []byte("\x89PNG\r\n\x1a\nroute-worker-result")
	executorCalls := 0
	worker := &service.OnlineExperienceTaskWorker{
		WorkerID:      "route-worker",
		LeaseDuration: time.Minute,
		Executor: func(_ context.Context, input service.OnlineExperienceImageExecutionInput) (service.OnlineExperienceImageExecutionResult, *types.NewAPIError) {
			executorCalls++
			require.Equal(t, accepted.TaskID, input.TaskID)
			require.Equal(t, onlineTaskRouteUserID, input.UserID)
			require.Equal(t, 1, input.Channel.Id)
			return service.OnlineExperienceImageExecutionResult{Bytes: imageBytes, MimeType: "image/png"}, nil
		},
	}
	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	require.Equal(t, 1, executorCalls)
	require.Zero(t, fixture.upstreamHit.Load(), "fixture upstream is not used by the injected worker contract")

	state := requireOnlineTaskState(t, fixture.request(
		http.MethodGet,
		"/api/online/tasks/"+accepted.TaskID,
		onlineTaskRouteUserID,
		"",
		nil,
	))
	require.Equal(t, "success", state.Status)
	require.Equal(t, accepted.ArtifactID, state.ArtifactID)
	require.Empty(t, state.ErrorCode)

	download := fixture.request(
		http.MethodGet,
		"/api/artifacts/"+accepted.ArtifactID+"/download",
		onlineTaskRouteUserID,
		"",
		nil,
	)
	require.Equal(t, http.StatusOK, download.Code, download.Body.String())
	require.Equal(t, imageBytes, download.Body.Bytes())
	require.Equal(t, "image/png", download.Header().Get("Content-Type"))

	lifecycle := fixture.loadLifecycle(accepted.TaskID)
	require.Equal(t, model.OnlineTaskBillingStateSettled, lifecycle.Ledger.State)
	require.EqualValues(t, 1, lifecycle.Ledger.Version)
	require.Equal(t, model.ArtifactStatusReady, lifecycle.Artifact.Status)
	require.Equal(t, accepted.ArtifactID, lifecycle.Operation.ArtifactPublicID)
}

func setupOnlineTaskRouteFixture(t *testing.T) *onlineTaskRouteFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)

	previousDB := model.DB
	previousLogDB := model.LOG_DB
	previousUsingSQLite := common.UsingSQLite
	previousUsingMySQL := common.UsingMySQL
	previousUsingPostgreSQL := common.UsingPostgreSQL
	previousRedisEnabled := common.RedisEnabled
	previousMemoryCacheEnabled := common.MemoryCacheEnabled
	previousGlobalAPIRateLimitEnabled := common.GlobalApiRateLimitEnable
	previousGroups := setting.UserUsableGroups2JSONString()
	previousModelPrices := ratio_setting.ModelPrice2JSONString()
	previousGroupRatios := ratio_setting.GroupRatio2JSONString()

	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	common.GlobalApiRateLimitEnable = false
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"member":"member"}`))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gpt-image-2":0.02,"image-generate-only":0.01}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"member":1,"staff-only":1}`))
	t.Setenv("ONLINE_EXPERIENCE_HARD_OFF", "")

	databasePath := filepath.Join(t.TempDir(), "online-experience-stage2b.db")
	dsn := fmt.Sprintf("file:%s?_busy_timeout=5000&_journal_mode=WAL", databasePath)
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(8)
	sqlDB.SetMaxIdleConns(8)
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.Channel{},
		&model.Ability{},
		&model.ChatSession{},
		&model.ChatMessage{},
		&model.Task{},
		&model.Artifact{},
		&model.OnlineTaskOperation{},
		&model.OnlineTaskPayload{},
		&model.OnlineTaskBillingLedger{},
		&model.SubscriptionPlan{},
		&model.UserSubscription{},
		&model.SubscriptionPreConsumeRecord{},
		&model.Log{},
	))

	fixture := &onlineTaskRouteFixture{
		t:        t,
		db:       db,
		users:    make(map[int]*model.User),
		cookies:  make(map[int][]*http.Cookie),
		storeDir: t.TempDir(),
	}
	fixture.upstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fixture.upstreamHit.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"submit must not reach upstream"}}`))
	}))

	for _, user := range []*model.User{
		{
			Id:       onlineTaskRouteUserID,
			Username: "online-stage2b-user-one",
			AffCode:  "oe-stage2b-one",
			Password: "password",
			Role:     common.RoleCommonUser,
			Status:   common.UserStatusEnabled,
			Group:    onlineTaskRouteMemberGroup,
			Quota:    5_000_000,
			Setting:  `{"billing_preference":"wallet_only"}`,
		},
		{
			Id:       onlineTaskRouteOtherUserID,
			Username: "online-stage2b-user-two",
			AffCode:  "oe-stage2b-two",
			Password: "password",
			Role:     common.RoleCommonUser,
			Status:   common.UserStatusEnabled,
			Group:    onlineTaskRouteMemberGroup,
			Quota:    5_000_000,
			Setting:  `{"billing_preference":"wallet_only"}`,
		},
	} {
		require.NoError(t, db.Create(user).Error)
		fixture.users[user.Id] = user
	}

	baseURL := fixture.upstream.URL
	require.NoError(t, db.Create(&model.Channel{
		Id:      1,
		Type:    constant.ChannelTypeGptImage,
		Key:     "fixture-provider-key",
		Name:    onlineTaskRouteModel,
		Status:  common.ChannelStatusEnabled,
		Models:  onlineTaskRouteModel,
		Group:   onlineTaskRouteMemberGroup,
		BaseURL: &baseURL,
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     onlineTaskRouteMemberGroup,
		Model:     onlineTaskRouteModel,
		ChannelId: 1,
		Enabled:   true,
	}).Error)

	generateOnlySetting, err := common.Marshal(dto.ChannelSettings{OnlineImageOperations: []string{"generate"}})
	require.NoError(t, err)
	generateOnlySettingString := string(generateOnlySetting)
	require.NoError(t, db.Create(&model.Channel{
		Id:      2,
		Type:    constant.ChannelTypeOpenAI,
		Key:     "fixture-generate-key",
		Name:    "image-generate-only",
		Status:  common.ChannelStatusEnabled,
		Models:  "image-generate-only",
		Group:   onlineTaskRouteMemberGroup,
		BaseURL: &baseURL,
		Setting: &generateOnlySettingString,
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     onlineTaskRouteMemberGroup,
		Model:     "image-generate-only",
		ChannelId: 2,
		Enabled:   true,
	}).Error)

	require.NoError(t, db.Create(&model.Channel{
		Id:      3,
		Type:    constant.ChannelTypeChatGPTWeb,
		Key:     "fixture-staff-key",
		Name:    "gpt-image-staff",
		Status:  common.ChannelStatusEnabled,
		Models:  "gpt-image-staff",
		Group:   "staff-only",
		BaseURL: &baseURL,
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     "staff-only",
		Model:     "gpt-image-staff",
		ChannelId: 3,
		Enabled:   true,
	}).Error)

	restoreStore := service.SetArtifactObjectStoreForTest(service.NewLocalObjectStore(fixture.storeDir))
	engine := gin.New()
	store := cookie.NewStore([]byte("online-experience-stage2b-route-secret"))
	engine.Use(sessions.Sessions("session", store))
	engine.GET("/__online-stage2b/login/:id", func(c *gin.Context) {
		userID, parseErr := strconv.Atoi(c.Param("id"))
		if parseErr != nil {
			c.Status(http.StatusBadRequest)
			return
		}
		var user model.User
		if queryErr := db.First(&user, userID).Error; queryErr != nil {
			c.Status(http.StatusNotFound)
			return
		}
		session := sessions.Default(c)
		session.Set("id", user.Id)
		session.Set("username", user.Username)
		session.Set("role", user.Role)
		session.Set("status", user.Status)
		session.Set("group", user.Group)
		if saveErr := session.Save(); saveErr != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		c.Status(http.StatusNoContent)
	})
	SetApiRouter(engine)
	fixture.engine = engine

	for userID := range fixture.users {
		loginRecorder := httptest.NewRecorder()
		engine.ServeHTTP(loginRecorder, httptest.NewRequest(http.MethodGet, "/__online-stage2b/login/"+strconv.Itoa(userID), nil))
		require.Equal(t, http.StatusNoContent, loginRecorder.Code)
		require.NotEmpty(t, loginRecorder.Result().Cookies())
		fixture.cookies[userID] = loginRecorder.Result().Cookies()
	}

	t.Cleanup(func() {
		restoreStore()
		fixture.upstream.Close()
		model.DB = previousDB
		model.LOG_DB = previousLogDB
		common.UsingSQLite = previousUsingSQLite
		common.UsingMySQL = previousUsingMySQL
		common.UsingPostgreSQL = previousUsingPostgreSQL
		common.RedisEnabled = previousRedisEnabled
		common.MemoryCacheEnabled = previousMemoryCacheEnabled
		common.GlobalApiRateLimitEnable = previousGlobalAPIRateLimitEnabled
		_ = setting.UpdateUserUsableGroupsByJSONString(previousGroups)
		_ = ratio_setting.UpdateModelPriceByJSONString(previousModelPrices)
		_ = ratio_setting.UpdateGroupRatioByJSONString(previousGroupRatios)
		_ = sqlDB.Close()
	})

	return fixture
}

func enableOnlineTaskRouteV3(t *testing.T) {
	t.Helper()
	restoreOnlineExperienceRouteSetting(t, operation_setting.OnlineExperienceSetting{
		Mode:           operation_setting.OnlineExperienceModeOn,
		RolloutVersion: "stage2b-route-tests",
	})
}

func onlineTaskRequestBody(t *testing.T, prompt string, overrides map[string]any) []byte {
	t.Helper()
	payload := map[string]any{
		"operation": "generate",
		"model":     onlineTaskRouteModel,
		"group":     onlineTaskRouteMemberGroup,
		"prompt":    prompt,
		"n":         1,
		"size":      "1024x1024",
		"quality":   "auto",
	}
	for key, value := range overrides {
		payload[key] = value
	}
	body, err := common.Marshal(payload)
	require.NoError(t, err)
	return body
}

func (fixture *onlineTaskRouteFixture) newRequest(method, path string, userID int, idempotencyKey string, body []byte) *http.Request {
	fixture.t.Helper()
	request := httptest.NewRequest(method, path, bytes.NewReader(body))
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if idempotencyKey != "" {
		request.Header.Set("Idempotency-Key", idempotencyKey)
	}
	if userID > 0 {
		request.Header.Set("New-Api-User", strconv.Itoa(userID))
		for _, sessionCookie := range fixture.cookies[userID] {
			request.AddCookie(sessionCookie)
		}
	}
	return request
}

func (fixture *onlineTaskRouteFixture) request(method, path string, userID int, idempotencyKey string, body []byte) *httptest.ResponseRecorder {
	fixture.t.Helper()
	recorder := httptest.NewRecorder()
	fixture.engine.ServeHTTP(recorder, fixture.newRequest(method, path, userID, idempotencyKey, body))
	return recorder
}

// expectedStatus defaults to a fresh, queued submission; a replay of one whose
// provider never confirmed it reports "reconciling" instead.
func requireOnlineTaskAccepted(t *testing.T, recorder *httptest.ResponseRecorder, expectedStatus ...string) onlineTaskSubmitResponse {
	t.Helper()
	require.Equal(t, http.StatusAccepted, recorder.Code, recorder.Body.String())
	var raw map[string]any
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &raw))
	keys := make([]string, 0, len(raw))
	for key := range raw {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	require.Equal(t, []string{"artifact_id", "poll_url", "replayed", "status", "task_id"}, keys)
	var response onlineTaskSubmitResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.NotEmpty(t, response.TaskID)
	wantStatus := "queued"
	if len(expectedStatus) > 0 {
		wantStatus = expectedStatus[0]
	}
	require.Equal(t, wantStatus, response.Status)
	require.Equal(t, "/api/online/tasks/"+response.TaskID, response.PollURL)
	require.NotEmpty(t, response.ArtifactID)
	return response
}

func requireOnlineTaskState(t *testing.T, recorder *httptest.ResponseRecorder) onlineTaskStateResponse {
	t.Helper()
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var raw struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &raw))
	keys := make([]string, 0, len(raw.Data))
	for key := range raw.Data {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	require.Equal(t, []string{
		"artifact_id",
		"error_code",
		"error_message",
		"progress",
		"status",
		"task_id",
		"type",
		"updated_at",
	}, keys)
	var envelope struct {
		Success bool                    `json:"success"`
		Data    onlineTaskStateResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &envelope))
	require.True(t, envelope.Success, recorder.Body.String())
	return envelope.Data
}

func onlineTaskErrorCode(t *testing.T, body []byte) string {
	t.Helper()
	var envelope struct {
		Code  string `json:"code"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	require.NoError(t, common.Unmarshal(body, &envelope))
	if envelope.Error.Code != "" {
		return envelope.Error.Code
	}
	return envelope.Code
}

func (fixture *onlineTaskRouteFixture) loadLifecycle(taskID string) onlineTaskLifecycle {
	fixture.t.Helper()
	var lifecycle onlineTaskLifecycle
	require.NoError(fixture.t, fixture.db.Where("task_id = ?", taskID).First(&lifecycle.Task).Error)
	require.NoError(fixture.t, fixture.db.Where("task_id = ?", taskID).First(&lifecycle.Operation).Error)
	require.NoError(fixture.t, fixture.db.Where("task_id = ?", taskID).First(&lifecycle.Artifact).Error)
	require.NoError(fixture.t, fixture.db.Where("task_id = ?", taskID).First(&lifecycle.Payload).Error)
	require.NoError(fixture.t, fixture.db.Where("task_id = ?", taskID).First(&lifecycle.Ledger).Error)
	return lifecycle
}

func (fixture *onlineTaskRouteFixture) requireLifecycleCounts(want int64) {
	fixture.t.Helper()
	for name, value := range map[string]any{
		"tasks":                       &model.Task{},
		"artifacts":                   &model.Artifact{},
		"online_task_operations":      &model.OnlineTaskOperation{},
		"online_task_payloads":        &model.OnlineTaskPayload{},
		"online_task_billing_ledgers": &model.OnlineTaskBillingLedger{},
	} {
		fixture.t.Run("count_"+name, func(t *testing.T) {
			require.Equal(t, want, fixture.countRows(value))
		})
	}
}

func (fixture *onlineTaskRouteFixture) countRows(value any) int64 {
	fixture.t.Helper()
	var count int64
	require.NoError(fixture.t, fixture.db.Model(value).Count(&count).Error)
	return count
}

func (fixture *onlineTaskRouteFixture) userQuota(userID int) int {
	fixture.t.Helper()
	var user model.User
	require.NoError(fixture.t, fixture.db.Select("id", "quota").First(&user, userID).Error)
	return user.Quota
}

func (fixture *onlineTaskRouteFixture) setBillingPreference(userID int, preference string) {
	fixture.t.Helper()
	settingJSON, err := common.Marshal(dto.UserSetting{BillingPreference: preference})
	require.NoError(fixture.t, err)
	require.NoError(fixture.t, fixture.db.Model(&model.User{}).Where("id = ?", userID).Update("setting", string(settingJSON)).Error)
}

func (fixture *onlineTaskRouteFixture) createActiveSubscription(userID int, amountTotal int64) *model.UserSubscription {
	fixture.t.Helper()
	plan := &model.SubscriptionPlan{
		Title:            "stage2b route subscription",
		PriceAmount:      1,
		Currency:         "USD",
		DurationUnit:     model.SubscriptionDurationMonth,
		DurationValue:    1,
		Enabled:          true,
		TotalAmount:      amountTotal,
		QuotaResetPeriod: model.SubscriptionResetNever,
	}
	require.NoError(fixture.t, fixture.db.Create(plan).Error)
	now := common.GetTimestamp()
	subscription := &model.UserSubscription{
		UserId:      userID,
		PlanId:      plan.Id,
		AmountTotal: amountTotal,
		AmountUsed:  0,
		StartTime:   now - 60,
		EndTime:     now + 86_400,
		Status:      "active",
		Source:      "test",
	}
	require.NoError(fixture.t, fixture.db.Create(subscription).Error)
	return subscription
}

func (fixture *onlineTaskRouteFixture) getSubscription(subscriptionID int) model.UserSubscription {
	fixture.t.Helper()
	var subscription model.UserSubscription
	require.NoError(fixture.t, fixture.db.First(&subscription, subscriptionID).Error)
	return subscription
}

func (fixture *onlineTaskRouteFixture) failInsertsInto(table string) {
	fixture.t.Helper()
	allowed := map[string]bool{
		"tasks":                       true,
		"artifacts":                   true,
		"online_task_payloads":        true,
		"online_task_billing_ledgers": true,
		"online_task_operations":      true,
	}
	require.True(fixture.t, allowed[table])
	triggerName := "fail_stage2b_" + strings.ReplaceAll(table, "-", "_")
	statement := fmt.Sprintf(
		"CREATE TRIGGER %s BEFORE INSERT ON %s BEGIN SELECT RAISE(ABORT, 'injected-stage2b'); END",
		triggerName,
		table,
	)
	require.NoError(fixture.t, fixture.db.Exec(statement).Error)
}

func (fixture *onlineTaskRouteFixture) requireTaskHiddenFromUser(taskID, artifactID string, userID int) {
	fixture.t.Helper()
	recorder := fixture.request(http.MethodGet, "/api/online/tasks/"+taskID, userID, "", nil)
	if recorder.Code == http.StatusOK {
		var response struct {
			Success bool `json:"success"`
		}
		require.NoError(fixture.t, common.Unmarshal(recorder.Body.Bytes(), &response))
		require.False(fixture.t, response.Success, recorder.Body.String())
	}
	require.NotContains(fixture.t, recorder.Body.String(), taskID)
	require.NotContains(fixture.t, recorder.Body.String(), artifactID)
}

func countOnlineTaskRouteFiles(t *testing.T, root string) int {
	t.Helper()
	count := 0
	err := filepath.WalkDir(root, func(_ string, info fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() {
			count++
		}
		return nil
	})
	require.NoError(t, err)
	return count
}
