package ratio_setting

import "testing"

func TestHaikuDotAliasUsesConfiguredCanonicalPrice(t *testing.T) {
	old := ModelRatio2JSONString()
	defer UpdateModelRatioByJSONString(old)
	if err := UpdateModelRatioByJSONString(`{"claude-haiku-4-5":0.7}`); err != nil {
		t.Fatal(err)
	}
	ratio, ok, _ := GetModelRatio("claude-haiku-4.5")
	if !ok || ratio != 0.7 {
		t.Fatalf("alias ratio=%v %v", ratio, ok)
	}
	if err := UpdateModelRatioByJSONString(`{"claude-haiku-4-5":0.7,"claude-haiku-4.5":0.9}`); err != nil {
		t.Fatal(err)
	}
	ratio, ok, _ = GetModelRatio("claude-haiku-4.5")
	if !ok || ratio != 0.9 {
		t.Fatalf("explicit alias price lost: %v", ratio)
	}
}
