package dto

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestOnlineExperienceTaskSubmitRequestPreservesExplicitZeroAndFalse(t *testing.T) {
	payload := []byte(`{
		"operation":"generate",
		"model":"gpt-image-2",
		"group":"member",
		"prompt":"draw a durable task",
		"n":0,
		"watermark":false,
		"output_compression":0
	}`)

	var request OnlineExperienceTaskSubmitRequest
	require.NoError(t, common.Unmarshal(payload, &request))
	require.NotNil(t, request.N)
	require.Zero(t, *request.N)
	require.NotNil(t, request.Watermark)
	require.False(t, *request.Watermark)
	require.NotNil(t, request.OutputCompression)
	require.Zero(t, *request.OutputCompression)

	roundTrip, err := common.Marshal(request)
	require.NoError(t, err)
	require.Contains(t, string(roundTrip), `"n":0`)
	require.Contains(t, string(roundTrip), `"watermark":false`)
	require.Contains(t, string(roundTrip), `"output_compression":0`)
}

func TestOnlineExperienceTaskSubmitRequestPreservesVideoZeroSeconds(t *testing.T) {
	payload := []byte(`{
		"operation":"text2video",
		"model":"online-ws-video",
		"prompt":"a clip",
		"seconds":0,
		"input_seconds":0
	}`)
	var request OnlineExperienceTaskSubmitRequest
	require.NoError(t, common.Unmarshal(payload, &request))
	require.NotNil(t, request.Seconds)
	require.Zero(t, *request.Seconds)
	require.NotNil(t, request.InputSeconds)
	require.Zero(t, *request.InputSeconds)
	roundTrip, err := common.Marshal(request)
	require.NoError(t, err)
	require.Contains(t, string(roundTrip), `"seconds":0`)
	require.Contains(t, string(roundTrip), `"input_seconds":0`)
}
