package router

import (
	"testing"

	"github.com/gin-gonic/gin"
)

func TestOnlineDraftAndLegacyHistoryRoutesRegistered(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetApiRouter(engine)

	seen := map[string]bool{}
	for _, route := range engine.Routes() {
		seen[route.Method+" "+route.Path] = true
	}

	for _, route := range []string{
		"GET /api/online/drafts/:session_id",
		"PUT /api/online/drafts/:session_id",
		"GET /api/online/drafts/:session_id/copies",
		"POST /api/online/migrations/legacy-history",
		"GET /api/chat/sessions",
		"POST /api/chat/sessions",
	} {
		if !seen[route] {
			t.Fatalf("missing route %s", route)
		}
	}
}
