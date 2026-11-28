package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
)

func TestDeriveServiceStatus(t *testing.T) {
	tests := []struct {
		name                 string
		totalChannels        int
		enabledChannels      int
		healthyChannels      int
		failedChannels       int
		staleChannels        int
		autoDisabledChannels int
		want                 string
	}{
		{
			name:            "all enabled probes healthy",
			totalChannels:   4,
			enabledChannels: 4,
			healthyChannels: 4,
			want:            "operational",
		},
		{
			name:                 "some enabled probes healthy",
			totalChannels:        4,
			enabledChannels:      4,
			healthyChannels:      2,
			failedChannels:       2,
			autoDisabledChannels: 0,
			want:                 "degraded",
		},
		{
			name:                 "stale enabled probes are not an outage because of auto disabled channels",
			totalChannels:        45,
			enabledChannels:      4,
			failedChannels:       2,
			staleChannels:        4,
			autoDisabledChannels: 2,
			want:                 "unknown",
		},
		{
			name:                 "every enabled channel has a fresh failed probe",
			totalChannels:        8,
			enabledChannels:      4,
			failedChannels:       6,
			autoDisabledChannels: 2,
			want:                 "outage",
		},
		{
			name:                 "no enabled channels",
			totalChannels:        3,
			autoDisabledChannels: 1,
			failedChannels:       1,
			want:                 "outage",
		},
		{
			name: "no channels",
			want: "unknown",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := deriveServiceStatus(
				tt.totalChannels,
				tt.enabledChannels,
				tt.healthyChannels,
				tt.failedChannels,
				tt.staleChannels,
				tt.autoDisabledChannels,
			)
			if got != tt.want {
				t.Fatalf("deriveServiceStatus() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestClassifyChannelServiceMapsAdvertisedFamilies(t *testing.T) {
	tests := []struct {
		name         string
		channelType  int
		wantKey      string
		wantName     string
		wantCategory string
	}{
		{name: "openai", channelType: constant.ChannelTypeOpenAI, wantKey: "openai", wantName: "GPT", wantCategory: "llm"},
		{name: "anthropic", channelType: constant.ChannelTypeAnthropic, wantKey: "claude", wantName: "Claude", wantCategory: "llm"},
		{name: "xai", channelType: constant.ChannelTypeXai, wantKey: "xai", wantName: "Grok", wantCategory: "llm"},
		{name: "grok build", channelType: constant.ChannelTypeGrokBuild, wantKey: "xai", wantName: "Grok", wantCategory: "llm"},
		{name: "deepseek", channelType: constant.ChannelTypeDeepSeek, wantKey: "deepseek", wantName: "DeepSeek", wantCategory: "llm"},
		{name: "zhipu", channelType: constant.ChannelTypeZhipu, wantKey: "zhipu", wantName: "GLM", wantCategory: "llm"},
		{name: "zhipu v4", channelType: constant.ChannelTypeZhipu_v4, wantKey: "zhipu", wantName: "GLM", wantCategory: "llm"},
		{name: "gemini stays unclassified", channelType: constant.ChannelTypeGemini},
		{name: "openrouter stays unclassified", channelType: constant.ChannelTypeOpenRouter},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			key, name, category := classifyChannelService(&model.Channel{Type: tt.channelType})
			if key != tt.wantKey || name != tt.wantName || category != tt.wantCategory {
				t.Fatalf("classifyChannelService(%d) = (%q, %q, %q), want (%q, %q, %q)",
					tt.channelType, key, name, category, tt.wantKey, tt.wantName, tt.wantCategory)
			}
		})
	}

	key, name, category := classifyChannelService(nil)
	if key != "" || name != "" || category != "" {
		t.Fatalf("classifyChannelService(nil) = (%q, %q, %q), want empty", key, name, category)
	}
}

func TestClassifyModelServiceMapsAdvertisedFamilies(t *testing.T) {
	tests := []struct {
		modelName string
		want      string
	}{
		{modelName: "gpt-5.5", want: "openai"},
		{modelName: "claude-sonnet-4.6", want: "claude"},
		{modelName: "grok-4.6", want: "xai"},
		{modelName: "deepseek-v4-pro", want: "deepseek"},
		{modelName: "glm-5.2", want: "zhipu"},
		{modelName: "chatglm-4", want: "zhipu"},
		{modelName: "gemini-2.5-pro", want: ""},
		{modelName: "   ", want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.modelName, func(t *testing.T) {
			if got := classifyModelService(tt.modelName); got != tt.want {
				t.Fatalf("classifyModelService(%q) = %q, want %q", tt.modelName, got, tt.want)
			}
		})
	}
}

func TestStatusCenterFamiliesAreDataDrivenFromChannels(t *testing.T) {
	channels := []*model.Channel{
		{Type: constant.ChannelTypeOpenAI},
		{Type: constant.ChannelTypeAnthropic},
		{Type: constant.ChannelTypeGemini},
		{Type: constant.ChannelTypeOpenRouter},
		{Type: constant.ChannelTypeDeepSeek},
	}

	got := map[string]string{}
	for _, channel := range channels {
		key, name, _ := classifyChannelService(channel)
		if key == "" {
			continue
		}
		got[key] = name
	}

	if _, ok := got["xai"]; ok {
		t.Fatalf("xai family appeared without matching channels: %#v", got)
	}
	if _, ok := got["zhipu"]; ok {
		t.Fatalf("zhipu family appeared without matching channels: %#v", got)
	}
	if _, ok := got["gemini"]; ok {
		t.Fatalf("gemini family must stay absent: %#v", got)
	}
	if got["openai"] != "GPT" || got["claude"] != "Claude" || got["deepseek"] != "DeepSeek" {
		t.Fatalf("unexpected classified families: %#v", got)
	}
	if len(got) != 3 {
		t.Fatalf("classified %d families, want 3: %#v", len(got), got)
	}
}

func TestServiceNameAndCategoryFromStatusKey(t *testing.T) {
	tests := []struct {
		key          string
		wantName     string
		wantCategory string
	}{
		{key: "openai", wantName: "GPT", wantCategory: "llm"},
		{key: "claude", wantName: "Claude", wantCategory: "llm"},
		{key: "xai", wantName: "Grok", wantCategory: "llm"},
		{key: "deepseek", wantName: "DeepSeek", wantCategory: "llm"},
		{key: "zhipu", wantName: "GLM", wantCategory: "llm"},
		{key: "gemini", wantName: "Gemini", wantCategory: "llm"},
		{key: "unknown_vendor", wantName: "Unknown Vendor", wantCategory: "other"},
	}

	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			if got := serviceNameFromKey(tt.key); got != tt.wantName {
				t.Fatalf("serviceNameFromKey(%q) = %q, want %q", tt.key, got, tt.wantName)
			}
			if got := classifyCategoryFromKey(tt.key); got != tt.wantCategory {
				t.Fatalf("classifyCategoryFromKey(%q) = %q, want %q", tt.key, got, tt.wantCategory)
			}
		})
	}
}
