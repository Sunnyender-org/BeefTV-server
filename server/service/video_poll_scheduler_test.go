package service

import (
	"context"
	"errors"
	"fmt"
	"gorm.io/gorm"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
)

type schedulerTestAdaptor struct {
	mockAdaptor
	fetch func(context.Context, string) (*http.Response, error)
	parse func([]byte) (*relaycommon.TaskInfo, error)
}

func (a *schedulerTestAdaptor) FetchTaskWithContext(ctx context.Context, base, key string, body map[string]any, proxy string) (*http.Response, error) {
	return a.fetch(ctx, base)
}
func (a *schedulerTestAdaptor) ParseTaskResult(body []byte) (*relaycommon.TaskInfo, error) {
	if a.parse != nil {
		return a.parse(body)
	}
	return &relaycommon.TaskInfo{Status: model.TaskStatusInProgress, Progress: "50%"}, nil
}

func TestVideoPollQueryDiagnosisPersistsAndClearsOnRecovery(t *testing.T) {
	setupPollSchedulerTest(t)
	seedSchedulerTask(t, 11, "query-error", "https://www.whatstoken.ai")
	var task model.Task
	require.NoError(t, model.DB.Where("task_id = ?", "query-error").First(&task).Error)
	require.NoError(t, model.DB.Model(&task).Update("quota", 3000).Error)
	queryError := relaycommon.NewWhatsTokenPollQueryError("", "permission_error", "Seedance requires an OpenAI or composite group")
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &schedulerTestAdaptor{
			fetch: func(context.Context, string) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"error":{"type":"permission_error"}}`))}, nil
			},
			parse: func([]byte) (*relaycommon.TaskInfo, error) {
				if queryError != nil {
					return nil, queryError
				}
				return &relaycommon.TaskInfo{Status: model.TaskStatusInProgress, Progress: "50%"}, nil
			},
		}
	}
	ctx := context.Background()
	_, err := model.DiscoverVideoPolls(ctx, 0, 10)
	require.NoError(t, err)
	for attempt := 0; attempt < 2; attempt++ {
		require.NoError(t, model.DB.Model(&model.VideoPoll{}).Where("task_id = ?", task.ID).Update("next_poll_at", 0).Error)
		require.NoError(t, model.DB.Model(&model.VideoPollChannel{}).Where("channel_id = ?", 11).Update("next_start_at", 0).Error)
		job, err := model.ClaimVideoPoll(ctx, 11, time.Now().UnixMilli(), time.Minute, 8, 4, time.Millisecond)
		require.NoError(t, err)
		require.NotNil(t, job)
		executeVideoPoll(ctx, videoPollConfig{Interval: time.Second, Timeout: time.Second}, *job)
		var row model.VideoPoll
		require.NoError(t, model.DB.First(&row, "task_id = ?", task.ID).Error)
		require.Equal(t, 200, row.LastHTTPCode)
		require.True(t, row.Active)
		if attempt == 0 {
			require.Equal(t, "permission_error", row.LastErrorCode)
			require.Contains(t, row.LastErrorDetail, "OpenAI 或 composite")
			require.Equal(t, 1, row.Failures)
		} else {
			require.Empty(t, row.LastErrorCode)
			require.Empty(t, row.LastErrorDetail)
			require.Zero(t, row.Failures)
		}
		queryError = nil
	}
	require.NoError(t, model.DB.First(&task, task.ID).Error)
	require.EqualValues(t, model.TaskStatusInProgress, task.Status)
	require.Equal(t, "50%", task.Progress)
	require.Equal(t, 3000, task.Quota)
	require.Empty(t, task.PrivateData.BillingState)
}
func setupPollSchedulerTest(t *testing.T) {
	truncate(t)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoPoll{}, &model.VideoPollChannel{}))
	require.NoError(t, model.DB.Exec("DELETE FROM video_polls").Error)
	require.NoError(t, model.DB.Exec("DELETE FROM video_poll_channels").Error)
	old := GetTaskAdaptorFunc
	t.Cleanup(func() {
		GetTaskAdaptorFunc = old
		model.DB.Exec("DELETE FROM video_polls")
		model.DB.Exec("DELETE FROM video_poll_channels")
	})
}

func TestVideoPollMalformedHTTP200KeepsCountingFailures(t *testing.T) {
	setupPollSchedulerTest(t)
	seedSchedulerTask(t, 11, "malformed", "https://www.whatstoken.ai")
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &schedulerTestAdaptor{
			fetch: func(context.Context, string) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"error":`))}, nil
			},
			parse: func(body []byte) (*relaycommon.TaskInfo, error) {
				var data map[string]any
				return nil, common.Unmarshal(body, &data)
			},
		}
	}
	ctx := context.Background()
	_, err := model.DiscoverVideoPolls(ctx, 0, 10)
	require.NoError(t, err)
	for attempt := 1; attempt <= 2; attempt++ {
		require.NoError(t, model.DB.Model(&model.VideoPoll{}).Where("channel_id = ?", 11).Update("next_poll_at", 0).Error)
		require.NoError(t, model.DB.Model(&model.VideoPollChannel{}).Where("channel_id = ?", 11).Update("next_start_at", 0).Error)
		job, err := model.ClaimVideoPoll(ctx, 11, time.Now().UnixMilli(), time.Minute, 8, 4, time.Millisecond)
		require.NoError(t, err)
		require.NotNil(t, job)
		executeVideoPoll(ctx, videoPollConfig{Interval: time.Second, Timeout: time.Second}, *job)
		var row model.VideoPoll
		require.NoError(t, model.DB.First(&row, "task_id = ?", job.TaskID).Error)
		require.Equal(t, 200, row.LastHTTPCode)
		require.Equal(t, "query_error", row.LastErrorCode)
		require.Equal(t, attempt, row.Failures)
		require.True(t, row.Active)
		var task model.Task
		require.NoError(t, model.DB.First(&task, job.TaskID).Error)
		require.EqualValues(t, model.TaskStatusInProgress, task.Status)
		require.Empty(t, task.PrivateData.BillingState)
	}
}

