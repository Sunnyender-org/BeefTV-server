package service

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"

	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/require"
)

// resetVideoCallbackKeyForTest clears the memoized key and returns a restore
// function, so one test can exercise several secret sources.
func resetVideoCallbackKeyForTest() func() {
	return SetVideoCallbackSigningKeyForTest("")
}

func TestVideoCallbackURLIsSignedAndVerifiable(t *testing.T) {
	t.Cleanup(resetVideoCallbackKeyForTest())
	t.Setenv(videoCallbackBaseURLEnv, "https://api.example.test/")
	t.Setenv(videoCallbackSecretEnv, "unit-test-callback-secret")
	t.Setenv(videoCallbackSecretFileEnv, "")
	resetVideoCallbackKeyForTest()

	callbackURL := VideoCallbackURL("task_abc123")
	prefix := "https://api.example.test" + VideoCallbackPath + "task_abc123?sig="
	require.True(t, strings.HasPrefix(callbackURL, prefix), callbackURL)

	signature := strings.TrimPrefix(callbackURL, prefix)
	require.True(t, VerifyVideoCallbackSignature("task_abc123", signature))
	// A signature is bound to one task, so a leaked URL cannot attach another.
	require.False(t, VerifyVideoCallbackSignature("task_abc124", signature))
	require.False(t, VerifyVideoCallbackSignature("task_abc123", signature+"x"))
	require.False(t, VerifyVideoCallbackSignature("task_abc123", ""))
	require.False(t, VerifyVideoCallbackSignature("", signature))
}

func TestVideoCallbackURLFallsBackToServerAddress(t *testing.T) {
	t.Cleanup(resetVideoCallbackKeyForTest())
	t.Setenv(videoCallbackBaseURLEnv, "")
	t.Setenv(videoCallbackSecretEnv, "unit-test-callback-secret")
	t.Setenv(videoCallbackSecretFileEnv, "")
	resetVideoCallbackKeyForTest()

	previous := system_setting.ServerAddress
	system_setting.ServerAddress = "https://beefapi.test/"
	t.Cleanup(func() { system_setting.ServerAddress = previous })

	callbackURL := VideoCallbackURL("task_fallback")
	require.True(t, strings.HasPrefix(callbackURL, "https://beefapi.test"+VideoCallbackPath+"task_fallback?sig="), callbackURL)
}

func TestVideoCallbackURLRequiresABaseURL(t *testing.T) {
	t.Cleanup(resetVideoCallbackKeyForTest())
	t.Setenv(videoCallbackBaseURLEnv, "")
	t.Setenv(videoCallbackSecretEnv, "unit-test-callback-secret")
	t.Setenv(videoCallbackSecretFileEnv, "")
	resetVideoCallbackKeyForTest()

	previous := system_setting.ServerAddress
	system_setting.ServerAddress = ""
	t.Cleanup(func() { system_setting.ServerAddress = previous })

	// No reachable origin means no usable URL: callers must not send a broken one.
	require.Empty(t, VideoCallbackURL("task_none"))
	require.Empty(t, VideoCallbackURL(""))
}

func TestVideoCallbackKeyFallsBackToAConfiguredCryptoSecret(t *testing.T) {
	t.Cleanup(resetVideoCallbackKeyForTest())
	t.Setenv(videoCallbackBaseURLEnv, "https://api.example.test")
	t.Setenv(videoCallbackSecretEnv, "")
	t.Setenv(videoCallbackSecretFileEnv, "")
	resetVideoCallbackKeyForTest()
	previousConfigured := common.CryptoSecretConfigured
	common.CryptoSecretConfigured = true
	t.Cleanup(func() { common.CryptoSecretConfigured = previousConfigured })

	// The recovery path stays enabled on a deployment that forgot the dedicated
	// secret but did configure a real one.
	first := SignVideoCallbackTaskID("task_derived")
	require.NotEmpty(t, first)
	require.True(t, VerifyVideoCallbackSignature("task_derived", first))
}

func TestVideoCallbackURLRefusesAnUnstableSigningKey(t *testing.T) {
	t.Cleanup(resetVideoCallbackKeyForTest())
	t.Setenv(videoCallbackBaseURLEnv, "https://api.example.test")
	t.Setenv(videoCallbackSecretEnv, "")
	t.Setenv(videoCallbackSecretFileEnv, "")
	resetVideoCallbackKeyForTest()
	previousConfigured := common.CryptoSecretConfigured
	common.CryptoSecretConfigured = false
	t.Cleanup(func() { common.CryptoSecretConfigured = previousConfigured })

	// Derived from a per-process random secret the URL would start failing
	// after a restart, stranding the task it promised to recover; refusing to
	// mint is the honest outcome.
	require.Empty(t, VideoCallbackURL("task_unstable"))
}

func TestVideoBatchItemPayloadPointsEveryPositionAtItsOwnTask(t *testing.T) {
	t.Cleanup(resetVideoCallbackKeyForTest())
	t.Setenv(videoCallbackBaseURLEnv, "https://callback.example.test")
	t.Setenv(videoCallbackSecretEnv, "unit-test-callback-secret")
	t.Setenv(videoCallbackSecretFileEnv, "")
	resetVideoCallbackKeyForTest()

	first := VideoCallbackURL("task_pos0")
	second := VideoCallbackURL("task_pos1")
	require.NotEmpty(t, first)
	require.NotEqual(t, first, second)
	frozen := []byte(`{"model":"seedance-2.0-mini","prompt":"p","callback_url":"` + first + `"}`)

	// The batch replays one frozen body per position; each position is its own
	// provider task, so the signed URL has to move with it.
	require.JSONEq(t, string(frozen), string(VideoBatchItemPayload(frozen, "task_pos0")))
	patched := string(VideoBatchItemPayload(frozen, "task_pos1"))
	require.Contains(t, patched, second)
	require.NotContains(t, patched, first)
	require.Contains(t, patched, `"prompt":"p"`, "the rest of the frozen body is preserved")

	// A caller-provided callback belongs to the caller.
	own := []byte(`{"model":"m","callback_url":"https://client.example/cb"}`)
	require.Equal(t, string(own), string(VideoBatchItemPayload(own, "task_pos2")))

	// Anything we cannot rewrite stays as it was.
	require.Equal(t, "not json", string(VideoBatchItemPayload([]byte("not json"), "task_pos3")))
	require.Empty(t, VideoBatchItemPayload(nil, "task_pos4"))
}
