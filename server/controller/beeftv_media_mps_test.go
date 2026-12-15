package controller

import (
	"bytes"
	"context"
	"encoding/json"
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
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type ctrlMediaMockStore struct {
	*controllerMockSyncStore
	subMu    sync.Mutex
	contents map[string][]byte
}

func newCtrlMediaMockStore() *ctrlMediaMockStore {
	return &ctrlMediaMockStore{
		controllerMockSyncStore: newControllerMockSyncStore(),
		contents:                make(map[string][]byte),
	}
}

func (m *ctrlMediaMockStore) PutSubtitle(key, text string) {
	clean := strings.TrimPrefix(strings.TrimSpace(key), "/")
	data := []byte(text)
	m.PutObject(clean, int64(len(data)))
	m.subMu.Lock()
	m.contents[clean] = data
	m.subMu.Unlock()
}

func (m *ctrlMediaMockStore) ReadObject(_ context.Context, objectKey string) ([]byte, error) {
	clean := strings.TrimPrefix(strings.TrimSpace(objectKey), "/")
	m.subMu.Lock()
	data, ok := m.contents[clean]
	m.subMu.Unlock()
	if !ok {
		return nil, fmt.Errorf("subtitle object not found: %s", clean)
	}
	copied := make([]byte, len(data))
	copy(copied, data)
	return copied, nil
}

type mediaCtrlTestEnv struct {
	router *gin.Engine
	db     *gorm.DB
	store  *ctrlMediaMockStore
	tokenA string
	tokenB string
	userA  *model.User
	userB  *model.User
	mpsSrv *httptest.Server
}

func setupMediaControllerTestEnv(t *testing.T) *mediaCtrlTestEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")

	prevDB := model.DB
	prevLogDB := model.LOG_DB
	prevSQLite := common.UsingSQLite
	prevMySQL := common.UsingMySQL
	prevPG := common.UsingPostgreSQL
	prevRedis := common.RedisEnabled
	prevUnit := common.QuotaPerUnit
	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false
	common.QuotaPerUnit = 500_000

	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"enterprise":1}`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"默认分组","enterprise":"BeefTV"}`))

	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	if sqlDB, err := db.DB(); err == nil {
		sqlDB.SetMaxOpenConns(1)
	}
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.UserWallet{},
		&model.Token{},
		&model.DesktopAuthDevice{},
		&model.CloudSyncBlob{},
		&model.CloudSyncCanvas{},
		&model.CloudSyncCanvasRevision{},
		&model.CloudSyncDownloadUsage{},
		&model.CloudSyncUserOverride{},
		&model.CloudSyncUserPreferences{},
		&model.CloudSyncCanvasSession{},
		&model.BeefTVMembershipPlan{},
		&model.BeefTVMembership{},
		&model.BeefTVTeam{},
		&model.BeefTVTeamMember{},
		&model.BeefTVTeamInvite{},
		&model.BeefTVTeamWalletLedger{},
		&model.BeefTVMediaJob{},
		&model.BeefTVMediaMonthlyUsage{},
		&model.Channel{},
	))
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, model.EnsureCloudSyncSpaceIndexesWithDB(db))
	require.NoError(t, model.EnsureDefaultBeefTVMembershipPlans())

	userA := &model.User{Id: 101, Username: "alice", DisplayName: "Alice", Email: "alice@example.com", Password: "pw", Group: "default", Status: common.UserStatusEnabled, AffCode: "m-a"}
	userB := &model.User{Id: 102, Username: "bob", DisplayName: "Bob", Email: "bob@example.com", Password: "pw", Group: "default", Status: common.UserStatusEnabled, AffCode: "m-b"}
	require.NoError(t, db.Create(userA).Error)
	require.NoError(t, db.Create(userB).Error)
	require.NoError(t, model.IncreaseUserQuotaForMarket(userA.Id, model.WalletMarketEnterprise, 50_000_000))

	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.FixedZone("CST", 8*3600))
	restoreNow := service.SetCloudSyncNowForTest(func() time.Time { return now })
	_, err = model.AdminGrantBeefTVMembership(model.BeefTVAdminGrantParams{
		OwnerType:    model.BeefTVMembershipOwnerUser,
		UserID:       userA.Id,
		PlanCode:     model.BeefTVPlanPro,
		DurationDays: 30,
	}, now)
	require.NoError(t, err)

	keyA := "mediauserakey0123456789abcdef0123456789abcdef"
	keyB := "mediauserbkey0123456789abcdef0123456789abcdef"
	require.NoError(t, db.Create(&model.Token{
		Id: 301, UserId: userA.Id, Key: keyA, Name: "BeefTV Alice", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, Group: service.EnterpriseUserGroup, SiteScope: model.WalletMarketEnterprise,
	}).Error)
	require.NoError(t, db.Create(&model.Token{
		Id: 302, UserId: userB.Id, Key: keyB, Name: "BeefTV Bob", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, Group: service.EnterpriseUserGroup, SiteScope: model.WalletMarketEnterprise,
	}).Error)

	mockStore := newCtrlMediaMockStore()
	restoreStore := service.SetCloudSyncStoreForTest(mockStore, &service.CloudSyncConfig{
		DefaultQuotaBytes: 50 << 30,
		MaxBlobBytes:      500 << 20,
	})

	var mu sync.Mutex
	seq := 0
	mpsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		action := r.Header.Get("X-TC-Action")
		switch action {
		case "EditMedia", "ProcessMedia":
			mu.Lock()
			seq++
			tid := fmt.Sprintf("ctrl-mps-%d", seq)
			mu.Unlock()
			if outPath, _ := body["OutputObjectPath"].(string); outPath != "" {
				mockStore.PutObject(strings.TrimPrefix(outPath, "/"), 2048)
			}
			_, _ = fmt.Fprintf(w, `{"Response":{"TaskId":%q,"RequestId":"req_ctrl"}}`, tid)
		case "DescribeTaskDetail":
			tid, _ := body["TaskId"].(string)
			jobID := ""
			op := ""
			var job model.BeefTVMediaJob
			if db.Where("mps_task_id = ?", tid).First(&job).Error == nil {
				jobID = job.PublicID
				op = job.Operation
			}
			var resp map[string]any
			if op == model.BeefTVMediaOpTranscribe {
				subPath := fmt.Sprintf("/sync/mps-out/v1/u%d/%s/ctrl_sub.srt", userA.Id, jobID)
				mockStore.PutSubtitle(subPath, "1\n00:00:00,000 --> 00:00:12,000\nHTTP 语音转写完成\n")
				resp = map[string]any{
					"Response": map[string]any{
						"TaskType": "WorkflowTask",
						"Status":   "FINISH",
						"WorkflowTask": map[string]any{
							"TaskId": tid,
							"Status": "FINISH",
							"SmartSubtitlesTaskResult": []map[string]any{
								{
									"Type": "AsrFullTextRecognition",
									"AsrFullTextTask": map[string]any{
										"Status": "SUCCESS",
										"Output": map[string]any{
											"SubtitlePath": "https://example.com/ctrl_sub.srt",
											"Path":         subPath,
											"SubtitleInfo": map[string]any{"Path": subPath, "Format": "srt"},
										},
									},
								},
							},
						},
					},
				}
			} else {
				outPath := fmt.Sprintf("/sync/mps-out/v1/u%d/%s/compose.mp4", userA.Id, jobID)
				mockStore.PutObject(strings.TrimPrefix(outPath, "/"), 2048)
				resp = map[string]any{
					"Response": map[string]any{
						"TaskType": "EditMediaTask",
						"Status":   "FINISH",
						"EditMediaTask": map[string]any{
							"TaskId": tid,
							"Status": "SUCCESS",
							"Output": map[string]any{
								"Path":     outPath,
								"MetaData": map[string]any{"Duration": 30.0},
							},
						},
					},
				}
			}
			enc, _ := json.Marshal(resp)
			_, _ = w.Write(enc)
		}
	}))

	mpsURL := mpsSrv.URL
	require.NoError(t, db.Create(&model.Channel{
		Id:      88,
		Type:    constant.ChannelTypeTencent,
		Status:  common.ChannelStatusEnabled,
		Name:    "tencent-mps-ctrl",
		BaseURL: &mpsURL,
		Key:     "mps|ap-guangzhou|sync-bucket-1250000000|AKIDCTRL|SKCTRL",
		Group:   service.EnterpriseUserGroup,
		Models:  "tencent-mps-media",
	}).Error)

	t.Cleanup(func() {
		mpsSrv.Close()
		restoreStore()
		restoreNow()
		_ = ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1}`)
		_ = setting.UpdateUserUsableGroupsByJSONString(`{"default":"默认分组","vip":"vip分组"}`)
		common.QuotaPerUnit = prevUnit
		model.DB = prevDB
		model.LOG_DB = prevLogDB
		common.UsingSQLite = prevSQLite
		common.UsingMySQL = prevMySQL
		common.UsingPostgreSQL = prevPG
		common.RedisEnabled = prevRedis
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	r := gin.New()
	r.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary())
	g := r.Group("/v1/beeftv/media")
	g.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Next()
	})
	g.Use(middleware.CORS(), middleware.TokenAuth(), middleware.RequireEnterpriseSite())
	{
		g.POST("/compose", CreateBeefTVMediaComposeJob)
		g.POST("/edit", CreateBeefTVMediaEditJob)
		g.POST("/transcribe", CreateBeefTVMediaTranscribeJob)
		g.GET("/jobs/:job_id", GetBeefTVMediaJob)
		g.GET("/quota", GetBeefTVMediaQuota)
	}

	return &mediaCtrlTestEnv{
		router: r,
		db:     db,
		store:  mockStore,
		tokenA: "sk-" + keyA,
		tokenB: "sk-" + keyB,
		userA:  userA,
		userB:  userB,
		mpsSrv: mpsSrv,
	}
}

func (e *mediaCtrlTestEnv) do(t *testing.T, method, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, "https://beeftv.cn"+path, reader)
	req.Host = "beeftv.cn"
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func TestBeefTVMediaHTTPPipelineEndToEnd(t *testing.T) {
	env := setupMediaControllerTestEnv(t)

	shaA := strings.Repeat("a", 64)
	shaB := strings.Repeat("b", 64)
	keyA, _ := service.BuildCloudSyncBlobObjectKey(env.userA.Id, shaA)
	keyB, _ := service.BuildCloudSyncBlobObjectKey(env.userB.Id, shaB)
	env.store.PutObject(keyA, 4096)
	env.store.PutObject(keyB, 4096)
	require.NoError(t, env.db.Create(&model.CloudSyncBlob{
		TeamID: 0, UserID: env.userA.Id, UploaderUserID: env.userA.Id, SHA256: shaA, ObjectKey: keyA, SizeBytes: 4096, MimeType: "video/mp4", Status: model.CloudSyncBlobStatusReady, CreatedAt: 1, ConfirmedAt: 1,
	}).Error)
	require.NoError(t, env.db.Create(&model.CloudSyncBlob{
		TeamID: 0, UserID: env.userB.Id, UploaderUserID: env.userB.Id, SHA256: shaB, ObjectKey: keyB, SizeBytes: 4096, MimeType: "video/mp4", Status: model.CloudSyncBlobStatusReady, CreatedAt: 1, ConfirmedAt: 1,
	}).Error)

	// 1. Quota check (Pro = 60 min)
	qRec := env.do(t, http.MethodGet, "/v1/beeftv/media/quota", env.tokenA, nil)
	require.Equal(t, http.StatusOK, qRec.Code, qRec.Body.String())
	require.Equal(t, "no-store", qRec.Header().Get("Cache-Control"))
	var qResp struct {
		Success bool                             `json:"success"`
		Data    service.BeefTVMediaQuotaResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(qRec.Body.Bytes(), &qResp))
	require.True(t, qResp.Success)
	require.True(t, qResp.Data.Eligible)
	require.Equal(t, 60.0, qResp.Data.IncludedMinutesLimit)

	// 2. Free user rejected with 403 web_membership_required
	freeEditRec := env.do(t, http.MethodPost, "/v1/beeftv/media/edit", env.tokenB, map[string]any{
		"operation":  "crop",
		"sha256":     shaB,
		"start_time": 0,
		"end_time":   10,
	})
	require.Equal(t, http.StatusForbidden, freeEditRec.Code, freeEditRec.Body.String())
	require.Contains(t, freeEditRec.Body.String(), "web_membership_required")

	// 3. Unknown SSRF URL injection rejected with 400
	ssrfRec := env.do(t, http.MethodPost, "/v1/beeftv/media/transcribe", env.tokenA, map[string]any{
		"sha256":    shaA,
		"video_url": "http://169.254.169.254/latest/meta-data",
	})
	require.Equal(t, http.StatusBadRequest, ssrfRec.Code, ssrfRec.Body.String())

	// 4. Cross-space blob rejected with 403
	crossBlobRec := env.do(t, http.MethodPost, "/v1/beeftv/media/transcribe", env.tokenA, map[string]any{
		"sha256": shaB,
	})
	require.Equal(t, http.StatusForbidden, crossBlobRec.Code, crossBlobRec.Body.String())

	// 5. Compose submit (202 Accepted) -> Poll (200 OK) -> Cross-user poll (404)
	composeRec := env.do(t, http.MethodPost, "/v1/beeftv/media/compose", env.tokenA, map[string]any{
		"request_id": "http-compose-1",
		"quality":    "standard",
		"target":     map[string]any{"width": 1920, "height": 1080, "fps": 30, "codec": "h264", "container": "mp4"},
		"tracks": []map[string]any{{
			"type":  "video",
			"items": []map[string]any{{"type": "video", "sha256": shaA, "duration": 30}},
		}},
	})
	require.Equal(t, http.StatusAccepted, composeRec.Code, composeRec.Body.String())
	var jobResp struct {
		Success bool                           `json:"success"`
		Data    service.BeefTVMediaJobResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(composeRec.Body.Bytes(), &jobResp))
	jobID := jobResp.Data.JobID
	require.NotEmpty(t, jobID)

	// Cross-user poll -> 404
	crossPoll := env.do(t, http.MethodGet, "/v1/beeftv/media/jobs/"+jobID, env.tokenB, nil)
	require.Equal(t, http.StatusNotFound, crossPoll.Code, crossPoll.Body.String())

	// Owner poll -> 200 succeeded with presigned output
	pollRec := env.do(t, http.MethodGet, "/v1/beeftv/media/jobs/"+jobID, env.tokenA, nil)
	require.Equal(t, http.StatusOK, pollRec.Code, pollRec.Body.String())
	var polled struct {
		Success bool                           `json:"success"`
		Data    service.BeefTVMediaJobResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(pollRec.Body.Bytes(), &polled))
	require.Equal(t, model.BeefTVMediaStatusSucceeded, polled.Data.Status)
	require.Len(t, polled.Data.Outputs, 1)
	require.Contains(t, polled.Data.Outputs[0].DownloadURL, "sync/mps-out/v1/")

	// 6. End-to-end HTTP POST /media/transcribe -> GET /media/jobs/:job_id (ignores SubtitlePath URL, hydrates COS Path SRT)
	trRec := env.do(t, http.MethodPost, "/v1/beeftv/media/transcribe", env.tokenA, map[string]any{
		"request_id":       "http-transcribe-1",
		"sha256":           shaA,
		"output_name":      "ctrl_sub",
		"language":         "zh_en",
		"format":           "srt",
		"duration_seconds": 30,
	})
	require.Equal(t, http.StatusAccepted, trRec.Code, trRec.Body.String())
	var trJobResp struct {
		Success bool                           `json:"success"`
		Data    service.BeefTVMediaJobResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(trRec.Body.Bytes(), &trJobResp))
	trJobID := trJobResp.Data.JobID
	require.NotEmpty(t, trJobID)

	trPollRec := env.do(t, http.MethodGet, "/v1/beeftv/media/jobs/"+trJobID, env.tokenA, nil)
	require.Equal(t, http.StatusOK, trPollRec.Code, trPollRec.Body.String())
	var trPolled struct {
		Success bool                           `json:"success"`
		Data    service.BeefTVMediaJobResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(trPollRec.Body.Bytes(), &trPolled))
	require.Equal(t, model.BeefTVMediaStatusSucceeded, trPolled.Data.Status)
	require.NotNil(t, trPolled.Data.Transcript)
	require.Equal(t, "HTTP 语音转写完成", trPolled.Data.Transcript.Text)
	require.Len(t, trPolled.Data.Transcript.Segments, 1)
	require.InDelta(t, 0.2, trPolled.Data.ActualMinutes, 1e-6)
}
