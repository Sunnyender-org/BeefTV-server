package controller

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Exercise the real Relay loop for a synchronous image request: the caller must
// receive the provider bytes unchanged, and the request must leave exactly one
// sync_image task row plus its audit copy. A defer that captures relayInfo by
// value (nil at registration) fails here, which unit tests over
// RecordSyncImageAudit cannot catch.
func TestRelaySyncImagePublishesTaskRowAndAuditCopy(t *testing.T) {
	testRelaySyncImageScenario(t, 200, false)
}
func TestRelaySyncImageUnkeyedUnknownIsNotSDKRetryable(t *testing.T) {
	testRelaySyncImageScenario(t, 502, false)
}
func TestRelaySyncImageWrappedTerminalRateLimit(t *testing.T) {
	t.Run("fallback succeeds", func(t *testing.T) { testRelaySyncImageScenario(t, terminalRateLimitThenSuccess, true) })
	t.Run("fallback exhausted", func(t *testing.T) { testRelaySyncImageScenario(t, terminalRateLimitExhausted, true) })
}

func TestRelaySyncImagePollingTimeoutFailover(t *testing.T) {
	for _, path := range []string{"/v1/images/generations", "/v1/images/edits"} {
		for _, keyed := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s success keyed=%t", path, keyed), func(t *testing.T) {
				testRelaySyncImageScenario(t, pollingTimeoutThenSuccess, keyed, path)
			})
		}
	}
	t.Run("four channels exhausted", func(t *testing.T) { testRelaySyncImageScenario(t, pollingTimeoutExhausted, true) })
	t.Run("no fallback channel", func(t *testing.T) { testRelaySyncImageScenario(t, pollingTimeoutNoFallback, true) })
	t.Run("generic fallback failure stops replay", func(t *testing.T) { testRelaySyncImageScenario(t, pollingTimeoutThenUnknown, true) })
	for _, tc := range []struct {
		name     string
		scenario int
	}{
		{"bad request", pollingTimeoutThenBadRequest},
		{"moderation refusal", pollingTimeoutThenReview},
		{"unauthorized", pollingTimeoutThenUnauthorized},
		{"rate limited", pollingTimeoutThenRateLimited},
	} {
		for _, keyed := range []bool{true, false} {
			t.Run(fmt.Sprintf("rejected fallback %s keyed=%t", tc.name, keyed), func(t *testing.T) {
				testRelaySyncImageScenario(t, tc.scenario, keyed)
			})
		}
	}
}

func TestRelaySyncImageStartRejectionFailover(t *testing.T) {
	for _, path := range []string{"/v1/images/generations", "/v1/images/edits"} {
		for _, keyed := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s success keyed=%t", path, keyed), func(t *testing.T) {
				testRelaySyncImageScenario(t, imageStartThenSuccess, keyed, path)
			})
		}
	}
	t.Run("four channels exhausted", func(t *testing.T) { testRelaySyncImageScenario(t, imageStartExhausted, true) })
	t.Run("no fallback", func(t *testing.T) { testRelaySyncImageScenario(t, imageStartNoFallback, true) })
	t.Run("fallback unknown stops replay", func(t *testing.T) { testRelaySyncImageScenario(t, imageStartThenUnknown, true) })
}

const imageStartThenSuccess = 604
const imageStartExhausted = 605
const imageStartNoFallback = 606
const imageStartThenUnknown = 607

const terminalRateLimitThenSuccess = -2
const terminalRateLimitExhausted = -3
const pollingTimeoutThenSuccess = -4
const pollingTimeoutExhausted = -5
const pollingTimeoutNoFallback = -6
const pollingTimeoutThenUnknown = -7
const pollingTimeoutThenBadRequest = -8
const pollingTimeoutThenUnauthorized = -9
const pollingTimeoutThenRateLimited = -10
const pollingTimeoutUsesTencent = -11
const pollingTimeoutThenReview = -12

func TestRelayTimeoutPrimaryUsesTencentFallback(t *testing.T) {
	testRelaySyncImageScenario(t, pollingTimeoutUsesTencent, true)
}

func TestRelaySyncImageIdempotencyAndFailureBilling(t *testing.T) {
	for _, status := range []int{200, 429, 502, 451, 0, -1, 307} {
		t.Run(fmt.Sprint(status), func(t *testing.T) { testRelaySyncImageScenario(t, status, true) })
	}
}

