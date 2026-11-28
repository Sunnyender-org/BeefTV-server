package relay

import (
	"testing"

	appconstant "github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestIsWebSearchChannelTypeSupportedIsFailClosed(t *testing.T) {
	require.True(t, IsWebSearchChannelTypeSupported(appconstant.ChannelTypeOpenAI))
	require.True(t, IsWebSearchChannelTypeSupported(appconstant.ChannelTypeCodex))
	require.False(t, IsWebSearchChannelTypeSupported(appconstant.ChannelTypeAzure))
	require.False(t, IsWebSearchChannelTypeSupported(appconstant.ChannelTypeCustom))
	require.False(t, IsWebSearchChannelTypeSupported(appconstant.ChannelTypeUnknown))
}

func TestBuildOpenAIWebSearchRequestBodyOnlyReplacesModel(t *testing.T) {
	input := []byte(`{
		"id":"session-1",
		"model":"gpt-5.6-sol",
		"commands":{"search_query":[{"q":"today"}]},
		"settings":{"external_web_access":true},
		"future_field":{"enabled":false,"count":0}
	}`)

	output, err := buildOpenAIWebSearchRequestBody(input, "mapped-gpt-5.6-sol")

	require.NoError(t, err)
	require.Equal(t, "mapped-gpt-5.6-sol", gjson.GetBytes(output, "model").String())
	require.Equal(t, "today", gjson.GetBytes(output, "commands.search_query.0.q").String())
	require.True(t, gjson.GetBytes(output, "settings.external_web_access").Bool())
	require.True(t, gjson.GetBytes(output, "future_field.enabled").Exists())
	require.False(t, gjson.GetBytes(output, "future_field.enabled").Bool())
	require.True(t, gjson.GetBytes(output, "future_field.count").Exists())
	require.Zero(t, gjson.GetBytes(output, "future_field.count").Int())
}
