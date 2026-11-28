package controller

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func mediaGuardTestMeta(images int, encodedBytes int) *types.TokenCountMeta {
	files := make([]*types.FileMeta, 0, images)
	for i := 0; i < images; i++ {
		files = append(files, types.NewImageFileMeta(
			types.NewBase64FileSource(strings.Repeat("a", encodedBytes/images), "image/png"),
			"high",
		))
	}
	return &types.TokenCountMeta{Files: files}
}

func mediaGuardTestConfig() common.RelayIngressLimitConfig {
	return common.RelayIngressLimitConfig{
		MediaLimitEnabled: true,
		MediaSoftImages:   32,
		MediaHardImages:   64,
		MediaSoftSizeMB:   48,
		MediaHardSizeMB:   96,
		MediaInflightMB:   192,
	}
}

func TestEnforceRelayMediaGuardRejectsBeforeBillingAndDisablesStreamError(t *testing.T) {
	previous := common.GetRelayIngressLimitConfig()
	common.SetRelayIngressLimitConfig(mediaGuardTestConfig())
	t.Cleanup(func() { common.SetRelayIngressLimitConfig(previous) })

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{ClientWantsStream: true, IsStream: true}
	release, apiErr := enforceRelayMediaGuard(c, info, mediaGuardTestMeta(65, 65*1024))

	require.Nil(t, release)
	require.NotNil(t, apiErr)
	require.Equal(t, 413, apiErr.StatusCode)
	require.Equal(t, types.ErrorCodeContextMediaLimitExceeded, apiErr.GetErrorCode())
	require.False(t, info.ClientWantsStream)
	require.False(t, info.IsStream)
	require.Equal(t, "new-conversation-recommended", c.Writer.Header().Get("X-BeefAPI-Context-Warning"))
}

func TestEnforceRelayMediaGuardAddsSoftWarningAndReleasesBudget(t *testing.T) {
	previous := common.GetRelayIngressLimitConfig()
	cfg := mediaGuardTestConfig()
	cfg.MediaInflightMB = 1
	common.SetRelayIngressLimitConfig(cfg)
	t.Cleanup(func() { common.SetRelayIngressLimitConfig(previous) })

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{}
	meta := mediaGuardTestMeta(32, 700*1024)
	release, apiErr := enforceRelayMediaGuard(c, info, meta)
	require.Nil(t, apiErr)
	require.NotNil(t, release)
	require.Equal(t, "new-conversation-recommended", c.Writer.Header().Get("X-BeefAPI-Context-Warning"))

	secondContext, _ := gin.CreateTestContext(httptest.NewRecorder())
	secondRelease, secondErr := enforceRelayMediaGuard(secondContext, &relaycommon.RelayInfo{}, meta)
	require.Nil(t, secondRelease)
	require.NotNil(t, secondErr)
	require.Equal(t, 429, secondErr.StatusCode)
	require.Equal(t, "2", secondContext.Writer.Header().Get("Retry-After"))

	release()
	thirdContext, _ := gin.CreateTestContext(httptest.NewRecorder())
	thirdRelease, thirdErr := enforceRelayMediaGuard(thirdContext, &relaycommon.RelayInfo{}, meta)
	require.Nil(t, thirdErr)
	require.NotNil(t, thirdRelease)
	thirdRelease()
}

func TestEnforceRelayMediaGuardCanBeDisabled(t *testing.T) {
	previous := common.GetRelayIngressLimitConfig()
	cfg := mediaGuardTestConfig()
	cfg.MediaLimitEnabled = false
	common.SetRelayIngressLimitConfig(cfg)
	t.Cleanup(func() { common.SetRelayIngressLimitConfig(previous) })

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	release, apiErr := enforceRelayMediaGuard(c, &relaycommon.RelayInfo{}, mediaGuardTestMeta(96, 1024))
	require.Nil(t, apiErr)
	require.NotNil(t, release)
	release()
	require.Empty(t, c.Writer.Header().Get("X-BeefAPI-Context-Warning"))
}