type imageRejectionFixture struct {
	status         int
	message        string
	native         bool
	review         bool
	gatewayTimeout bool
}

func TestRelaySyncImageAdmissionFailures(t *testing.T) {
	for name, fixture := range map[string]imageRejectionFixture{
		"wrapped no accounts":    {502, `provider request failed: 上游任务已明确失败: custom upstream temporary error: 503 {"error":{"message":"No available compatible accounts","type":"api_error"}}`, false, false, false},
		"wrapped model missing":  {502, `provider request failed: 上游任务已明确失败: custom upstream rejected request parameters: 400 {"error":{"code":"request_failed","message":"Model not found","type":"service_error"}}`, false, false, false},
		"no accounts":            {503, "No available compatible accounts", false, false, false},
		"no distributor channel": {503, "分组 GPT-image（2K） 下模型 gpt-image-2 无可用渠道（distributor） (request id: 20261015fixture)", false, false, false},
	} {
		for _, path := range []string{"/v1/images/generations", "/v1/images/edits"} {
			for _, keyed := range []bool{false, true} {
				for _, scenario := range []int{imageStartThenSuccess, imageStartExhausted, imageStartNoFallback, imageStartThenUnknown} {
					t.Run(fmt.Sprintf("%s %s keyed=%t scenario=%d", name, path, keyed, scenario), func(t *testing.T) {
						testRelaySyncImageScenarioWithFixture(t, scenario, keyed, &fixture, path)
					})
				}
			}
		}
	}
}

func TestRelaySyncImageReviewRejectionDoesNotSwitchChannel(t *testing.T) {
	fixture := imageRejectionFixture{status: 502, review: true, message: `provider request failed: 上游任务已明确失败: custom upstream rejected request parameters: 477 {"error":{"code":"image_task_failed_or_requires_review","message":"上游图片任务失败或需要审核，请更换提示词后重试","type":"server_error"}}`}
	for _, keyed := range []bool{false, true} {
		t.Run(fmt.Sprint(keyed), func(t *testing.T) { testRelaySyncImageScenarioWithFixture(t, imageStartNoFallback, keyed, &fixture) })
	}
}

func testRelaySyncImageScenario(t *testing.T, upstreamStatus int, keyed bool, paths ...string) {
	testRelaySyncImageScenarioWithFixture(t, upstreamStatus, keyed, nil, paths...)
}

var syncImageFixtureID atomic.Int64

