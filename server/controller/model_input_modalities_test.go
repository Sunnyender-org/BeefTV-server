package controller

import (
	"encoding/json"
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

func TestDeclaredModelMediaReviewSupport(t *testing.T) {
	for _, id := range []string{"kimi-k3.2-flash", "kimi-k3-2-flash-261221", " KIMI-K3.2-FLASH "} {
		t.Run(id, func(t *testing.T) {
			entry := dto.OpenAIModels{Id: id}
			applyDeclaredModelInputModalities(&entry)
			applyDeclaredModelMediaReviewSupport(&entry)
			require.Equal(t, []string{"text", "image", "video"}, entry.InputModalities)
			require.NotNil(t, entry.SupportsMediaReview)
			require.False(t, *entry.SupportsMediaReview)
		})
	}

	for _, id := range []string{"qwen3.8-omni-flash", "coze-2-2-turbo-261215", "glm-5.3-flash", "kimi-k3.1-pro", "unknown-text-model"} {
		t.Run("eligible_"+id, func(t *testing.T) {
			entry := dto.OpenAIModels{Id: id}
			applyDeclaredModelMediaReviewSupport(&entry)
			require.Nil(t, entry.SupportsMediaReview)
		})
	}

	t.Run("does_not_override_explicit_flag", func(t *testing.T) {
		allowed := true
		entry := dto.OpenAIModels{
			Id:                  "kimi-k3.2-flash",
			SupportsMediaReview: &allowed,
		}
		applyDeclaredModelMediaReviewSupport(&entry)
		require.NotNil(t, entry.SupportsMediaReview)
		require.True(t, *entry.SupportsMediaReview)
	})

	t.Run("wire_json_serializes_false_and_omits_nil", func(t *testing.T) {
		kimi := dto.OpenAIModels{Id: "kimi-k3.2-flash"}
		applyDeclaredModelInputModalities(&kimi)
		applyDeclaredModelMediaReviewSupport(&kimi)
		kimiJSON, err := json.Marshal(kimi)
		require.NoError(t, err)
		require.Contains(t, string(kimiJSON), `"supports_media_review":false`)

		omni := dto.OpenAIModels{Id: "qwen3.8-omni-flash"}
		applyDeclaredModelInputModalities(&omni)
		applyDeclaredModelMediaReviewSupport(&omni)
		omniJSON, err := json.Marshal(omni)
		require.NoError(t, err)
		require.NotContains(t, string(omniJSON), `"supports_media_review"`)
	})
}
