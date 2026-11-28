package dto

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestOpenAIResponsesTokenMetaIncludesTopLevelAndNestedImages(t *testing.T) {
	payload := `{
		"model":"gpt-test",
		"input":[
			{"type":"input_image","image_url":"data:image/png;base64,aaaa","detail":"high"},
			{"type":"message","role":"user","content":[
				{"type":"input_text","text":"hello"},
				{"type":"input_image","image_url":"data:image/jpeg;base64,bbbb"}
			]}
		]
	}`
	var request OpenAIResponsesRequest
	require.NoError(t, common.Unmarshal([]byte(payload), &request))

	meta := request.GetTokenCountMeta()
	require.Len(t, meta.Files, 2)
	require.Equal(t, "high", meta.Files[0].Detail)
	require.Contains(t, meta.CombineText, "hello")
}

func TestOpenAIResponsesCompactionTokenMetaIncludesImages(t *testing.T) {
	request := OpenAIResponsesCompactionRequest{
		Input: []byte(`[{"type":"input_image","image_url":"data:image/png;base64,` + strings.Repeat("a", 1024) + `"}]`),
	}
	meta := request.GetTokenCountMeta()
	require.Len(t, meta.Files, 1)
	require.Equal(t, "data:image/png;base64,"+strings.Repeat("a", 1024), meta.Files[0].Source.GetRawData())
}
