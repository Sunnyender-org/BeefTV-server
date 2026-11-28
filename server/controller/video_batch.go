package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

// GetVideoBatch returns one batch the caller owns. A batch id alone is never
// enough: ownership and market are part of the lookup, so this route grants no
// access to another account's videos, a channel or a key.
func GetVideoBatch(c *gin.Context) {
	receipt, err := service.GetOwnedVideoBatch(c.Request.Context(), c, c.Param("batch_id"))
	if err != nil {
		videoProxyError(c, http.StatusNotFound, "invalid_request_error", "The batch does not exist.")
		return
	}
	if receipt.Status == "processing" {
		c.Header("Cache-Control", "no-store")
	}
	c.JSON(http.StatusOK, receipt)
}
