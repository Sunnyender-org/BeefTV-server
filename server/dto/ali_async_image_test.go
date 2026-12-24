package dto

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNormalizeAliAsyncImage(t *testing.T) {
	t.Run("defaults prompt_extend to false and omits thinking/mode", func(t *testing.T) {
		req := ImageRequest{
			Model:  "dashscope-image-sample",
			Prompt: "a ceramic tea bowl on dark linen",
			Size:   "1024x1024",
		}
		sel, err := req.NormalizeAliAsyncImage()
		require.NoError(t, err)
		require.Equal(t, "1K", sel.Tier)
		require.Equal(t, "1024*1024", sel.DashScopeSize)
		require.Equal(t, 1, sel.N)
		require.False(t, sel.PromptExtend)
		require.Equal(t, "", sel.PromptExtendMode)
		require.Nil(t, sel.EnableThinking)
		require.False(t, sel.ForceRGBA)
		require.False(t, sel.ConsistentEdit)
	})

	t.Run("area threshold splits 1K and 2K cleanly at 2,250,000 pixels", func(t *testing.T) {
		req1k := ImageRequest{Model: "dashscope-image-sample", Prompt: "cat", Size: "1500x1500"}
		sel1k, err := req1k.NormalizeAliAsyncImage()
		require.NoError(t, err)
		require.Equal(t, "1K", sel1k.Tier)
		require.Equal(t, "1500*1500", sel1k.DashScopeSize)

		req2k := ImageRequest{Model: "dashscope-image-sample", Prompt: "cat", Size: "1500*1501"}
		sel2k, err := req2k.NormalizeAliAsyncImage()
		require.NoError(t, err)
		require.Equal(t, "2K", sel2k.Tier)
		require.Equal(t, "1500*1501", sel2k.DashScopeSize)

		reqAuto := ImageRequest{Model: "dashscope-image-sample", Prompt: "cat", Size: "auto"}
		selAuto, err := reqAuto.NormalizeAliAsyncImage()
		require.NoError(t, err)
		require.Equal(t, "1K", selAuto.Tier)
		require.Equal(t, "1024*1024", selAuto.DashScopeSize)

		reqOmitted := ImageRequest{Model: "dashscope-image-sample", Prompt: "cat"}
		selOmitted, err := reqOmitted.NormalizeAliAsyncImage()
		require.NoError(t, err)
		require.Equal(t, "1K", selOmitted.Tier)
		require.Equal(t, "1024*1024", selOmitted.DashScopeSize)

		reqQ1K := ImageRequest{Model: "dashscope-image-sample", Prompt: "cat", Quality: "1K"}
		selQ1K, err := reqQ1K.NormalizeAliAsyncImage()
		require.NoError(t, err)
		require.Equal(t, "1K", selQ1K.Tier)
		require.Equal(t, "1024*1024", selQ1K.DashScopeSize)

		reqQ2K := ImageRequest{Model: "dashscope-image-sample", Prompt: "cat", Quality: "2K"}
		selQ2K, err := reqQ2K.NormalizeAliAsyncImage()
		require.NoError(t, err)
		require.Equal(t, "2K", selQ2K.Tier)
		require.Equal(t, "2048*2048", selQ2K.DashScopeSize)
	})

	t.Run("rejects invalid size area and aspect ratio", func(t *testing.T) {
		for _, bad := range []string{"256x256", "3000x3000", "2000x200", "badsize"} {
			req := ImageRequest{Model: "dashscope-image-sample", Prompt: "cat", Size: bad}
			_, err := req.NormalizeAliAsyncImage()
			require.Error(t, err, "expected error for size=%s", bad)
		}
	})

	t.Run("enables agent rewrite with explicit thinking and defaults thinking false", func(t *testing.T) {
		reqDefault := ImageRequest{
			Model:  "dashscope-image-sample",
			Prompt: "storyboard",
			Extra: map[string]json.RawMessage{
				"prompt_extend":      json.RawMessage(`true`),
				"prompt_extend_mode": json.RawMessage(`"agent"`),
			},
		}
		selDefault, err := reqDefault.NormalizeAliAsyncImage()
		require.NoError(t, err)
		require.True(t, selDefault.PromptExtend)
		require.Equal(t, "agent", selDefault.PromptExtendMode)
		require.NotNil(t, selDefault.EnableThinking)
		require.False(t, *selDefault.EnableThinking)

		reqThink := ImageRequest{
			Model:  "dashscope-image-sample",
			Prompt: "storyboard",
			Extra: map[string]json.RawMessage{
				"prompt_extend":      json.RawMessage(`true`),
				"prompt_extend_mode": json.RawMessage(`"agent"`),
				"enable_thinking":    json.RawMessage(`true`),
			},
		}
		selThink, err := reqThink.NormalizeAliAsyncImage()
		require.NoError(t, err)
		require.NotNil(t, selThink.EnableThinking)
		require.True(t, *selThink.EnableThinking)
	})

	t.Run("enforces consistent_edit and transparent/force_rgba mutual exclusion", func(t *testing.T) {
		reqNoRef := ImageRequest{
			Model:  "dashscope-image-sample",
			Prompt: "change jacket color",
			Extra:  map[string]json.RawMessage{"consistent_edit": json.RawMessage(`true`)},
		}
		_, err := reqNoRef.NormalizeAliAsyncImage()
		require.Error(t, err)

		reqConflictBg := ImageRequest{
			Model:      "dashscope-image-sample",
			Prompt:     "change jacket color",
			Image:      json.RawMessage(`"https://example.com/a.png"`),
			Background: json.RawMessage(`"transparent"`),
			Extra:      map[string]json.RawMessage{"consistent_edit": json.RawMessage(`true`)},
		}
		_, err = reqConflictBg.NormalizeAliAsyncImage()
		require.Error(t, err)

		reqConflictFlag := ImageRequest{
			Model:  "dashscope-image-sample",
			Prompt: "change jacket color",
			Image:  json.RawMessage(`"https://example.com/a.png"`),
			Extra: map[string]json.RawMessage{
				"consistent_edit": json.RawMessage(`true`),
				"force_rgba":      json.RawMessage(`true`),
			},
		}
		_, err = reqConflictFlag.NormalizeAliAsyncImage()
		require.Error(t, err)

		reqValidEdit := ImageRequest{
			Model:  "dashscope-image-sample",
			Prompt: "change jacket color",
			Image:  json.RawMessage(`"https://example.com/a.png"`),
			Extra:  map[string]json.RawMessage{"consistent_edit": json.RawMessage(`true`)},
		}
		sel, err := reqValidEdit.NormalizeAliAsyncImage()
		require.NoError(t, err)
		require.True(t, sel.ConsistentEdit)
		require.False(t, sel.ForceRGBA)
	})

	t.Run("rejects >10 refs, >6 outputs, mask, stream, non-png format, long negative_prompt, and bad seed", func(t *testing.T) {
		refs11 := `["https://e.com/1.png","https://e.com/2.png","https://e.com/3.png","https://e.com/4.png","https://e.com/5.png","https://e.com/6.png","https://e.com/7.png","https://e.com/8.png","https://e.com/9.png","https://e.com/10.png","https://e.com/11.png"]`
		_, err := (&ImageRequest{Model: "m", Prompt: "x", Images: json.RawMessage(refs11)}).NormalizeAliAsyncImage()
		require.Error(t, err)

		seven := uint(7)
		_, err = (&ImageRequest{Model: "m", Prompt: "x", N: &seven}).NormalizeAliAsyncImage()
		require.Error(t, err)

		_, err = (&ImageRequest{Model: "m", Prompt: "x", Mask: json.RawMessage(`"https://e.com/m.png"`)}).NormalizeAliAsyncImage()
		require.Error(t, err)

		stream := true
		_, err = (&ImageRequest{Model: "m", Prompt: "x", Stream: &stream}).NormalizeAliAsyncImage()
		require.Error(t, err)

		_, err = (&ImageRequest{Model: "m", Prompt: "x", OutputFormat: json.RawMessage(`"jpeg"`)}).NormalizeAliAsyncImage()
		require.Error(t, err)

		_, err = (&ImageRequest{Model: "m", Prompt: "x", ResponseFormat: "b64_json"}).NormalizeAliAsyncImage()
		require.Error(t, err)

		longNeg := `"` + strings.Repeat("a", 501) + `"`
		_, err = (&ImageRequest{Model: "m", Prompt: "x", Extra: map[string]json.RawMessage{"negative_prompt": json.RawMessage(longNeg)}}).NormalizeAliAsyncImage()
		require.Error(t, err)

		_, err = (&ImageRequest{Model: "m", Prompt: "x", Extra: map[string]json.RawMessage{"seed": json.RawMessage(`-1`)}}).NormalizeAliAsyncImage()
		require.Error(t, err)

		_, err = (&ImageRequest{Model: "m", Prompt: "x", Extra: map[string]json.RawMessage{"unknown_flag": json.RawMessage(`true`)}}).NormalizeAliAsyncImage()
		require.Error(t, err)
	})
}
