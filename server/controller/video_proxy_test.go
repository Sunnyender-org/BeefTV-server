package controller

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type managedVideoProxyStore struct {
	*service.InMemoryObjectStore
}

type videoDeadlineWriter struct {
	gin.ResponseWriter
	deadlines []time.Time
}

func (w *videoDeadlineWriter) SetWriteDeadline(t time.Time) error {
	w.deadlines = append(w.deadlines, t)
	return nil
}

func (s *managedVideoProxyStore) PresignPut(context.Context, string, time.Duration) (string, error) {
	return "https://upload.example.invalid/video", nil
}

func (s *managedVideoProxyStore) Head(ctx context.Context, key string) (service.ObjectMeta, error) {
	reader, meta, err := s.Get(ctx, key)
	if reader != nil {
		_ = reader.Close()
	}
	return meta, err
}

func (s *managedVideoProxyStore) SignedURL(context.Context, string, time.Duration) (string, error) {
	return "https://images.example.invalid/o/video-token", nil
}

type interruptedVideoStore struct {
	*managedVideoProxyStore
	started, closed chan struct{}
	panicOnRead     bool
}

type interruptedVideoReader struct {
	ctx   context.Context
	store *interruptedVideoStore
	once  sync.Once
}

func (s *interruptedVideoStore) Get(ctx context.Context, key string) (io.ReadCloser, service.ObjectMeta, error) {
	meta, err := s.managedVideoProxyStore.Head(ctx, key)
	return &interruptedVideoReader{ctx: ctx, store: s}, meta, err
}

func (r *interruptedVideoReader) Read([]byte) (int, error) {
	close(r.store.started)
	if r.store.panicOnRead {
		panic("interrupted reader")
	}
	<-r.ctx.Done()
	return 0, r.ctx.Err()
}

func (r *interruptedVideoReader) Close() error {
	r.once.Do(func() { close(r.store.closed) })
	return nil
}

func TestVideoProxyInterruptedStreamReleasesSlot(t *testing.T) {
	for _, panicOnRead := range []bool{false, true} {
		t.Run(fmt.Sprint(panicOnRead), func(t *testing.T) {
			setupArtifactControllerTestDB(t)
			key, err := service.BuildOpaqueObjectKey(service.ObjectKindTransientVideo, []byte("1234567890abcdef"))
			require.NoError(t, err)
			base := &managedVideoProxyStore{InMemoryObjectStore: service.NewInMemoryObjectStore()}
			_, err = base.Put(context.Background(), key, strings.NewReader("original-mp4"), "video/mp4")
			require.NoError(t, err)
			t.Cleanup(service.SetManagedVideoObjectStoreForTest(base))
			for range 3 {
				r, _, err := service.OpenManagedVideoProxy(context.Background(), key)
				require.NoError(t, err)
				t.Cleanup(func() { _ = r.Close() })
			}
			store := &interruptedVideoStore{managedVideoProxyStore: base, started: make(chan struct{}), closed: make(chan struct{}), panicOnRead: panicOnRead}
			t.Cleanup(service.SetManagedVideoObjectStoreForTest(store))
			task := &model.Task{TaskID: "interrupt", UserId: 1, Platform: model.DoubaoVideoTaskPlatform(), Status: model.TaskStatusSuccess, Properties: model.Properties{OriginModelName: "seedance-2.0-mini"}, PrivateData: model.TaskPrivateData{TokenId: 7, ResultObjectKey: key}}
			require.NoError(t, model.DB.Create(task).Error)
			c, _ := newAuthenticatedContext(t, http.MethodGet, "/v1/videos/interrupt/content?delivery=proxy", nil, 1)
			c.Set("token_id", 7)
			c.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
			ctx, cancel := context.WithCancel(c.Request.Context())
			defer cancel()
			c.Request = c.Request.WithContext(ctx)
			done := make(chan struct{})
			go func() { defer close(done); defer func() { _ = recover() }(); VideoProxy(c) }()
			select {
			case <-store.started:
			case <-time.After(time.Second):
				t.Fatal("stream did not start")
			}
			cancel()
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("stream did not stop after interruption")
			}
			select {
			case <-store.closed:
			default:
				t.Fatal("reader was not closed")
			}
			restore := service.SetManagedVideoObjectStoreForTest(base)
			defer restore()
			r, _, err := service.OpenManagedVideoProxy(context.Background(), key)
			require.NoError(t, err, "interrupted handler retained fourth slot")
			_ = r.Close()
		})
	}
}

