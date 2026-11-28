package dto

import "testing"

func TestImage2DefaultQualityDoesNotChangeExplicitTiersOrOtherModels(t *testing.T) {
	for _, model := range []string{"gpt-image-2", "gpt-image-2.5", "gpt-image-2.5-flare", "gpt-image-2.5-sunburst", "gpt-image-1", "tencent-og-image2"} {
		for _, quality := range []string{"", "auto", " AUTO ", "low", "medium", "high", "xhigh", "max"} {
			want := quality
			if model == "gpt-image-2" && (quality == "" || quality == "auto" || quality == " AUTO ") {
				want = "low"
			}
			if got := DefaultImageQuality(model, quality); got != want {
				t.Errorf("%s/%q: got %q, want %q", model, quality, got, want)
			}
		}
	}
}
