package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type videoContentAdaptor struct {
	init   func(*relaycommon.RelayInfo)
	fetch  func(context.Context, string, string, map[string]any, string) (*http.Response, error)
	result *relaycommon.TaskInfo
}

func (a *videoContentAdaptor) Init(info *relaycommon.RelayInfo) {
	if a.init != nil {
		a.init(info)
	}
}
func (a *videoContentAdaptor) FetchTask(base, key string, body map[string]any, proxy string) (*http.Response, error) {
	return a.FetchTaskWithContext(context.Background(), base, key, body, proxy)
}
func (a *videoContentAdaptor) FetchTaskWithContext(ctx context.Context, base, key string, body map[string]any, proxy string) (*http.Response, error) {
	if a.fetch != nil {
		return a.fetch(ctx, base, key, body, proxy)
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
}
func (a *videoContentAdaptor) ParseTaskResult([]byte) (*relaycommon.TaskInfo, error) {
	return a.result, nil
}
func (*videoContentAdaptor) AdjustBillingOnComplete(*model.Task, *relaycommon.TaskInfo) int {
	panic("content recovery must not adjust billing")
}

func setupVideoContentDB(t *testing.T) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sql, err := db.DB()
	require.NoError(t, err)
	sql.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Task{}, &model.VideoDelivery{}))
	oldDB, oldCache, oldAdaptor := model.DB, common.MemoryCacheEnabled, GetTaskAdaptorFunc
	model.DB, common.MemoryCacheEnabled, GetTaskAdaptorFunc = db, false, nil
	t.Cleanup(func() {
		model.DB, common.MemoryCacheEnabled, GetTaskAdaptorFunc = oldDB, oldCache, oldAdaptor
		sql.Close()
	})
}

func seedVideoContentTask(t *testing.T, channelType int, base string) *model.Task {
	t.Helper()
	require.NoError(t, model.DB.Create(&model.Channel{Id: 91, Type: channelType, Key: "rotated-key", BaseURL: &base}).Error)
	task := &model.Task{TaskID: "task_owned_content", ChannelId: 91, Platform: constant.TaskPlatform("content-test"), Status: model.TaskStatusSuccess, Quota: 123,
		Properties:  model.Properties{OriginModelName: "test-video", UpstreamModelName: "original-video"},
		PrivateData: model.TaskPrivateData{Key: "pinned-key", UpstreamTaskID: "original-id", VideoProviderBaseURL: base}}
	require.NoError(t, model.DB.Create(task).Error)
	return task
}

func allowVideoContentServers(t *testing.T, servers ...*httptest.Server) {
	t.Helper()
	settings := setupProtectedDownloadTest(t)
	settings.AllowPrivateIp = true
	settings.AllowedPorts = nil
	for _, server := range servers {
		u, err := url.Parse(server.URL)
		require.NoError(t, err)
		settings.AllowedPorts = append(settings.AllowedPorts, u.Port())
	}
}

func readVideoContent(t *testing.T, response *http.Response) string {
	t.Helper()
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	return string(body)
}

