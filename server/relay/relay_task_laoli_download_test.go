package relay

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestLaoliPollReturnsDownloadablePublicURL(t *testing.T) {
	for _, host := range []string{"beefapi.com", "global.beefapi.com", "enterprise.beefapi.com", constant.BeefTVHost, "attacker.invalid"} {
		t.Run(host, func(t *testing.T) {
			setupSeedanceFetchTestDB(t)
			require.NoError(t, model.DB.AutoMigrate(&model.Channel{}))
			site := service.ResolveSiteContext(host)
			task := &model.Task{TaskID: "task_public", UserId: 1, ChannelId: 417,
				Platform: constant.TaskPlatform("55"), Status: model.TaskStatusSuccess,
				Properties: model.Properties{OriginModelName: "seedance-2.5", VideoProvider: "laoli"},
				PrivateData: model.TaskPrivateData{TokenId: 7, WalletMarket: site.Market,
					UpstreamTaskID: "upstream-secret", ResultURL: "https://upstream.invalid/video?secret=hidden"},
				Data: []byte(`{"id":"upstream-secret","url":"https://upstream.invalid/video?secret=hidden"}`),
			}
			require.NoError(t, model.DB.Create(task).Error)
			fetch := func(userID, tokenID int) ([]byte, *dto.TaskError) {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodGet, "https://"+host+"/v1/videos/task_public", nil)
				c.Request.RequestURI = "/v1/videos/task_public"
				c.Request.Header.Set("X-Forwarded-Host", "attacker.invalid")
				c.Request.Header.Set("X-Forwarded-Proto", "http")
				c.Set("id", userID)
				c.Set("token_id", tokenID)
				c.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
				return videoFetchByIDRespBodyBuilder(c)
			}
			body, taskErr := fetch(1, 7)
			require.Nil(t, taskErr)
			var result struct {
				ID       string `json:"id"`
				Metadata struct {
					URL string `json:"url"`
				} `json:"metadata"`
			}
			require.NoError(t, common.Unmarshal(body, &result))
			require.Equal(t, task.TaskID, result.ID)
			require.Equal(t, site.APIBase+"/videos/task_public/content", result.Metadata.URL)
			download, err := url.Parse(result.Metadata.URL)
			require.NoError(t, err)
			require.Equal(t, "https", download.Scheme)
			require.NotEmpty(t, download.Host)
			require.NotContains(t, string(body), "upstream-secret")
			require.NotContains(t, string(body), "secret=hidden")
			require.NotContains(t, string(body), "attacker.invalid")
			_, taskErr = fetch(1, 8)
			require.NotNil(t, taskErr, "a different token must still be denied")
			_, taskErr = fetch(2, 7)
			require.NotNil(t, taskErr, "a different owner must still be denied")
			require.NoError(t, model.DB.Model(task).Update("status", model.TaskStatusInProgress).Error)
			body, taskErr = fetch(1, 7)
			require.Nil(t, taskErr)
			require.NotContains(t, string(body), "/content", "unfinished tasks have no download URL")
			task.Properties.Deleted = true
			require.NoError(t, model.DB.Model(task).Updates(map[string]any{"status": model.TaskStatusSuccess, "properties": task.Properties}).Error)
			_, taskErr = fetch(1, 7)
			require.NotNil(t, taskErr, "deleted results must still be hidden")
		})
	}
}
