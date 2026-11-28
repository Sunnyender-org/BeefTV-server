package common

import (
	"github.com/QuantumNous/new-api/constant"

	"github.com/gin-gonic/gin"
)

const defaultRequestBodyLimitMB = 128

func RequestBodyLimitMB(_ *gin.Context) int {
	maxMB := constant.MaxRequestBodyMB
	if maxMB <= 0 {
		maxMB = defaultRequestBodyLimitMB
	}
	return maxMB
}
