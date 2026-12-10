package controller

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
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

func TestRelaySyncImageAdmissionStatusFailover(t *testing.T) {
	cases := []struct {
		name           string
		primaryStatus  int
		primaryBody    string
		expectFailover bool
	}{
		{
			name:           "403 overdue balance fails over to backup",
			primaryStatus:  http.StatusForbidden,
			primaryBody:    `{"error":{"code":"AccountOverdueError","message":"The request failed because your account has an overdue balance."}}`,
			expectFailover: true,
		},
		{
			name:           "402 payment required fails over to backup",
			primaryStatus:  http.StatusPaymentRequired,
			primaryBody:    `{"error":{"code":"InsufficientBalance","message":"Insufficient balance."}}`,
			expectFailover: true,
		},
		{
			name:           "400 content moderation does not fail over",
			primaryStatus:  http.StatusBadRequest,
			primaryBody:    `{"error":{"code":"OutputImageSensitiveContentDetected","message":"The request failed because the output image may contain sensitive information."}}`,
			expectFailover: false,
		},
	}

	var encoded bytes.Buffer
	require.NoError(t, png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 2, 2))))
	successBody := `{"data":[{"b64_json":"` + base64.StdEncoding.EncodeToString(encoded.Bytes()) + `"}]}`

	for idx, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			oldRatios := ratio_setting.ModelRatio2JSONString()
			require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-image-2":1}`))
			t.Cleanup(func() { _ = ratio_setting.UpdateModelRatioByJSONString(oldRatios) })

			oldDB, oldLogDB := model.DB, model.LOG_DB
			oldCache, oldRedis, oldSQLite := common.MemoryCacheEnabled, common.RedisEnabled, common.UsingSQLite
			oldRetry, oldLog, oldError, oldBatch := common.RetryTimes, common.LogConsumeEnabled, constant.ErrorLogEnabled, common.BatchUpdateEnabled
			common.MemoryCacheEnabled = false
			common.RedisEnabled = false
			common.UsingSQLite = true
			common.RetryTimes = 2
			common.LogConsumeEnabled = true
			constant.ErrorLogEnabled = false
			common.BatchUpdateEnabled = false

			db, err := gorm.Open(sqlite.Open("file:"+t.TempDir()+"/admission-failover.db"), &gorm.Config{})
			require.NoError(t, err)
			sqlDB, err := db.DB()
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
				_ = sqlDB.Close()
			})

			require.NoError(t, db.AutoMigrate(
				&model.Option{}, &model.User{}, &model.Token{}, &model.Channel{}, &model.Ability{},
				&model.Log{}, &model.Task{}, &model.Artifact{}, &model.UsageBillingReceipt{},
				&model.ImageSubmission{}, &model.AnalyticsUserAttribution{}, &model.UserWallet{},
				&model.UserIdentityClaim{}, &model.UserIdentityBackfillState{},
			))

			var primaryCalls, backupCalls atomic.Int32
			primarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				primaryCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.primaryStatus)
				_, _ = io.WriteString(w, tc.primaryBody)
			}))
			defer primarySrv.Close()

			backupSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				backupCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, successBody)
			}))
			defer backupSrv.Close()

			uid := 930100 + idx*10
			require.NoError(t, db.Create(&model.User{Id: uid, Username: fmt.Sprintf("admission-user-%d", idx), Quota: 100000000, Group: "default", Status: 1}).Error)
			require.NoError(t, db.Create(&model.Token{Id: uid, UserId: uid, Key: "fixture-key", RemainQuota: 100000000, Status: 1}).Error)

			primaryPriority := int64(10)
			backupPriority := int64(0)
			primary := model.Channel{
				Id: uid, Type: constant.ChannelTypeOpenAI, Name: "primary-ch", Key: "primary-key",
				BaseURL: &primarySrv.URL, Status: common.ChannelStatusEnabled, Group: "default",
				Models: "gpt-image-2", Priority: &primaryPriority, AutoBan: common.GetPointer(0),
			}
			backup := model.Channel{
				Id: uid + 1, Type: constant.ChannelTypeOpenAI, Name: "backup-ch", Key: "backup-key",
				BaseURL: &backupSrv.URL, Status: common.ChannelStatusEnabled, Group: "default",
				Models: "gpt-image-2", Priority: &backupPriority, AutoBan: common.GetPointer(0),
			}
			require.NoError(t, db.Create(&primary).Error)
			require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "gpt-image-2", ChannelId: primary.Id, Enabled: true, Weight: 1, Priority: &primaryPriority}).Error)
			require.NoError(t, db.Create(&backup).Error)
			require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "gpt-image-2", ChannelId: backup.Id, Enabled: true, Weight: 1, Priority: &backupPriority}).Error)

			service.InitHttpClient()

			gin.SetMode(gin.TestMode)
			r := gin.New()
			var usedChannels []string
			r.Use(middleware.BodyStorageCleanup(), func(c *gin.Context) {
				common.SetContextKey(c, constant.ContextKeyUserId, uid)
				common.SetContextKey(c, constant.ContextKeyTokenId, uid)
				common.SetContextKey(c, constant.ContextKeyTokenKey, "fixture-key")
				common.SetContextKey(c, constant.ContextKeyUserQuota, 100000000)
				common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
				common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
				common.SetContextKey(c, constant.ContextKeyTokenGroup, "default")
				common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())
				common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
				c.Set(common.RequestIdKey, fmt.Sprintf("req-admission-%d", idx))
				require.Nil(t, middleware.SetupContextForSelectedChannel(c, &primary, "gpt-image-2"))
			}, middleware.ImageSubmissionGuard())
			r.POST("/v1/images/generations", func(c *gin.Context) {
				Relay(c, types.RelayFormatOpenAIImage)
				usedChannels = c.GetStringSlice("use_channel")
			})

			req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewBufferString(`{"model":"gpt-image-2","prompt":"sunset over mountains","size":"1024x1024"}`))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			require.EqualValues(t, 1, primaryCalls.Load())
			if tc.expectFailover {
				require.Equal(t, http.StatusOK, w.Code, "unexpected body: %s", w.Body.String())
				require.EqualValues(t, 1, backupCalls.Load())
				require.Equal(t, []string{strconv.Itoa(primary.Id), strconv.Itoa(backup.Id)}, usedChannels)

				var consumeLogs int64
				require.NoError(t, db.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&consumeLogs).Error)
				require.EqualValues(t, 1, consumeLogs)
			} else {
				require.NotEqual(t, http.StatusOK, w.Code)
				require.EqualValues(t, 0, backupCalls.Load())
				require.Equal(t, []string{strconv.Itoa(primary.Id)}, usedChannels)
				require.Eventually(t, func() bool {
					var user model.User
					var token model.Token
					return db.First(&user, uid).Error == nil &&
						db.First(&token, uid).Error == nil &&
						user.Quota == 100000000 &&
						token.RemainQuota == 100000000
				}, 3*time.Second, 10*time.Millisecond, "rejected image must refund pre-reserved funds before DB cleanup")
			}
		})
	}
}
