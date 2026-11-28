package controller

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

func ListVideos(c *gin.Context) {
	query, ok := parseSeedanceVideoListQuery(c)
	if !ok {
		return
	}
	page, err := service.ListOwnedSeedanceVideos(c.Request.Context(), query)
	if err != nil {
		writeSeedanceVideoError(c, err)
		return
	}
	data := make([]*dto.OpenAIVideo, 0, len(page.Tasks))
	for _, task := range page.Tasks {
		data = append(data, task.ToPublicOpenAIVideo())
	}
	out := gin.H{"object": "list", "data": data, "has_more": page.HasMore}
	if len(data) > 0 {
		out["first_id"] = data[0].ID
		out["last_id"] = data[len(data)-1].ID
	}
	if page.HasMore {
		out["next_cursor"] = page.NextCursor
	}
	c.JSON(http.StatusOK, out)
}

func DeleteVideo(c *gin.Context) {
	limited, allow := service.TokenModelAllowlist(c)
	task, err := service.DeleteOwnedSeedanceVideo(
		c.Request.Context(),
		c.GetInt("id"),
		c.GetInt("token_id"),
		c.Param("task_id"),
		allow,
		limited,
	)
	if err != nil {
		writeSeedanceVideoError(c, err)
		return
	}
	c.JSON(http.StatusOK, task.ToPublicOpenAIVideo())
}

func parseSeedanceVideoListQuery(c *gin.Context) (service.SeedanceVideoListQuery, bool) {
	if strings.TrimSpace(c.Query("page")) != "" || strings.TrimSpace(c.Query("page_num")) != "" {
		videoProxyError(c, http.StatusBadRequest, "invalid_request_error", "use after and limit")
		return service.SeedanceVideoListQuery{}, false
	}
	after := strings.TrimSpace(c.Query("after"))
	cursor := strings.TrimSpace(c.Query("cursor"))
	if after != "" && cursor != "" {
		videoProxyError(c, http.StatusBadRequest, "invalid_request_error", "use after or cursor")
		return service.SeedanceVideoListQuery{}, false
	}
	limited, allow := service.TokenModelAllowlist(c)
	query := service.SeedanceVideoListQuery{
		UserID:        c.GetInt("id"),
		TokenID:       c.GetInt("token_id"),
		AfterTaskID:   after,
		Cursor:        cursor,
		Model:         strings.TrimSpace(c.Query("model")),
		AllowedModels: allow,
		ModelLimited:  limited,
		OrderAsc:      strings.EqualFold(c.Query("order"), "asc"),
	}
	if raw := firstNonEmptyQuery(c.Query("limit"), c.Query("page_size")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			videoProxyError(c, http.StatusBadRequest, "invalid_request_error", "limit must be a non-negative integer")
			return query, false
		}
		query.Limit = n
	}
	return query, true
}

func writeSeedanceVideoError(c *gin.Context, err *service.SeedanceVideoError) {
	if err == nil {
		videoProxyError(c, http.StatusInternalServerError, "server_error", "Failed to process video task")
		return
	}
	errType := "invalid_request_error"
	if err.Status >= http.StatusInternalServerError {
		errType = "server_error"
	}
	videoProxyError(c, err.Status, errType, err.Message)
}

func firstNonEmptyQuery(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
