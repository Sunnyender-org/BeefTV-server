package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func writeBeefTVShowcaseError(c *gin.Context, err error) {
	if err == nil {
		return
	}
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, model.ErrBeefTVShowcaseNotFound):
		status = http.StatusNotFound
	case errors.Is(err, model.ErrBeefTVShowcaseConflict):
		status = http.StatusConflict
	case errors.Is(err, model.ErrBeefTVShowcaseInvalidInput):
		status = http.StatusBadRequest
	}
	c.JSON(status, gin.H{
		"success": false,
		"message": err.Error(),
	})
}

func buildBeefTVShowcaseViews(items []model.BeefTVShowcaseCase) []model.BeefTVShowcaseCaseView {
	views := make([]model.BeefTVShowcaseCaseView, 0, len(items))
	for _, item := range items {
		views = append(views, item.ToView())
	}
	return views
}

func buildBeefTVShowcasePublicViews(items []model.BeefTVShowcaseCase) []model.BeefTVShowcaseCaseView {
	views := make([]model.BeefTVShowcaseCaseView, 0, len(items))
	for _, item := range items {
		views = append(views, item.ToPublicView())
	}
	return views
}

func computeShowcaseRevision(views []model.BeefTVShowcaseCaseView) string {
	payload, _ := json.Marshal(views)
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:8])
}

// GetBeefTVShowcaseCatalog returns enabled showcase cases for Desktop & Web Create launchpad.
func GetBeefTVShowcaseCatalog(c *gin.Context) {
	items, err := model.ListBeefTVShowcaseCases(false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	views := buildBeefTVShowcasePublicViews(items)
	var latestUpdated time.Time
	for _, item := range items {
		if item.UpdatedAt.After(latestUpdated) {
			latestUpdated = item.UpdatedAt
		}
	}
	updatedAt := ""
	if !latestUpdated.IsZero() {
		updatedAt = latestUpdated.UTC().Format(time.RFC3339)
	}

	c.Header("Cache-Control", "public, max-age=60, stale-while-revalidate=300")
	common.ApiSuccess(c, gin.H{
		"revision":   computeShowcaseRevision(views),
		"updatedAt":  updatedAt,
		"categories": model.BeefTVShowcaseCategories,
		"cases":      views,
	})
}

// AdminListBeefTVShowcaseCases returns all showcase cases (including disabled) for admin management.
func AdminListBeefTVShowcaseCases(c *gin.Context) {
	items, err := model.ListBeefTVShowcaseCases(true)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	views := buildBeefTVShowcaseViews(items)
	common.ApiSuccess(c, gin.H{
		"categories": model.BeefTVShowcaseCategories,
		"cases":      views,
	})
}

// AdminCreateBeefTVShowcaseCase creates a new showcase case.
func AdminCreateBeefTVShowcaseCase(c *gin.Context) {
	var req model.BeefTVShowcaseCaseInput
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请求参数格式错误"})
		return
	}
	created, err := model.CreateBeefTVShowcaseCase(req)
	if err != nil {
		writeBeefTVShowcaseError(c, err)
		return
	}
	common.ApiSuccess(c, created.ToView())
}

// AdminUpdateBeefTVShowcaseCase updates an existing showcase case.
func AdminUpdateBeefTVShowcaseCase(c *gin.Context) {
	var req model.BeefTVShowcaseCaseInput
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请求参数格式错误"})
		return
	}
	updated, err := model.UpdateBeefTVShowcaseCase(c.Param("id"), req)
	if err != nil {
		writeBeefTVShowcaseError(c, err)
		return
	}
	common.ApiSuccess(c, updated.ToView())
}

// AdminDeleteBeefTVShowcaseCase deletes a showcase case.
func AdminDeleteBeefTVShowcaseCase(c *gin.Context) {
	id := c.Param("id")
	if err := model.DeleteBeefTVShowcaseCase(id); err != nil {
		writeBeefTVShowcaseError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"deleted": true,
		"id":      id,
	})
}

type adminReorderBeefTVShowcaseRequest struct {
	IDs []string `json:"ids"`
}

// AdminReorderBeefTVShowcaseCases updates sort_order for showcase cases.
func AdminReorderBeefTVShowcaseCases(c *gin.Context) {
	var req adminReorderBeefTVShowcaseRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请求参数格式错误"})
		return
	}
	items, err := model.ReorderBeefTVShowcaseCases(req.IDs)
	if err != nil {
		writeBeefTVShowcaseError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"cases": buildBeefTVShowcaseViews(items),
	})
}
