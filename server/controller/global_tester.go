package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"net/http"
	"strconv"
)

func GetGlobalTesterSelf(c *gin.Context) {
	if middleware.GetSiteContext(c).Market != service.SiteMarketGlobal {
		c.JSON(404, gin.H{"success": false, "message": "Not available on this site"})
		return
	}
	testerRespond(c, c.GetInt("id"), false)
}

type globalTesterAdminData struct {
	model.GlobalTesterView
	Related []model.RelatedTesterAccount `json:"related"`
}

func testerRespond(c *gin.Context, id int, withRelated bool) {
	v, err := model.GetGlobalTester(id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if !withRelated {
		c.JSON(http.StatusOK, gin.H{"success": true, "data": v})
		return
	}
	related, err := model.FindRelatedAccountsForTester(id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": globalTesterAdminData{GlobalTesterView: v, Related: related}})
}
func GetGlobalTesterAdmin(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		c.JSON(400, gin.H{"success": false, "message": "Invalid user ID"})
		return
	}
	testerRespond(c, id, true)
}
func ManageGlobalTester(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		c.JSON(400, gin.H{"success": false, "message": "Invalid user ID"})
		return
	}
	var target model.User
	if err := model.DB.Select("id", "role").First(&target, id).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	if role := c.GetInt("role"); role <= target.Role && role != common.RoleRootUser {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "Insufficient permission for this account"})
		return
	}
	var req struct {
		Action         string `json:"action"`
		ConfirmRelated bool   `json:"confirm_related"`
	}
	if common.DecodeJson(c.Request.Body, &req) != nil {
		c.JSON(400, gin.H{"success": false, "message": "Invalid request"})
		return
	}
	if req.Action != "enroll" && req.Action != "pause" && req.Action != "resume" && req.Action != "settle" {
		c.JSON(400, gin.H{"success": false, "message": "Invalid action"})
		return
	}
	if req.Action == "enroll" && !req.ConfirmRelated {
		related, relatedErr := model.FindRelatedAccountsForTester(id)
		if relatedErr != nil {
			common.ApiError(c, relatedErr)
			return
		}
		if len(related) > 0 {
			v, viewErr := model.GetGlobalTester(id)
			if viewErr != nil {
				common.ApiError(c, viewErr)
				return
			}
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "发现同一网络或相近名字的账号，请确认后再发放",
				"data":    globalTesterAdminData{GlobalTesterView: v, Related: related},
			})
			return
		}
	}
	if err := model.ApplyGlobalTester(id, c.GetInt("id"), req.Action); err != nil {
		common.ApiError(c, err)
		return
	}
	logLine := "海外内测额度操作: " + req.Action + " operator=" + strconv.Itoa(c.GetInt("id"))
	if req.Action == "enroll" && req.ConfirmRelated {
		logLine += " confirm_related=true"
	}
	model.RecordLog(id, model.LogTypeManage, logLine)
	testerRespond(c, id, true)
}
func ListGlobalTesters(c *gin.Context) {
	page, _ := strconv.Atoi(c.Query("page"))
	if page < 1 {
		page = 1
	}
	var claims []model.GlobalTesterClaim
	var total int64
	if err := model.DB.Model(&model.GlobalTesterClaim{}).Count(&total).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	if err := model.DB.Order("user_id").Limit(50).Offset((page - 1) * 50).Find(&claims).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(200, gin.H{"success": true, "data": gin.H{"items": claims, "total": total}})
}
