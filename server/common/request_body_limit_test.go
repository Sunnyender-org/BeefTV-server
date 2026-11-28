package common

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/constant"

	"github.com/gin-gonic/gin"
)

func TestRequestBodyLimitMBUsesDefaultLimit(t *testing.T) {
	oldMax := constant.MaxRequestBodyMB
	t.Cleanup(func() {
		constant.MaxRequestBodyMB = oldMax
	})
	constant.MaxRequestBodyMB = 256

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "https://beeftv.app/v1/responses", nil)

	if got := RequestBodyLimitMB(c); got != 256 {
		t.Fatalf("RequestBodyLimitMB = %d, want 256", got)
	}
}
