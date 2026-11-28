package controller

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRecoveredImageJobRequiresOriginalOwnerAndMarket(t *testing.T) {
	oldDB := model.DB
	db, err := gorm.Open(sqlite.Open("file:"+t.TempDir()+"/image-owner.db"), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	t.Cleanup(func() { model.DB = oldDB })
	require.NoError(t, db.AutoMigrate(&model.Task{}))
	task := model.Task{TaskID: "original-image-job", UserId: 41, Platform: constant.TaskPlatformSyncImage, Status: model.TaskStatusInProgress, PrivateData: model.TaskPrivateData{WalletMarket: model.WalletMarketGlobal, ImageRecovery: &model.ImageRecovery{CredentialFingerprint: "private-account-fingerprint"}}}
	require.NoError(t, db.Create(&task).Error)
	for _, endpoint := range []string{"", "/result"} {
		for _, access := range []struct {
			name, market string
			user, status int
		}{
			{"owner", model.WalletMarketGlobal, 41, 200},
			{"other-user", model.WalletMarketGlobal, 42, 404},
			{"other-market", model.WalletMarketDomestic, 41, 404},
		} {
			t.Run(access.name+endpoint, func(t *testing.T) {
				router := gin.New()
				router.Use(func(c *gin.Context) {
					common.SetContextKey(c, constant.ContextKeyUserId, access.user)
					c.Set("token_site_scope", access.market)
				})
				router.GET("/v1/images/jobs/:job_id", GetImageJob)
				router.GET("/v1/images/jobs/:job_id/result", GetImageJobResult)
				response := httptest.NewRecorder()
				router.ServeHTTP(response, httptest.NewRequest("GET", "/v1/images/jobs/"+task.TaskID+endpoint, nil))
				want := access.status
				if endpoint != "" && want == 200 {
					want = 409
				}
				require.Equal(t, want, response.Code)
				require.NotContains(t, response.Body.String(), "private-account-fingerprint")
				require.NotContains(t, response.Body.String(), "private_data")
			})
		}
	}
}
