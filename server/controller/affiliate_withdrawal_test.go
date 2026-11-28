package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestAdminCreateAffiliateWithdrawalRejectsNonAdmin(t *testing.T) {
	gin.SetMode(gin.TestMode)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Params = gin.Params{{Key: "id", Value: "1"}}
	c.Request = httptest.NewRequest(
		http.MethodPost,
		"/api/user/1/aff_withdraw",
		strings.NewReader(`{"quota":500000}`),
	)
	c.Set("id", 2)
	c.Set("role", common.RoleCommonUser)

	AdminCreateAffiliateWithdrawal(c)

	assert.Equal(t, http.StatusForbidden, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "无权操作")
}
