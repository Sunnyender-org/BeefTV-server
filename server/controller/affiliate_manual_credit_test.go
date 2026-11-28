package controller

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type affiliateManualCreditControllerFixture struct {
	db     *gorm.DB
	root   *model.User
	admin  *model.User
	target *model.User
}

func setupAffiliateManualCreditControllerTest(t *testing.T) affiliateManualCreditControllerFixture {
	t.Helper()
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AffiliateManualCredit{}))

	root := &model.User{
		Username: "affiliate-credit-root",
		AffCode:  "affiliate-credit-root-code",
		Role:     common.RoleRootUser,
		Status:   common.UserStatusEnabled,
	}
	admin := &model.User{
		Username: "affiliate-credit-admin",
		AffCode:  "affiliate-credit-admin-code",
		Role:     common.RoleAdminUser,
		Status:   common.UserStatusEnabled,
	}
	target := &model.User{
		Username: "affiliate-credit-target",
		AffCode:  "affiliate-credit-target-code",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(root).Error)
	require.NoError(t, db.Create(admin).Error)
	require.NoError(t, db.Create(target).Error)
	return affiliateManualCreditControllerFixture{
		db:     db,
		root:   root,
		admin:  admin,
		target: target,
	}
}

func TestAdminCreateAffiliateManualCreditRejectsOverseasMarket(t *testing.T) {
	fixture := setupAffiliateManualCreditControllerTest(t)
	targetId := strconv.Itoa(fixture.target.Id)
	ctx, recorder := newAuthenticatedContext(
		t,
		http.MethodPost,
		"/api/user/"+targetId+"/aff_credits",
		map[string]any{
			"quota":           500,
			"reason":          "should not credit global",
			"idempotency_key": "controller-credit-global-0001",
			"market":          "global",
		},
		fixture.admin.Id,
	)
	ctx.Params = gin.Params{{Key: "id", Value: targetId}}
	ctx.Set("role", common.RoleAdminUser)
	AdminCreateAffiliateManualCredit(ctx)
	response := decodeAPIResponse(t, recorder)
	require.False(t, response.Success)
	require.Contains(t, response.Message, "国内")
	var credits int64
	require.NoError(t, model.DB.Model(&model.AffiliateManualCredit{}).Count(&credits).Error)
	require.Zero(t, credits)
}

func TestAdminCreateAffiliateManualCreditAllowsLowerRoleAndLists(t *testing.T) {
	fixture := setupAffiliateManualCreditControllerTest(t)
	targetId := strconv.Itoa(fixture.target.Id)

	ctx, recorder := newAuthenticatedContext(
		t,
		http.MethodPost,
		"/api/user/"+targetId+"/aff_credits",
		map[string]any{
			"quota":           500,
			"reason":          "offline payment",
			"idempotency_key": "controller-credit-create-0001",
		},
		fixture.admin.Id,
	)
	ctx.Params = gin.Params{{Key: "id", Value: targetId}}
	ctx.Set("role", common.RoleAdminUser)
	AdminCreateAffiliateManualCredit(ctx)

	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, "response message: %s", response.Message)
	var result model.AffiliateManualCreditResult
	require.NoError(t, common.Unmarshal(response.Data, &result))
	require.NotNil(t, result.Credit)
	assert.Equal(t, fixture.target.Id, result.Credit.UserId)
	assert.Equal(t, fixture.admin.Id, result.Credit.AdminId)
	assert.Equal(t, 500, result.AffQuota)
	assert.Equal(t, 500, result.AffHistoryQuota)

	listCtx, listRecorder := newAuthenticatedContext(
		t,
		http.MethodGet,
		"/api/user/"+targetId+"/aff_credits?p=1&size=5",
		nil,
		fixture.admin.Id,
	)
	listCtx.Params = gin.Params{{Key: "id", Value: targetId}}
	listCtx.Set("role", common.RoleAdminUser)
	AdminListAffiliateManualCredits(listCtx)

	listResponse := decodeAPIResponse(t, listRecorder)
	require.True(t, listResponse.Success, "response message: %s", listResponse.Message)
	var page struct {
		Items []model.AffiliateManualCredit `json:"items"`
		Total int64                         `json:"total"`
	}
	require.NoError(t, common.Unmarshal(listResponse.Data, &page))
	assert.EqualValues(t, 1, page.Total)
	require.Len(t, page.Items, 1)
	assert.Equal(t, result.Credit.Id, page.Items[0].Id)
}

