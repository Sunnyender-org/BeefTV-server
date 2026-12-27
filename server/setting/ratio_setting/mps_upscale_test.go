package ratio_setting

import (
	"math"
	"testing"
)

func TestMPSUpscaleRatesAndDefinitions(t *testing.T) {
	def, tier, outShort, err := MPSUpscaleDefinition(MPSEnhanceReal, 640, 360, 2)
	if err != nil {
		t.Fatalf("MPSUpscaleDefinition error: %v", err)
	}
	if def != 327013 || tier != "720p" || outShort != 720 {
		t.Fatalf("unexpected 720p mapping: def=%d tier=%s short=%d", def, tier, outShort)
	}
	def1080, tier1080, outShort1080, err := MPSUpscaleDefinition(MPSEnhanceReal, 960, 540, 2)
	if err != nil || def1080 != 327014 || tier1080 != "1080p" || outShort1080 != 1080 {
		t.Fatalf("unexpected Real 1080p mapping: def=%d tier=%s short=%d err=%v", def1080, tier1080, outShort1080, err)
	}
	if IsMPSRestoreDefinition(327014) {
		t.Fatalf("expected DetailMax 1080p preset 327014 not to be treated as legacy restore preset")
	}
	def2k, tier2k, outShort2k, err := MPSUpscaleDefinition(MPSEnhanceReal, 1280, 720, 2)
	if err != nil || def2k != 327015 || tier2k != "2k" || outShort2k != 1440 {
		t.Fatalf("unexpected Real 2k mapping: def=%d tier=%s short=%d err=%v", def2k, tier2k, outShort2k, err)
	}
	def4k, tier4k, outShort4k, err := MPSUpscaleDefinition(MPSEnhanceReal, 1920, 1080, 2)
	if err != nil || def4k != 327016 || tier4k != "4k" || outShort4k != 2160 {
		t.Fatalf("unexpected Real 4k mapping: def=%d tier=%s short=%d err=%v", def4k, tier4k, outShort4k, err)
	}
	defAnime1080, tierAnime1080, outShortAnime1080, err := MPSUpscaleDefinition(MPSEnhanceAnime, 960, 540, 2)
	if err != nil || defAnime1080 != 327004 || tierAnime1080 != "1080p" || outShortAnime1080 != 1080 {
		t.Fatalf("unexpected Anime 1080p mapping: def=%d tier=%s short=%d err=%v", defAnime1080, tierAnime1080, outShortAnime1080, err)
	}

	rate, err := MPSUpscaleRate(MPSEnhanceReal, 1080, 29.97)
	if err != nil || rate != 3.095 {
		t.Fatalf("expected 3.095 CNY/min, got %v (err=%v)", rate, err)
	}
	rate60, err := MPSUpscaleRate(MPSEnhanceSeedance, 1440, 60)
	if err != nil || rate60 != 10.72 {
		t.Fatalf("expected 10.72 CNY/min, got %v (err=%v)", rate60, err)
	}
	restoreRate, err := MPSUpscaleRate(MPSVideoRestore, 2160, 24)
	if err != nil || restoreRate != 23.24 {
		t.Fatalf("expected 23.24 CNY/min, got %v (err=%v)", restoreRate, err)
	}
	if _, err := MPSUpscaleRate(MPSEnhanceReal, 1080, 120); err == nil {
		t.Fatalf("expected error for >60fps")
	}
}

func TestMPSSubtitleEraseRatesAndSellCNY(t *testing.T) {
	cases := []struct {
		w, h int
		want float64
		tier string
	}{
		{1280, 720, 1.50, "720p"},
		{720, 1280, 1.50, "720p"},
		{1920, 1080, 3.00, "1080p"},
		{2560, 1440, 6.00, "2k"},
		{3840, 2160, 6.00, "4k"},
	}
	for _, tc := range cases {
		rate, tier, _, err := MPSSubtitleEraseRate(tc.w, tc.h)
		if err != nil {
			t.Fatalf("%dx%d unexpected err: %v", tc.w, tc.h, err)
		}
		if rate != tc.want || tier != tc.tier {
			t.Fatalf("%dx%d got rate=%v tier=%s, want %v/%s", tc.w, tc.h, rate, tier, tc.want, tc.tier)
		}
	}
	cny, err := MPSVideoSellCNY(1.50, DefaultMPSMarkup, 6.0)
	if err != nil || math.Abs(cny-0.15) > 1e-6 {
		t.Fatalf("expected 0.15 CNY for 6s 720p subtitle erase, got %v (err=%v)", cny, err)
	}
}

