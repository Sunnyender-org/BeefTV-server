package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bytes"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

type fakeSeedanceGet struct {
	status string
	code   int
	err    error
}

type fakeSeedanceUpstream struct {
	status  string
	getCode int
	getErr  error
	getSeq  []fakeSeedanceGet
	delCode int
	delErr  error
	gets    atomic.Int32
	dels    atomic.Int32
	onGet   func()
	onDel   func()
}

func (f *fakeSeedanceUpstream) GetStatus(context.Context, string, string, string, string) (string, int, error) {
	n := int(f.gets.Add(1) - 1)
	if f.onGet != nil {
		f.onGet()
	}
	if n < len(f.getSeq) {
		step := f.getSeq[n]
		if step.err != nil {
			return "", step.code, step.err
		}
		code := step.code
		if code == 0 {
			code = http.StatusOK
		}
		return step.status, code, nil
	}
	if f.getErr != nil {
		return "", f.getCode, f.getErr
	}
	code := f.getCode
	if code == 0 {
		code = http.StatusOK
	}
	return f.status, code, nil
}

func (f *fakeSeedanceUpstream) Delete(context.Context, string, string, string, string) (int, error) {
	f.dels.Add(1)
	if f.onDel != nil {
		f.onDel()
	}
	if f.delErr != nil {
		return f.delCode, f.delErr
	}
	code := f.delCode
	if code == 0 {
		code = http.StatusOK
	}
	return code, nil
}

func useFakeSeedanceUpstream(t *testing.T, fake seedanceUpstreamClient) {
	t.Helper()
	prev := seedanceUpstream
	seedanceUpstream = fake
	t.Cleanup(func() { seedanceUpstream = prev })
}

func seedSeedanceChannel(t *testing.T, id int, baseURL, key string) {
	t.Helper()
	ch := &model.Channel{
		Id: id, Name: "seedance-type54", Type: constant.ChannelTypeDoubaoVideo,
		Key: key, Status: common.ChannelStatusEnabled, BaseURL: &baseURL,
	}
	require.NoError(t, model.DB.Create(ch).Error)
}

func insertSeedanceTask(t *testing.T, userID, tokenID, channelID int, taskID, modelName string, status model.TaskStatus, quota int) *model.Task {
	t.Helper()
	task := makeTask(userID, channelID, quota, tokenID, BillingSourceWallet, 0)
	task.TaskID = taskID
	task.Platform = model.DoubaoVideoTaskPlatform()
	task.Status = status
	task.Properties.OriginModelName = modelName
	task.PrivateData.UpstreamTaskID = "cgt-local-fixture"
	task.PrivateData.ResultURL = "https://tos.example.invalid/signed.mp4?sig=secret"
	require.NoError(t, model.DB.Create(task).Error)
	return task
}

func TestListOwnedSeedanceVideosIsolatesCallerAndHidesDeleted(t *testing.T) {
	truncate(t)
	seedUser(t, 31, 10000)
	seedToken(t, 31, 31, "sk-list-a", 10000)
	seedToken(t, 32, 31, "sk-list-b", 10000)
	seedChannel(t, 31)

	keep := insertSeedanceTask(t, 31, 31, 31, "task_keep", "seedance-2.0-mini", model.TaskStatusSuccess, 100)
	_ = insertSeedanceTask(t, 31, 32, 31, "task_other_token", "seedance-2.0-mini", model.TaskStatusSuccess, 100)
	_ = insertSeedanceTask(t, 99, 99, 31, "task_other_user", "seedance-2.0-mini", model.TaskStatusSuccess, 100)
	hidden := insertSeedanceTask(t, 31, 31, 31, "task_hidden", "seedance-2.0-mini", model.TaskStatusSuccess, 100)
	hidden.Properties.Deleted = true
	require.NoError(t, model.DB.Save(hidden).Error)
	grok := makeTask(31, 31, 100, 31, BillingSourceWallet, 0)
	grok.TaskID = "task_grok"
	grok.Platform = constant.TaskPlatform("63")
	grok.Properties.OriginModelName = "grok-imagine-video-1.5"
	require.NoError(t, model.DB.Create(grok).Error)
	foreign := insertSeedanceTask(t, 31, 31, 31, "task_sora", "sora-2", model.TaskStatusSuccess, 100)
	_ = foreign

	page, err := ListOwnedSeedanceVideos(context.Background(), SeedanceVideoListQuery{UserID: 31, TokenID: 31})
	require.Nil(t, err)
	require.False(t, page.HasMore)
	require.Empty(t, page.NextCursor)
	require.Len(t, page.Tasks, 1)
	video := page.Tasks[0].ToPublicOpenAIVideo()
	require.Equal(t, keep.TaskID, video.ID)
	require.Equal(t, "seedance-2.0-mini", video.Model)
	require.Equal(t, "/v1/videos/"+keep.TaskID+"/content", video.Metadata["url"])
	raw, marshalErr := common.Marshal(video)
	require.NoError(t, marshalErr)
	require.NotContains(t, string(raw), "cgt-")
	require.NotContains(t, string(raw), "signed.mp4")
	require.NotContains(t, string(raw), "sk-")

	limited, err := ListOwnedSeedanceVideos(context.Background(), SeedanceVideoListQuery{
		UserID: 31, TokenID: 31, ModelLimited: true, AllowedModels: map[string]bool{"seedance-2.0-fast": true},
	})
	require.Nil(t, err)
	require.Empty(t, limited.Tasks)
}

