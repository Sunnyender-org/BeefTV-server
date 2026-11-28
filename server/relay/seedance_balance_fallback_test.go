package relay

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

func TestSeedanceBalanceFallbackKeepsReceiptQuoteAndSingleCharge(t *testing.T) {
	for _, name := range []string{"seedance-2.0", "seedance-2.5"} {
		t.Run(name, func(t *testing.T) {
			task, source, target := setupFaceDispatch(t, "InsufficientBalance", 402, 0, name)
			// Funding failure can use the official channel: face verification is not
			// required unless the rejection was about faces.
			settings, err := common.Marshal(dto.ChannelSettings{SeedanceRoutes: map[string]dto.SeedanceRouteSettings{name: {PricesCNY: map[string]dto.SeedanceRoutePrice{"720p": {WithoutReferenceVideo: 80, WithReferenceVideo: 40}}}}})
			require.NoError(t, err)
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 702).Update("setting", string(settings)).Error)
			originalID, quote := task.TaskID, *task.PrivateData.BillingContext
			DispatchReservedVideoSubmit(context.Background(), task.ID)
			task = loadFaceTask(t, task.ID)
			require.Equal(t, 702, task.ChannelId)
			require.Equal(t, 1, task.PrivateData.VideoSubmitAttempt)
			require.Equal(t, "InsufficientBalance", task.PrivateData.VideoFaceFallback.ErrorCode)
			assertFaceBalances(t, 4900)
			// Restart resumes the saved plan. Repeated dispatch and recovery never repost.
			DispatchReservedVideoSubmit(context.Background(), task.ID)
			DispatchReservedVideoSubmit(context.Background(), task.ID)
			require.NoError(t, service.RecoverVideoSubmissions(context.Background()))
			task = loadFaceTask(t, task.ID)
			require.Equal(t, originalID, task.TaskID)
			require.Equal(t, quote, *task.PrivateData.BillingContext)
			pollFaceTask(t, task)
			require.EqualValues(t, model.TaskStatusSuccess, loadFaceTask(t, task.ID).Status)
			require.Len(t, source.calls(), 1)
			require.Len(t, target.calls(), 1)
			assertFaceBalances(t, 4900)
		})
	}
}

