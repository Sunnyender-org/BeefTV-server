package controller

import (
	"net/http"
	"net/http/httptest"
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
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var enterpriseImageCapabilityModels = []string{
	"dola-seedream-5-5-261028", "dola-seedream-5-0-pro-260628", "dola-seedream-5-0-flash-260915", "seedream-5-0-260128",
}

func setupEnterpriseImageCapabilitiesTest(t *testing.T, priced bool) {
	t.Helper()
	previousBook := ratio_setting.EnterpriseCNYPricebookJSON()
	previousSources := ratio_setting.EnterpriseModelGroupsJSON()
	previousGroups := ratio_setting.GroupRatio2JSONString()
	previousPrices := ratio_setting.ModelPrice2JSONString()
	previousSQLite, previousMySQL, previousPostgres, previousRedis := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled
	db := setupBeefTVControllerTestDB(t)
	common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = true, false, false, false
	require.NoError(t, db.AutoMigrate(&model.Model{}, &model.Vendor{}, &model.User{}, &model.Token{}, &model.DesktopAuthDevice{}, &model.UserWallet{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}))
	t.Cleanup(func() {
		// Empty the fixture's pricing cache before its isolated DB is closed.
		require.NoError(t, db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&model.Ability{}).Error)
		model.RefreshPricing()
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(previousBook))
		require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(previousSources))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroups))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(previousPrices))
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = previousSQLite, previousMySQL, previousPostgres, previousRedis
	})
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"企业":1,"legacy-cny":1}`))
	group := "legacy-cny"
	prices := map[string]float64{}
	legacy := map[string]string{}
	book := map[string]ratio_setting.EnterpriseCNYModelPrice{}
	for i, name := range enterpriseImageCapabilityModels {
		prices[constant.ImageDefaultPriceKey(name)] = .1
		if priced {
			group = ratio_setting.EnterpriseBillingGroup
			amount := .1
			book[constant.ImageDefaultPriceKey(name)] = ratio_setting.EnterpriseCNYModelPrice{WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &amount}}
		} else {
			legacy[name] = group
		}
		require.NoError(t, db.Create(&model.Channel{Id: i + 1, Type: constant.ChannelTypeVolcEngine, Status: common.ChannelStatusEnabled, Group: group, Models: name}).Error)
		require.NoError(t, db.Create(&model.Ability{ChannelId: i + 1, Group: group, Model: name, Enabled: true}).Error)
	}
	encoded, err := common.Marshal(book)
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(encoded)))
	encoded, err = common.Marshal(legacy)
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(string(encoded)))
	encoded, err = common.Marshal(prices)
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(string(encoded)))
	require.NoError(t, i18n.Init())
	user := &model.User{Username: "enterprise-capability-fixture", Password: "fixture", Group: "default", Status: common.UserStatusEnabled, Role: common.RoleCommonUser}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, db.Create(&model.UserWallet{UserID: user.Id, Market: model.WalletMarketEnterprise, Quota: 1000000}).Error)
	token := &model.Token{UserId: user.Id, Key: "enterpriseimagecapsfixture123", Name: "fixture", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, SiteScope: model.WalletMarketEnterprise, Group: service.EnterpriseUserGroup}
	require.NoError(t, db.Create(token).Error)
	require.NoError(t, db.Create(&model.DesktopAuthDevice{UserId: user.Id, TokenId: token.Id, ClientId: model.DesktopAuthBeefTVClientID, DeviceCodeHash: "fixture-enterprise-image-caps", UserCode: "CAPS-1234", Market: model.WalletMarketEnterprise, Status: model.DesktopAuthStatusConsumed, ExpiresTime: common.GetTimestamp() + 60}).Error)
	model.RefreshPricing()
}

func assertEnterpriseImageModelsHandlers(t *testing.T, fixturePrefix string) {
	t.Helper()
	for _, authenticated := range []bool{false, true} {
		label := "public"
		if authenticated {
			label = "authenticated"
		}
		t.Run(label, func(t *testing.T) {
			router := gin.New()
			if authenticated {
				router.GET("/v1/models", middleware.TokenAuth(), func(c *gin.Context) { ListModels(c, constant.ChannelTypeOpenAI) })
			} else {
				router.GET("/v1/models", ListPublicModels)
			}
			request := httptest.NewRequest(http.MethodGet, "https://enterprise.beefapi.com/v1/models", nil)
			if authenticated {
				request.Header.Set("Authorization", "Bearer sk-enterpriseimagecapsfixture123")
			}
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			var decoded struct {
				Data []dto.OpenAIModels `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &decoded))
			exportMediaHandlerFixture(t, fixturePrefix+"-"+label, response.Body.Bytes())
			entries := map[string]dto.OpenAIModels{}
			for _, entry := range decoded.Data {
				entries[entry.Id] = entry
			}
			require.Len(t, entries, 4, response.Body.String())
			for _, name := range enterpriseImageCapabilityModels {
				t.Run(name, func(t *testing.T) {
					entry, exists := entries[name]
					require.True(t, exists)
					require.NotNil(t, entry.ImageCapabilities, "enterprise capabilities must use the same source group as submission")
					require.Len(t, entry.ImageCapabilitiesVersion, 64)
					maxRefs := 10
					if name == "seedream-5-0-260128" {
						maxRefs = 14
					}
					require.Equal(t, maxRefs, entry.ImageCapabilities.References.MaxImages)
					require.Zero(t, entry.ImageCapabilities.References.MaxImageBytes)
					require.Equal(t, "2K", entry.ImageCapabilities.Size.Default)
					require.Equal(t, []string{}, entry.ImageCapabilities.Quality.Values)
					require.Contains(t, entry.SupportedEndpointTypes, constant.EndpointTypeImageGeneration)
				})
			}
		})
	}
}

func TestEnterpriseImageCapabilitiesUsePricedGroupForModelsHandlers(t *testing.T) {
	setupEnterpriseImageCapabilitiesTest(t, true)
	assertEnterpriseImageModelsHandlers(t, "models-enterprise-priced")
}

func TestEnterpriseImageCapabilitiesKeepLegacyGroupWithoutPricebook(t *testing.T) {
	setupEnterpriseImageCapabilitiesTest(t, false)
	assertEnterpriseImageModelsHandlers(t, "models-enterprise-legacy")
}