func TestVideoContentOriginalQueryUsesPinnedIdentityAndAnonymousCDN(t *testing.T) {
	setupVideoContentDB(t)
	var hits int
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		require.Equal(t, http.MethodGet, r.Method)
		require.Empty(t, r.Header.Get("Authorization"))
		require.Empty(t, r.Header.Get("x-goog-api-key"))
		w.Header().Set("Content-Type", "video/mp4")
		fmt.Fprint(w, "original-video-bytes")
	}))
	defer cdn.Close()
	allowVideoContentServers(t, cdn)
	task := seedVideoContentTask(t, constant.ChannelTypeGemini, "https://provider.example")
	queries := 0
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &videoContentAdaptor{init: func(info *relaycommon.RelayInfo) { require.Equal(t, "pinned-key", info.ApiKey) },
			fetch: func(ctx context.Context, base, key string, body map[string]any, proxy string) (*http.Response, error) {
				queries++
				require.Equal(t, "https://provider.example", base)
				require.Equal(t, "pinned-key", key)
				require.Equal(t, "original-id", body["task_id"])
				require.Equal(t, "original-video", body["model"])
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			}, result: &relaycommon.TaskInfo{TaskID: "original-id", Status: model.TaskStatusSuccess, RemoteUrl: cdn.URL + "/video"}}
	}
	response, err := OpenVideoTaskContent(context.Background(), task)
	require.NoError(t, err)
	require.Equal(t, "original-video-bytes", readVideoContent(t, response))
	require.Equal(t, 1, queries)
	require.Equal(t, 1, hits)
	var after model.Task
	require.NoError(t, model.DB.First(&after, task.ID).Error)
	require.Equal(t, task.PrivateData, after.PrivateData)
	require.Equal(t, task.Quota, after.Quota)
	var count int64
	require.NoError(t, model.DB.Model(&model.Task{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &videoContentAdaptor{result: &relaycommon.TaskInfo{TaskID: "different-id", Status: model.TaskStatusSuccess, Url: cdn.URL + "/wrong"}}
	}
	_, err = OpenVideoTaskContent(context.Background(), task)
	require.Error(t, err)
	require.Equal(t, 1, hits, "another task's result must never be fetched")
}

func TestVideoContentStoredInlineAvoidsQueueAndPreservesTask(t *testing.T) {
	for _, channelType := range []int{constant.ChannelTypeFal, constant.ChannelTypeVertexAi} {
		t.Run(fmt.Sprint(channelType), func(t *testing.T) {
			setupVideoContentDB(t)
			task := seedVideoContentTask(t, channelType, "https://provider.example")
			task.PrivateData.ResultURL = "/v1/videos/" + task.TaskID + "/content"
			var err error
			task.Data, err = common.Marshal(map[string]any{"video": map[string]any{"url": "data:video/mp4;base64,bXA0IQ==", "content_type": "video/mp4"}})
			require.NoError(t, err)
			require.NoError(t, model.DB.Save(task).Error)
			GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
				t.Fatal("retained inline bytes must not query or submit to the provider")
				return nil
			}
			response, err := OpenVideoTaskContent(context.Background(), task)
			require.NoError(t, err)
			require.Equal(t, "video/mp4", response.Header.Get("Content-Type"))
			require.EqualValues(t, 4, response.ContentLength)
			require.Equal(t, "mp4!", readVideoContent(t, response))
			var after model.Task
			require.NoError(t, model.DB.First(&after, task.ID).Error)
			require.Equal(t, task.TaskID, after.TaskID)
			require.Equal(t, task.PrivateData, after.PrivateData)
			require.Equal(t, task.Quota, after.Quota)
			require.Equal(t, task.Data, after.Data)
		})
	}
}

func TestVideoContentGeminiStoredURIAndQueryURI(t *testing.T) {
	setupVideoContentDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "pinned-key", r.Header.Get("x-goog-api-key"))
		require.Empty(t, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "video/mp4")
		fmt.Fprint(w, "google-video")
	}))
	defer server.Close()
	allowVideoContentServers(t, server)
	task := seedVideoContentTask(t, constant.ChannelTypeGemini, server.URL)
	for _, payload := range []string{
		`{"uri":"` + server.URL + `/video"}`,
		`{"response":{"generateVideoResponse":{"generatedSamples":[{"video":{"uri":"` + server.URL + `/video"}}]}}}`,
		`{"response":{"generateVideoResponse":{"generatedVideos":[{"video":{"uri":"` + server.URL + `/video"}}]}}}`,
	} {
		task.Data = []byte(payload)
		response, err := OpenVideoTaskContent(context.Background(), task)
		require.NoError(t, err)
		require.Equal(t, "google-video", readVideoContent(t, response))
		GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
			return &videoContentAdaptor{result: &relaycommon.TaskInfo{TaskID: "original-id", Status: model.TaskStatusSuccess},
				fetch: func(context.Context, string, string, map[string]any, string) (*http.Response, error) {
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload))}, nil
				}}
		}
		response, err = OpenVideoTaskContent(context.Background(), task)
		require.NoError(t, err)
		require.Equal(t, "google-video", readVideoContent(t, response))
		GetTaskAdaptorFunc = nil
	}
	task.Data = nil // Exercise an actual refresh, without an already usable URI.
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return &videoContentAdaptor{} }
	_, err := OpenVideoTaskContent(context.Background(), task)
	require.Error(t, err, "a null parse result must fail without a panic")
}

