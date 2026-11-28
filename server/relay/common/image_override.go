package common

import (
	"fmt"
	"github.com/QuantumNous/new-api/constant"
	"reflect"

	"github.com/QuantumNous/new-api/common"
)

// Prompt overrides remain valid; a priced or verified image route must not
// change its selected contract after quoting and channel eligibility checks.
func ApplyImageParamOverride(payload []byte, info *RelayInfo) ([]byte, error) {
	result, err := ApplyParamOverrideWithRelayInfo(payload, info)
	if err != nil {
		return nil, err
	}
	_, managed := info.ChannelSetting.ImageRoutes[info.OriginModelName]
	if !managed && info.PriceData.ImagePricing == nil && info.ImageMediaProtocol != constant.ManagedMediaProtocolV1 {
		return result, nil
	}
	var before, after map[string]any
	if err := common.Unmarshal(payload, &before); err != nil {
		return nil, err
	}
	if err := common.Unmarshal(result, &after); err != nil {
		return nil, err
	}
	if info.ImageMediaProtocol == constant.ManagedMediaProtocolV1 {
		// Conversion has already selected the supplier wire. Only prompt overrides
		// are allowed; native PascalCase media/format fields must also stay frozen.
		for _, key := range []string{"prompt", "Prompt"} {
			delete(before, key)
			delete(after, key)
		}
		if !reflect.DeepEqual(before, after) {
			return nil, fmt.Errorf("image parameter override cannot change the selected direct-media wire")
		}
		return result, nil
	}
	for _, field := range []string{"model", "quality", "size", "n", "image", "images", "reference_images", "ref_assets", "mask", "mask_image_url", "background", "output_format"} {
		if !reflect.DeepEqual(before[field], after[field]) {
			return nil, fmt.Errorf("image parameter override cannot change %s after selection", field)
		}
	}
	return result, nil
}