func TestVideoPollHTTP200RateLimitHonorsRetryAfterAndChannelCooldown(t *testing.T) {
	setupPollSchedulerTest(t)
	seedSchedulerTask(t, 11, "limited-200", "https://www.whatstoken.ai")
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &schedulerTestAdaptor{
			fetch: func(context.Context, string) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Header: http.Header{"Retry-After": {"120"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"type":"rate_limit_error"}}`))}, nil
			},
			parse: func([]byte) (*relaycommon.TaskInfo, error) {
				return nil, relaycommon.NewWhatsTokenPollQueryError("", "rate_limit_error", "try later")
			},
		}
	}
	ctx := context.Background()
	_, err := model.DiscoverVideoPolls(ctx, 0, 10)
	require.NoError(t, err)
	now := time.Now().UnixMilli()
	job, err := model.ClaimVideoPoll(ctx, 11, now, time.Minute, 8, 4, time.Millisecond)
	require.NoError(t, err)
	require.NotNil(t, job)
	result := executeVideoPoll(ctx, videoPollConfig{Interval: time.Second, Timeout: time.Second}, *job)
	require.GreaterOrEqual(t, result.retryAfter, 120*time.Second)
	var row model.VideoPoll
	require.NoError(t, model.DB.First(&row, "task_id = ?", job.TaskID).Error)
	require.Equal(t, 200, row.LastHTTPCode)
	require.Equal(t, "rate_limit_error", row.LastErrorCode)
	require.GreaterOrEqual(t, row.NextPollAt, now+120000)
	var channel model.VideoPollChannel
	require.NoError(t, model.DB.First(&channel, "channel_id = ?", 11).Error)
	require.GreaterOrEqual(t, channel.NextStartAt, now+120000)
}
func seedSchedulerTask(t *testing.T, ch int, id string, url string) {
	var n int64
	model.DB.Model(&model.Channel{}).Where("id = ?", ch).Count(&n)
	if n == 0 {
		seedSeedanceChannel(t, ch, url, "test-key")
	}
	task := &model.Task{TaskID: id, ChannelId: ch, Platform: constant.TaskPlatform("54"), Status: model.TaskStatusInProgress, Progress: "50%"}
	task.PrivateData.UpstreamTaskID = id
	require.NoError(t, model.DB.Create(task).Error)
}
func TestVideoPollSchedulerSlowChannelDoesNotBlockHealthy(t *testing.T) {
	setupPollSchedulerTest(t)
	var fast, slow, cancelled atomic.Int32
	slowServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { slow.Add(1); <-r.Context().Done(); cancelled.Add(1) }))
	defer slowServer.Close()
	fastServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fast.Add(1); io.WriteString(w, `{}`) }))
	defer fastServer.Close()
	seedSchedulerTask(t, 11, "slow", slowServer.URL)
	for i := 0; i < 5; i++ {
		seedSchedulerTask(t, 12, fmt.Sprintf("fast-%d", i), fastServer.URL)
	}
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &schedulerTestAdaptor{fetch: func(ctx context.Context, base string) (*http.Response, error) {
			req, _ := http.NewRequestWithContext(ctx, "GET", base, nil)
			return http.DefaultClient.Do(req)
		}}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	cfg := videoPollConfig{Workers: 3, PerChannel: 1, Interval: time.Minute, Timeout: 800 * time.Millisecond, Spacing: 100 * time.Millisecond}
	go func() { runVideoPollScheduler(ctx, cfg); close(done) }()
	defer func() { cancel(); <-done }()
	require.Eventually(t, func() bool { return fast.Load() == 5 }, 3*time.Second, 20*time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("shutdown leaked poll worker")
	}
	require.Eventually(t, func() bool { return cancelled.Load() >= 1 }, time.Second, 10*time.Millisecond, "server must observe cancellation after the client worker exits")
	require.GreaterOrEqual(t, slow.Load(), int32(1))
	var failed int64
	model.DB.Model(&model.Task{}).Where("status = ?", model.TaskStatusFailure).Count(&failed)
	require.Zero(t, failed)
}
func TestVideoPollHTTPErrorNeverRefundsAndHonorsRetryAfter(t *testing.T) {
	setupPollSchedulerTest(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(429)
		io.WriteString(w, `{"error":{"message":"limited"}}`)
	}))
	defer server.Close()
	seedSchedulerTask(t, 11, "rate-limit", server.URL)
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &schedulerTestAdaptor{fetch: func(ctx context.Context, base string) (*http.Response, error) {
			req, _ := http.NewRequestWithContext(ctx, "GET", base, nil)
			return http.DefaultClient.Do(req)
		}}
	}
	ctx := context.Background()
	_, err := model.DiscoverVideoPolls(ctx, 0, 10)
	require.NoError(t, err)
	now := time.Now().UnixMilli()
	job, err := model.ClaimVideoPoll(ctx, 11, now, time.Minute, 8, 4, time.Millisecond)
	require.NoError(t, err)
	require.NotNil(t, job)
	r := executeVideoPoll(ctx, videoPollConfig{Interval: 5 * time.Second, Timeout: time.Second}, *job)
	require.GreaterOrEqual(t, r.retryAfter, 120*time.Second)
	var row model.VideoPoll
	require.NoError(t, model.DB.First(&row, "task_id = ?", job.TaskID).Error)
	require.GreaterOrEqual(t, row.NextPollAt, now+120000)
	require.Equal(t, 429, row.LastHTTPCode)
	require.Equal(t, "upstream_http", row.LastErrorCode)
	require.Empty(t, row.LastErrorDetail)
	require.True(t, row.Active)
	var task model.Task
	require.NoError(t, model.DB.First(&task, job.TaskID).Error)
	require.EqualValues(t, model.TaskStatusInProgress, task.Status)
	require.Empty(t, task.PrivateData.BillingState)
}
func TestVideoPollRetryDelayBounds(t *testing.T) {
	for i := 0; i < 100; i++ {
		d := videoPollDelay(0, 5*time.Second, 0)
		require.GreaterOrEqual(t, d, 5*time.Second)
		require.LessOrEqual(t, d, 6*time.Second)
		require.GreaterOrEqual(t, videoPollDelay(8, 5*time.Second, 10*time.Minute), 10*time.Minute)
	}
	now := time.Now()
	require.Equal(t, 2*time.Minute, videoPollRetryAfter("120", now))
	require.Zero(t, videoPollRetryAfter("bad", now))
	require.Greater(t, videoPollRetryAfter(now.Add(time.Minute).UTC().Format(http.TimeFormat), now), 59*time.Second)
}

// Opt-in actual scheduler + HTTP capacity test. No paid API calls and no
// production data. A long interval ensures each task has one first observation.
func TestVideoPollCapacity(t *testing.T) {
	if testing.Short() || os.Getenv("VIDEO_POLL_CAPACITY_TEST") != "1" {
		t.Skip("opt-in capacity experiment")
	}
	latency := time.Duration(common.GetEnvOrDefault("VIDEO_POLL_CAPACITY_LATENCY_MS", 200)) * time.Millisecond
	perChannel := common.GetEnvOrDefault("VIDEO_POLL_CAPACITY_PER_CHANNEL", 4)
	for _, n := range []int{100, 300} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			setupPollSchedulerTest(t)
			var current, peak, calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				v := current.Add(1)
				defer current.Add(-1)
				for p := peak.Load(); v > p && !peak.CompareAndSwap(p, v); p = peak.Load() {
				}
				select {
				case <-time.After(latency):
					calls.Add(1)
					io.WriteString(w, `{}`)
				case <-r.Context().Done():
				}
			}))
			defer server.Close()
			for i := 0; i < n; i++ {
				seedSchedulerTask(t, 11, fmt.Sprintf("capacity-%d", i), server.URL)
			}
			GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
				return &schedulerTestAdaptor{fetch: func(ctx context.Context, base string) (*http.Response, error) {
					req, _ := http.NewRequestWithContext(ctx, "GET", base, nil)
					return http.DefaultClient.Do(req)
				}}
			}
			qps := 20
			if raw := os.Getenv("VIDEO_POLL_CAPACITY_QPS"); raw != "" {
				v, e := strconv.Atoi(raw)
				require.NoError(t, e)
				qps = v
			}
			cfg := videoPollConfig{Workers: 8, PerChannel: perChannel, Interval: time.Hour, Timeout: 3 * time.Second, Spacing: time.Second / time.Duration(qps)}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			started := time.Now()
			go func() { runVideoPollScheduler(ctx, cfg); close(done) }()
			defer func() { cancel(); <-done }()
			require.Eventually(t, func() bool {
				var done int64
				model.DB.Model(&model.VideoPoll{}).Where("last_http_code = 200").Count(&done)
				return done == int64(n)
			}, 4*time.Minute, 100*time.Millisecond)
			elapsed := time.Since(started)
			var rows []model.VideoPoll
			require.NoError(t, model.DB.Order("last_poll_at").Find(&rows).Error)
			t.Logf("CAPACITY qps=%d latency_ms=%d per_channel=%d tasks=%d seconds=%.3f observed_requests=%d max_active=%d discovery_p95_ms=%d", qps, latency.Milliseconds(), perChannel, n, elapsed.Seconds(), calls.Load(), peak.Load(), rows[(n*95/100)-1].LastPollAt-started.UnixMilli())
			require.LessOrEqual(t, peak.Load(), int32(perChannel))
			require.Equal(t, int32(n), calls.Load())
		})
	}
}

type contextParserTestAdaptor struct{ schedulerTestAdaptor }

func (a *contextParserTestAdaptor) ParseTaskResultWithContext(ctx context.Context, _ []byte) (*relaycommon.TaskInfo, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}
func TestVideoPollNestedParseTimeoutDoesNotPublishOrRefund(t *testing.T) {
	setupPollSchedulerTest(t)
	seedSchedulerTask(t, 11, "parse-timeout", "http://example.invalid")
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &contextParserTestAdaptor{schedulerTestAdaptor{fetch: func(context.Context, string) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"status":"Success"}`))}, nil
		}}}
	}
	ctx := context.Background()
	_, err := model.DiscoverVideoPolls(ctx, 0, 10)
	require.NoError(t, err)
	job, err := model.ClaimVideoPoll(ctx, 11, time.Now().UnixMilli(), time.Minute, 8, 4, time.Millisecond)
	require.NoError(t, err)
	require.NotNil(t, job)
	began := time.Now()
	executeVideoPoll(ctx, videoPollConfig{Interval: 5 * time.Second, Timeout: 100 * time.Millisecond}, *job)
	require.Less(t, time.Since(began), time.Second)
	var task model.Task
	require.NoError(t, model.DB.First(&task, job.TaskID).Error)
	require.EqualValues(t, model.TaskStatusInProgress, task.Status)
	require.Empty(t, task.PrivateData.BillingState)
	var poll model.VideoPoll
	require.NoError(t, model.DB.First(&poll, "task_id = ?", job.TaskID).Error)
	require.Equal(t, "timeout", poll.LastErrorCode)
	require.Empty(t, poll.LastErrorDetail)
	require.True(t, poll.Active)
	require.Zero(t, countLogs(t))
}