func TestVideoContentProviderEndpointsAndRange(t *testing.T) {
	for _, provider := range []string{"openai", "sora", "laoli"} {
		t.Run(provider, func(t *testing.T) {
			setupVideoContentDB(t)
			path := "/v1/videos/original-id/content"
			if provider == "laoli" {
				path = "/v1/videos/original-id/download"
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, http.MethodGet, r.Method)
				require.Equal(t, path, r.URL.Path)
				require.Equal(t, "Bearer pinned-key", r.Header.Get("Authorization"))
				require.Equal(t, "bytes=0-3", r.Header.Get("Range"))
				w.Header().Set("Content-Type", "video/mp4")
				w.Header().Set("Content-Range", "bytes 0-3/12")
				w.WriteHeader(http.StatusPartialContent)
				fmt.Fprint(w, "mp4!")
			}))
			defer server.Close()
			allowVideoContentServers(t, server)
			kind := constant.ChannelTypeSora
			if provider == "openai" {
				kind = constant.ChannelTypeOpenAI
			}
			task := seedVideoContentTask(t, kind, server.URL)
			task.Properties.VideoProvider = provider
			response, err := OpenVideoTaskContentRange(context.Background(), task, "bytes=0-3")
			require.NoError(t, err)
			require.Equal(t, http.StatusPartialContent, response.StatusCode)
			require.Equal(t, "bytes 0-3/12", response.Header.Get("Content-Range"))
			require.Equal(t, "mp4!", readVideoContent(t, response))
		})
	}
}

func TestVideoContentRedirectCredentialsStayAtOriginalOrigin(t *testing.T) {
	var origin *httptest.Server
	var destinationHits int
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		destinationHits++
		require.Empty(t, r.Header.Get("Authorization"))
		require.Empty(t, r.Header.Get("x-goog-api-key"))
		require.Empty(t, r.Header.Get("Cookie"))
		require.Empty(t, r.Header.Get("Referer"))
		require.Equal(t, "bytes=0-3", r.Header.Get("Range"))
		http.Redirect(w, r, origin.URL+"/returned", 302)
	}))
	defer other.Close()
	origin = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			require.Equal(t, "Bearer pinned-key", r.Header.Get("Authorization"))
			http.Redirect(w, r, "/same", 302)
		case "/same":
			require.Equal(t, "Bearer pinned-key", r.Header.Get("Authorization"))
			require.Equal(t, "bytes=0-3", r.Header.Get("Range"))
			http.Redirect(w, r, other.URL+"/external", 302)
		case "/returned":
			require.Empty(t, r.Header.Get("Authorization"), "returning to the initial origin must not restore credentials")
			require.Empty(t, r.Header.Get("Referer"))
			w.Header().Set("Content-Type", "video/mp4")
			fmt.Fprint(w, "mp4!")
		case "/unsafe-query":
			http.Redirect(w, r, other.URL+"/video?key=pinned-key", 302)
		case "/unsafe-path":
			http.Redirect(w, r, other.URL+"/pinned-key/video", 302)
		case "/unsafe-userinfo":
			location, _ := url.Parse(other.URL + "/video")
			location.User = url.UserPassword("other", "secret")
			http.Redirect(w, r, location.String(), 302)
		default:
			t.Fatal("unexpected request")
		}
	}))
	defer origin.Close()
	allowVideoContentServers(t, origin, other)
	response, err := openVideoMedia(context.Background(), origin.URL+"/start", origin.URL, "pinned-key", false, "", "bytes=0-3")
	require.NoError(t, err)
	require.Equal(t, "mp4!", readVideoContent(t, response))
	require.Equal(t, 1, destinationHits)
	for _, location := range []string{other.URL + "/pinned-key/video", other.URL + "/video?key=pinned-key", origin.URL + "/unsafe-query", origin.URL + "/unsafe-path", origin.URL + "/unsafe-userinfo"} {
		_, err = openVideoMedia(context.Background(), location, origin.URL, "pinned-key", true, "", "")
		require.Error(t, err)
	}
	require.Equal(t, 1, destinationHits, "credential-bearing locations must be rejected before connection")
}