func TestDeleteOwnedSeedanceVideoCancelRefundsQueuedOnly(t *testing.T) {
	truncate(t)
	ctx := context.Background()
	const userID, tokenID, channelID = 41, 41, 41
	const initQuota, preConsumed = 10000, 4000
	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-del-queued", 6000)
	seedSeedanceChannel(t, channelID, "https://example.invalid", "upstream-key")
	fake := &fakeSeedanceUpstream{
		getSeq:  []fakeSeedanceGet{{status: "queued"}, {status: "cancelled"}},
		delCode: http.StatusOK,
	}
	useFakeSeedanceUpstream(t, fake)
	task := insertSeedanceTask(t, userID, tokenID, channelID, "task_queued", "seedance-2.0-mini", model.TaskStatusQueued, preConsumed)

	taskOut, err := DeleteOwnedSeedanceVideo(ctx, userID, tokenID, task.TaskID, nil, false)
	require.Nil(t, err)
	require.Equal(t, "failed", taskOut.ToPublicOpenAIVideo().Status)
	require.Equal(t, int32(2), fake.gets.Load())
	require.Equal(t, int32(1), fake.dels.Load())
	require.Equal(t, initQuota+preConsumed, getUserQuota(t, userID))
	reloaded, exist, loadErr := model.GetByTaskIdAndToken(userID, tokenID, task.TaskID)
	require.NoError(t, loadErr)
	require.True(t, exist)
	require.True(t, reloaded.ResultHidden())
	require.EqualValues(t, model.TaskStatusFailure, reloaded.Status)
	require.Equal(t, "cgt-local-fixture", reloaded.PrivateData.UpstreamTaskID, "ledger keeps private upstream id")

	again, err := DeleteOwnedSeedanceVideo(ctx, userID, tokenID, task.TaskID, nil, false)
	require.Nil(t, err)
	require.Equal(t, task.TaskID, again.TaskID)
	require.Equal(t, int32(1), fake.dels.Load(), "repeat delete is local")
	require.Equal(t, initQuota+preConsumed, getUserQuota(t, userID), "no double refund")
}

