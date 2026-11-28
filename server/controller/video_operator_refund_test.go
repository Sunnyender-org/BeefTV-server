package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestOperatorRefundRootRouteAndLateCallback(t *testing.T) {
	db := setupArtifactControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Token{}, &model.Channel{}, &model.Log{}, &model.UserWallet{}, &model.VideoPoll{}, &model.VideoReconciliation{}, &model.VideoDelivery{}, &model.VideoSubmission{}, &model.VideoQuotaProjection{}, &model.QuotaData{}))
	oldLogDB, oldRedis := model.LOG_DB, common.RedisEnabled
	model.LOG_DB, common.RedisEnabled = db, false
	t.Cleanup(func() { model.LOG_DB, common.RedisEnabled = oldLogDB, oldRedis })
	for id, role := range map[int]int{1: common.RoleCommonUser, 10: common.RoleAdminUser, 99: common.RoleRootUser} {
		if id == 1 {
			require.NoError(t, db.Model(&model.User{}).Where("id = ?", id).Updates(map[string]any{"role": role, "status": common.UserStatusEnabled}).Error)
		} else {
			require.NoError(t, db.Create(&model.User{Id: id, Username: fmt.Sprintf("operator-%d", id), AffCode: fmt.Sprintf("op%d", id), Role: role, Status: common.UserStatusEnabled}).Error)
		}
	}
	task := &model.Task{TaskID: "task-operator-http", Platform: "54", UserId: 1, ChannelId: 343, Quota: 1000,
		Status: model.TaskStatusInProgress, Progress: "50%", SubmitTime: time.Now().Add(-9 * time.Hour).Unix(),
		PrivateData: model.TaskPrivateData{UpstreamTaskID: "cgt-original", WalletMarket: model.WalletMarketDomestic, BillingSource: "wallet", WalletPreConsumed: 1000}}
	require.NoError(t, db.Create(task).Error)
	require.NoError(t, db.Create(&model.VideoPoll{TaskID: task.ID, ChannelID: 343, Active: true, Failures: 100, LastErrorCode: "invalid_request_error"}).Error)
	r := gin.New()
	r.Use(sessions.Sessions("session", cookie.NewStore([]byte("synthetic-refund-session-secret"))))
	r.GET("/test-login/:id", func(c *gin.Context) {
		var id int
		_, err := fmt.Sscanf(c.Param("id"), "%d", &id)
		require.NoError(t, err)
		s := sessions.Default(c)
		s.Set("id", id)
		require.NoError(t, s.Save())
		c.Status(204)
	})
	r.POST("/api/task/video_reconcile", middleware.RootAuth(), ReconcileVideoTask)
	post := func(id int, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/task/video_reconcile", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("New-Api-User", fmt.Sprint(id))
		if id > 0 {
			login := httptest.NewRecorder()
			r.ServeHTTP(login, httptest.NewRequest("GET", fmt.Sprintf("/test-login/%d", id), nil))
			req.AddCookie(login.Result().Cookies()[0])
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	body := `{"task_id":"task-operator-http","upstream_task_id":"cgt-original","action":"refund_unresolved","reason":"Owner approved refund; platform absorbs unknown supplier cost"}`
	for _, id := range []int{0, 1, 10} {
		w := post(id, body)
		var response struct {
			Success bool `json:"success"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
		require.False(t, response.Success, w.Body.String())
	}
	w := post(99, strings.Replace(body, "cgt-original", "cgt-other", 1))
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	w = post(99, body)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"refunded_quota":1000`)
	require.Contains(t, w.Body.String(), `"billing_state":"refunded"`)
	require.Equal(t, http.StatusConflict, post(99, body).Code)
	t.Cleanup(service.SetVideoCallbackSigningKeyForTest("synthetic-operator-callback-key"))
	r.POST("/api/task/video_callback/:task_id", VideoCallback)
	path := service.VideoCallbackPath + task.TaskID + "?sig=" + service.SignVideoCallbackTaskID(task.TaskID)
	for range 2 {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(`{"id":"cgt-original","status":"completed"}`)))
		require.Equal(t, http.StatusOK, w.Code)
		require.Contains(t, w.Body.String(), `"ignored":true`)
	}
	var audits []model.VideoReconciliation
	require.NoError(t, db.Find(&audits).Error)
	require.Len(t, audits, 2, "one operator decision and one deduplicated late result")
	require.NoError(t, db.First(task, task.ID).Error)
	require.EqualValues(t, model.TaskStatusFailure, task.Status)
	require.Zero(t, task.Quota)
	var user model.User
	require.NoError(t, db.First(&user, 1).Error)
	require.Equal(t, 101000, user.Quota)
}