func TestMPSSmartEraseRatesAcrossAllModes(t *testing.T) {
	// 1. Subtitle standard + OCR only (+0.60) and OCR + Translate (+0.80, not +1.40) + Embed (+0.063)
	ocrRate, tier, _, err := MPSSmartEraseRate(1280, 720, MPSSmartErasePricingSpec{
		EraseType:     "subtitle",
		SubtitleModel: "standard",
		OCRExtract:    true,
	})
	if err != nil || tier != "720p" || math.Abs(ocrRate-2.10) > 1e-6 {
		t.Fatalf("expected 2.10 CNY/min for 720p subtitle + OCR, got %v tier=%s err=%v", ocrRate, tier, err)
	}

	transEmbedRate, _, _, err := MPSSmartEraseRate(1920, 1080, MPSSmartErasePricingSpec{
		EraseType:     "subtitle",
		SubtitleModel: "area",
		OCRExtract:    true,
		Translate:     true,
		SubtitleEmbed: true,
	})
	if err != nil || math.Abs(transEmbedRate-3.863) > 1e-6 {
		t.Fatalf("expected 3.863 CNY/min for 1080p subtitle + translate + embed, got %v err=%v", transEmbedRate, err)
	}

	// 2. Subtitle Mega (303): 720p = 30 CNY/min, 1080p/2K/4K = 75 CNY/min
	mega720, _, _, err := MPSSmartEraseRate(1280, 720, MPSSmartErasePricingSpec{EraseType: "subtitle", SubtitleModel: "mega"})
	if err != nil || mega720 != 30.0 {
		t.Fatalf("expected 30.0 CNY/min for 720p mega, got %v err=%v", mega720, err)
	}
	mega4k, _, _, err := MPSSmartEraseRate(3840, 2160, MPSSmartErasePricingSpec{EraseType: "subtitle", SubtitleModel: "mega"})
	if err != nil || mega4k != 75.0 {
		t.Fatalf("expected 75.0 CNY/min for 4K mega, got %v err=%v", mega4k, err)
	}

	// 3. Watermark advanced (default matching MPS preset 201) vs explicit basic
	wmAdvDefault720, wmTier720, _, err := MPSSmartEraseRate(1280, 720, MPSSmartErasePricingSpec{EraseType: "watermark"})
	if err != nil || wmTier720 != "720p" || wmAdvDefault720 != 1.50 {
		t.Fatalf("expected 1.50 CNY/min for 720p watermark advanced default, got %v tier=%s err=%v", wmAdvDefault720, wmTier720, err)
	}
	wmBasic480, wmTier480, _, err := MPSSmartEraseRate(854, 480, MPSSmartErasePricingSpec{EraseType: "watermark", WatermarkModel: "basic"})
	if err != nil || wmTier480 != "480p" || wmBasic480 != 0.13 {
		t.Fatalf("expected 0.13 CNY/min for 480p watermark basic, got %v tier=%s err=%v", wmBasic480, wmTier480, err)
	}
	wmBasic4k, _, _, err := MPSSmartEraseRate(3840, 2160, MPSSmartErasePricingSpec{EraseType: "watermark", WatermarkModel: "basic"})
	if err != nil || wmBasic4k != 1.34 {
		t.Fatalf("expected 1.34 CNY/min for 4K watermark basic, got %v err=%v", wmBasic4k, err)
	}
	wmAdv1080, _, _, err := MPSSmartEraseRate(1920, 1080, MPSSmartErasePricingSpec{EraseType: "watermark", WatermarkModel: "advanced"})
	if err != nil || wmAdv1080 != 3.00 {
		t.Fatalf("expected 3.00 CNY/min for 1080p watermark advanced, got %v err=%v", wmAdv1080, err)
	}

	// 4. Privacy protection (blur / mosaic): 1.00 / 2.00 / 4.00 CNY/min
	priv720, _, _, err := MPSSmartEraseRate(1280, 720, MPSSmartErasePricingSpec{EraseType: "privacy"})
	if err != nil || priv720 != 1.00 {
		t.Fatalf("expected 1.00 CNY/min for 720p privacy, got %v err=%v", priv720, err)
	}
	priv2k, _, _, err := MPSSmartEraseRate(2560, 1440, MPSSmartErasePricingSpec{EraseType: "privacy"})
	if err != nil || priv2k != 4.00 {
		t.Fatalf("expected 4.00 CNY/min for 2K privacy, got %v err=%v", priv2k, err)
	}
}