func TestDeleteOwnedSeedanceVideoRejectsRunningAndSuccessRace(t *testing.T) {
	truncate(t)
	ctx := context.Background()
	const userID, tokenID, channelID = 42, 42, 42
	const initQuota, preConsumed = 10000, 4000
	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-del-run", 6000)
	seedSeedanceChannel(t, channelID, "https://example.invalid", "upstream-key")

	t.Run("running", func(t *testing.T) {
		fake := &fakeSeedanceUpstream{status: "running"}
		useFakeSeedanceUpstream(t, fake)
		task := insertSeedanceTask(t, userID, tokenID, channelID, "task_running", "seedance-2.0-mini", model.TaskStatusInProgress, preConsumed)
		_, err := DeleteOwnedSeedanceVideo(ctx, userID, tokenID, task.TaskID, nil, false)
		require.NotNil(t, err)
		require.Equal(t, http.StatusConflict, err.Status)
		require.Zero(t, fake.dels.Load())
		require.Equal(t, initQuota, getUserQuota(t, userID))
		reloaded, _, _ := model.GetByTaskId(userID, task.TaskID)
		require.EqualValues(t, model.TaskStatusInProgress, reloaded.Status)
		require.False(t, reloaded.ResultHidden())
	})

	t.Run("upstream already succeeded", func(t *testing.T) {
		fake := &fakeSeedanceUpstream{status: "succeeded"}
		useFakeSeedanceUpstream(t, fake)
		task := insertSeedanceTask(t, userID, tokenID, channelID, "task_race_success", "seedance-2.0-mini", model.TaskStatusQueued, preConsumed)
		_, err := DeleteOwnedSeedanceVideo(ctx, userID, tokenID, task.TaskID, nil, false)
		require.NotNil(t, err)
		require.Equal(t, http.StatusConflict, err.Status)
		require.Zero(t, fake.dels.Load())
		require.Equal(t, initQuota, getUserQuota(t, userID))
		simulatePollBilling(ctx, task, model.TaskStatusSuccess, preConsumed)
		require.Equal(t, initQuota, getUserQuota(t, userID), "success settlement keeps reserved quota")
		reloaded, _, _ := model.GetByTaskId(userID, task.TaskID)
		require.EqualValues(t, model.TaskStatusSuccess, reloaded.Status)
		require.False(t, reloaded.ResultHidden())
	})

	t.Run("poll wins during delete", func(t *testing.T) {
		task := insertSeedanceTask(t, userID, tokenID, channelID, "task_poll_win", "seedance-2.0-mini", model.TaskStatusQueued, preConsumed)
		fake := &fakeSeedanceUpstream{
			getSeq:  []fakeSeedanceGet{{status: "queued"}, {status: "succeeded"}},
			delCode: http.StatusOK,
		}
		fake.onDel = func() {
			copy := *task
			simulatePollBilling(ctx, &copy, model.TaskStatusSuccess, preConsumed)
		}
		useFakeSeedanceUpstream(t, fake)
		_, err := DeleteOwnedSeedanceVideo(ctx, userID, tokenID, task.TaskID, nil, false)
		require.NotNil(t, err)
		require.Equal(t, http.StatusConflict, err.Status)
		require.Equal(t, initQuota, getUserQuota(t, userID), "poll success billing is kept")
		reloaded, _, _ := model.GetByTaskId(userID, task.TaskID)
		require.EqualValues(t, model.TaskStatusSuccess, reloaded.Status)
	})
}

func TestDeleteOwnedSeedanceVideoSuccessHidesWithoutRefund(t *testing.T) {
	truncate(t)
	ctx := context.Background()
	const userID, tokenID, channelID = 43, 43, 43
	const initQuota, preConsumed = 10000, 4000
	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-del-ok", 6000)
	seedSeedanceChannel(t, channelID, "https://example.invalid", "upstream-key")
	fake := &fakeSeedanceUpstream{delCode: http.StatusOK}
	useFakeSeedanceUpstream(t, fake)
	task := insertSeedanceTask(t, userID, tokenID, channelID, "task_done", "seedance-2.0-mini", model.TaskStatusSuccess, preConsumed)
	task.PrivateData.BillingState = model.TaskBillingSettled
	require.NoError(t, model.DB.Save(task).Error)

	taskOut, err := DeleteOwnedSeedanceVideo(ctx, userID, tokenID, task.TaskID, nil, false)
	require.Nil(t, err)
	video := taskOut.ToPublicOpenAIVideo()
	require.Equal(t, "completed", video.Status)
	require.Nil(t, video.Metadata)
	require.Zero(t, fake.gets.Load())
	require.Equal(t, int32(1), fake.dels.Load())
	require.Equal(t, initQuota, getUserQuota(t, userID))
	reloaded, _, _ := model.GetByTaskId(userID, task.TaskID)
	require.True(t, reloaded.ResultHidden())
	require.EqualValues(t, model.TaskStatusSuccess, reloaded.Status)
	require.Equal(t, preConsumed, reloaded.Quota)
}

func TestDeleteOwnedSeedanceVideoUpstreamFailureDoesNotHide(t *testing.T) {
	truncate(t)
	ctx := context.Background()
	seedUser(t, 44, 10000)
	seedToken(t, 44, 44, "sk-del-fail", 6000)
	seedSeedanceChannel(t, 44, "https://example.invalid", "upstream-key")
	fake := &fakeSeedanceUpstream{status: "queued", delCode: http.StatusInternalServerError}
	useFakeSeedanceUpstream(t, fake)
	task := insertSeedanceTask(t, 44, 44, 44, "task_up_fail", "seedance-2.0-mini", model.TaskStatusQueued, 4000)
	_, err := DeleteOwnedSeedanceVideo(ctx, 44, 44, task.TaskID, nil, false)
	require.NotNil(t, err)
	require.Equal(t, http.StatusBadGateway, err.Status)
	reloaded, _, _ := model.GetByTaskId(44, task.TaskID)
	require.EqualValues(t, model.TaskStatusQueued, reloaded.Status)
	require.False(t, reloaded.ResultHidden())
	require.Equal(t, 10000, getUserQuota(t, 44))
}