func TestVideoPollQueryErrorPersistsSanitizedTruncatedDetail(t *testing.T) {
	setupPollSchedulerTest(t)
	seedSeedanceChannel(t, 11, "https://vod.tencentcloudapi.com", "vod|1300123456|SecIdABC123|SecKeyXYZ789")
	seedSchedulerTask(t, 11, "parse-error", "https://vod.tencentcloudapi.com")
	var task model.Task
	require.NoError(t, model.DB.Where("task_id = ?", "parse-error").First(&task).Error)

	var fetchErr error
	var parseErr error
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &schedulerTestAdaptor{
			fetch: func(context.Context, string) (*http.Response, error) {
				if fetchErr != nil {
					return nil, fetchErr
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"FINISH"}`))}, nil
			},
			parse: func([]byte) (*relaycommon.TaskInfo, error) {
				return nil, parseErr
			},
		}
	}

	ctx := context.Background()
	_, err := model.DiscoverVideoPolls(ctx, 0, 10)
	require.NoError(t, err)

	pollOnce := func() model.VideoPoll {
		require.NoError(t, model.DB.Model(&model.VideoPoll{}).Where("task_id = ?", task.ID).Update("next_poll_at", 0).Error)
		require.NoError(t, model.DB.Model(&model.VideoPollChannel{}).Where("channel_id = ?", 11).Update("next_start_at", 0).Error)
		job, err := model.ClaimVideoPoll(ctx, 11, time.Now().UnixMilli(), time.Minute, 8, 4, time.Millisecond)
		require.NoError(t, err)
		require.NotNil(t, job)
		executeVideoPoll(ctx, videoPollConfig{Interval: time.Second, Timeout: time.Second}, *job)
		var row model.VideoPoll
		require.NoError(t, model.DB.First(&row, "task_id = ?", task.ID).Error)
		return row
	}

	// 1. Parse error with embedded URL must persist sanitized cause (not generic "video status HTTP 200").
	parseErr = errors.New("finished VOD task is missing valid TotalSeconds for https://internal.example.com/secret?sig=abc123")
	row := pollOnce()
	require.Equal(t, 200, row.LastHTTPCode)
	require.Equal(t, "query_error", row.LastErrorCode)
	require.Contains(t, row.LastErrorDetail, "finished VOD task is missing valid TotalSeconds")
	require.NotContains(t, row.LastErrorDetail, "https://")
	require.NotContains(t, row.LastErrorDetail, "sig=abc123")

	// 2. Proxy URLs, credentials, VOD key segments, NUL bytes, invalid UTF-8 and newlines must be redacted/sanitized.
	fetchErr = errors.New("proxy socks5://user:pass@proxy:1080 failed\r\nheader Authorization: Bearer secret-tok Basic dXNlcjpwYXNz id=AKID1234567890 key=sk-proj1234567890 api_key=abc cred=SecIdABC123/SecKeyXYZ789\x00\xff\xfe end")
	row = pollOnce()
	require.Equal(t, 0, row.LastHTTPCode)
	require.Equal(t, "query_error", row.LastErrorCode)
	require.True(t, utf8.ValidString(row.LastErrorDetail))
	for _, forbidden := range []string{"socks5://", "user:pass", "secret-tok", "dXNlcjpwYXNz", "AKID1234567890", "sk-proj1234567890", "api_key=abc", "SecIdABC123", "SecKeyXYZ789", "\x00", "\n", "\r"} {
		require.NotContains(t, row.LastErrorDetail, forbidden)
	}
	require.Contains(t, row.LastErrorDetail, "end")
	fetchErr = nil

	// 3. Oversized multibyte error must be cleanly rune-truncated to VideoPollMaxErrorDetailRunes.
	parseErr = errors.New(strings.Repeat("错", 300))
	row = pollOnce()
	require.Equal(t, "query_error", row.LastErrorCode)
	require.Equal(t, model.VideoPollMaxErrorDetailRunes, utf8.RuneCountInString(row.LastErrorDetail))
	require.True(t, utf8.ValidString(row.LastErrorDetail))
}

func TestVideoPollIdleDoesNotScanDatabaseAtWorkerTickRate(t *testing.T) {
	setupPollSchedulerTest(t)
	var queries atomic.Int32
	const hook = "test:idle-video-query-count"
	require.NoError(t, model.DB.Callback().Query().After("gorm:query").Register(hook, func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "LEFT JOIN video_poll_channels") {
			queries.Add(1)
		}
	}))
	t.Cleanup(func() { model.DB.Callback().Query().Remove(hook) })
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	runVideoPollScheduler(ctx, videoPollConfig{Workers: 8, PerChannel: 4, Interval: 5 * time.Second, Timeout: time.Second, Spacing: 500 * time.Millisecond})
	require.GreaterOrEqual(t, queries.Load(), int32(1))
	require.LessOrEqual(t, queries.Load(), int32(3))
}

func TestVideoPollTerminalMissingOutputGraceWindowThenAutoRefund(t *testing.T) {
	setupPollSchedulerTest(t)
	seedUser(t, 101, 10000)
	seedSchedulerTask(t, 11, "empty-output-task", "https://tokenhub.tencentmaas.com")
	var task model.Task
	require.NoError(t, model.DB.Where("task_id = ?", "empty-output-task").First(&task).Error)
	task.UserId = 101
	task.Quota = 5000
	task.PrivateData.WalletMarket = model.WalletMarketDomestic
	require.NoError(t, model.DB.Save(&task).Error)
	var beforeQuota int
	require.NoError(t, model.DB.Table("users").Select("quota").Where("id = ?", task.UserId).Scan(&beforeQuota).Error)

	parseErr := relaycommon.NewTerminalSuccessMissingOutputError("TokenHub Previs result has no valid HTTPS video_url")
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &schedulerTestAdaptor{
			fetch: func(context.Context, string) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"success","video_url":""}`))}, nil
			},
			parse: func([]byte) (*relaycommon.TaskInfo, error) {
				return nil, parseErr
			},
		}
	}

	ctx := context.Background()
	_, err := model.DiscoverVideoPolls(ctx, 0, 10)
	require.NoError(t, err)

	pollOnce := func() (model.VideoPoll, model.Task) {
		require.NoError(t, model.DB.Model(&model.VideoPoll{}).Where("task_id = ?", task.ID).Update("next_poll_at", 0).Error)
		require.NoError(t, model.DB.Model(&model.VideoPollChannel{}).Where("channel_id = ?", 11).Update("next_start_at", 0).Error)
		job, err := model.ClaimVideoPoll(ctx, 11, time.Now().UnixMilli(), time.Minute, 8, 4, time.Millisecond)
		require.NoError(t, err)
		require.NotNil(t, job)
		executeVideoPoll(ctx, videoPollConfig{Interval: time.Second, Timeout: time.Second}, *job)
		var poll model.VideoPoll
		require.NoError(t, model.DB.First(&poll, "task_id = ?", task.ID).Error)
		var latest model.Task
		require.NoError(t, model.DB.First(&latest, task.ID).Error)
		return poll, latest
	}

	// Polls 1..7 stay in the grace window as empty_output without refunding.
	for i := 1; i < videoPollEmptyOutputFailThreshold; i++ {
		poll, latest := pollOnce()
		require.True(t, poll.Active, "attempt %d", i)
		require.Equal(t, videoPollErrorCodeEmptyOutput, poll.LastErrorCode, "attempt %d", i)
		require.Equal(t, i, poll.Failures, "attempt %d", i)
		require.EqualValues(t, model.TaskStatusInProgress, latest.Status, "attempt %d", i)
		require.Equal(t, 5000, latest.Quota, "attempt %d", i)
	}

	// Poll 8 exhausts the grace window and transitions to FAILURE with full refund.
	poll, latest := pollOnce()
	require.False(t, poll.Active)
	require.Empty(t, poll.LastErrorCode)
	require.Zero(t, poll.Failures)
	require.EqualValues(t, model.TaskStatusFailure, latest.Status)
	require.Equal(t, "100%", latest.Progress)
	require.Equal(t, relaycommon.UpstreamEmptyOutputErrorCode, latest.PrivateData.FailureErrorCode)
	require.Equal(t, relaycommon.UpstreamEmptyOutputPublicMessage, latest.FailReason)
	require.Equal(t, relaycommon.UpstreamEmptyOutputPublicMessage, latest.PublicFailReasonForLang(true))
	require.Equal(t, "Upstream finished the task without returning a usable media file; no charge was incurred, please retry", latest.PublicFailReasonForLang(false))
	require.Equal(t, model.TaskBillingRefunded, latest.PrivateData.BillingState)
	require.Zero(t, latest.Quota)
	var afterQuota int
	require.NoError(t, model.DB.Table("users").Select("quota").Where("id = ?", task.UserId).Scan(&afterQuota).Error)
	require.Equal(t, beforeQuota+5000, afterQuota)
}

