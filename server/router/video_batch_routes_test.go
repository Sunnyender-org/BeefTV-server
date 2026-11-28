package router

import (
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// A16 guard: the batch contract hangs off specific entries. Renaming or dropping
// one of them must fail here instead of silently shipping a route that no longer
// reads `n` (or a batch read path nobody can reach).
func TestVideoBatchRoutesStayRegistered(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetVideoRouter(engine)

	registered := map[string]bool{}
	for _, route := range engine.Routes() {
		registered[route.Method+" "+route.Path] = true
	}
	for _, want := range []string{
		"POST /v1/videos",
		"POST /v1/videos/generations",
		"POST /v1/video/generations",
		"POST /v1/videos/edits",
		"POST /v1/videos/:video_id/remix",
		"GET /v1/video/batches/:batch_id",
	} {
		require.True(t, registered[want], "route %s must stay registered", want)
	}

	// The dedicated protocols keep their own shape; a batch is never addressed
	// through them.
	for _, unwanted := range []string{
		"POST /kling/v1/videos/text2video/batches",
		"POST /jimeng/batches",
	} {
		require.False(t, registered[unwanted], "route %s must not exist", unwanted)
	}
}
