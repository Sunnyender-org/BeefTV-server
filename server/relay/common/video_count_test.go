package common

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRequestedVideoCountReadsTopLevelInteger(t *testing.T) {
	cases := []struct {
		name string
		raw  map[string]any
		want int
	}{
		{"absent body", nil, 1},
		{"absent field", map[string]any{"prompt": "cube"}, 1},
		{"one", map[string]any{"n": float64(1)}, 1},
		{"cap", map[string]any{"n": float64(MaxRequestedVideoCount)}, MaxRequestedVideoCount},
		{"two", map[string]any{"n": float64(2)}, 2},
		{"integer type", map[string]any{"n": 3}, 3},
		{"int64 type", map[string]any{"n": int64(2)}, 2},
		{"multipart text", map[string]any{"n": "2"}, 2},
		{"padded text", map[string]any{"n": " 2 "}, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := RequestedVideoCount(tc.raw)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestRequestedVideoCountRejectsNonIntegerAndOutOfRange(t *testing.T) {
	over := MaxRequestedVideoCount + 1
	cases := []struct {
		name string
		raw  map[string]any
	}{
		{"null", map[string]any{"n": nil}},
		{"boolean", map[string]any{"n": true}},
		{"zero", map[string]any{"n": float64(0)}},
		{"negative", map[string]any{"n": float64(-1)}},
		{"decimal", map[string]any{"n": 1.5}},
		{"decimal text", map[string]any{"n": "1.5"}},
		{"text", map[string]any{"n": "two"}},
		{"array", map[string]any{"n": []any{1}}},
		{"repeated form value", map[string]any{"n": []string{"1", "2"}}},
		{"over cap", map[string]any{"n": float64(over)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := RequestedVideoCount(tc.raw)
			require.EqualError(t, err, "n must be an integer between 1 and 4")
		})
	}
}

func TestRequestedVideoCountRejectsNestedCount(t *testing.T) {
	_, err := RequestedVideoCount(map[string]any{"prompt": "cube", "metadata": map[string]any{"n": float64(2)}})
	require.EqualError(t, err, "n must be declared at the top level")
}

// The compatibility policy: a caller's conventional vocabulary is accepted (and
// either honoured through an alias or ignored), while a name we cannot place
// still fails — silently accepting a typo would produce a different video.
func TestVideoCompatVocabulary(t *testing.T) {
	for _, field := range []string{
		"style", "negative_prompt", "guidance_scale", "num_frames", "webhook_url",
		"response_format", "user", "width", "height", "fps", "quality_level",
	} {
		require.True(t, IsVideoCompatDecoration(field), field)
	}
	for _, field := range []string{"prompt", "resolution", "seconds", "resoluton", "aspect_ratio"} {
		require.False(t, IsVideoCompatDecoration(field), field)
	}

	require.Equal(t, "ratio", NormalizeVideoAlias("aspect_ratio"))
	require.Equal(t, "duration", NormalizeVideoAlias("duration_seconds"))
	require.Equal(t, "prompt", NormalizeVideoAlias("prompt"))

	// Aliases are honoured, not dropped.
	value, ok := FirstVideoField(map[string]any{"aspect_ratio": "9:16"}, nil, "ratio")
	require.True(t, ok)
	require.Equal(t, "9:16", value)
	value, ok = FirstVideoField(map[string]any{"ratio": "1:1", "aspect_ratio": "9:16"}, nil, "ratio")
	require.True(t, ok)
	require.Equal(t, "1:1", value, "the canonical spelling wins when both are present")
}
