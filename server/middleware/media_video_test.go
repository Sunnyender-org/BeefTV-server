package middleware

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func managedVideoMiddlewareDB(t *testing.T) {
	t.Helper()
	videoGuardDB(t)
	t.Setenv("VIDEO_SUBMISSION_ACCEPT_ENABLED", "true")
	require.NoError(t, model.DB.AutoMigrate(&model.Task{}, &model.VideoBatch{}, &model.ImageSubmission{}))
}

func managedVideoMiddlewareRequest(t *testing.T, method, ref, prompt string) *http.Request {
	t.Helper()
	if method == http.MethodGet {
		return httptest.NewRequest(method, "https://beefapi.com/v1/media/tasks/"+url.PathEscape(ref)+"?media_type=video", nil)
	}
	body, err := common.Marshal(gin.H{
		"task_ref": ref, "media_type": "video", "model": "opaque-video-model",
		"operation": "text_to_video", "input": gin.H{"prompt": prompt},
	})
	require.NoError(t, err)
	req := httptest.NewRequest(method, "https://beefapi.com/v1/media/tasks", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
	return req
}

func TestManagedVideoRejectedSubmissionRetainsClaimAndNeverResubmits(t *testing.T) {
	managedVideoMiddlewareDB(t)
	caller := service.MediaTaskCaller{UserID: 1, TokenID: 2, Market: model.WalletMarketDomestic}
	const ref = "original-video-attempt"
	calls := 0
	r := gin.New()
	r.Use(BodyStorageCleanup(), func(c *gin.Context) {
		c.Set("id", caller.UserID)
		c.Set("token_id", caller.TokenID)
		c.Set("token_site_scope", caller.Market)
	})
	r.POST("/v1/media/tasks", MediaTaskEnvelope(), MediaTaskSubmissionGuard(), MediaTaskRelayInput(), func(c *gin.Context) {
		calls++
		require.Equal(t, "/v1/videos", c.Request.URL.Path)
		require.NotNil(t, service.VideoSubmissionFromContext(c))
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "fake_provider_rejection"}})
	})
	call := func(prompt string) *httptest.ResponseRecorder {
		return imageGuardCall(r, managedVideoMiddlewareRequest(t, http.MethodPost, ref, prompt))
	}
	first := call("motion")
	require.Equal(t, http.StatusAccepted, first.Code, first.Body.String())
	require.Equal(t, "video", gjson.Get(first.Body.String(), "media_type").String())
	require.Equal(t, "failed", gjson.Get(first.Body.String(), "status").String())
	require.Equal(t, "input", gjson.Get(first.Body.String(), "error.category").String())
	require.Equal(t, "[]", gjson.Get(first.Body.String(), "outputs").Raw)
	require.Equal(t, "/v1/media/tasks/"+ref+"?media_type=video", first.Header().Get("Location"))
	var original model.VideoSubmission
	require.NoError(t, model.DB.First(&original, "id = ?", service.VideoSubmissionIdentity(caller, ref)).Error)
	require.Equal(t, "rejected", original.State)
	require.Equal(t, http.StatusBadRequest, original.ResponseCode)
	require.Zero(t, original.TaskID)
	require.Contains(t, original.ResponseBody, "fake_provider_rejection")
	for range 3 {
		replay := call("motion")
		require.Equal(t, http.StatusAccepted, replay.Code, replay.Body.String())
		require.JSONEq(t, first.Body.String(), replay.Body.String())
		require.Equal(t, "true", replay.Header().Get("Idempotency-Replayed"))
	}
	conflict := call("different motion")
	require.Equal(t, http.StatusConflict, conflict.Code, conflict.Body.String())
	require.Equal(t, "idempotency_conflict", gjson.Get(conflict.Body.String(), "error.code").String())
	require.Equal(t, 1, calls)
	var retained model.VideoSubmission
	require.NoError(t, model.DB.First(&retained, "id = ?", original.ID).Error)
	require.Equal(t, original, retained)
	var tasks, claims int64
	require.NoError(t, model.DB.Model(&model.Task{}).Count(&tasks).Error)
	require.NoError(t, model.DB.Model(&model.VideoSubmission{}).Count(&claims).Error)
	require.Zero(t, tasks)
	require.EqualValues(t, 1, claims)
}

