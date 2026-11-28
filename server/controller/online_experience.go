package controller

import (
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func GetOnlineExperienceBootstrap(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("Vary", "Cookie, New-Api-User")
	userID := c.GetInt("id")
	bootstrap, err := service.BuildOnlineExperienceBootstrap(userID)
	if err != nil {
		common.SysError(fmt.Sprintf("online experience bootstrap degraded for user %d: %v", userID, err))
	}
	common.ApiSuccess(c, bootstrap)
}
