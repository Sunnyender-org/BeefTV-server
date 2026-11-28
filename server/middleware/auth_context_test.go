package middleware

import (
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestUserBaseWriteContextSetsRoleForSensitiveChecks(t *testing.T) {
	gin.SetMode(gin.TestMode)

	oldWords := append([]string(nil), setting.SensitiveWords...)
	oldRoleWords := setting.SensitiveWordsByRole
	t.Cleanup(func() {
		setting.SensitiveWords = oldWords
		setting.SensitiveWordsByRole = oldRoleWords
	})

	setting.SensitiveWords = []string{"jailbreak"}
	setting.SensitiveWordsByRole = map[string][]string{
		strconv.Itoa(common.RoleAdvancedUser): {"破限"},
	}

	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	(&model.UserBase{Role: common.RoleAdvancedUser}).WriteContext(ctx)

	require.Equal(t, common.RoleAdvancedUser, ctx.GetInt("role"))

	contains, words := service.CheckSensitiveTextForRole("mentions jailbreak", ctx.GetInt("role"))
	require.False(t, contains, words)

	contains, words = service.CheckSensitiveTextForRole("mentions 破限", ctx.GetInt("role"))
	require.True(t, contains)
	require.Equal(t, []string{"破限"}, words)
}
