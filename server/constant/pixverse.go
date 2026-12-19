package constant

import "strings"

const (
	// PixVerseV7VideoModel is the public BeefTV model ID for Tencent Cloud VOD
	// CreateAigcVideoTask (ModelName="PixVerse", ModelVersion="v7").
	PixVerseV7VideoModel = "pixverse-v7"
)

func IsPixVerseV7Model(model string) bool {
	return strings.EqualFold(strings.TrimSpace(model), PixVerseV7VideoModel)
}
