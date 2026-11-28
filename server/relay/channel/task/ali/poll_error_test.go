package ali

import (
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
)

func TestWhatsTokenWanQueryErrorIsNotTaskFailure(t *testing.T) {
	for _, host := range []string{"https://whatstoken.ai", "https://dashscope.aliyuncs.com"} {
		result, err := (&TaskAdaptor{baseURL: host}).ParseTaskResult([]byte(`{"error":{"type":"permission_error","message":"The request failed because the input image may contain sensitive information."}}`))
		require.Nil(t, result)
		require.Error(t, err)
		if relaycommon.IsWhatsTokenBaseURL(host) {
			var queryError *relaycommon.WhatsTokenPollQueryError
			require.ErrorAs(t, err, &queryError)
			require.Equal(t, "permission_error", queryError.Type)
		}
	}
}