func testRelaySyncImageScenarioWithFixture(t *testing.T, upstreamStatus int, keyed bool, fixture *imageRejectionFixture, paths ...string) {
	fallbackRejection := map[int]int{
		pollingTimeoutThenBadRequest:   http.StatusBadRequest,
		pollingTimeoutThenReview:       http.StatusUnavailableForLegalReasons,
		pollingTimeoutThenUnauthorized: http.StatusUnauthorized,
		pollingTimeoutThenRateLimited:  http.StatusTooManyRequests,
	}[upstreamStatus]
	path := "/v1/images/generations"
	if len(paths) > 0 {
		path = paths[0]
	}
	if upstreamStatus == pollingTimeoutUsesTencent {
		oldPrices := ratio_setting.ModelPrice2JSONString()
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gpt-image-2":0.36}`))
		t.Cleanup(func() { _ = ratio_setting.UpdateModelPriceByJSONString(oldPrices) })
	}
	oldRatios := ratio_setting.ModelRatio2JSONString()
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString("{\"gpt-image-2\":1}"))
	t.Cleanup(func() { _ = ratio_setting.UpdateModelRatioByJSONString(oldRatios) })

	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldCache, oldRedis, oldSQLite := common.MemoryCacheEnabled, common.RedisEnabled, common.UsingSQLite
	oldRetry, oldLog, oldError, oldBatch := common.RetryTimes, common.LogConsumeEnabled, constant.ErrorLogEnabled, common.BatchUpdateEnabled
	common.MemoryCacheEnabled = false
	common.RedisEnabled = false
	common.UsingSQLite = true
	common.RetryTimes = 2
	if upstreamStatus == pollingTimeoutExhausted || upstreamStatus == imageStartExhausted {
		common.RetryTimes = 5
	}
	common.LogConsumeEnabled = true
	constant.ErrorLogEnabled = false
	common.BatchUpdateEnabled = false
	db, err := gorm.Open(sqlite.Open("file:"+t.TempDir()+"/sync-image.db"), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db
	t.Cleanup(service.SetImageReceiptSpoolRootForTest(t.TempDir() + "/pending"))
	restoreStore := service.SetArtifactObjectStoreForTest(service.NewLocalObjectStore(t.TempDir()))
	t.Cleanup(func() {
		restoreStore()
		model.DB = oldDB
		model.LOG_DB = oldLogDB
		common.MemoryCacheEnabled = oldCache
		common.RedisEnabled = oldRedis
		common.UsingSQLite = oldSQLite
		common.RetryTimes = oldRetry
		common.LogConsumeEnabled = oldLog
		constant.ErrorLogEnabled = oldError
		common.BatchUpdateEnabled = oldBatch
	})
	require.NoError(t, db.AutoMigrate(
		&model.VideoPoll{}, &model.VideoPollChannel{}, &model.Option{}, &model.User{}, &model.Token{}, &model.Channel{}, &model.Ability{},
		&model.Log{}, &model.Task{}, &model.Artifact{}, &model.UsageBillingReceipt{},
		&model.ImageSubmission{}, &model.AnalyticsUserAttribution{}, &model.UserWallet{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}))

	var encoded bytes.Buffer
	require.NoError(t, png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 2, 2))))
	imageBytes := encoded.Bytes()
	payload := `{"data":[{"b64_json":"` + base64.StdEncoding.EncodeToString(imageBytes) + `"}]}`
	var upstreamCalls int
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	refusedURL := "http://" + listener.Addr().String()
	require.NoError(t, listener.Close())
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls++
		requestBody, _ := io.ReadAll(r.Body)
		require.Contains(t, string(requestBody), "gpt-image-2")
		if path == "/v1/images/edits" {
			require.True(t, bytes.Contains(requestBody, imageBytes) || (fixture != nil && fixture.native && bytes.Contains(requestBody, []byte(base64.StdEncoding.EncodeToString(imageBytes)))), "the fallback must retain the reference image")
		}
		if upstreamStatus == 307 {
			w.Header().Set("Location", refusedURL)
			w.WriteHeader(307)
			return
		}
		if upstreamStatus == 0 {
			conn, _, err := w.(http.Hijacker).Hijack()
			require.NoError(t, err)
			conn.Close()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if upstreamStatus >= imageStartThenSuccess && (upstreamCalls == 1 || upstreamStatus == imageStartExhausted) {
			if fixture != nil {
				if fixture.gatewayTimeout {
					w.Header().Set("Content-Type", "text/html")
					w.WriteHeader(504)
					_, _ = io.WriteString(w, "<html><title>504 Gateway Time-out</title><body>nginx/1.18.0 (Ubuntu)</body></html>")
					return
				}
				if fixture.native {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, "data: {\"type\":\"error\",\"error\":{\"code\":\"server_is_overloaded\",\"message\":\"Our servers are currently overloaded. Please try again later.\"}}\n")
				} else {
					w.WriteHeader(fixture.status)
					body, err := common.Marshal(map[string]any{"error": map[string]string{"message": fixture.message}})
					require.NoError(t, err)
					_, _ = w.Write(body)
				}
				return
			}
			w.WriteHeader(502)
			_, _ = io.WriteString(w, `{"error":{"message":"provider request failed: image_start: 404 {\"detail\":\"Model not found\"}"}}`)
			return
		}
		if upstreamStatus <= pollingTimeoutThenSuccess && (upstreamCalls == 1 || upstreamStatus == pollingTimeoutExhausted) {
			w.WriteHeader(502)
			_, _ = io.WriteString(w, `{"error":{"message":"provider request failed: ChatGPT 图片查询超时（最长 3 分钟）；最近查询错误：ChatGPT 图片状态查询被上游限流（HTTP 429）"}}`)
			return
		}
		if fallbackRejection != 0 {
			w.WriteHeader(fallbackRejection)
			_, _ = io.WriteString(w, `{"error":{"message":"fixture submission rejected"}}`)
			return
		}
		if upstreamStatus == pollingTimeoutThenUnknown || upstreamStatus == imageStartThenUnknown {
			w.WriteHeader(502)
			_, _ = io.WriteString(w, `{"error":{"message":"provider request failed: response lost"}}`)
			return
		}
		if (upstreamStatus == terminalRateLimitThenSuccess && upstreamCalls == 1) || upstreamStatus == terminalRateLimitExhausted {
			w.WriteHeader(502)
			_, _ = io.WriteString(w, `{"error":{"message":"provider request failed: 上游任务已明确失败: custom upstream temporary error: 429 {\"error\":{\"message\":\"Upstream rate limit exceeded, please retry later\",\"type\":\"rate_limit_error\"}}"}}`)
			return
		}
		if upstreamStatus != imageStartThenSuccess && upstreamStatus != pollingTimeoutThenSuccess && upstreamStatus != pollingTimeoutUsesTencent && upstreamStatus != terminalRateLimitThenSuccess && upstreamStatus != 200 && upstreamStatus != -1 && !(upstreamStatus == 429 && upstreamCalls > 1) {
			w.WriteHeader(upstreamStatus)
			_, _ = io.WriteString(w, `{"error":{"message":"fixture provider error"}}`)
			return
		}
		if fixture != nil && fixture.native {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, `data: {"type":"response.completed","response":{"output":[{"type":"image_generation_call","result":"`+base64.StdEncoding.EncodeToString(imageBytes)+`"}]}}`+"\n")
			return
		}
		_, _ = io.WriteString(w, payload)
	}))
	defer upstream.Close()

	uid := 923411 + int(syncImageFixtureID.Add(10))
	require.NoError(t, db.Create(&model.User{Id: uid, Username: "sync-image-fixture", Quota: 100000000, Group: "default", Status: 1}).Error)
	require.NoError(t, db.Create(&model.Token{Id: uid, UserId: uid, Key: "fixture-only", RemainQuota: 100000000, Status: 1}).Error)
	channel := model.Channel{
		Id: uid, Type: constant.ChannelTypeOpenAI, Name: "image-fixture", Key: "fixture-only",
		BaseURL: &upstream.URL, Status: 1, Group: "default", Models: "gpt-image-2", AutoBan: common.GetPointer(0),
	}
	if fixture != nil && fixture.native {
		channel.Type = constant.ChannelTypeGptImage
		channel.Key = `{"access_token":"fixture-only","account_id":"image-admission-fixture"}`
	}
	if upstreamStatus == -1 {
		channel.BaseURL = &refusedURL
	}
	primaryPriority := int64(0)
	if upstreamStatus == pollingTimeoutUsesTencent {
		primaryPriority = 4
		channel.Priority = &primaryPriority
	}
	require.NoError(t, db.Create(&channel).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "gpt-image-2", ChannelId: channel.Id, Enabled: true, Weight: 1, Priority: &primaryPriority}).Error)
	if (fixture != nil && fixture.review) || fallbackRejection != 0 || upstreamStatus == imageStartThenSuccess || upstreamStatus == imageStartExhausted || upstreamStatus == imageStartThenUnknown || upstreamStatus == 429 || upstreamStatus == -1 || upstreamStatus == terminalRateLimitThenSuccess || upstreamStatus == terminalRateLimitExhausted || upstreamStatus == pollingTimeoutThenSuccess || upstreamStatus == pollingTimeoutUsesTencent || upstreamStatus == pollingTimeoutExhausted || upstreamStatus == pollingTimeoutThenUnknown {
		fallback := channel
		fallback.BaseURL = &upstream.URL
		fallback.Id++
		fallback.Name = "fallback-fixture"
		if upstreamStatus == pollingTimeoutUsesTencent {
			fallback.Priority = common.GetPointer(int64(2))
		}
		require.NoError(t, db.Create(&fallback).Error)
		require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "gpt-image-2", ChannelId: fallback.Id, Enabled: true, Weight: 1, Priority: fallback.Priority}).Error)
		if upstreamStatus == pollingTimeoutUsesTencent {
			restoreDelivery := service.SetImageDeliveryForTest(service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{
				Mode:        service.ImageDeliveryModeR2Redirect,
				DownloadURL: func(context.Context, string, int64) ([]byte, string, error) { return imageBytes, "image/png", nil },
			}))
			t.Cleanup(restoreDelivery)
			tencentCalls := 0
			tencentServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				tencentCalls++
				if r.Header.Get("X-TC-Action") == "CreateAigcImageTask" {
					_, _ = io.WriteString(w, `{"Response":{"TaskId":"fallback-task"}}`)
				} else {
					_, _ = io.WriteString(w, `{"Response":{"AigcImageTask":{"Status":"FINISH","Output":{"FileInfos":[{"FileUrl":"https://media.example/fallback.png"}]}}}}`)
				}
			}))
			t.Cleanup(func() {
				tencentServer.Close()
				require.Equal(t, 2, tencentCalls, "one Tencent submit and one original-task query")
			})
			tencent := channel
			tencent.Id += 2
			tencent.Name = "tencent-skipped-fixture"
			tencent.Type = constant.ChannelTypeTencent
			tencent.Key = "vod|123|fixture-id|fixture-secret"
			tencent.BaseURL = &tencentServer.URL
			tencent.Priority = common.GetPointer(int64(3))
			tencent.ModelMapping = common.GetPointer(`{"gpt-image-2":"vod/OG/image2"}`)
			require.NoError(t, db.Create(&tencent).Error)
			require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "gpt-image-2", ChannelId: tencent.Id, Enabled: true, Weight: 1, Priority: tencent.Priority}).Error)
		}
		if upstreamStatus == pollingTimeoutThenReview || upstreamStatus == imageStartExhausted || upstreamStatus == imageStartThenUnknown || upstreamStatus == pollingTimeoutExhausted || upstreamStatus == pollingTimeoutThenUnknown {
			for i := 0; i < 3; i++ {
				fallback.Id++
				require.NoError(t, db.Create(&fallback).Error)
				require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "gpt-image-2", ChannelId: fallback.Id, Enabled: true, Weight: 1}).Error)
			}
		}
	}
	service.InitHttpClient()

	setup := func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyUserId, uid)
		common.SetContextKey(c, constant.ContextKeyTokenId, uid)
		common.SetContextKey(c, constant.ContextKeyTokenKey, "fixture-only")
		common.SetContextKey(c, constant.ContextKeyUserQuota, 100000000)
		common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		common.SetContextKey(c, constant.ContextKeyTokenGroup, "default")
		common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
		c.Set(common.RequestIdKey, "req-sync-image-local")
		require.Nil(t, middleware.SetupContextForSelectedChannel(c, &channel, "gpt-image-2"))

	}
	r := gin.New()
	r.Use(middleware.BodyStorageCleanup(), func(c *gin.Context) { setup(c) }, middleware.ImageSubmissionGuard())
	var usedChannels []string
	r.POST(path, func(c *gin.Context) {
		Relay(c, types.RelayFormatOpenAIImage)
		usedChannels = c.GetStringSlice("use_channel")
	})
	call := func() *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		req := httptest.NewRequest("POST", path, strings.NewReader(`{"model":"gpt-image-2","prompt":"a red dot","n":1,"size":"1024x1024","response_format":"b64_json"}`))
		req.Header.Set("Content-Type", "application/json")
		if path == "/v1/images/edits" {
			var body bytes.Buffer
			form := multipart.NewWriter(&body)
			for key, value := range map[string]string{"model": "gpt-image-2", "prompt": "a red dot", "n": "1", "size": "1024x1024", "response_format": "b64_json"} {
				require.NoError(t, form.WriteField(key, value))
			}
			part, err := form.CreateFormFile("image", "reference.png")
			require.NoError(t, err)
			_, err = part.Write(imageBytes)
			require.NoError(t, err)
			require.NoError(t, form.Close())
			req = httptest.NewRequest("POST", path, bytes.NewReader(body.Bytes()))
			req.Header.Set("Content-Type", form.FormDataContentType())
		}
		if keyed {
			req.Header.Set("Idempotency-Key", "sync-image-billing-replay")
		}
		r.ServeHTTP(recorder, req)
		return recorder
	}
	recorder := call()
	if keyed {
		for i := 0; i < 3; i++ {
			replay := call()
			require.Equal(t, recorder.Code, replay.Code)
			require.Equal(t, recorder.Body.String(), replay.Body.String())
		}
	}
	expectedCalls := 1
	if fallbackRejection != 0 || upstreamStatus == imageStartThenSuccess || upstreamStatus == imageStartThenUnknown || upstreamStatus == 429 || upstreamStatus == terminalRateLimitThenSuccess || upstreamStatus == terminalRateLimitExhausted || upstreamStatus == pollingTimeoutThenSuccess || upstreamStatus == pollingTimeoutUsesTencent || upstreamStatus == pollingTimeoutThenUnknown {
		expectedCalls = 2
	}
	if upstreamStatus == pollingTimeoutExhausted || upstreamStatus == imageStartExhausted {
		expectedCalls = service.MaxImageAttempts
	}
	if upstreamStatus == pollingTimeoutUsesTencent {
		expectedCalls = 1
	}
	require.Equal(t, expectedCalls, upstreamCalls)
	if upstreamStatus <= pollingTimeoutThenSuccess || upstreamStatus >= imageStartThenSuccess {
		expectedSelected := expectedCalls
		if upstreamStatus == pollingTimeoutUsesTencent {
			expectedSelected = 2
			require.Equal(t, []string{fmt.Sprint(uid), fmt.Sprint(uid + 2)}, usedChannels)
		}
		require.Len(t, usedChannels, expectedSelected)
		seen := map[string]bool{}
		for _, id := range usedChannels {
			require.False(t, seen[id], "each failover must select a different channel")
			seen[id] = true
		}
	}
	if upstreamStatus == terminalRateLimitExhausted {
		require.Equal(t, 429, recorder.Code)
		require.NotContains(t, recorder.Body.String(), "image_result_unknown")
	}
	if (upstreamStatus == imageStartExhausted || upstreamStatus == imageStartNoFallback) && (fixture == nil || !fixture.gatewayTimeout) {
		require.NotContains(t, recorder.Body.String(), "image_result_unknown")
		expectedStatus := 502
		if fixture != nil {
			expectedStatus = fixture.status
			if fixture.native {
				expectedStatus = 500
			}
			if fixture.review {
				expectedStatus = 422
				require.Contains(t, recorder.Body.String(), "image_review_required")
			} else if strings.Contains(fixture.message, `"message":"Model not found"`) {
				require.Contains(t, recorder.Body.String(), "image_model_unavailable")
			} else {
				require.Contains(t, recorder.Body.String(), "upstream_crowded")
			}
		} else {
			require.Contains(t, recorder.Body.String(), "image_model_unavailable")
		}
		require.Equal(t, expectedStatus, recorder.Code)
		require.Equal(t, "false", recorder.Header().Get("x-should-retry"))
	}
	if upstreamStatus != pollingTimeoutUsesTencent && (fallbackRejection != 0 || upstreamStatus == imageStartExhausted || upstreamStatus == imageStartNoFallback || upstreamStatus == imageStartThenUnknown || upstreamStatus == 502 || upstreamStatus == 451 || upstreamStatus == 0 || upstreamStatus == 307 || upstreamStatus == terminalRateLimitExhausted || upstreamStatus == pollingTimeoutExhausted || upstreamStatus == pollingTimeoutNoFallback || upstreamStatus == pollingTimeoutThenUnknown) {
		if (fixture != nil && fixture.gatewayTimeout) || upstreamStatus == imageStartThenUnknown || upstreamStatus == 502 || upstreamStatus == 0 || upstreamStatus == 307 || upstreamStatus <= pollingTimeoutExhausted {
			if keyed {
				require.Equal(t, 409, recorder.Code)
			} else {
				require.Equal(t, 422, recorder.Code)
			}
			require.Contains(t, recorder.Body.String(), "image_result_unknown")
			require.Equal(t, "false", recorder.Header().Get("x-should-retry"))
		}
		var logs []model.Log
		require.NoError(t, db.Where("type = ?", 2).Find(&logs).Error)
		require.Empty(t, logs)
		require.Eventually(t, func() bool {
			var user model.User
			var token model.Token
			return db.First(&user, uid).Error == nil && db.First(&token, uid).Error == nil && user.Quota == 100000000 && token.RemainQuota == 100000000
		}, 3*time.Second, 10*time.Millisecond, "failed image must return pre-reserved funds exactly once")
		var tasks []model.Task
		require.NoError(t, db.Find(&tasks).Error)
		require.Len(t, tasks, 1)
		require.Zero(t, tasks[0].Quota)
		var audit struct {
			Attempts []service.SyncImageAttempt `json:"attempts"`
		}
		require.NoError(t, common.Unmarshal(tasks[0].Data, &audit))
		require.Len(t, audit.Attempts, expectedCalls)
		return
	}

	require.Contains(t, recorder.Body.String(), "b64_json", "the caller still receives the provider payload unchanged")
	require.Equal(t, 200, recorder.Code)

	var tasks []model.Task
	require.NoError(t, db.Where("platform = ?", string(constant.TaskPlatformSyncImage)).Find(&tasks).Error)
	require.Len(t, tasks, 1, "one dispatched image request publishes one task row")
	task := tasks[0]
	var audit struct {
		Attempts []service.SyncImageAttempt `json:"attempts"`
	}
	require.NoError(t, common.Unmarshal(task.Data, &audit))
	count := len(usedChannels)
	require.Len(t, audit.Attempts, count)
	if count > 1 {
		require.Equal(t, channel.Id, audit.Attempts[0].ChannelID)
		require.Equal(t, 200, audit.Attempts[count-1].Status)
	}
	if upstreamStatus == pollingTimeoutUsesTencent {
		require.Equal(t, channel.Id, audit.Attempts[0].ChannelID)
		require.Empty(t, audit.Attempts[0].UpstreamTaskID)
		require.Equal(t, channel.Id+2, audit.Attempts[1].ChannelID)
		require.Equal(t, "fallback-task", audit.Attempts[1].UpstreamTaskID)
		require.Equal(t, "fallback-task", task.PrivateData.UpstreamTaskID)
	}
	if upstreamStatus == imageStartThenSuccess || upstreamStatus == terminalRateLimitThenSuccess || upstreamStatus == pollingTimeoutThenSuccess {
		require.Equal(t, channel.Id+1, task.ChannelId, "successful attempt must use a different channel")
	}
	require.Equal(t, model.TaskStatusSuccess, string(task.Status))
	if path == "/v1/images/edits" {
		require.Equal(t, constant.GptImageActionEdit, task.Action)
	} else {
		require.Equal(t, constant.GptImageActionGenerate, task.Action)
	}
	require.Equal(t, "100%", task.Progress)
	require.NotEmpty(t, task.TaskID)

	var logs []model.Log
	require.NoError(t, db.Where("type = ?", 2).Find(&logs).Error)
	require.Len(t, logs, 1)
	require.Equal(t, logs[0].Quota, task.Quota, "任务记录 must mirror the consume log")
	var finalUser model.User
	var finalToken model.Token
	require.NoError(t, db.First(&finalUser, uid).Error)
	require.NoError(t, db.First(&finalToken, uid).Error)
	require.EqualValues(t, 100000000-logs[0].Quota, finalUser.Quota)
	require.EqualValues(t, 100000000-logs[0].Quota, finalToken.RemainQuota)

	if (fixture != nil && fixture.native) || upstreamStatus == pollingTimeoutUsesTencent {
		// Type 59 / Tencent's captured wire response is SSE; its image response is synthesized
		// by the adapter. The OpenAI JSON audit-copy assertion below does not apply.
		var delivered struct {
			Data []struct {
				B64 string `json:"b64_json"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &delivered))
		require.Len(t, delivered.Data, 1)
		decoded, err := base64.StdEncoding.DecodeString(delivered.Data[0].B64)
		require.NoError(t, err)
		require.Equal(t, imageBytes, decoded)
		return
	}
	var artifacts []model.Artifact
	require.NoError(t, db.Where("task_id = ?", task.TaskID).Find(&artifacts).Error)
	require.Len(t, artifacts, 1)
	require.Equal(t, model.ArtifactStorageLaneTransientImage, artifacts[0].StorageLane)
	require.Equal(t, model.ArtifactStatusReady, artifacts[0].Status)
	require.Equal(t, int64(len(imageBytes)), artifacts[0].SizeBytes)
	reader, _, err := service.GetArtifactObjectStore().Get(context.Background(), artifacts[0].StorageKey)
	require.NoError(t, err)
	defer reader.Close()
	stored, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.Equal(t, imageBytes, stored)
}

func TestRelayHTML504Failover(t *testing.T) {
	for _, path := range []string{"/v1/images/generations", "/v1/images/edits"} {
		for _, keyed := range []bool{false, true} {
			for _, scenario := range []int{imageStartThenSuccess, imageStartExhausted, imageStartNoFallback} {
				t.Run(fmt.Sprintf("%s/%t/%d", path, keyed, scenario), func(t *testing.T) {
					testRelaySyncImageScenarioWithFixture(t, scenario, keyed, &imageRejectionFixture{gatewayTimeout: true}, path)
				})
			}
		}
	}
}
