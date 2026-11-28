package service

import (
	"crypto/ed25519"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestSkillHubDedicatedReleaseSignature(t *testing.T) {
	h := skillHubFixture(t)
	seed := make([]byte, 32)
	seed[0] = 19
	private := ed25519.NewKeyFromSeed(seed)
	keyFile := filepath.Join(t.TempDir(), "skillhub.key")
	require.NoError(t, os.WriteFile(keyFile, []byte(base64.StdEncoding.EncodeToString(seed)), 0o600))
	t.Setenv("BEEFTV_SKILLHUB_SIGNING_KEY_FILE", keyFile)
	t.Setenv("BEEFTV_SKILLHUB_SIGNING_KEY", "")
	original := officialSkillHubReleases()[0]
	signed, e := h.Release(original.SkillID, original.ReleaseID)
	require.NoError(t, e)
	require.NotNil(t, signed.Attestation)
	payload, e := base64.StdEncoding.DecodeString(signed.Attestation.Payload)
	require.NoError(t, e)
	signature, e := base64.StdEncoding.DecodeString(signed.Attestation.Signature)
	require.NoError(t, e)
	require.True(t, ed25519.Verify(private.Public().(ed25519.PublicKey), payload, signature))
	var decoded SkillHubReleaseView
	require.NoError(t, common.Unmarshal(payload, &decoded))
	require.Nil(t, decoded.Attestation)
	require.Equal(t, original, decoded)
	payload[0] ^= 1
	require.False(t, ed25519.Verify(private.Public().(ed25519.PublicKey), payload, signature))
	trust, e := h.Trust()
	require.NoError(t, e)
	require.Equal(t, "beeftv.skillhub.release.v1", trust["purpose"])
	require.Len(t, trust["keys"], 1)
	require.NoError(t, os.WriteFile(keyFile, []byte("invalid-key"), 0o600))
	_, e = h.Release(original.SkillID, original.ReleaseID)
	require.Error(t, e)
}

func TestSkillHubStarterSourceURLFollowsWebURL(t *testing.T) {
	t.Setenv("BEEFTV_SKILLHUB_WEB_URL", "")
	require.Equal(t, "https://beeftv.cn", officialSkillHubReleases()[0].SourceURL)

	t.Setenv("BEEFTV_SKILLHUB_WEB_URL", "https://beeftv.app/")
	releases := officialSkillHubReleases()
	require.Equal(t, "https://beeftv.app", releases[0].SourceURL)
	require.Equal(t, "builtin://beeftv/skills/novel-to-manju-agent", releases[3].SourceURL)
}
