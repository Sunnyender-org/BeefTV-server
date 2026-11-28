package controller

import (
	"mime"
	"path"
	"strconv"

	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func skillHubQueryTarget(c *gin.Context) (service.SkillHubTarget, bool) {
	target := service.SkillHubTarget{Target: c.Query("target"), Capabilities: c.QueryArray("capability")}
	if raw, exists := c.GetQuery("capabilitiesKnown"); exists {
		known, err := strconv.ParseBool(raw)
		if err != nil {
			c.AbortWithStatusJSON(400, gin.H{"success": false, "reason": "invalid_capabilities", "message": "能力配置状态无效"})
			return target, false
		}
		target.CapabilitiesKnown = &known
	}
	return target, true
}

func SkillHubSearch(c *gin.Context) {
	h := hub(c)
	if h == nil {
		return
	}
	page, _ := strconv.Atoi(c.Query("page"))
	size, _ := strconv.Atoi(c.Query("pageSize"))
	target, ok := skillHubQueryTarget(c)
	if !ok {
		return
	}
	result, err := h.Search(c.Query("q"), page, size, target)
	if err != nil {
		hubFail(c, err)
		return
	}
	hubOK(c, result)
}

func SkillHubDiscoverRelease(c *gin.Context) {
	h := hub(c)
	if h == nil {
		return
	}
	target, ok := skillHubQueryTarget(c)
	if !ok {
		return
	}
	result, err := h.DiscoverRelease(c.Param("skillId"), c.Param("releaseId"), target)
	if err != nil {
		hubFail(c, err)
		return
	}
	hubOK(c, result)
}

func SkillHubReadFile(c *gin.Context) {
	h := hub(c)
	if h == nil {
		return
	}
	data, file, err := h.ReadFile(c.Request.Context(), c.Param("skillId"), c.Param("releaseId"), c.Query("path"))
	if err != nil {
		hubFail(c, err)
		return
	}
	c.Header("ETag", `"`+file.SHA256+`"`)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(file.Path)}))
	c.Data(200, file.MIMEType, data)
}
