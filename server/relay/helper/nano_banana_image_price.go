package helper

import (
	"errors"

	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func nanoBanana3Price(c *gin.Context, info *relaycommon.RelayInfo, request *dto.ImageRequest, book string, group types.GroupRatioInfo) (types.PriceData, error) {
	s, err := request.NormalizeNanoBanana3Image()
	if err != nil {
		return types.PriceData{}, err
	}
	inputs := s.ReferenceCount
	if request.PriceReferenceCount != nil {
		inputs = *request.PriceReferenceCount
		if inputs < 0 || inputs > dto.NanoBanana3MaxReferences {
			return types.PriceData{}, errors.New("invalid Nano Banana 3 image reference count")
		}
	}
	return settleStandardImageTierPrice(c, info, request, "standard", s.Tier, inputs, s.MaxOutputs(), book, group)
}
