package controller

import (
	"crypto/sha256"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func applyImageModelCapabilities(c *gin.Context, entry *dto.OpenAIModels, groups []string) {
	applyMediaModelCapabilities(c, entry, groups)
	groupJSON, _ := common.Marshal(groups)
	key := "image_catalog_capabilities:" + string(groupJSON)
	value, exists := c.Get(key)
	if !exists {
		capabilities, err := service.ResolveImageCatalogCapabilities(groups)
		if err != nil {
			common.SysLog("image catalog capabilities unavailable")
			capabilities = map[string]*dto.ImageCapabilityConfig{}
		}
		value = capabilities
		c.Set(key, value)
	}
	capability := value.(map[string]*dto.ImageCapabilityConfig)[entry.Id]
	entry.ImageCapabilities, entry.ImageCapabilitiesVersion = nil, ""
	if capability == nil {
		return
	}
	// Keep required array fields JSON arrays even for empty controls.
	if capability.Size.Values == nil {
		capability.Size.Values = []string{}
	}
	if capability.Quality.Values == nil {
		capability.Quality.Values = []string{}
	}
	raw, err := common.Marshal(capability)
	if err != nil {
		return
	}
	entry.ImageCapabilities = capability
	entry.ImageCapabilitiesVersion = fmt.Sprintf("%x", sha256.Sum256(raw))
	found := false
	for _, endpoint := range entry.SupportedEndpointTypes {
		if endpoint == constant.EndpointTypeImageGeneration {
			found = true
		}
	}
	if !found {
		entry.SupportedEndpointTypes = append(append([]constant.EndpointType(nil), entry.SupportedEndpointTypes...), constant.EndpointTypeImageGeneration)
	}
}