func TestDeleteOwnedSeedanceVideoRunningWithoutUpstreamIDDoesNotRefund(t *testing.T) {
	truncate(t)
	seedUser(t, 47, 10000)
	seedToken(t, 47, 47, "sk-no-up", 6000)
	seedSeedanceChannel(t, 47, "https://example.invalid", "upstream-key")
	fake := &fakeSeedanceUpstream{status: "queued"}
	useFakeSeedanceUpstream(t, fake)
	task := insertSeedanceTask(t, 47, 47, 47, "task_no_up", "seedance-2.0-mini", model.TaskStatusInProgress, 4000)
	task.PrivateData.UpstreamTaskID = ""
	require.NoError(t, model.DB.Save(task).Error)
	_, err := DeleteOwnedSeedanceVideo(context.Background(), 47, 47, task.TaskID, nil, false)
	require.NotNil(t, err)
	require.Equal(t, http.StatusConflict, err.Status)
	require.Zero(t, fake.dels.Load())
	require.Equal(t, 10000, getUserQuota(t, 47))
}

func TestDeleteOwnedSeedanceVideoAuthorization(t *testing.T) {
	truncate(t)
	seedUser(t, 45, 10000)
	seedToken(t, 45, 45, "sk-del-auth", 6000)
	seedSeedanceChannel(t, 45, "https://example.invalid", "upstream-key")
	task := insertSeedanceTask(t, 45, 45, 45, "task_auth", "seedance-2.0-mini", model.TaskStatusQueued, 100)
	_, err := DeleteOwnedSeedanceVideo(context.Background(), 45, 99, task.TaskID, nil, false)
	require.NotNil(t, err)
	require.Equal(t, http.StatusNotFound, err.Status)
	_, err = DeleteOwnedSeedanceVideo(context.Background(), 99, 45, task.TaskID, nil, false)
	require.NotNil(t, err)
	require.Equal(t, http.StatusNotFound, err.Status)
	_, err = DeleteOwnedSeedanceVideo(context.Background(), 45, 45, task.TaskID, map[string]bool{"seedance-2.0-fast": true}, true)
	require.NotNil(t, err)
	require.Equal(t, http.StatusNotFound, err.Status)
}

