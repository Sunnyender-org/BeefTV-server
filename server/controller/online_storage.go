package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

func GetOnlineStorage(c *gin.Context) {
	usage, err := service.GetOnlineArtifactStorageUsage(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"limit_bytes":     usage.LimitBytes,
		"used_bytes":      usage.UsedBytes,
		"reserved_bytes":  usage.ReservedBytes,
		"available_bytes": usage.AvailableBytes,
	})
}
