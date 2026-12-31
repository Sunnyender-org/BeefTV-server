package ratio_setting

import "strings"

const (
	// SeedAudio10Model is the token-billed Seed Audio 1.0 model ID.
	SeedAudio10Model = "seed-audio-1.0"
	// MurekaMusicV95Model is the public model ID for TokenHub Mureka Music V9.5.
	MurekaMusicV95Model = "mureka-music-v9.5"
	// MurekaMusicV95ReserveTokens is the single-source pre-consume token reserve
	// per song; lower-cost modes refund unused reserve on settlement.
	MurekaMusicV95ReserveTokens = 300000.0
)

// IsAudioTokenModel reports whether a token-mode model is billed on actual
// audio tokens rather than input speech characters.
func IsAudioTokenModel(modelName string) bool {
	name := strings.TrimSpace(modelName)
	return strings.EqualFold(name, SeedAudio10Model) || strings.EqualFold(name, MurekaMusicV95Model)
}
