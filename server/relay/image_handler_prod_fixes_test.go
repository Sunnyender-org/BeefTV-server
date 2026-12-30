package relay

import (
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
)

func TestValidateImageReferenceURLSchemes(t *testing.T) {
	t.Run("rejects local relative canvas-api path", func(t *testing.T) {
		slots := []relaycommon.ReferenceMediaSlot{
			{
				Kind:    "image",
				Ordinal: 1,
				URLs:    []string{"/canvas-api/image-presets/1bbd1d49-7443-444c-b66f-40c3f5b96db0/preview?v=1"},
			},
		}
		err := validateImageReferenceURLSchemes(slots)
		require.Error(t, err)
		require.Contains(t, err.Error(), "第 1 张参考图链接格式无效")
	})

	t.Run("rejects relative mask path with mask message", func(t *testing.T) {
		slots := []relaycommon.ReferenceMediaSlot{
			{Kind: "mask", Ordinal: 2, URLs: []string{"/local/mask.png"}},
		}
		err := validateImageReferenceURLSchemes(slots)
		require.Error(t, err)
		require.Contains(t, err.Error(), "第 2 张遮罩图链接格式无效")
	})

	t.Run("allows https, http, and data URIs", func(t *testing.T) {
		slots := []relaycommon.ReferenceMediaSlot{
			{Kind: "image", Ordinal: 1, URLs: []string{"https://beeftv-prod.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/abc"}},
			{Kind: "image", Ordinal: 2, URLs: []string{"http://example.com/a.png"}},
			{Kind: "image", Ordinal: 3, URLs: []string{"data:image/png;base64,iVBORw0KGgo="}},
		}
		require.NoError(t, validateImageReferenceURLSchemes(slots))
	})
}