func TestNativeSeedanceUpstreamUsesOriginalTaskURL(t *testing.T) {
	truncate(t)
	InitHttpClient()
	var gotMethod, gotPath, gotAuth string
	var gets atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		require.NotContains(t, string(body), "task_")
		if r.Method == http.MethodGet {
			n := gets.Add(1)
			if n == 1 {
				_, _ = io.WriteString(w, `{"status":"queued"}`)
				return
			}
			_, _ = io.WriteString(w, `{"status":"cancelled"}`)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(server.Close)
	seedUser(t, 46, 10000)
	seedToken(t, 46, 46, "sk-native", 6000)
	seedSeedanceChannel(t, 46, server.URL, "upstream-key")
	useFakeSeedanceUpstream(t, nativeSeedanceUpstream{})
	task := insertSeedanceTask(t, 46, 46, 46, "task_native", "seedance-2.0-mini", model.TaskStatusQueued, 4000)

	_, err := DeleteOwnedSeedanceVideo(context.Background(), 46, 46, task.TaskID, nil, false)
	require.Nil(t, err)
	require.Equal(t, int32(2), gets.Load())
	require.Equal(t, http.MethodGet, gotMethod)
	require.Equal(t, "/api/v3/contents/generations/tasks/cgt-local-fixture", gotPath)
	require.True(t, strings.HasPrefix(gotAuth, "Bearer "))
	require.NotContains(t, gotPath, "task_native")
	require.NotContains(t, gotAuth, "sk-native")
}

func TestNativeSeedanceCancelRequiresCancelledAfterDelete(t *testing.T) {
	truncate(t)
	InitHttpClient()
	var methods []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		switch r.Method {
		case http.MethodGet:
			if countMethod(methods, http.MethodGet) == 1 {
				_, _ = io.WriteString(w, `{"status":"queued"}`)
				return
			}
			_, _ = io.WriteString(w, `{"status":"cancelled"}`)
		case http.MethodDelete:
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{}`)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(server.Close)
	seedUser(t, 71, 10000)
	seedToken(t, 71, 71, "sk-seq-ok", 6000)
	seedSeedanceChannel(t, 71, server.URL, "upstream-key")
	useFakeSeedanceUpstream(t, nativeSeedanceUpstream{})
	task := insertSeedanceTask(t, 71, 71, 71, "task_seq_ok", "seedance-2.0-mini", model.TaskStatusQueued, 4000)
	out, err := DeleteOwnedSeedanceVideo(context.Background(), 71, 71, task.TaskID, nil, false)
	require.Nil(t, err)
	require.Equal(t, []string{http.MethodGet, http.MethodDelete, http.MethodGet}, methods)
	require.True(t, out.ResultHidden())
	require.Equal(t, 14000, getUserQuota(t, 71))
}

func TestNativeSeedanceCancelDoesNotRefundDeleteThen404(t *testing.T) {
	truncate(t)
	InitHttpClient()
	var methods []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		switch r.Method {
		case http.MethodGet:
			if countMethod(methods, http.MethodGet) == 1 {
				_, _ = io.WriteString(w, `{"status":"queued"}`)
				return
			}
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":{"code":"InvalidParameter","message":"not found"}}`)
		case http.MethodDelete:
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{}`)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(server.Close)
	seedUser(t, 72, 10000)
	seedToken(t, 72, 72, "sk-seq-404", 6000)
	seedSeedanceChannel(t, 72, server.URL, "upstream-key")
	useFakeSeedanceUpstream(t, nativeSeedanceUpstream{})
	task := insertSeedanceTask(t, 72, 72, 72, "task_seq_404", "seedance-2.0-mini", model.TaskStatusQueued, 4000)
	_, err := DeleteOwnedSeedanceVideo(context.Background(), 72, 72, task.TaskID, nil, false)
	require.NotNil(t, err)
	require.Equal(t, http.StatusConflict, err.Status)
	require.Equal(t, []string{http.MethodGet, http.MethodDelete, http.MethodGet}, methods)
	require.Equal(t, 10000, getUserQuota(t, 72))
	reloaded, _, _ := model.GetByTaskId(72, task.TaskID)
	require.EqualValues(t, model.TaskStatusQueued, reloaded.Status)
	require.False(t, reloaded.ResultHidden())
}

func TestDeleteOwnedSeedanceVideoPostDeleteUnknownDoesNotRefund(t *testing.T) {
	truncate(t)
	seedUser(t, 73, 10000)
	seedToken(t, 73, 73, "sk-unknown", 6000)
	seedSeedanceChannel(t, 73, "https://example.invalid", "upstream-key")
	fake := &fakeSeedanceUpstream{
		getSeq:  []fakeSeedanceGet{{status: "queued"}, {status: "mystery"}},
		delCode: http.StatusOK,
	}
	useFakeSeedanceUpstream(t, fake)
	task := insertSeedanceTask(t, 73, 73, 73, "task_unknown", "seedance-2.0-mini", model.TaskStatusQueued, 4000)
	_, err := DeleteOwnedSeedanceVideo(context.Background(), 73, 73, task.TaskID, nil, false)
	require.NotNil(t, err)
	require.Equal(t, http.StatusConflict, err.Status)
	require.Equal(t, int32(2), fake.gets.Load())
	require.Equal(t, 10000, getUserQuota(t, 73))
}

func countMethod(methods []string, method string) int {
	n := 0
	for _, got := range methods {
		if got == method {
			n++
		}
	}
	return n
}

func TestNativeSeedanceGetStatusReadsDelayedBody(t *testing.T) {
	InitHttpClient()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		time.Sleep(200 * time.Millisecond)
		_, _ = io.WriteString(w, `{"status":"queued"}`)
	}))
	t.Cleanup(server.Close)
	status, code, err := nativeSeedanceUpstream{}.GetStatus(context.Background(), server.URL, "upstream-key", "cgt-local-fixture", "")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "queued", status)
}

func TestDeleteOwnedSeedanceVideoUnconfirmedDoesNotRefund(t *testing.T) {
	truncate(t)
	seedUser(t, 48, 10000)
	seedToken(t, 48, 48, "sk-404", 6000)
	seedSeedanceChannel(t, 48, "https://example.invalid", "upstream-key")
	fake := &fakeSeedanceUpstream{getCode: http.StatusNotFound}
	useFakeSeedanceUpstream(t, fake)
	task := insertSeedanceTask(t, 48, 48, 48, "task_404", "seedance-2.0-mini", model.TaskStatusQueued, 4000)
	_, err := DeleteOwnedSeedanceVideo(context.Background(), 48, 48, task.TaskID, nil, false)
	require.NotNil(t, err)
	require.Equal(t, http.StatusConflict, err.Status)
	require.Zero(t, fake.dels.Load())
	require.Equal(t, 10000, getUserQuota(t, 48))
	reloaded, _, _ := model.GetByTaskId(48, task.TaskID)
	require.EqualValues(t, model.TaskStatusQueued, reloaded.Status)
	require.False(t, reloaded.ResultHidden())
}

func TestDeleteOwnedSeedanceVideoCancelledDoesNotCallDelete(t *testing.T) {
	truncate(t)
	seedUser(t, 49, 10000)
	seedToken(t, 49, 49, "sk-can", 6000)
	seedSeedanceChannel(t, 49, "https://example.invalid", "upstream-key")
	fake := &fakeSeedanceUpstream{status: "cancelled"}
	useFakeSeedanceUpstream(t, fake)
	task := insertSeedanceTask(t, 49, 49, 49, "task_cancelled", "seedance-2.0-mini", model.TaskStatusQueued, 4000)
	out, err := DeleteOwnedSeedanceVideo(context.Background(), 49, 49, task.TaskID, nil, false)
	require.Nil(t, err)
	require.Zero(t, fake.dels.Load())
	require.Equal(t, 14000, getUserQuota(t, 49))
	require.True(t, out.ResultHidden())
	require.EqualValues(t, model.TaskStatusFailure, out.Status)
}

func TestListOwnedSeedanceVideosCursorAndScanBound(t *testing.T) {
	truncate(t)
	seedUser(t, 50, 10000)
	seedToken(t, 50, 50, "sk-cur", 10000)
	seedChannel(t, 50)
	for i := 0; i < 8; i++ {
		insertSeedanceTask(t, 50, 99, 50, "task_other_"+string(rune('a'+i)), "seedance-2.0-mini", model.TaskStatusSuccess, 100)
	}
	first := insertSeedanceTask(t, 50, 50, 50, "task_owned_a", "seedance-2.0-mini", model.TaskStatusSuccess, 100)
	second := insertSeedanceTask(t, 50, 50, 50, "task_owned_b", "seedance-2.0-mini", model.TaskStatusSuccess, 100)
	owned := []string{second.TaskID, first.TaskID}
	page, err := ListOwnedSeedanceVideos(context.Background(), SeedanceVideoListQuery{UserID: 50, TokenID: 50, Limit: 1})
	require.Nil(t, err)
	require.True(t, page.HasMore)
	require.NotEmpty(t, page.NextCursor)
	require.Len(t, page.Tasks, 1)
	require.Equal(t, owned[0], page.Tasks[0].TaskID)
	next, err := ListOwnedSeedanceVideos(context.Background(), SeedanceVideoListQuery{UserID: 50, TokenID: 50, Limit: 1, AfterTaskID: page.Tasks[0].TaskID})
	require.Nil(t, err)
	require.False(t, next.HasMore)
	require.Len(t, next.Tasks, 1)
	require.Equal(t, owned[1], next.Tasks[0].TaskID)
	fromCursor, err := ListOwnedSeedanceVideos(context.Background(), SeedanceVideoListQuery{UserID: 50, TokenID: 50, Limit: 1, Cursor: page.NextCursor})
	require.Nil(t, err)
	require.Equal(t, next.Tasks[0].TaskID, fromCursor.Tasks[0].TaskID)
	repeat, err := ListOwnedSeedanceVideos(context.Background(), SeedanceVideoListQuery{UserID: 50, TokenID: 50, Limit: 1, Cursor: page.NextCursor})
	require.Nil(t, err)
	require.Equal(t, next.Tasks[0].TaskID, repeat.Tasks[0].TaskID)
	huge, err := ListOwnedSeedanceVideos(context.Background(), SeedanceVideoListQuery{UserID: 50, TokenID: 50, Limit: math.MaxInt})
	require.Nil(t, err)
	require.LessOrEqual(t, len(huge.Tasks), seedanceVideoListMaxLimit)
	require.False(t, huge.HasMore)
	_, err = ListOwnedSeedanceVideos(context.Background(), SeedanceVideoListQuery{UserID: 50, TokenID: 50, AfterTaskID: page.Tasks[0].TaskID, Cursor: page.NextCursor})
	require.NotNil(t, err)
	require.Equal(t, http.StatusBadRequest, err.Status)
}

func TestSeedanceTaskChannelCredsRejectsMultiKeyWithoutSnapshot(t *testing.T) {
	truncate(t)
	base := "https://example.invalid"
	ch := &model.Channel{
		Id: 51, Name: "multi", Type: constant.ChannelTypeDoubaoVideo, Key: "k1\nk2",
		Status: common.ChannelStatusEnabled, BaseURL: &base,
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2},
	}
	require.NoError(t, model.DB.Create(ch).Error)
	task := &model.Task{ChannelId: 51, PrivateData: model.TaskPrivateData{}}
	_, _, _, err := seedanceTaskChannelCreds(task)
	require.NotNil(t, err)
	require.Equal(t, http.StatusBadGateway, err.Status)
}

func TestDenySeedanceVideoAccess(t *testing.T) {
	seedance := &model.Task{
		Platform: model.DoubaoVideoTaskPlatform(), UserId: 1,
		Properties:  model.Properties{OriginModelName: "seedance-2.0-mini"},
		PrivateData: model.TaskPrivateData{TokenId: 7},
	}
	require.False(t, DenySeedanceVideoAccess(seedance, 0, false, nil), "session owns the user task")
	require.True(t, DenySeedanceVideoAccess(seedance, 8, false, nil), "other token")
	require.False(t, DenySeedanceVideoAccess(seedance, 7, false, nil))
	require.True(t, DenySeedanceVideoAccess(seedance, 7, true, map[string]bool{"seedance-2.0-fast": true}))
	seedance.Properties.Deleted = true
	require.True(t, DenySeedanceVideoAccess(seedance, 0, false, nil), "deleted blocked for session")
	grok := &model.Task{Platform: constant.TaskPlatform("63"), UserId: 1, Properties: model.Properties{OriginModelName: "grok-imagine-video-1.5"}}
	require.False(t, DenySeedanceVideoAccess(grok, 8, true, map[string]bool{"nope": true}))
}

func TestListOwnedSeedanceVideosScanCapEmitsAdvanceableCursor(t *testing.T) {
	truncate(t)
	seedUser(t, 60, 10000)
	seedToken(t, 60, 60, "sk-scan", 10000)
	seedChannel(t, 60)
	owned := insertSeedanceTask(t, 60, 60, 60, "task_owned_oldest", "seedance-2.0-mini", model.TaskStatusSuccess, 100)
	rows := make([]*model.Task, 0, 1001)
	for i := 0; i < 400; i++ {
		rows = append(rows, seedanceListFixture(60, 99, 60, fmt.Sprintf("task_tok_%d", i), "seedance-2.0-mini", false))
	}
	for i := 0; i < 400; i++ {
		rows = append(rows, seedanceListFixture(60, 60, 60, fmt.Sprintf("task_del_%d", i), "seedance-2.0-mini", true))
	}
	for i := 0; i < 201; i++ {
		rows = append(rows, seedanceListFixture(60, 60, 60, fmt.Sprintf("task_mod_%d", i), "sora-2", false))
	}
	require.NoError(t, model.DB.CreateInBatches(rows, 100).Error)

	seen := map[string]int{}
	cursor := ""
	var found *model.Task
	for pageNum := 0; pageNum < 5; pageNum++ {
		page, err := ListOwnedSeedanceVideos(context.Background(), SeedanceVideoListQuery{UserID: 60, TokenID: 60, Limit: 20, Cursor: cursor})
		require.Nil(t, err)
		if page.HasMore {
			require.NotEmpty(t, page.NextCursor)
		}
		for _, task := range page.Tasks {
			seen[task.TaskID]++
			require.Equal(t, 1, seen[task.TaskID], "duplicate %s", task.TaskID)
			if task.TaskID == owned.TaskID {
				found = task
			}
		}
		if !page.HasMore {
			break
		}
		cursor = page.NextCursor
	}
	require.NotNil(t, found)
	require.Equal(t, owned.TaskID, found.TaskID)
	require.Equal(t, 1, seen[owned.TaskID])
}

func seedanceListFixture(userID, tokenID, channelID int, taskID, modelName string, deleted bool) *model.Task {
	task := makeTask(userID, channelID, 100, tokenID, BillingSourceWallet, 0)
	task.TaskID = taskID
	task.Platform = model.DoubaoVideoTaskPlatform()
	task.Status = model.TaskStatusSuccess
	task.Properties.OriginModelName = modelName
	task.Properties.Deleted = deleted
	task.PrivateData.TokenId = tokenID
	return task
}

func TestDenySeedanceVideoAccessSurvivesCatalogRemoval(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	require.NoError(t, ratio_setting.UpdateVideoCatalog("{}"))
	alias := &model.Task{
		Platform: model.DoubaoVideoTaskPlatform(), UserId: 1,
		Properties:  model.Properties{OriginModelName: "custom-seedance-alias", Deleted: true},
		PrivateData: model.TaskPrivateData{TokenId: 7},
	}
	require.True(t, DenySeedanceVideoAccess(alias, 0, false, nil))
	alias.Properties.Deleted = false
	require.True(t, DenySeedanceVideoAccess(alias, 8, false, nil))
	require.False(t, DenySeedanceVideoAccess(alias, 7, false, nil))
	require.False(t, isSeedanceType54Model("custom-seedance-alias"))
}

func TestSeedanceUpstreamDoClassifiesTransportErrorNotTimeout(t *testing.T) {
	InitHttpClient()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())
	_, code, callErr := nativeSeedanceUpstream{}.GetStatus(context.Background(), "http://"+addr, "upstream-key", "cgt-local-fixture", "")
	require.Error(t, callErr)
	require.ErrorIs(t, callErr, errSeedanceVideoUpstream)
	require.False(t, errors.Is(callErr, errSeedanceVideoTimeout))
	require.Zero(t, code)
}

type seedancePoll404Stub struct {
	body []byte
	code int
}

func (s *seedancePoll404Stub) Init(*relaycommon.RelayInfo) {}

func (s *seedancePoll404Stub) FetchTask(string, string, map[string]any, string) (*http.Response, error) {
	return &http.Response{
		StatusCode: s.code,
		Body:       io.NopCloser(bytes.NewReader(s.body)),
		Header:     make(http.Header),
	}, nil
}

func (s *seedancePoll404Stub) ParseTaskResult(body []byte) (*relaycommon.TaskInfo, error) {
	var parsed struct {
		Status string `json:"status"`
	}
	if err := common.Unmarshal(body, &parsed); err != nil {
		return nil, err
	}
	info := &relaycommon.TaskInfo{}
	switch parsed.Status {
	case "failed", "cancelled", "expired":
		info.Status = model.TaskStatusFailure
	case "succeeded":
		info.Status = model.TaskStatusSuccess
	case "queued", "pending":
		info.Status = model.TaskStatusQueued
	default:
		info.Status = model.TaskStatusInProgress
	}
	return info, nil
}

func (s *seedancePoll404Stub) AdjustBillingOnComplete(*model.Task, *relaycommon.TaskInfo) int {
	return 0
}

func TestPollerFetch404DoesNotRefundQueuedSeedance(t *testing.T) {
	truncate(t)
	seedUser(t, 74, 10000)
	seedToken(t, 74, 74, "sk-poll-404", 6000)
	base := "https://example.invalid"
	ch := &model.Channel{
		Id: 74, Name: "seedance-type54", Type: constant.ChannelTypeDoubaoVideo,
		Key: "upstream-key", Status: common.ChannelStatusEnabled, BaseURL: &base,
	}
	require.NoError(t, model.DB.Create(ch).Error)
	task := insertSeedanceTask(t, 74, 74, 74, "task_poll_404", "seedance-2.0-mini", model.TaskStatusQueued, 4000)
	taskM := map[string]*model.Task{task.GetUpstreamTaskID(): task}
	err := updateVideoSingleTask(context.Background(), &seedancePoll404Stub{
		code: http.StatusNotFound,
		body: []byte(`{"error":{"code":"InvalidParameter","message":"not found"}}`),
	}, ch, task.GetUpstreamTaskID(), taskM)
	require.ErrorContains(t, err, "HTTP 404")
	require.Equal(t, 10000, getUserQuota(t, 74))
	reloaded, _, _ := model.GetByTaskId(74, task.TaskID)
	require.NotEqualValues(t, model.TaskStatusFailure, reloaded.Status)
	require.NotEqual(t, "100%", reloaded.Progress)
}

func TestEnsureOfficialVideoTaskIDPersistsDataIDWithoutInventing(t *testing.T) {
	task := &model.Task{TaskID: "task_local", Data: []byte(`{"id":"cgt-from-data"}`)}
	require.Equal(t, "cgt-from-data", EnsureOfficialVideoTaskID(context.Background(), task))
	require.Equal(t, "cgt-from-data", task.PrivateData.UpstreamTaskID)
	empty := &model.Task{TaskID: "task_local", Data: []byte(`{"status":"queued"}`)}
	require.Equal(t, "", EnsureOfficialVideoTaskID(context.Background(), empty))
	require.Equal(t, "", empty.PrivateData.UpstreamTaskID)
}
