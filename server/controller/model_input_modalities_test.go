package controller

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/QuantumNous/new-api/dto"
)

func TestDeclaredModelInputModalities(t *testing.T) {
	tests := []struct {
		model string
		want  []string
	}{
		{model: "deepseek-v4-pro", want: []string{"text"}},
		{model: "deepseek-v4.1-flash", want: []string{"text", "image"}},
		{model: "glm-5.3-flash", want: []string{"text", "image", "video"}},
		{model: "glm-5.4", want: []string{"text", "image", "video"}},
		{model: "kimi-k3.1-pro", want: []string{"text", "image", "video"}},
		{model: "kimi-k3.2-flash", want: []string{"text", "image", "video"}},
		{model: "minimax-m4", want: []string{"text", "image", "video"}},
		{model: "qwen3.8-omni-flash", want: []string{"text", "image", "audio", "video"}},
		{model: "coze-2-2-turbo", want: []string{"text", "image", "audio", "video"}},
		{model: "coze-2-2-turbo-261215", want: []string{"text", "image", "audio", "video"}},
		{model: "wand-vega-vl-1.0-lite", want: []string{"text", "image"}},
		{model: "wand-vega-vl-1.0-flash", want: []string{"text", "image", "audio", "video"}},
		{model: "wand-vega-vl-1.0-pro", want: []string{"text", "image", "audio", "video"}},
		{model: "gemini-3.1-pro", want: []string{"text", "image", "audio", "video"}},
		{model: "gemini-3.8-flash", want: []string{"text", "image", "audio", "video"}},
		{model: "unknown-text-model", want: nil},
	}

	for _, tc := range tests {
		t.Run(tc.model, func(t *testing.T) {
			entry := dto.OpenAIModels{Id: tc.model}
			applyDeclaredModelInputModalities(&entry)
			require.Equal(t, tc.want, entry.InputModalities)
		})
	}

	t.Run("does_not_override_explicit_modalities", func(t *testing.T) {
		entry := dto.OpenAIModels{
			Id:              "deepseek-v4.1-flash",
			InputModalities: []string{"text"},
		}
		applyDeclaredModelInputModalities(&entry)
		require.Equal(t, []string{"text"}, entry.InputModalities)
	})
}