func TestVideoContentProtectedDownloadAndProxyCannotBeBypassed(t *testing.T) {
	var hits int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++; fmt.Fprint(w, "blocked") }))
	defer server.Close()
	settings := setupProtectedDownloadTest(t)
	u, err := url.Parse(server.URL)
	require.NoError(t, err)
	settings.AllowedPorts = []string{u.Port()}
	_, err = openVideoMedia(context.Background(), server.URL, server.URL, "", false, "", "")
	require.Error(t, err)
	settings.AllowPrivateIp = true
	for _, proxy := range []string{"http://127.0.0.1:1", "socks5://127.0.0.1:1"} {
		_, err = openVideoMedia(context.Background(), server.URL, server.URL, "", false, proxy, "")
		require.Error(t, err)
	}
	require.Zero(t, hits)
}

type videoCorruptReceiptStore struct {
	*R2ObjectStore
	deletes int
}

type videoSpoolS3 struct {
	*fakeS3
	t *testing.T
}

type videoFailingRemoteStore struct {
	*R2ObjectStore
	calls int
}

func (s *videoFailingRemoteStore) TransferVideo(context.Context, *model.VideoDelivery) (int64, error) {
	s.calls++
	return 0, fmt.Errorf("public URL expired")
}

func (s *videoSpoolS3) PutObject(ctx context.Context, input *s3.PutObjectInput, opts ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	deadline, ok := ctx.Deadline()
	require.True(s.t, ok)
	require.Greater(s.t, time.Until(deadline), 11*time.Minute, "the source deadline must not shorten the upload context")
	file, ok := input.Body.(*os.File)
	require.True(s.t, ok, "private spool must stream to S3 without a memory copy")
	stat, err := file.Stat()
	require.NoError(s.t, err)
	require.Equal(s.t, os.FileMode(0600), stat.Mode().Perm())
	require.Empty(s.t, videoContentQueryAdmission, "inline memory admission is released before upload")
	return s.fakeS3.PutObject(ctx, input, opts...)
}

func (s *videoCorruptReceiptStore) Put(ctx context.Context, key string, body io.Reader, mime string) (StoredObject, error) {
	object, err := s.R2ObjectStore.Put(ctx, key, body, mime)
	object.SHA256Hex = "wrong-hash"
	return object, err
}
func (s *videoCorruptReceiptStore) Delete(ctx context.Context, key string) error {
	s.deletes++
	return s.R2ObjectStore.Delete(ctx, key)
}

func TestVideoContentInlineTransferUsesPrivateSpoolAndVerifiesBytes(t *testing.T) {
	setupVideoContentDB(t)
	t.Setenv("TMPDIR", t.TempDir())
	task := seedVideoContentTask(t, constant.ChannelTypeVertexAi, "https://vertex.example")
	data := "inline-original-video"
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &videoContentAdaptor{
			fetch: func(ctx context.Context, _, _ string, _ map[string]any, _ string) (*http.Response, error) {
				deadline, ok := ctx.Deadline()
				require.True(t, ok)
				require.Greater(t, time.Until(deadline), 5*time.Minute)
				require.LessOrEqual(t, time.Until(deadline), 6*time.Minute)
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			},
			result: &relaycommon.TaskInfo{Status: model.TaskStatusSuccess, Url: "data:video/mp4;base64," + base64.StdEncoding.EncodeToString([]byte(data))},
		}
	}
	store := NewR2ObjectStoreWithAPI(&videoSpoolS3{newFakeS3(), t}, ObjectStorageSettings{Bucket: "bucket"})
	remote := &videoFailingRemoteStore{R2ObjectStore: store}
	defer SetManagedVideoObjectStoreForTest(remote)()
	key := "transient/video/v1/1234567890abcdef1234567890abcdef"
	job := &model.VideoDelivery{TaskID: task.ID, ObjectKey: key, SourceURL: "https://expired.example/video.mp4", Deadline: time.Now().Unix() + 60}
	ctx, cancel := context.WithTimeout(context.Background(), model.VideoDeliveryAttemptTimeout)
	defer cancel()
	size, err := transferVideoJob(ctx, job)
	require.NoError(t, err)
	require.Equal(t, 1, remote.calls, "Worker failure refreshes the existing task content")
	require.EqualValues(t, len(data), size)
	reader, _, err := store.Get(context.Background(), key)
	require.NoError(t, err)
	got, err := io.ReadAll(reader)
	reader.Close()
	require.NoError(t, err)
	require.Equal(t, data, string(got))
	files, err := filepath.Glob(filepath.Join(os.Getenv("TMPDIR"), "beefapi-video-content-*"))
	require.NoError(t, err)
	require.Empty(t, files)
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { panic("existing object must not query provider again") }
	task.PrivateData.ResultObjectKey = key
	require.NoError(t, model.DB.Save(task).Error)
	response, err := OpenVideoTaskContent(context.Background(), task)
	require.NoError(t, err)
	require.Equal(t, data, readVideoContent(t, response))
	var after model.Task
	require.NoError(t, model.DB.First(&after, task.ID).Error)
	require.Equal(t, model.TaskStatus(model.TaskStatusSuccess), after.Status)
	require.Equal(t, 123, after.Quota)
	require.Empty(t, after.PrivateData.BillingState, "legacy success remains unmodified")
}

