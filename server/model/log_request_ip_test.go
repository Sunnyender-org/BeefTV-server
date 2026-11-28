package model

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestLogWritersHandleRequestlessContextWithIPRecording(t *testing.T) {
	for _, writer := range []string{"error", "consume", "receipt"} {
		for _, scenario := range []struct {
			name     string
			request  bool
			recordIP bool
			wantIP   string
		}{
			{"background", false, true, ""},
			{"http", true, true, "192.0.2.42"},
			{"disabled", true, false, ""},
		} {
			t.Run(writer+"/"+scenario.name, func(t *testing.T) {
				db := setupConsumeLogTestDB(t)
				require.NoError(t, db.AutoMigrate(&User{}, &AnalyticsUserAttribution{}))
				setting := `{"record_ip_log":false}`
				if scenario.recordIP {
					setting = `{"record_ip_log":true}`
				}
				require.NoError(t, db.Create(&User{Id: 1, Username: "test", Setting: setting}).Error)
				ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
				if scenario.request {
					ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
					ctx.Request.RemoteAddr = "192.0.2.42:1234"
				}
				ctx.Set("username", "test")
				ctx.Set(common.RequestIdKey, "ip-regression")
				params := RecordConsumeLogParams{ChannelId: 343, ModelName: "seedance-2.0-mini", Quota: 23, Content: "test log"}
				switch writer {
				case "error":
					RecordErrorLog(ctx, 1, 343, params.ModelName, "模型测试", params.Content, 0, 0, false, "", nil)
				case "consume":
					RecordConsumeLog(ctx, 1, params)
				case "receipt":
					require.NoError(t, UpsertUsageReceiptConsumeLog(ctx, 1, "ip-regression", params))
				}
				var log Log
				require.NoError(t, db.First(&log).Error)
				require.Equal(t, scenario.wantIP, log.Ip)
				require.Equal(t, "ip-regression", log.RequestId)
				require.Equal(t, 343, log.ChannelId)
				require.Equal(t, params.ModelName, log.ModelName)
				require.Equal(t, params.Content, log.Content)
				if writer != "error" {
					require.Equal(t, 23, log.Quota)
				}
			})
		}
	}
}
