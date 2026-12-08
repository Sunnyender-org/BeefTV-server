package constant

import "testing"

func TestIsSupportedChannelTypeRejectsRemovedChannels(t *testing.T) {
	for _, removed := range UnsupportedChannelTypes() {
		if IsSupportedChannelType(removed) {
			t.Fatalf("removed channel type %d should be unsupported", removed)
		}
		if got := GetChannelTypeName(removed); got != "Unknown" {
			t.Fatalf("removed channel type %d name = %q, want Unknown", removed, got)
		}
	}
	for _, supported := range []int{ChannelTypeOpenAI, ChannelTypeAnthropic, ChannelTypeVolcEngine, ChannelTypeDoubaoVideo, ChannelTypeTencent, ChannelTypeFal, ChannelTypeHiggsfield, ChannelTypeSandAI, ChannelTypeKlingV4} {
		if !IsSupportedChannelType(supported) {
			t.Fatalf("channel type %d should be supported", supported)
		}
	}
}