func TestSeedanceBalanceFallbackAllowsSharedAggregatorAccount(t *testing.T) {
	task, source, target := setupFaceDispatch(t, "InsufficientBalance", 402, 0)
	originalHandler := source.server.Config.Handler
	alternateCalls := 0
	source.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method == http.MethodPost && strings.Contains(string(body), `"model":"seedance-2.5"`) {
			alternateCalls++
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"cgt-alternate"}`)
			return
		}
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		originalHandler.ServeHTTP(w, r)
	})
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 702).Updates(map[string]any{"base_url": source.server.URL, "key": "provider-key-701"}).Error)
	DispatchReservedVideoSubmit(context.Background(), task.ID)
	require.Equal(t, 702, loadFaceTask(t, task.ID).ChannelId)
	DispatchReservedVideoSubmit(context.Background(), task.ID)
	require.Equal(t, "cgt-alternate", loadFaceTask(t, task.ID).GetUpstreamTaskID())
	require.Equal(t, 1, alternateCalls)
	require.Len(t, source.calls(), 1)
	require.Empty(t, target.calls())
	assertFaceBalances(t, 4900)
}

func TestSeedanceBalanceFallbackDoesNotReplayUnknownOrAcceptedTasks(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		want   model.TaskStatus
	}{
		{"server-error", 500, model.TaskStatusReconciling},
		{"timeout", 408, model.TaskStatusReconciling},
		{"success-status-with-error", 200, model.TaskStatusReconciling},
		{"accepted-then-poll-failure", 0, model.TaskStatusFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task, source, target := setupFaceDispatch(t, "InsufficientBalance", tc.status, 0)
			DispatchReservedVideoSubmit(context.Background(), task.ID)
			if tc.status == 0 {
				pollFaceTask(t, loadFaceTask(t, task.ID))
			}
			task = loadFaceTask(t, task.ID)
			require.Equal(t, tc.want, task.Status)
			require.Zero(t, task.PrivateData.VideoSubmitAttempt)
			require.Len(t, source.calls(), 1)
			require.Empty(t, target.calls())
		})
	}
}

func TestSeedanceBalanceFallbackFailureOrNoTargetRefundsOnce(t *testing.T) {
	for _, noTarget := range []bool{false, true} {
		t.Run(map[bool]string{false: "fallback-rejected", true: "no-target"}[noTarget], func(t *testing.T) {
			task, source, target := setupFaceDispatch(t, "InsufficientBalance", 402, 402)
			if noTarget {
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 702).Update("status", 2).Error)
			}
			DispatchReservedVideoSubmit(context.Background(), task.ID)
			DispatchReservedVideoSubmit(context.Background(), task.ID)
			DispatchReservedVideoSubmit(context.Background(), task.ID)
			require.NoError(t, service.RecoverVideoSubmissions(context.Background()))
			task = loadFaceTask(t, task.ID)
			require.EqualValues(t, model.TaskStatusFailure, task.Status)
			require.Equal(t, "refunded", task.PrivateData.BillingState)
			assertFaceBalances(t, 5000)
			require.Len(t, source.calls(), 1)
			if noTarget {
				require.Empty(t, target.calls())
			} else {
				require.Len(t, target.calls(), 1)
			}
			var refunds int64
			require.NoError(t, model.DB.Model(&model.Log{}).Where("type = ?", model.LogTypeRefund).Count(&refunds).Error)
			require.EqualValues(t, 1, refunds)
		})
	}
}

func TestSeedanceBalanceFallbackWalksChannelsOnce(t *testing.T) {
	for _, tc := range []struct {
		name     string
		lastHTTP int
		want     model.TaskStatus
		balance  int
	}{
		{"success", 0, model.TaskStatusSuccess, 4900},
		{"exhausted", 402, model.TaskStatusFailure, 5000},
		{"unknown-stops", 500, model.TaskStatusReconciling, 4900},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task, source, second := setupFaceDispatch(t, "InsufficientBalance", 402, 402, "seedance-2.0")
			last := newFaceTestProvider(t, "cgt-last", "success", tc.lastHTTP)
			if tc.lastHTTP == 402 {
				last.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					body, _ := io.ReadAll(r.Body)
					last.mu.Lock()
					last.bodies = append(last.bodies, string(body))
					last.mu.Unlock()
					w.WriteHeader(402)
					_, _ = io.WriteString(w, `{"error":{"code":"InsufficientBalance"}}`)
				})
			}
			var third model.Channel
			require.NoError(t, model.DB.First(&third, 702).Error)
			third.Id, third.Key, third.BaseURL = 703, "third-key", &last.server.URL
			require.NoError(t, model.DB.Create(&third).Error)
			require.NoError(t, model.DB.Create(&model.Ability{Group: "seedance", Model: "seedance-2.0", ChannelId: 703, Enabled: true}).Error)
			DispatchReservedVideoSubmit(context.Background(), task.ID)
			firstFallback := loadFaceTask(t, task.ID)
			DispatchReservedVideoSubmit(context.Background(), task.ID)
			task = loadFaceTask(t, task.ID)
			require.Equal(t, 703, task.ChannelId)
			require.Equal(t, 2, task.PrivateData.VideoSubmitAttempt)
			require.Equal(t, 701, task.PrivateData.VideoFaceFallback.ChannelID)
			require.Len(t, task.PrivateData.VideoFallbackHistory, 2)
			require.Equal(t, 702, task.PrivateData.VideoFallbackHistory[1].ChannelID)
			// A prior-attempt callback must not attach an upstream receipt to this plan.
			_, _, err := model.AttachVideoCallbackAcceptance(model.WithVideoCallbackAttempt(context.Background(), 1), task.TaskID, "stale-second", "stale")
			require.ErrorIs(t, err, model.ErrVideoCallbackIdentityMismatch)
			firstFallback.Status = model.TaskStatusFailure
			result, err := model.CompleteTaskBillingContext(context.Background(), firstFallback, model.TaskStatusSubmitting, 0, true)
			require.NoError(t, err)
			require.False(t, result.Won)
			DispatchReservedVideoSubmit(context.Background(), task.ID)
			DispatchReservedVideoSubmit(context.Background(), task.ID)
			require.NoError(t, service.RecoverVideoSubmissions(context.Background()))
			task = loadFaceTask(t, task.ID)
			if tc.lastHTTP == 0 {
				pollFaceTask(t, task)
			}
			require.Equal(t, tc.want, loadFaceTask(t, task.ID).Status)
			assertFaceBalances(t, tc.balance)
			require.Len(t, source.calls(), 1)
			require.Len(t, second.calls(), 1)
			require.Len(t, last.calls(), 1)
			require.Contains(t, last.calls()[0], "attempt=2")
			if tc.lastHTTP == 500 {
				// Unknown send may later acquire its receipt through the CURRENT callback.
				recovered, attached, err := model.AttachVideoCallbackAcceptance(model.WithVideoCallbackAttempt(context.Background(), 2), task.TaskID, "cgt-last", "provider callback")
				require.NoError(t, err)
				require.True(t, attached)
				var poll model.VideoPoll
				require.NoError(t, model.DB.Where("task_id = ?", task.ID).First(&poll).Error)
				require.True(t, poll.Active)
				require.Equal(t, 703, poll.ChannelID)
				require.NoError(t, service.RecoverVideoSubmissions(context.Background()))
				pollFaceTask(t, &recovered)
				require.EqualValues(t, model.TaskStatusSuccess, loadFaceTask(t, task.ID).Status)
				require.Len(t, last.calls(), 1)
				assertFaceBalances(t, 4900)
			}
		})
	}
}

func TestSeedanceMixedBalanceAndFaceFallback(t *testing.T) {
	face := "InputImageSensitiveContentDetected.PrivacyInformation"
	for _, tc := range []struct {
		name, first, second string
		thirdFaces          bool
		wantSuccess         bool
	}{
		{"balance-then-face", "InsufficientBalance", face, true, true},
		{"face-then-balance", face, "InsufficientBalance", true, true},
		{"second-face-stops", face, face, true, false},
		{"face-then-balance-keeps-face-requirement", face, "InsufficientBalance", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status := 400
			if tc.first == "InsufficientBalance" {
				status = 402
			}
			task, source, second := setupFaceDispatch(t, tc.first, status, 0)
			second.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				second.mu.Lock()
				second.bodies = append(second.bodies, string(body))
				second.mu.Unlock()
				status := 400
				if tc.second == "InsufficientBalance" {
					status = 402
				}
				w.WriteHeader(status)
				_, _ = io.WriteString(w, `{"error":{"code":"`+tc.second+`"}}`)
			})
			last := newFaceTestProvider(t, "cgt-third", "success", 0)
			var third model.Channel
			require.NoError(t, model.DB.First(&third, 702).Error)
			third.Id, third.Key, third.BaseURL = 703, "third-key", &last.server.URL
			settings := third.GetSetting()
			route := settings.SeedanceRoutes["seedance-2.5"]
			route.FacesVerified = tc.thirdFaces
			settings.SeedanceRoutes["seedance-2.5"] = route
			raw, err := common.Marshal(settings)
			require.NoError(t, err)
			setting := string(raw)
			third.Setting = &setting
			require.NoError(t, model.DB.Create(&third).Error)
			require.NoError(t, model.DB.Create(&model.Ability{Group: "seedance", Model: "seedance-2.5", ChannelId: 703, Enabled: true}).Error)
			for range 4 {
				DispatchReservedVideoSubmit(context.Background(), task.ID)
			}
			task = loadFaceTask(t, task.ID)
			if tc.wantSuccess {
				require.Equal(t, 2, task.PrivateData.VideoSubmitAttempt)
				pollFaceTask(t, task)
				require.EqualValues(t, model.TaskStatusSuccess, loadFaceTask(t, task.ID).Status)
				require.Len(t, last.calls(), 1)
				assertFaceBalances(t, 4900)
			} else {
				require.EqualValues(t, model.TaskStatusFailure, task.Status)
				require.Empty(t, last.calls())
				assertFaceBalances(t, 5000)
			}
			require.Len(t, source.calls(), 1)
			require.Len(t, second.calls(), 1)
		})
	}
}
