package ratio_setting

import "testing"

func TestGPTSellCompletionRatiosRespectConfiguration(t *testing.T) {
	original := CompletionRatio2JSONString()
	t.Cleanup(func() {
		if err := UpdateCompletionRatioByJSONString(original); err != nil {
			t.Fatal(err)
		}
	})
	for _, tc := range []struct {
		config string
		want   float64
	}{
		{`{"gpt-5.5":6,"gpt-5.6-sol":6,"gpt-5.6-terra":6}`, 6},
		{`{"gpt-5.5":5,"gpt-5.6-sol":5,"gpt-5.6-terra":5}`, 5},
	} {
		if err := UpdateCompletionRatioByJSONString(tc.config); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"gpt-5.5", "gpt-5.6-sol", "gpt-5.6-terra"} {
			if got := GetCompletionRatio(name); got != tc.want {
				t.Errorf("%s billing ratio = %v, want %v", name, got, tc.want)
			}
			info := GetCompletionRatioInfo(name)
			if info.Locked || info.Ratio != tc.want {
				t.Errorf("%s: got %+v, want unlocked %v", name, info, tc.want)
			}
		}
	}
}

func TestGPTSellCompletionRatioFallbackPreservesExistingBilling(t *testing.T) {
	original := CompletionRatio2JSONString()
	t.Cleanup(func() { _ = UpdateCompletionRatioByJSONString(original) })
	if err := UpdateCompletionRatioByJSONString(`{}`); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"gpt-5.5", "gpt-5.6-sol", "gpt-5.6-terra"} {
		if got := GetCompletionRatio(name); got != 8 {
			t.Errorf("%s fallback = %v, want 8", name, got)
		}
	}
	if info := GetCompletionRatioInfo("gpt-5.6-luna"); !info.Locked || info.Ratio != 6 {
		t.Fatalf("unrelated locked model changed: %+v", info)
	}
}
