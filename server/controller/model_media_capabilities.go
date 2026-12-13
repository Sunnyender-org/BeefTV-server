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

func applyMediaModelCapabilities(c *gin.Context, entry *dto.OpenAIModels, groups []string) {
	groupJSON, _ := common.Marshal(groups)
	key := "managed_media_catalog:" + string(groupJSON)
	value, ok := c.Get(key)
	if !ok {
		rawHost := ""
		if c != nil && c.Request != nil {
			rawHost = c.Request.Host
		}
		capabilities, err := service.ResolveMediaCatalogCapabilitiesForHost(groups, rawHost)
		if err != nil {
			common.SysLog("media catalog capabilities unavailable")
			capabilities = map[string]map[string]dto.MediaTaskCapability{}
		}
		value = capabilities
		c.Set(key, value)
	}
	entry.MediaCapabilities = value.(map[string]map[string]dto.MediaTaskCapability)[entry.Id]
	entry.MediaCapabilitiesVersion = ""
	if _, ok := entry.MediaCapabilities["audio"]; ok {
		found := false
		for _, endpoint := range entry.SupportedEndpointTypes {
			if endpoint == constant.EndpointTypeAudioSpeech {
				found = true
			}
		}
		if !found {
			entry.SupportedEndpointTypes = append(append([]constant.EndpointType(nil), entry.SupportedEndpointTypes...), constant.EndpointTypeAudioSpeech)
		}
	}
	if len(entry.MediaCapabilities) > 0 {
		raw, err := common.Marshal(entry.MediaCapabilities)
		if err == nil {
			entry.MediaCapabilitiesVersion = fmt.Sprintf("%x", sha256.Sum256(raw))
		}
	}
}