func TestVideoContentSpoolRejectsTruncatedMalformedAndCorruptContent(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	store := NewR2ObjectStoreWithAPI(newFakeS3(), ObjectStorageSettings{Bucket: "bucket"})
	defer SetManagedVideoObjectStoreForTest(store)()
	key := "transient/video/v1/1234567890abcdef1234567890abcdef"
	response := &http.Response{StatusCode: 200, ContentLength: 10, Header: http.Header{"Content-Type": {"video/mp4"}}, Body: io.NopCloser(strings.NewReader("short"))}
	_, err := storeVideoTaskContent(context.Background(), key, response)
	require.Error(t, err)
	_, err = store.Head(context.Background(), key)
	require.Error(t, err)
	partial := &http.Response{StatusCode: 206, ContentLength: 4, Body: io.NopCloser(strings.NewReader("mp4!"))}
	_, err = storeVideoTaskContent(context.Background(), key, partial)
	require.Error(t, err, "archive must not accept a partial media response")
	partial.Body.Close()
	for _, source := range []string{"data:video/mp4;base64,@@@=", "data:text/html;base64,eA==", "data:video/mp4,bytes"} {
		response, err = openInlineVideoContent(context.Background(), source)
		if err == nil {
			_, err = storeVideoTaskContent(context.Background(), key, response)
			response.Body.Close()
		}
		require.Error(t, err)
	}
	corrupt := &videoCorruptReceiptStore{R2ObjectStore: store}
	restore := SetManagedVideoObjectStoreForTest(corrupt)
	response = videoContentResponse(context.Background(), io.NopCloser(strings.NewReader("mp4!")), 4, "video/mp4")
	_, err = storeVideoTaskContent(context.Background(), key, response)
	restore()
	require.Error(t, err)
	require.Equal(t, 1, corrupt.deletes)
	_, err = store.Head(context.Background(), key)
	require.Error(t, err)
	files, err := filepath.Glob(filepath.Join(os.Getenv("TMPDIR"), "beefapi-video-content-*"))
	require.NoError(t, err)
	require.Empty(t, files)
}

type cancellingVideoReader struct {
	io.Reader
	cancel context.CancelFunc
}

func (r *cancellingVideoReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.cancel()
	return n, err
}

func TestVideoContentSpoolCancellationNeverUploads(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	store := NewR2ObjectStoreWithAPI(newFakeS3(), ObjectStorageSettings{Bucket: "bucket"})
	defer SetManagedVideoObjectStoreForTest(store)()
	key := "transient/video/v1/1234567890abcdef1234567890abcdef"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	body := &cancellingVideoReader{Reader: strings.NewReader("mp4!"), cancel: cancel}
	response := &http.Response{StatusCode: 200, ContentLength: 4, Header: http.Header{"Content-Type": {"video/mp4"}}, Body: io.NopCloser(body)}
	_, err := storeVideoTaskContent(ctx, key, response)
	require.ErrorIs(t, err, context.Canceled)
	_, err = store.Head(context.Background(), key)
	require.Error(t, err)
	files, err := filepath.Glob(filepath.Join(os.Getenv("TMPDIR"), "beefapi-video-content-*"))
	require.NoError(t, err)
	require.Empty(t, files)
}

