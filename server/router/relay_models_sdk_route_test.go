package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRelayRouterModelAndVideoBatchAuthMatrix(t *testing.T) {
	gin.SetMode(gin.TestMode)
	prevDB, prevLogDB := model.DB, model.LOG_DB
	prevSQLite, prevMySQL, prevPG, prevRedis := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled
	prevBook := ratio_setting.EnterpriseCNYPricebookJSON()
	prevGroups := ratio_setting.GroupRatio2JSONString()

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB, model.LOG_DB = db, db
	common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = true, false, false, false
	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.Token{}, &model.DesktopAuthDevice{}, &model.UserWallet{},
		&model.Channel{}, &model.Ability{}, &model.Model{}, &model.Vendor{},
		&model.Task{}, &model.VideoBatch{}, &model.VideoBatchItem{}, &model.VideoSubmission{},
	))
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("ENTERPRISE_RELAY_ENABLED", "true")
	t.Cleanup(func() {
		_ = db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&model.Ability{}).Error
		model.RefreshPricing()
		_ = ratio_setting.UpdateEnterpriseCNYPricebook(prevBook)
		_ = ratio_setting.UpdateGroupRatioByJSONString(prevGroups)
		model.DB, model.LOG_DB = prevDB, prevLogDB
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = prevSQLite, prevMySQL, prevPG, prevRedis
	})

	require.NoError(t, i18n.Init())
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"global":1,"企业":1}`))
	zero := 0.0
	bookRaw, err := common.Marshal(map[string]ratio_setting.EnterpriseCNYModelPrice{
		"deepseek-v4.1-flash": {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{InputCNY: 1, OutputCNY: 4, CacheReadCNY: &zero, CacheWriteCNY: &zero}},
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(bookRaw)))

	baseURL := "https://ark.ap-southeast.bytepluses.com"
	require.NoError(t, db.Create(&model.Channel{
		Id: 201, Type: constant.ChannelTypeVolcEngine, BaseURL: &baseURL, Status: common.ChannelStatusEnabled,
		Group: ratio_setting.EnterpriseBillingGroup + ",default,global", Models: "deepseek-v4.1-flash,gpt-4o-mini",
	}).Error)
	for _, grp := range []string{ratio_setting.EnterpriseBillingGroup, "default", "global"} {
		for _, mdl := range []string{"deepseek-v4.1-flash", "gpt-4o-mini"} {
			require.NoError(t, db.Create(&model.Ability{
				ChannelId: 201, Group: grp, Model: mdl, Enabled: true,
			}).Error)
		}
	}
	model.RefreshPricing()

	entUser := &model.User{Username: "ent-sdk-user", Password: "pw", Group: "default", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Quota: 100000}
	require.NoError(t, db.Create(entUser).Error)
	require.NoError(t, db.Create(&model.UserWallet{UserID: entUser.Id, Market: model.WalletMarketEnterprise, Quota: 100000}).Error)
	require.NoError(t, db.Create(&model.UserWallet{UserID: entUser.Id, Market: model.WalletMarketGlobal, Quota: 100000}).Error)

	entToken := &model.Token{UserId: entUser.Id, Key: "entsdkmatrixtoken12345678", Name: "ent-sdk", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, SiteScope: model.WalletMarketEnterprise, Group: service.EnterpriseUserGroup}
	require.NoError(t, db.Create(entToken).Error)
	domesticToken := &model.Token{UserId: entUser.Id, Key: "domsdkmatrixtoken12345678", Name: "dom-sdk", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, SiteScope: model.WalletMarketDomestic, Group: "default"}
	require.NoError(t, db.Create(domesticToken).Error)

	ownedTask := &model.Task{TaskID: "task_router_owned", UserId: entUser.Id, Status: model.TaskStatusInProgress, Platform: "doubao_video"}
	require.NoError(t, db.Create(ownedTask).Error)
	require.NoError(t, db.Create(&model.VideoBatch{
		ID: "batch_router_owned", SubmissionID: "sub_router_owned", UserID: entUser.Id, TokenID: entToken.Id,
		Market: model.WalletMarketEnterprise, RequestedCount: 1, ModelName: "deepseek-v4.1-flash",
	}).Error)
	require.NoError(t, db.Create(&model.VideoBatchItem{
		BatchID: "batch_router_owned", ItemIndex: 0, TaskID: ownedTask.ID, PublicTaskID: "task_router_owned",
	}).Error)

	engine := gin.New()
	engine.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary())
	SetRelayRouter(engine)
	SetVideoRouter(engine)

	type authStyle struct {
		name  string
		apply func(req *http.Request, rawKey string)
	}
	styles := []authStyle{
		{"bearer", func(r *http.Request, k string) { r.Header.Set("Authorization", "Bearer sk-"+k) }},
		{"x_api_key", func(r *http.Request, k string) { r.Header.Set("x-api-key", "sk-"+k) }},
		{"x_goog_api_key", func(r *http.Request, k string) { r.Header.Set("x-goog-api-key", "sk-"+k) }},
		{"query_key", func(r *http.Request, k string) {
			q := r.URL.Query()
			q.Set("key", "sk-"+k)
			r.URL.RawQuery = q.Encode()
		}},
	}

	// 1. Enterprise / BeefTV host matrix across /v1/models, /v1/models/:model, /v1beta/models, /v1beta/models/:model.
	for _, st := range styles {
		for _, path := range []string{"/v1/models", "/v1/models/deepseek-v4.1-flash", "/v1beta/models", "/v1beta/models/deepseek-v4.1-flash"} {
			t.Run("beeftv_"+st.name+"_"+path, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, "https://beeftv.app"+path, nil)
				st.apply(req, entToken.Key)
				rec := httptest.NewRecorder()
				engine.ServeHTTP(rec, req)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				if strings.HasPrefix(path, "/v1beta/") || st.name == "x_goog_api_key" || st.name == "query_key" {
					if strings.Count(path, "/") == 3 {
						var gm dto.GeminiModel
						require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &gm))
						require.Equal(t, "deepseek-v4.1-flash", gm.Name)
					} else {
						var gl struct {
							Models []dto.GeminiModel `json:"models"`
						}
						require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &gl))
						require.NotEmpty(t, gl.Models)
					}
				}
			})
		}
	}

	// 2. Non-enterprise (domestic host) Gemini RetrieveModel returns dto.GeminiModel {"name": ...}, not OpenAI {"id": ...}.
	for _, st := range []authStyle{styles[2], styles[3]} {
		for _, path := range []string{"/v1beta/models/gpt-4o-mini", "/v1/models/gpt-4o-mini"} {
			t.Run("domestic_gemini_"+st.name+"_"+path, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, "https://api.beefapi.com"+path, nil)
				st.apply(req, domesticToken.Key)
				rec := httptest.NewRecorder()
				engine.ServeHTTP(rec, req)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				var gm dto.GeminiModel
				require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &gm))
				require.Equal(t, "gpt-4o-mini", gm.Name)
			})
		}
	}

	// 3. Production SetVideoRouter admits GET /v1/video/batches/:batch_id on beeftv.app.
	batchReq := httptest.NewRequest(http.MethodGet, "https://beeftv.app/v1/video/batches/batch_router_owned", nil)
	batchReq.Header.Set("Authorization", "Bearer sk-"+entToken.Key)
	batchRec := httptest.NewRecorder()
	engine.ServeHTTP(batchRec, batchReq)
	require.Equal(t, http.StatusOK, batchRec.Code, batchRec.Body.String())
}
