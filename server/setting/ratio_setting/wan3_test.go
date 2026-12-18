package ratio_setting

import (
	"math"
	"testing"
)

func floatPtr(v float64) *float64 { return &v }

func TestWan3EstimatedReserveSeconds(t *testing.T) {
	if Wan3MaxDuration != 30 {
		t.Fatalf("Wan3MaxDuration = %d, want 30", Wan3MaxDuration)
	}
	if Wan3MaxReferenceVideoDuration != 15 {
		t.Fatalf("Wan3MaxReferenceVideoDuration = %d, want 15", Wan3MaxReferenceVideoDuration)
	}
	if Wan3MaxBillableReferenceSeconds != 16 {
		t.Fatalf("Wan3MaxBillableReferenceSeconds = %d, want 16", Wan3MaxBillableReferenceSeconds)
	}
	if Wan3MaxBillableSeconds != 46 {
		t.Fatalf("Wan3MaxBillableSeconds = %d, want 46", Wan3MaxBillableSeconds)
	}
	tests := []struct {
		duration          int
		hasReferenceVideo bool
		want              int
	}{
		{duration: 5, hasReferenceVideo: false, want: 5},
		{duration: 15, hasReferenceVideo: false, want: 15},
		{duration: 30, hasReferenceVideo: false, want: 30},
		{duration: 5, hasReferenceVideo: true, want: 21},
		{duration: 14, hasReferenceVideo: true, want: 30},
		{duration: 15, hasReferenceVideo: true, want: 31},
		{duration: 30, hasReferenceVideo: true, want: 46},
	}
	for _, tc := range tests {
		if got := Wan3EstimatedReserveSeconds(tc.duration, tc.hasReferenceVideo); got != tc.want {
			t.Errorf("Wan3EstimatedReserveSeconds(%d, %v) = %d, want %d", tc.duration, tc.hasReferenceVideo, got, tc.want)
		}
	}
}