func TestVideoProxyRedirectsOwnedManagedR2Object(t *testing.T) {
	setupArtifactControllerTestDB(t)
	objectID := make([]byte, 16)
	for i := range objectID {
		objectID[i] = 0x61
	}
	key, err := service.BuildOpaqueObjectKey(service.ObjectKindTransientVideo, objectID)
	require.NoError(t, err)
	store := &managedVideoProxyStore{InMemoryObjectStore: service.NewInMemoryObjectStore()}
	_, err = store.Put(context.Background(), key, strings.NewReader("mp4"), "video/mp4")
	require.NoError(t, err)
	restore := service.SetManagedVideoObjectStoreForTest(store)
	t.Cleanup(restore)

	now := common.GetTimestamp()
	task := &model.Task{
		TaskID: "task_managed_video", UserId: 1, Platform: constant.TaskPlatform("63"),
		Status: model.TaskStatusSuccess, Progress: "100%", SubmitTime: now,
		PrivateData: model.TaskPrivateData{ResultObjectKey: key},
	}
	require.NoError(t, model.DB.Create(task).Error)

	c, recorder := newAuthenticatedContext(t, http.MethodGet, "/v1/videos/task_managed_video/content", nil, 1)
	c.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
	VideoProxy(c)
	require.Equal(t, http.StatusFound, recorder.Code)
	require.Equal(t, "https://images.example.invalid/o/video-token", recorder.Header().Get("Location"))
	require.Equal(t, "no-store", recorder.Header().Get("Cache-Control"))
}

func TestVideoProxyStreamModeKeepsTaskIsolation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		owner   int
		market  string
		deleted bool
		state   string
		want    int
	}{
		{name: "owned ready", owner: 1, want: 200},
		{name: "saved projection", owner: 1, state: "ready", want: 200},
		{name: "other owner", owner: 2, want: 404},
		{name: "enterprise boundary", owner: 1, market: model.WalletMarketEnterprise, want: 404},
		{name: "deleted", owner: 1, deleted: true, want: 404},
		{name: "saving", owner: 1, state: "pending", want: 503},
		{name: "save failed", owner: 1, state: "failed", want: 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupArtifactControllerTestDB(t)
			key, err := service.BuildOpaqueObjectKey(service.ObjectKindTransientVideo, []byte("1234567890abcdef"))
			require.NoError(t, err)
			store := &managedVideoProxyStore{InMemoryObjectStore: service.NewInMemoryObjectStore()}
			_, err = store.Put(context.Background(), key, strings.NewReader("original-mp4"), "video/mp4")
			require.NoError(t, err)
			t.Cleanup(service.SetManagedVideoObjectStoreForTest(store))
			task := &model.Task{TaskID: "task_stream", UserId: tc.owner, Platform: model.DoubaoVideoTaskPlatform(), Status: model.TaskStatusSuccess,
				Properties: model.Properties{OriginModelName: "seedance-2.0-mini", Deleted: tc.deleted}, PrivateData: model.TaskPrivateData{TokenId: 7, WalletMarket: tc.market, ResultObjectKey: key, VideoDeliveryState: tc.state}}
			require.NoError(t, model.DB.Create(task).Error)
			c, rec := newAuthenticatedContext(t, http.MethodGet, "/v1/videos/task_stream/content?delivery=proxy", nil, 1)
			c.Set("token_id", 7)
			c.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
			writer := &videoDeadlineWriter{ResponseWriter: c.Writer}
			c.Writer = writer
			started := time.Now()
			VideoProxy(c)
			require.Equal(t, tc.want, rec.Code, rec.Body.String())
			if tc.want == 200 {
				require.Len(t, writer.deadlines, 2)
				require.WithinDuration(t, started.Add(service.ManagedVideoProxyTimeout), writer.deadlines[0], time.Second)
				require.True(t, writer.deadlines[1].IsZero(), "write deadline was not cleared")
				require.Equal(t, "original-mp4", rec.Body.String())
				require.Empty(t, rec.Header().Get("Location"))
				require.Equal(t, "video/mp4", rec.Header().Get("Content-Type"))
				require.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"))
			}
		})
	}
}

