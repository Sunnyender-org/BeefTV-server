package dto

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestWandMultimodalInputSurvivesConversionAndEstimation(t *testing.T) {
	body := `{"model":"wand-vega-vl-1.0-flash","thinking_enabled":false,"temperature":0,"messages":[{"role":"user","content":[{"type":"text","text":"describe"},{"type":"video_url","video_url":{"url":"https://media.example/a.mp4"}},{"type":"input_audio","input_audio":{"url":"https://media.example/a.wav"}},{"type":"file","file":{"file_url":"https://media.example/a.pdf"}},{"type":"file","file":{"file_name":"a.pdf","file_data":"data:application/pdf;base64,YQ=="}}]}]}`
	var request GeneralOpenAIRequest
	require.NoError(t, common.Unmarshal([]byte(body), &request))
	meta := request.GetTokenCountMeta()
	require.Len(t, meta.Files, 4)
	require.Equal(t, []types.FileType{types.FileTypeVideo, types.FileTypeAudio, types.FileTypeFile, types.FileTypeFile}, []types.FileType{meta.Files[0].FileType, meta.Files[1].FileType, meta.Files[2].FileType, meta.Files[3].FileType})
	encoded, err := common.Marshal(request)
	require.NoError(t, err)
	var original, got map[string]any
	require.NoError(t, common.Unmarshal([]byte(body), &original))
	require.NoError(t, common.Unmarshal(encoded, &got))
	require.Equal(t, original["messages"], got["messages"], "estimation must not rewrite or drop raw media fields")
	require.Equal(t, false, got["thinking_enabled"])
	require.Equal(t, float64(0), got["temperature"])
	file := request.Messages[0].ParseContent()[4].GetFile()
	require.Equal(t, "a.pdf", file.FileName)
}