func TestVideoContentCancellationAndBoundRemainSafe(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	response := videoContentResponse(ctx, io.NopCloser(strings.NewReader("mp4!")), 4, "video/mp4")
	cancel()
	_, err := io.ReadAll(response.Body)
	require.ErrorIs(t, err, context.Canceled)
	_, err = OpenVideoTaskContent(ctx, &model.Task{Status: model.TaskStatusSuccess})
	require.ErrorIs(t, err, context.Canceled)
	r := &videoContentReader{ReadCloser: io.NopCloser(strings.NewReader("oversize")), ctx: context.Background(), remaining: 2}
	_, err = r.Read(make([]byte, 10))
	require.Error(t, err)
	_, err = r.Read(make([]byte, 10))
	require.Error(t, err, "repeated reads must not panic after the bound is exceeded")
}

func TestVideoContentCachedInlineAdmissionFollowsBodyAndCancellation(t *testing.T) {
	setupVideoContentDB(t)
	task := seedVideoContentTask(t, constant.ChannelTypeFal, "https://provider.example")
	task.Data = []byte(`{"video":{"url":"data:video/mp4;base64,bXA0IQ=="}}`)
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		t.Fatal("cached inline content must not query the provider")
		return nil
	}
	first, err := OpenVideoTaskContent(context.Background(), task)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, first.Body.Close()) })
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	second, err := OpenVideoTaskContent(ctx, task)
	if second != nil {
		_ = second.Body.Close()
	}
	require.ErrorIs(t, err, context.DeadlineExceeded, "the first retained body keeps the inline slot")
	require.NoError(t, first.Body.Close())
	require.NoError(t, first.Body.Close())
	thirdCtx, thirdCancel := context.WithTimeout(context.Background(), time.Second)
	defer thirdCancel()
	third, err := OpenVideoTaskContent(thirdCtx, task)
	require.NoError(t, err, "closing the first body releases the slot")
	require.Equal(t, "mp4!", readVideoContent(t, third))
}

func TestVideoContentQueryAdmissionFollowsInlineBodyAndCancellation(t *testing.T) {
	setupVideoContentDB(t)
	task := seedVideoContentTask(t, constant.ChannelTypeVertexAi, "https://vertex.example")
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &videoContentAdaptor{result: &relaycommon.TaskInfo{Status: model.TaskStatusSuccess, Url: "data:video/mp4;base64,bXA0IQ=="}}
	}
	first, err := OpenVideoTaskContent(context.Background(), task)
	require.NoError(t, err)
	require.Len(t, videoContentQueryAdmission, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err = OpenVideoTaskContent(ctx, task)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NoError(t, first.Body.Close())
	require.NoError(t, first.Body.Close())
	require.Empty(t, videoContentQueryAdmission)
	third, err := OpenVideoTaskContent(context.Background(), task)
	require.NoError(t, err)
	require.Equal(t, "mp4!", readVideoContent(t, third))
	require.Empty(t, videoContentQueryAdmission)
}

func TestVideoContentR2UsesSeekableVideoWithoutBufferCopy(t *testing.T) {
	body := strings.NewReader("seekable-original-video")
	api := &imageReceiptBodyS3{newFakeS3(), body, t}
	store := NewR2ObjectStoreWithAPI(api, ObjectStorageSettings{Bucket: "bucket"})
	key, err := BuildOpaqueObjectKey(ObjectKindTransientVideo, bytes.Repeat([]byte{0x44}, 16))
	require.NoError(t, err)
	object, err := store.Put(context.Background(), key, body, "video/mp4")
	require.NoError(t, err)
	hash := sha256.Sum256([]byte("seekable-original-video"))
	require.Equal(t, fmt.Sprintf("%x", hash), object.SHA256Hex)
	require.EqualValues(t, 23, object.SizeBytes)
}