func TestVideoProxyDoesNotStreamWhileManagedDeliveryIsPending(t *testing.T) {
	setupArtifactControllerTestDB(t)
	for _, state := range []string{"pending", "failed"} {
		task := &model.Task{TaskID: "saving-" + state, UserId: 1, Platform: model.DoubaoVideoTaskPlatform(), Status: model.TaskStatusSuccess, Properties: model.Properties{OriginModelName: "seedance-2.0-mini"}, PrivateData: model.TaskPrivateData{TokenId: 7, VideoDeliveryState: state, ResultURL: "https://must-not-fetch.invalid/video"}}
		require.NoError(t, model.DB.Create(task).Error)
		c, rec := newAuthenticatedContext(t, http.MethodGet, "/v1/videos/"+task.TaskID+"/content", nil, 1)
		c.Set("token_id", 7)
		c.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
		VideoProxy(c)
		if state == "pending" {
			require.Equal(t, http.StatusServiceUnavailable, rec.Code)
			require.Equal(t, "5", rec.Header().Get("Retry-After"))
		} else {
			require.Equal(t, http.StatusBadGateway, rec.Code)
		}
	}
}

func TestVideoProxyBlocksDeletedSeedanceAndOtherToken(t *testing.T) {
	setupArtifactControllerTestDB(t)
	now := common.GetTimestamp()
	owned := &model.Task{
		TaskID: "task_seedance_ok", UserId: 1, Platform: model.DoubaoVideoTaskPlatform(),
		Status: model.TaskStatusSuccess, Progress: "100%", SubmitTime: now,
		Properties:  model.Properties{OriginModelName: "seedance-2.0-mini"},
		PrivateData: model.TaskPrivateData{TokenId: 7, ResultObjectKey: "not-used"},
	}
	deleted := &model.Task{
		TaskID: "task_seedance_del", UserId: 1, Platform: model.DoubaoVideoTaskPlatform(),
		Status: model.TaskStatusSuccess, Progress: "100%", SubmitTime: now,
		Properties:  model.Properties{OriginModelName: "seedance-2.0-mini", Deleted: true},
		PrivateData: model.TaskPrivateData{TokenId: 7},
	}
	require.NoError(t, model.DB.Create(owned).Error)
	require.NoError(t, model.DB.Create(deleted).Error)

	c, rec := newAuthenticatedContext(t, http.MethodGet, "/v1/videos/task_seedance_del/content", nil, 1)
	c.Set("token_id", 7)
	c.Params = gin.Params{{Key: "task_id", Value: deleted.TaskID}}
	VideoProxy(c)
	require.Equal(t, http.StatusNotFound, rec.Code)

	c, rec = newAuthenticatedContext(t, http.MethodGet, "/v1/videos/task_seedance_ok/content", nil, 1)
	c.Set("token_id", 8)
	c.Params = gin.Params{{Key: "task_id", Value: owned.TaskID}}
	VideoProxy(c)
	require.Equal(t, http.StatusNotFound, rec.Code)

	c, rec = newAuthenticatedContext(t, http.MethodGet, "/v1/videos/task_seedance_ok/content", nil, 1)
	c.Params = gin.Params{{Key: "task_id", Value: owned.TaskID}}
	VideoProxy(c)
	require.NotEqual(t, http.StatusNotFound, rec.Code, "session without token_id can access own undeleted task")
}