func TestVideoPollOrdinaryQueryErrorNeverAutoRefundsAndMigratedEmptyOutputWaitsOneGracePoll(t *testing.T) {
	setupPollSchedulerTest(t)
	seedUser(t, 102, 10000)
	seedSchedulerTask(t, 11, "legacy-query-error", "https://tokenhub.tencentmaas.com")
	var task model.Task
	require.NoError(t, model.DB.Where("task_id = ?", "legacy-query-error").First(&task).Error)
	task.UserId = 102
	task.Quota = 2000
	task.PrivateData.WalletMarket = model.WalletMarketDomestic
	require.NoError(t, model.DB.Save(&task).Error)

	parseErr := errors.New("ordinary temporary query parse error")
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &schedulerTestAdaptor{
			fetch: func(context.Context, string) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"success","video_url":""}`))}, nil
			},
			parse: func([]byte) (*relaycommon.TaskInfo, error) {
				return nil, parseErr
			},
		}
	}

	ctx := context.Background()
	_, err := model.DiscoverVideoPolls(ctx, 0, 10)
	require.NoError(t, err)

	pollOnce := func() (model.VideoPoll, model.Task) {
		require.NoError(t, model.DB.Model(&model.VideoPoll{}).Where("task_id = ?", task.ID).Update("next_poll_at", 0).Error)
		require.NoError(t, model.DB.Model(&model.VideoPollChannel{}).Where("channel_id = ?", 11).Update("next_start_at", 0).Error)
		job, err := model.ClaimVideoPoll(ctx, 11, time.Now().UnixMilli(), time.Minute, 8, 4, time.Millisecond)
		require.NoError(t, err)
		require.NotNil(t, job)
		executeVideoPoll(ctx, videoPollConfig{Interval: time.Second, Timeout: time.Second}, *job)
		var poll model.VideoPoll
		require.NoError(t, model.DB.First(&poll, "task_id = ?", task.ID).Error)
		var latest model.Task
		require.NoError(t, model.DB.First(&latest, task.ID).Error)
		return poll, latest
	}

	// Even past threshold, ordinary query_error must NOT auto-refund.
	for i := 1; i <= videoPollEmptyOutputFailThreshold+2; i++ {
		poll, latest := pollOnce()
		require.True(t, poll.Active)
		require.Equal(t, "query_error", poll.LastErrorCode)
		require.EqualValues(t, model.TaskStatusInProgress, latest.Status)
		require.Equal(t, 2000, latest.Quota)
	}

	// Switching to ErrTerminalSuccessMissingOutput (like existing stuck task 376120
	// after deploy) waits one grace poll to record empty_output, then refunds on the next.
	parseErr = relaycommon.NewTerminalSuccessMissingOutputError("TokenHub Previs result has no valid HTTPS video_url")
	poll, latest := pollOnce()
	require.True(t, poll.Active)
	require.Equal(t, videoPollErrorCodeEmptyOutput, poll.LastErrorCode)
	require.EqualValues(t, model.TaskStatusInProgress, latest.Status)

	poll, latest = pollOnce()
	require.False(t, poll.Active)
	require.EqualValues(t, model.TaskStatusFailure, latest.Status)
	require.Equal(t, model.TaskBillingRefunded, latest.PrivateData.BillingState)
	require.Zero(t, latest.Quota)
}

func TestExecuteVideoPollSkipsUnacceptedSyncImageWithoutQueryError(t *testing.T) {
	setupPollSchedulerTest(t)
	now := time.Now().Unix()
	cases := []struct {
		name           string
		status         model.TaskStatus
		upstreamTaskID string
	}{
		{name: "submitting without upstream id", status: model.TaskStatusSubmitting, upstreamTaskID: ""},
		{name: "reconciling without upstream id", status: model.TaskStatusReconciling, upstreamTaskID: ""},
		{name: "in_progress without upstream id", status: model.TaskStatusInProgress, upstreamTaskID: ""},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			task := model.Task{
				UserId:     1,
				TaskID:     fmt.Sprintf("task_unaccepted_img_%d", i),
				Platform:   constant.TaskPlatformSyncImage,
				ChannelId:  455 + i,
				Status:     tc.status,
				SubmitTime: now,
				PrivateData: model.TaskPrivateData{
					UpstreamTaskID: tc.upstreamTaskID,
					ImageRecovery:  &model.ImageRecovery{BaseURL: "https://vod.example", ModelName: "seedream"},
				},
			}
			require.NoError(t, model.DB.Create(&task).Error)
			poll := model.VideoPoll{
				TaskID:     task.ID,
				ChannelID:  task.ChannelId,
				Active:     true,
				NextPollAt: 0,
			}
			require.NoError(t, model.DB.Create(&poll).Error)

			job, err := model.ClaimVideoPoll(context.Background(), task.ChannelId, time.Now().UnixMilli(), time.Minute, 8, 4, time.Millisecond)
			require.NoError(t, err)
			require.NotNil(t, job)

			executeVideoPoll(context.Background(), videoPollConfig{Interval: time.Second, Timeout: time.Second}, *job)

			var got model.VideoPoll
			require.NoError(t, model.DB.First(&got, "task_id = ?", task.ID).Error)
			require.True(t, got.Active)
			require.Zero(t, got.Failures)
			require.Empty(t, got.LastErrorCode)
			require.Empty(t, got.LastErrorDetail)
		})
	}
}