func TestManagedVideoExhaustedTokenOnlyReadsOrReplaysOwnedClaim(t *testing.T) {
	managedVideoMiddlewareDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.Token{}))
	oldEnabled, oldCount, oldSuccess, oldMinutes := setting.ModelRequestRateLimitEnabled, setting.ModelRequestRateLimitCount, setting.ModelRequestRateLimitSuccessCount, setting.ModelRequestRateLimitDurationMinutes
	setting.ModelRequestRateLimitEnabled, setting.ModelRequestRateLimitCount, setting.ModelRequestRateLimitSuccessCount, setting.ModelRequestRateLimitDurationMinutes = true, 1, 10, 1
	t.Cleanup(func() {
		setting.ModelRequestRateLimitEnabled, setting.ModelRequestRateLimitCount, setting.ModelRequestRateLimitSuccessCount, setting.ModelRequestRateLimitDurationMinutes = oldEnabled, oldCount, oldSuccess, oldMinutes
	})
	oldRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = oldRedis })
	user := model.User{Id: 971, Username: "managed-video-auth", AffCode: "mva971", Status: common.UserStatusEnabled, Group: "default"}
	otherUser := model.User{Id: 972, Username: "managed-video-other", AffCode: "mva972", Status: common.UserStatusEnabled, Group: "default"}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.DB.Create(&otherUser).Error)
	token := model.Token{Id: 973, UserId: user.Id, Key: "managedvideoownertoken", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 1, SiteScope: model.WalletMarketDomestic}
	otherToken := model.Token{Id: 974, UserId: user.Id, Key: "managedvideoothertoken", Status: common.TokenStatusExhausted, ExpiredTime: -1, SiteScope: model.WalletMarketDomestic}
	otherUserToken := model.Token{Id: 975, UserId: otherUser.Id, Key: "managedvideootherusertoken", Status: common.TokenStatusExhausted, ExpiredTime: -1, SiteScope: model.WalletMarketDomestic}
	for _, row := range []*model.Token{&token, &otherToken, &otherUserToken} {
		require.NoError(t, model.DB.Create(row).Error)
	}
	caller := service.MediaTaskCaller{UserID: user.Id, TokenID: token.Id, Market: model.WalletMarketDomestic}
	const ref = "video/original%ref+query?x"
	claimID := service.VideoSubmissionIdentity(caller, ref)
	creates, reads := 0, 0
	r := gin.New()
	r.Use(BodyStorageCleanup())
	r.POST("/v1/media/tasks", MediaTaskEnvelope(), TokenAuth(), func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyTokenGroup, "managed-video-auth-tests")
		if c.GetHeader("X-Test-Remove-Claim") == "yes" {
			require.True(t, c.GetBool(videoQuotaReplayOnlyKey), "quota recovery must never authorize a new claim")
			require.NoError(t, model.DB.Where("id = ?", claimID).Delete(&model.VideoSubmission{}).Error)
		}
	}, ModelRequestRateLimit(), MediaTaskSubmissionGuard(), MediaTaskRelayInput(), func(c *gin.Context) {
		creates++
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "fake_provider_rejection"}})
	})
	r.GET("/v1/media/tasks/*task_ref", TokenAuth(), func(c *gin.Context) {
		reads++
		out, err := service.ResolveManagedVideoTask(c.Request.Context(), service.MediaTaskCallerFromContext(c), service.MediaTaskRefFromContext(c))
		require.NoError(t, err)
		c.JSON(http.StatusOK, out)
	})
	call := func(method, key, taskRef, host, remove string) *httptest.ResponseRecorder {
		req := managedVideoMiddlewareRequest(t, method, taskRef, "motion")
		req.Host = host
		req.Header.Set("Authorization", "Bearer sk-"+key)
		req.Header.Set("X-Test-Remove-Claim", remove)
		return imageGuardCall(r, req)
	}
	first := call(http.MethodPost, token.Key, ref, "beefapi.com", "")
	require.Equal(t, http.StatusAccepted, first.Code, first.Body.String())
	limited := call(http.MethodPost, token.Key, "rate-limited-new-attempt", "beefapi.com", "")
	require.Equal(t, http.StatusTooManyRequests, limited.Code, "fresh generation is still rate limited")
	require.NoError(t, model.DB.Model(&token).Updates(map[string]any{"remain_quota": 0, "status": common.TokenStatusExhausted}).Error)
	read := call(http.MethodGet, token.Key, ref, "beefapi.com", "")
	require.Equal(t, http.StatusOK, read.Code, read.Body.String())
	require.Equal(t, ref, gjson.Get(read.Body.String(), "task_ref").String())
	// Exhausted token can also query its owned video claim without ?media_type=.
	autoReq := httptest.NewRequest(http.MethodGet, "https://beefapi.com/v1/media/tasks/"+url.PathEscape(ref), nil)
	autoReq.Host = "beefapi.com"
	autoReq.Header.Set("Authorization", "Bearer sk-"+token.Key)
	autoRead := imageGuardCall(r, autoReq)
	require.Equal(t, http.StatusOK, autoRead.Code, autoRead.Body.String())
	require.Equal(t, ref, gjson.Get(autoRead.Body.String(), "task_ref").String())
	unknownAutoReq := httptest.NewRequest(http.MethodGet, "https://beefapi.com/v1/media/tasks/unknown-no-type", nil)
	unknownAutoReq.Host = "beefapi.com"
	unknownAutoReq.Header.Set("Authorization", "Bearer sk-"+token.Key)
	unknownAuto := imageGuardCall(r, unknownAutoReq)
	require.GreaterOrEqual(t, unknownAuto.Code, 400)
	require.NotEqual(t, http.StatusNotFound, unknownAuto.Code, "unknown reference without media_type must still be denied by auth")
	replay := call(http.MethodPost, token.Key, ref, "beefapi.com", "")
	require.Equal(t, http.StatusAccepted, replay.Code, replay.Body.String())
	require.Equal(t, "true", replay.Header().Get("Idempotency-Replayed"))
	require.JSONEq(t, first.Body.String(), replay.Body.String())

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		for _, key := range []string{otherToken.Key, otherUserToken.Key} {
			denied := call(method, key, ref, "beefapi.com", "")
			require.GreaterOrEqual(t, denied.Code, 400, denied.Body.String())
			require.Less(t, denied.Code, 500, denied.Body.String())
			require.NotEqual(t, http.StatusNotFound, denied.Code, "authentication must deny before query handler")
		}
		require.Equal(t, http.StatusForbidden, call(method, token.Key, ref, "global.beefapi.com", "").Code)
		unknown := call(method, token.Key, "unknown-video-attempt", "beefapi.com", "")
		require.GreaterOrEqual(t, unknown.Code, 400, unknown.Body.String())
		require.Less(t, unknown.Code, 500, unknown.Body.String())
		require.NotEqual(t, http.StatusNotFound, unknown.Code, "unknown reference must be denied by auth")
	}
	// Matching the hash alone is insufficient if any persisted owner field differs.
	for field, wrong := range map[string]any{"user_id": otherUser.Id, "token_id": otherToken.Id, "market": model.WalletMarketGlobal} {
		t.Run("claim_"+field, func(t *testing.T) {
			require.NoError(t, model.DB.Model(&model.VideoSubmission{}).Where("id = ?", claimID).Update(field, wrong).Error)
			for _, method := range []string{http.MethodGet, http.MethodPost} {
				denied := call(method, token.Key, ref, "beefapi.com", "")
				require.GreaterOrEqual(t, denied.Code, 400, denied.Body.String())
				require.Less(t, denied.Code, 500, denied.Body.String())
				require.NotEqual(t, http.StatusNotFound, denied.Code, "authentication must deny before query handler")
			}
			require.NoError(t, model.DB.Model(&model.VideoSubmission{}).Where("id = ?", claimID).Updates(map[string]any{"user_id": user.Id, "token_id": token.Id, "market": caller.Market}).Error)
		})
	}
	imageOnly := model.ImageSubmission{ID: service.ImageSubmissionIdentity(caller, "image-only-attempt"), OwnerNonce: "image-owner", CreatedAt: time.Now().Unix()}
	require.NoError(t, model.DB.Create(&imageOnly).Error)
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		denied := call(method, token.Key, "image-only-attempt", "beefapi.com", "")
		require.GreaterOrEqual(t, denied.Code, 400, denied.Body.String())
		require.Less(t, denied.Code, 500, denied.Body.String())
		require.NotEqual(t, http.StatusNotFound, denied.Code, "authentication must deny before query handler")
	}
	for name, change := range map[string]map[string]any{
		"disabled": {"status": common.TokenStatusDisabled},
		"expired":  {"status": common.TokenStatusExhausted, "expired_time": time.Now().Add(-time.Hour).Unix()},
	} {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, model.DB.Model(&token).Updates(change).Error)
			for _, method := range []string{http.MethodGet, http.MethodPost} {
				denied := call(method, token.Key, ref, "beefapi.com", "")
				require.GreaterOrEqual(t, denied.Code, 400, denied.Body.String())
				require.Less(t, denied.Code, 500, denied.Body.String())
				require.NotEqual(t, http.StatusNotFound, denied.Code, "authentication must deny before query handler")
			}
			require.NoError(t, model.DB.Model(&token).Updates(map[string]any{"status": common.TokenStatusExhausted, "expired_time": -1}).Error)
		})
	}
	require.Equal(t, 1, creates)
	require.Equal(t, 2, reads)
	var claims int64
	require.NoError(t, model.DB.Model(&model.VideoSubmission{}).Count(&claims).Error)
	require.EqualValues(t, 1, claims, "denied reads and writes must not create claims")

	// Auth passed for an existing claim, but the claim disappears before the guard.
	removed := call(http.MethodPost, token.Key, ref, "beefapi.com", "yes")
	require.Equal(t, http.StatusServiceUnavailable, removed.Code, removed.Body.String())
	require.Equal(t, 1, creates)
	require.NoError(t, model.DB.Model(&model.VideoSubmission{}).Count(&claims).Error)
	require.Zero(t, claims, "the replay-only flag must prevent reclaiming the deleted attempt")
}

func TestManagedVideoDisabledGuardRejectsBeforeDownstream(t *testing.T) {
	managedVideoMiddlewareDB(t)
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "false")
	calls := 0
	r := gin.New()
	r.Use(BodyStorageCleanup())
	r.POST("/v1/media/tasks", MediaTaskEnvelope(), MediaTaskSubmissionGuard(), MediaTaskRelayInput(), func(c *gin.Context) {
		calls++
		c.Status(http.StatusOK)
	})
	w := imageGuardCall(r, managedVideoMiddlewareRequest(t, http.MethodPost, "disabled-video-attempt", "motion"))
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	require.Equal(t, "media_type_unavailable", gjson.Get(w.Body.String(), "error.code").String())
	require.Equal(t, "false", w.Header().Get("x-should-retry"))
	require.Zero(t, calls)
	var claims int64
	require.NoError(t, model.DB.Model(&model.VideoSubmission{}).Count(&claims).Error)
	require.Zero(t, claims)
}
