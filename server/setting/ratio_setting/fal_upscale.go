package ratio_setting

import (
	"fmt"
	"math"
)

type FalUpscaleModel struct {
	ID            string `json:"id"`
	Label         string `json:"label"`
	MediaType     string `json:"media_type"`
	Endpoint      string `json:"endpoint"`
	ProviderModel string `json:"provider_model"`
}

const (
	// New Topaz tasks sell at supplier cost plus 100%; existing tasks keep their snapshot.
	FalUpscaleMarkup = 2.0
	TopazStandard    = "topaz-standard-v2"
	TopazWonder      = "topaz-wonder-3.5"
	TopazProteus     = "topaz-proteus"
	TopazStarlight   = "topaz-starlight-fast-2"
)

func FalUpscaleModels() []FalUpscaleModel {
	return []FalUpscaleModel{
		{TopazStandard, "Topaz Standard V2", "image", "topaz/upscale/image/precision", "Standard V2"},
		{TopazWonder, "Topaz Wonder 3.5", "image", "topaz/upscale/image/generative", "Wonder 3.5"},
		{TopazProteus, "Topaz Proteus", "video", "topaz/upscale/video/precision", "Proteus"},
		{TopazStarlight, "Topaz Starlight Fast 2", "video", "topaz/upscale/video/generative", "Starlight Fast 2"},
	}
}

func FalUpscaleForModel(id string) (FalUpscaleModel, bool) {
	for _, spec := range FalUpscaleModels() {
		if spec.ID == id {
			return spec, true
		}
	}
	return FalUpscaleModel{}, false
}

func FalUpscaleReservation(name string, fx, usd float64) (float64, error) {
	if _, ok := FalUpscaleForModel(name); !ok || math.IsNaN(fx) || math.IsInf(fx, 0) || fx < 5 || fx > 10 || math.IsNaN(usd) || math.IsInf(usd, 0) || usd <= 0 || usd > 100 {
		return 0, fmt.Errorf("Topaz requires a reviewed USD reservation and USD/CNY rate")
	}
	return usd * fx * FalUpscaleMarkup, nil
}

const (
	falUnitPriceUSD                   = 0.01
	falImageUnitsPer24MP              = 8.0
	falImageOutputPixelBlock          = 24_000_000.0
	falVideoSecondsPerBlock           = 10.0
	falVideoUnits1080pPer10s          = 10.0
	falVideoUnits1440pPer10s          = 20.0
	falVideoUnits4KPer10s             = 60.0
	falStarlightVideoUnits1080pPer10s = 60.0
	falStarlightVideoUnits4KPer10s    = 130.0
)

func EstimateFalUpscaleReserveUSD(name string, factor float64, width, height int, durationSeconds, maxReserveUSD float64, frameRate ...float64) float64 {
	spec, ok := FalUpscaleForModel(name)
	if !ok {
		return maxReserveUSD
	}
	if math.IsNaN(factor) || math.IsInf(factor, 0) || factor < 1 {
		factor = 2
	}
	var estimated float64
	if spec.MediaType == "image" {
		blocks := 1.0
		if width > 0 && height > 0 {
			outputPixels := float64(width) * float64(height) * factor * factor
			if b := math.Ceil(outputPixels / falImageOutputPixelBlock); b > 1 {
				blocks = b
			}
		} else if factor > 2 {
			if b := math.Ceil((factor * factor) / 4); b > 1 {
				blocks = b
			}
		}
		estimated = blocks * falImageUnitsPer24MP * falUnitPriceUSD
	} else {
		blocks := 1.0
		if durationSeconds > 0 && !math.IsNaN(durationSeconds) && !math.IsInf(durationSeconds, 0) {
			if b := math.Ceil(durationSeconds / falVideoSecondsPerBlock); b > 1 {
				blocks = b
			}
		}
		unitsPerBlock := falVideoUnits1080pPer10s
		if spec.ID == TopazStarlight {
			unitsPerBlock = falStarlightVideoUnits1080pPer10s
			if width > 0 && height > 0 {
				outputPixels := float64(width) * float64(height) * factor * factor
				if outputPixels > 1920*1080 {
					unitsPerBlock = falStarlightVideoUnits4KPer10s
				}
			} else if factor > 2 {
				unitsPerBlock = falStarlightVideoUnits4KPer10s
			}
			if len(frameRate) > 0 && frameRate[0] > 30.0+1e-3 && !math.IsNaN(frameRate[0]) && !math.IsInf(frameRate[0], 0) {
				if fpsBlocks := math.Ceil((frameRate[0] - 1e-3) / 30.0); fpsBlocks > 1 {
					unitsPerBlock *= fpsBlocks
				}
			}
		} else if width > 0 && height > 0 {
			outputPixels := float64(width) * float64(height) * factor * factor
			if outputPixels > 2560*1440 {
				unitsPerBlock = falVideoUnits4KPer10s
			} else if outputPixels > 1920*1080 {
				unitsPerBlock = falVideoUnits1440pPer10s
			}
		} else if factor > 2 {
			unitsPerBlock = falVideoUnits4KPer10s
		}
		estimated = blocks * unitsPerBlock * falUnitPriceUSD
	}
	if !math.IsNaN(maxReserveUSD) && !math.IsInf(maxReserveUSD, 0) && maxReserveUSD > 0 && estimated > maxReserveUSD {
		return maxReserveUSD
	}
	return math.Round(estimated*100) / 100
}