func TestAdminCreateAffiliateManualCreditEnforcesRoleHierarchy(t *testing.T) {
	fixture := setupAffiliateManualCreditControllerTest(t)
	targetId := strconv.Itoa(fixture.admin.Id)

	ctx, recorder := newAuthenticatedContext(
		t,
		http.MethodPost,
		"/api/user/"+targetId+"/aff_credits",
		map[string]any{
			"quota":           500,
			"reason":          "must be rejected",
			"idempotency_key": "controller-credit-role-0001",
		},
		fixture.admin.Id,
	)
	ctx.Params = gin.Params{{Key: "id", Value: targetId}}
	ctx.Set("role", common.RoleAdminUser)
	AdminCreateAffiliateManualCredit(ctx)

	response := decodeAPIResponse(t, recorder)
	require.False(t, response.Success)
	var ledgerCount int64
	require.NoError(t, fixture.db.Model(&model.AffiliateManualCredit{}).Count(&ledgerCount).Error)
	assert.EqualValues(t, 0, ledgerCount)

	commonCtx, commonRecorder := newAuthenticatedContext(
		t,
		http.MethodPost,
		"/api/user/"+strconv.Itoa(fixture.target.Id)+"/aff_credits",
		map[string]any{
			"quota":           500,
			"reason":          "must be rejected",
			"idempotency_key": "controller-credit-role-0002",
		},
		fixture.target.Id,
	)
	commonCtx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(fixture.target.Id)}}
	commonCtx.Set("role", common.RoleCommonUser)
	AdminCreateAffiliateManualCredit(commonCtx)
	assert.Equal(t, http.StatusForbidden, commonRecorder.Code)
}

func TestAdminReverseAffiliateManualCreditRequiresRoot(t *testing.T) {
	fixture := setupAffiliateManualCreditControllerTest(t)
	credit, err := model.CreateAffiliateManualCredit(
		fixture.target.Id,
		fixture.admin.Id,
		500,
		"offline payment",
		"controller-credit-reverse-0001",
	)
	require.NoError(t, err)
	targetId := strconv.Itoa(fixture.target.Id)
	creditId := strconv.Itoa(credit.Credit.Id)

	adminCtx, adminRecorder := newAuthenticatedContext(
		t,
		http.MethodPost,
		"/api/user/"+targetId+"/aff_credits/"+creditId+"/reverse",
		map[string]any{"reason": "admin must not reverse"},
		fixture.admin.Id,
	)
	adminCtx.Params = gin.Params{
		{Key: "id", Value: targetId},
		{Key: "credit_id", Value: creditId},
	}
	adminCtx.Set("role", common.RoleAdminUser)
	AdminReverseAffiliateManualCredit(adminCtx)
	adminResponse := decodeAPIResponse(t, adminRecorder)
	require.False(t, adminResponse.Success)

	rootCtx, rootRecorder := newAuthenticatedContext(
		t,
		http.MethodPost,
		"/api/user/"+targetId+"/aff_credits/"+creditId+"/reverse",
		map[string]any{"reason": "wrong target"},
		fixture.root.Id,
	)
	rootCtx.Params = gin.Params{
		{Key: "id", Value: targetId},
		{Key: "credit_id", Value: creditId},
	}
	rootCtx.Set("role", common.RoleRootUser)
	AdminReverseAffiliateManualCredit(rootCtx)
	rootResponse := decodeAPIResponse(t, rootRecorder)
	require.True(t, rootResponse.Success, "response message: %s", rootResponse.Message)
	var result model.AffiliateManualCreditResult
	require.NoError(t, common.Unmarshal(rootResponse.Data, &result))
	assert.Equal(t, model.AffiliateManualCreditStatusReversed, result.Credit.Status)
	assert.Equal(t, 0, result.AffQuota)
	assert.Equal(t, 0, result.AffHistoryQuota)
}

func TestAdminCreateAffiliateManualCreditReturnsConflictForKeyReuse(t *testing.T) {
	fixture := setupAffiliateManualCreditControllerTest(t)
	targetId := strconv.Itoa(fixture.target.Id)
	key := "controller-credit-conflict-0001"

	for index, quota := range []int64{500, 600} {
		ctx, recorder := newAuthenticatedContext(
			t,
			http.MethodPost,
			"/api/user/"+targetId+"/aff_credits",
			map[string]any{
				"quota":           quota,
				"reason":          "offline payment",
				"idempotency_key": key,
			},
			fixture.admin.Id,
		)
		ctx.Params = gin.Params{{Key: "id", Value: targetId}}
		ctx.Set("role", common.RoleAdminUser)
		AdminCreateAffiliateManualCredit(ctx)
		if index == 0 {
			require.True(t, decodeAPIResponse(t, recorder).Success)
			continue
		}
		assert.Equal(t, http.StatusConflict, recorder.Code)
		response := decodeAPIResponse(t, recorder)
		assert.False(t, response.Success)
	}
}