func TestVideoProxyLeavesNonSeedanceUnchanged(t *testing.T) {
	setupArtifactControllerTestDB(t)
	now := common.GetTimestamp()
	task := &model.Task{
		TaskID: "task_grok_video", UserId: 1, Platform: constant.TaskPlatform("63"),
		Status: model.TaskStatusSuccess, Progress: "100%", SubmitTime: now,
		Properties:  model.Properties{OriginModelName: "grok-imagine-video-1.5"},
		PrivateData: model.TaskPrivateData{TokenId: 7},
	}
	require.NoError(t, model.DB.Create(task).Error)
	c, rec := newAuthenticatedContext(t, http.MethodGet, "/v1/videos/task_grok_video/content", nil, 1)
	c.Set("token_id", 8)
	c.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
	VideoProxy(c)
	require.NotEqual(t, http.StatusNotFound, rec.Code)
}

func TestVideoProxyDeletedCustomAliasStaysDeniedAfterCatalogRemoval(t *testing.T) {
	setupArtifactControllerTestDB(t)
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	require.NoError(t, ratio_setting.UpdateVideoCatalog("{}"))
	now := common.GetTimestamp()
	deleted := &model.Task{
		TaskID: "task_alias_del", UserId: 1, Platform: model.DoubaoVideoTaskPlatform(),
		Status: model.TaskStatusSuccess, Progress: "100%", SubmitTime: now,
		Properties:  model.Properties{OriginModelName: "custom-seedance-alias", Deleted: true},
		PrivateData: model.TaskPrivateData{TokenId: 7},
	}
	alive := &model.Task{
		TaskID: "task_alias_ok", UserId: 1, Platform: model.DoubaoVideoTaskPlatform(),
		Status: model.TaskStatusSuccess, Progress: "100%", SubmitTime: now,
		Properties:  model.Properties{OriginModelName: "custom-seedance-alias"},
		PrivateData: model.TaskPrivateData{TokenId: 7},
	}
	require.NoError(t, model.DB.Create(deleted).Error)
	require.NoError(t, model.DB.Create(alive).Error)

	c, rec := newAuthenticatedContext(t, http.MethodGet, "/v1/videos/task_alias_del/content", nil, 1)
	c.Set("token_id", 7)
	c.Params = gin.Params{{Key: "task_id", Value: deleted.TaskID}}
	VideoProxy(c)
	require.Equal(t, http.StatusNotFound, rec.Code)

	c, rec = newAuthenticatedContext(t, http.MethodGet, "/v1/videos/task_alias_ok/content", nil, 1)
	c.Set("token_id", 8)
	c.Params = gin.Params{{Key: "task_id", Value: alive.TaskID}}
	VideoProxy(c)
	require.Equal(t, http.StatusNotFound, rec.Code)
}

func TestCopyVideoProxyHeadersAllowlistsResponseHeaders(t *testing.T) {
	src := http.Header{}
	src.Set("Content-Type", "video/mp4")
	src.Set("Content-Length", "123")
	src.Set("Set-Cookie", "session=attacker")
	src.Set("Connection", "close")
	src.Set("X-Accel-Redirect", "/internal")

	dst := http.Header{}
	copyVideoProxyHeaders(dst, src)

	if dst.Get("Content-Type") != "video/mp4" {
		t.Fatalf("expected Content-Type to pass through, got %q", dst.Get("Content-Type"))
	}
	if dst.Get("Content-Length") != "123" {
		t.Fatalf("expected Content-Length to pass through, got %q", dst.Get("Content-Length"))
	}
	for _, blocked := range []string{"Set-Cookie", "Connection", "X-Accel-Redirect"} {
		if got := dst.Get(blocked); got != "" {
			t.Fatalf("expected %s to be stripped, got %q", blocked, got)
		}
	}
}
