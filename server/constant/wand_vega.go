package constant

import "strings"

const (
	// WandVegaVideo15LiteModel is the public BeefTV model ID for Tencent Cloud
	// VOD CreateAigcVideoTask (ModelName="wand-vega-video", ModelVersion="1.5-lite").
	WandVegaVideo15LiteModel = "happywan-lite"
)

func IsWandVegaVideo15LiteModel(model string) bool {
	return strings.EqualFold(strings.TrimSpace(model), WandVegaVideo15LiteModel)
}