func TestWan3EstimatedReserveSecondsWithMeasured(t *testing.T) {
	tests := []struct {
		name     string
		duration int
		hasRef   bool
		measured *float64
		want     int
	}{
		{name: "measured 8.0s adds 9s", duration: 5, hasRef: true, measured: floatPtr(8.0), want: 14},
		{name: "measured 8.2s adds 10s", duration: 5, hasRef: true, measured: floatPtr(8.2), want: 15},
		{name: "measured capped at 16s", duration: 10, hasRef: true, measured: floatPtr(25.0), want: 26},
		{name: "nan falls back to 16s", duration: 5, hasRef: true, measured: floatPtr(math.NaN()), want: 21},
		{name: "inf falls back to 16s", duration: 5, hasRef: true, measured: floatPtr(math.Inf(1)), want: 21},
		{name: "zero falls back to 16s", duration: 5, hasRef: true, measured: floatPtr(0), want: 21},
		{name: "no ref ignores measured", duration: 5, hasRef: false, measured: floatPtr(8.0), want: 5},
	}
	for _, tc := range tests {
		if got := Wan3EstimatedReserveSecondsWithMeasured(tc.duration, tc.hasRef, tc.measured); got != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestHappyWanEstimatedReserveSecondsWithMeasured(t *testing.T) {
	tests := []struct {
		name     string
		model    string
		duration int
		hasRef   bool
		isEdit   bool
		measured *float64
		want     float64
	}{
		{name: "edit 8s ref on happywan", model: HappyWanVideoModel, duration: -1, hasRef: true, isEdit: true, measured: floatPtr(8.0), want: 18},
		{name: "edit 8.3s ref on happywan", model: HappyWanVideoModel, duration: -1, hasRef: true, isEdit: true, measured: floatPtr(8.3), want: 20},
		{name: "edit 8s ref on happywan-prime", model: HappyWanVideoPrimeModel, duration: -1, hasRef: true, isEdit: true, measured: floatPtr(8.0), want: 9 + 9*0.6},
		{name: "edit 1s ref clamps output to 2s", model: HappyWanVideoModel, duration: -1, hasRef: true, isEdit: true, measured: floatPtr(0.5), want: 4},
		{name: "edit multi-video 50s caps output 45 and input 46", model: HappyWanVideoModel, duration: -1, hasRef: true, isEdit: true, measured: floatPtr(50.0), want: 91},
		{name: "edit unmeasured falls back to 91", model: HappyWanVideoModel, duration: -1, hasRef: true, isEdit: true, measured: nil, want: 91},
		{name: "reference explicit 5s + measured 8s", model: HappyWanVideoModel, duration: 5, hasRef: true, isEdit: false, measured: floatPtr(8.0), want: 14},
		{name: "reference smart -1 + measured 8s keeps 45s output", model: HappyWanVideoModel, duration: -1, hasRef: true, isEdit: false, measured: floatPtr(8.0), want: 54},
		{name: "reference explicit 5s + measured 8s prime", model: HappyWanVideoPrimeModel, duration: 5, hasRef: true, isEdit: false, measured: floatPtr(8.0), want: 5 + 9*0.6},
	}
	for _, tc := range tests {
		got := HappyWanEstimatedReserveSecondsWithMeasured(tc.duration, tc.hasRef, tc.isEdit, tc.model, tc.measured)
		if math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("%s: got %.6f, want %.6f", tc.name, got, tc.want)
		}
	}
}

func TestSeedAudioReserveEstimateInput(t *testing.T) {
	rate := 1.0 // CNY/min -> reserve CNY == billableSeconds / 60

	// General text-to-audio (SeedAudio15) keeps the conservative 360s ceiling so
	// short ambient/music/Chinese-numeral prompts can never under-reserve.
	for _, prompt := range []string{"测试播音台词", "生成一段十分钟的海浪声", ""} {
		got, err := EstimateSeedAudioReserveCNYForInput(SeedAudio15, rate, SeedAudioReserveInput{Prompt: prompt})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		maxSettled, err := SeedAudioSellCNY(rate, SeedAudioMaxOutputSeconds)
		if err != nil {
			t.Fatalf("unexpected sell err: %v", err)
		}
		if got+1e-9 < maxSettled {
			t.Fatalf("prompt %q reserve = %.6f < max settlement %.6f", prompt, got, maxSettled)
		}
	}

	// Stem separation: removes artificial 15s floor (uses 2s min); exact default
	// prompt reserves 3 stems, while any custom prompt conservatively reserves 6.
	for _, prompt := range []string{"", SeedAudioDefaultStemPromptZH} {
		defStem, err := EstimateSeedAudioReserveCNYForInput(SeedAudio15StemSeparation, rate, SeedAudioReserveInput{MediaDurationSeconds: 5.0, Prompt: prompt})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if math.Abs(defStem-(5.0*3*1.05)/60.0) > 1e-9 {
			t.Fatalf("default stem 5s (%q) = %.6f, want %.6f", prompt, defStem, (5.0*3*1.05)/60.0)
		}
	}
	for _, customPrompt := range []string{"仅提取人声", "拆分全部乐器和人声", "extract only vocal in a small room", "请帮我做专业混音分轨"} {
		customStem, err := EstimateSeedAudioReserveCNYForInput(SeedAudio15StemSeparation, rate, SeedAudioReserveInput{MediaDurationSeconds: 10.0, Prompt: customPrompt})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if math.Abs(customStem-(10.0*6*1.05)/60.0) > 1e-9 {
			t.Fatalf("custom stem prompt (%q) must fail-safe to 6 stems: got %.6f, want %.6f", customPrompt, customStem, (10.0*6*1.05)/60.0)
		}
	}

	// Video dubbing (1.25x) and video translation (1.15x) honor actual duration down to 4s instead of 15s floor.
	dub5, err := EstimateSeedAudioReserveCNYForInput(SeedAudio15VideoDubbing, rate, SeedAudioReserveInput{MediaDurationSeconds: 5.0})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if math.Abs(dub5-(5.0*1.25)/60.0) > 1e-9 {
		t.Fatalf("dubbing 5s = %.6f, want %.6f", dub5, (5.0*1.25)/60.0)
	}
	trans5, err := EstimateSeedAudioReserveCNYForInput(SeedAudio15VideoTranslation, rate, SeedAudioReserveInput{MediaDurationSeconds: 5.0})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if math.Abs(trans5-(5.0*1.15)/60.0) > 1e-9 {
		t.Fatalf("translation 5s = %.6f, want %.6f", trans5, (5.0*1.15)/60.0)
	}
}

func TestAliOmni4KAndHDRPricingRatios(t *testing.T) {
	// HappyWan-Prime 4K SDR & 4K HDR multipliers with base 0.40 CNY/s give exact 2-decimal rates:
	//   4K SDR: 2.95/s output, 1.77/s input
	//   4K HDR: 3.40/s output (+0.45/s HDR), 1.77/s input (no HDR surcharge on reference video)
	const baseCNY = 0.40

	outSDR, inSDR, hdrSDR, ok := AliOmniPricingRatios(HappyWanVideoPrimeModel, "4k", "sdr")
	if !ok {
		t.Fatalf("expected happywan-prime 4k sdr to be priced")
	}
	if math.Abs(baseCNY*outSDR-2.95) > 1e-9 || math.Abs(baseCNY*inSDR-1.77) > 1e-9 || hdrSDR != 0 {
		t.Fatalf("4K SDR rates = (out=%.6f in=%.6f hdr=%.6f), want (2.95, 1.77, 0)", baseCNY*outSDR, baseCNY*inSDR, hdrSDR)
	}

	outHDR, inHDR, hdrSurcharge, ok := AliOmniPricingRatios(HappyWanVideoPrimeModel, "2160p", "HDR")
	if !ok {
		t.Fatalf("expected happywan-prime 4k hdr to be priced")
	}
	if math.Abs(baseCNY*outHDR-3.40) > 1e-9 || math.Abs(baseCNY*inHDR-1.77) > 1e-9 || math.Abs(baseCNY*hdrSurcharge-0.45) > 1e-9 {
		t.Fatalf("4K HDR rates = (out=%.6f in=%.6f hdr=%.6f), want (3.40, 1.77, 0.45)", baseCNY*outHDR, baseCNY*inHDR, baseCNY*hdrSurcharge)
	}

	// Reserve seconds under 4K HDR must keep reference video at 1.77/s rather than 3.40*0.6.
	sec := HappyWanEstimatedReserveSecondsForPricing(5, true, false, HappyWanVideoPrimeModel, "4K", "hdr", floatPtr(8.0))
	reserveCNY := baseCNY * outHDR * sec
	wantReserveCNY := 5.0*3.40 + 9.0*1.77
	if math.Abs(reserveCNY-wantReserveCNY) > 1e-9 {
		t.Fatalf("4K HDR reserve CNY = %.6f, want %.6f", reserveCNY, wantReserveCNY)
	}

	// Standard happywan and Wan 3.0 reject 4K; non-4K resolutions reject HDR.
	for _, tc := range []struct {
		model, res, dr string
	}{
		{HappyWanVideoModel, "4k", "sdr"},
		{HappyWanVideoModel, "4k", "hdr"},
		{Wan3VideoModel, "4k", "sdr"},
		{Wan3VideoPrimeModel, "4k", "sdr"},
		{HappyWanVideoPrimeModel, "1080p", "hdr"},
		{HappyWanVideoPrimeModel, "720p", "hdr"},
		{HappyWanVideoPrimeModel, "480p", "hdr"},
		{HappyWanVideoPrimeModel, "4k", "dolby"},
	} {
		if _, _, _, ok := AliOmniPricingRatios(tc.model, tc.res, tc.dr); ok {
			t.Fatalf("expected %+v to be rejected", tc)
		}
	}

	if got := AliOmniSRToResolution(2160); got != "4K" {
		t.Fatalf("AliOmniSRToResolution(2160) = %q, want 4K", got)
	}
	if got := AliOmniSRToResolution(1080); got != "1080P" {
		t.Fatalf("AliOmniSRToResolution(1080) = %q, want 1080P", got)
	}
}
