package controller

import (
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"testing"
)

func TestImageCapabilityProjectionAddsEndpointAndVersionForUnknownID(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	capability := &dto.ImageCapabilityConfig{References: dto.ImageReferenceConfig{MaxImages: 0}, MaxOutputs: 2}
	c.Set(`image_catalog_capabilities:["member"]`, map[string]*dto.ImageCapabilityConfig{"audit-opaque-20261029": capability})
	entry := dto.OpenAIModels{Id: "audit-opaque-20261029"}
	applyImageModelCapabilities(c, &entry, []string{"member"})
	require.Same(t, capability, entry.ImageCapabilities)
	require.Contains(t, entry.SupportedEndpointTypes, constant.EndpointTypeImageGeneration)
	require.Len(t, entry.ImageCapabilitiesVersion, 64)
	before := entry.ImageCapabilitiesVersion
	capability.MaxOutputs = 3
	applyImageModelCapabilities(c, &entry, []string{"member"})
	require.NotEqual(t, before, entry.ImageCapabilitiesVersion)
}
