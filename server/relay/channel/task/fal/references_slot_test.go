package fal

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestBuildH3ReferencesSlotNumberingMatchesAllImagesOrder(t *testing.T) {
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
	spec.ID = ratio_setting.FalH3MaxModel
	spec.Images.MaxBytes = 32 // tiny limit so oversized reference data URL triggers validateImage

	okFrame := "data:image/png;base64,iVBORw0KGgo="
	okLast := "data:image/png;base64,iVBORw0KGg=="
	oversizedRef := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte(strings.Repeat("a", 64)))

	cases := []struct {
		name        string
		raw         map[string]any
		wantOrdinal int
	}{
		{
			name: "legacy first_frame + reference_image_urls",
			raw: map[string]any{
				"first_frame":          okFrame,
				"reference_image_urls": []any{oversizedRef},
			},
			wantOrdinal: 2,
		},
		{
			name: "canonical interleaved [first_frame, reference_image, last_frame]",
			raw: map[string]any{
				"content": []any{
					map[string]any{"type": "image_url", "role": "first_frame", "image_url": map[string]any{"url": okFrame}},
					map[string]any{"type": "image_url", "role": "reference_image", "image_url": map[string]any{"url": oversizedRef}},
					map[string]any{"type": "image_url", "role": "last_frame", "image_url": map[string]any{"url": okLast}},
				},
			},
			wantOrdinal: 2,
		},
		{
			name: "canonical [reference_image, first_frame]",
			raw: map[string]any{
				"content": []any{
					map[string]any{"type": "image_url", "role": "reference_image", "image_url": map[string]any{"url": oversizedRef}},
					map[string]any{"type": "image_url", "role": "first_frame", "image_url": map[string]any{"url": okFrame}},
				},
			},
			wantOrdinal: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)

			orderedImages := relaycommon.OrderedVideoReferenceImages(tc.raw)
			require.NoError(t, normalizeH3Content(tc.raw, spec))

			plan := &submitPlan{Duration: 5, Resolution: "768p"}
			err := buildH3References(c, tc.raw, map[string]any{}, plan, spec, orderedImages)
			require.Error(t, err)

			var prepErr *relaycommon.ReferenceAssetPrepError
			require.ErrorAs(t, err, &prepErr)
			require.Equal(t, "image", prepErr.Kind)
			require.Equal(t, tc.wantOrdinal, prepErr.Ordinal)
			require.Equal(t, "reference_image", prepErr.Role)
		})
	}
}
