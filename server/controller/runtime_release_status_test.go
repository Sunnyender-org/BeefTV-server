package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAdminStatusReportsIndependentRuntimeImages(t *testing.T) {
	t.Setenv("BEEFAPI_RUNTIME_REUSED", "true")
	t.Setenv("BEEFAPI_CPA_RELEASE_IMAGE", "ghcr.io/example/app@sha256:old-cpa")
	t.Setenv("BEEFAPI_CURSOR_RELEASE_IMAGE", "ghcr.io/example/app@sha256:old-sdk")
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	GetStatusAdmin(ctx)
	var body struct {
		Data struct {
			Runtime struct {
				Reused bool   `json:"reused"`
				CPA    string `json:"cpa_image"`
				Cursor string `json:"cursor_image"`
			} `json:"runtime_releases"`
		} `json:"data"`
	}
	if err := common.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.Data.Runtime.Reused || !strings.HasSuffix(body.Data.Runtime.CPA, "old-cpa") || !strings.HasSuffix(body.Data.Runtime.Cursor, "old-sdk") {
		t.Fatalf("runtime metadata missing: %s", recorder.Body.String())
	}
}
