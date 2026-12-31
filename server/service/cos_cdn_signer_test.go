package service

import (
	"bytes"
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"
)

func TestCOSCDNSignerOfficialTypeDVector(t *testing.T) {
	// Official Tencent Cloud CDN Type D documentation test vector:
	// MD5("dimtm5evg50ijsx2hvuwyfoiu65" + "/test.jpg" + "1582791032") == "900a5049aa8ac1ab144527d9c2be4cea"
	signer, err := newCOSCDNSigner("https://CDN-Media.BeefTV.cn/", "dimtm5evg50ijsx2hvuwyfoiu65", nil, 0)
	require.NoError(t, err)
	signer.now = func() time.Time { return time.Unix(1582790132, 0) } // +900s = 1582791032

	got, matched, err := signer.Sign("test.jpg", 900*time.Second)
	require.NoError(t, err)
	require.True(t, matched)
	require.Equal(t, "https://cdn-media.beeftv.cn/test.jpg?sign=900a5049aa8ac1ab144527d9c2be4cea&t=1582791032", got)

	// With ValidDurationSeconds=900, CDN expires at t + 900 == now + ttl,
	// so passing ttl=900s yields t == now (1582791032 when now=1582791032).
	signerWithWindow, err := newCOSCDNSigner("https://cdn-media.beeftv.cn", "dimtm5evg50ijsx2hvuwyfoiu65", nil, 900)
	require.NoError(t, err)
	signerWithWindow.now = func() time.Time { return time.Unix(1582791032, 0) }

	gotWindow, matched, err := signerWithWindow.Sign("test.jpg", 900*time.Second)
	require.NoError(t, err)
	require.True(t, matched)
	require.Equal(t, "https://cdn-media.beeftv.cn/test.jpg?sign=900a5049aa8ac1ab144527d9c2be4cea&t=1582791032", gotWindow)

	// Shorter remaining lease TTL produces an earlier t so t + 900 == exact lease expiry.
	gotShort, matched, err := signerWithWindow.Sign("test.jpg", 120*time.Second)
	require.NoError(t, err)
	require.True(t, matched)
	u, err := url.Parse(gotShort)
	require.NoError(t, err)
	tVal, err := strconv.ParseInt(u.Query().Get("t"), 10, 64)
	require.NoError(t, err)
	require.Equal(t, int64(1582791032+120), tVal+900)
}

func TestCOSCDNEnvConfigValidationFailClosed(t *testing.T) {
	clearEnv := func() {
		for _, k := range []string{
			"COS_CDN_BASE_URL",
			"COS_CDN_SIGNING_KEY",
			"COS_CDN_SIGNING_KEY_FILE",
			"COS_CDN_KEY_PREFIXES",
			"COS_CDN_VALID_DURATION_SECONDS",
			"COS_OBJECT_BUCKET",
			"COS_VIDEO_BUCKET",
			"R2_DELIVERY_BASE_URL",
			"COS_DOMESTIC_TRANSFER_URL",
		} {
			t.Setenv(k, "")
		}
	}
	clearEnv()
	signer, err := loadCOSCDNSignerFromEnv()
	require.NoError(t, err)
	require.Nil(t, signer)

	// Verify server/.env.example leaves all COS_CDN_* empty so copying it boots cleanly.
	envExample, err := os.ReadFile(filepath.Join("..", ".env.example"))
	require.NoError(t, err)
	for _, line := range strings.Split(string(envExample), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "COS_CDN_") {
			parts := strings.SplitN(trimmed, "=", 2)
			require.Len(t, parts, 2)
			require.Empty(t, strings.TrimSpace(parts[1]), "expected empty default in .env.example for %s", parts[0])
		}
	}

	// Stray setting without COS_CDN_BASE_URL fails closed.
	t.Setenv("COS_CDN_KEY_PREFIXES", "sync/")
	_, err = loadCOSCDNSignerFromEnv()
	require.Error(t, err)

	dir := t.TempDir()
	keyPath := filepath.Join(dir, "cdn_key")
	require.NoError(t, os.WriteFile(keyPath, []byte("SecretCDNKey2026ForTencentTypeD1"), 0600))

	// Plaintext COS_CDN_SIGNING_KEY is rejected and never echoed.
	clearEnv()
	t.Setenv("COS_CDN_BASE_URL", "https://cdn-media.beeftv.cn")
	t.Setenv("COS_CDN_SIGNING_KEY", "plaintext-cdn-secret-should-not-leak")
	t.Setenv("COS_CDN_VALID_DURATION_SECONDS", "1800")
	_, err = loadCOSCDNSignerFromEnv()
	require.Error(t, err)
	require.NotContains(t, err.Error(), "plaintext-cdn-secret-should-not-leak")

	// Reject 41-char key and punctuation-bearing key (Tencent CDN Type D requires 6-40 [A-Za-z0-9]; restricted file requires >=32).
	for name, badKey := range map[string]string{
		"too_long_41": strings.Repeat("A", 41),
		"punctuation": "SecretCDNKey2026-WithDash0000001",
	} {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, []byte(badKey), 0600))
		clearEnv()
		t.Setenv("COS_CDN_BASE_URL", "https://cdn-media.beeftv.cn")
		t.Setenv("COS_CDN_SIGNING_KEY_FILE", p)
		t.Setenv("COS_CDN_VALID_DURATION_SECONDS", "1800")
		_, err = loadCOSCDNSignerFromEnv()
		require.Error(t, err, "expected error for invalid key %s", name)
	}

	// Omitting COS_CDN_VALID_DURATION_SECONDS when CDN is enabled fails closed.
	clearEnv()
	t.Setenv("COS_CDN_BASE_URL", "https://cdn-media.beeftv.cn")
	t.Setenv("COS_CDN_SIGNING_KEY_FILE", keyPath)
	_, err = loadCOSCDNSignerFromEnv()
	require.Error(t, err)

	// Reject non-HTTPS, IP literals, localhost/private domains, invalid hostnames, own app/API hosts, custom ports, paths, queries, userinfo.
	badBases := []string{
		"http://cdn-media.beeftv.cn",
		"https://127.0.0.1",
		"https://localhost",
		"https://cdn.local",
		"https://cdn.lan",
		"https://cdn.home",
		"https://cdn.test",
		"https://bad_host.beeftv.cn",
		"https://beeftv.cn",
		"https://api.beefapi.com",
		"https://cdn-media.beeftv.cn:8443",
		"https://cdn-media.beeftv.cn/subpath",
		"https://cdn-media.beeftv.cn?foo=bar",
		"https://user:pass@cdn-media.beeftv.cn",
	}
	for _, bad := range badBases {
		clearEnv()
		t.Setenv("COS_CDN_BASE_URL", bad)
		t.Setenv("COS_CDN_SIGNING_KEY_FILE", keyPath)
		t.Setenv("COS_CDN_VALID_DURATION_SECONDS", "1800")
		_, err = loadCOSCDNSignerFromEnv()
		require.Error(t, err, "expected error for bad base URL %q", bad)
	}

	// Reject host conflict with R2_DELIVERY_BASE_URL or COS_DOMESTIC_TRANSFER_URL.
	for _, envKey := range []string{"R2_DELIVERY_BASE_URL", "COS_DOMESTIC_TRANSFER_URL"} {
		clearEnv()
		t.Setenv(envKey, "https://cdn-media.beeftv.cn/transfer")
		t.Setenv("COS_CDN_BASE_URL", "https://cdn-media.beeftv.cn")
		t.Setenv("COS_CDN_SIGNING_KEY_FILE", keyPath)
		t.Setenv("COS_CDN_VALID_DURATION_SECONDS", "1800")
		_, err = loadCOSCDNSignerFromEnv()
		require.Error(t, err, "expected conflict error with %s", envKey)
	}

	// Reject malformed prefixes and valid-duration bounds.
	for _, badPrefix := range []string{"sync/,,other/", "//sync/", "../escape/", "bad?query", "bad//double"} {
		clearEnv()
		t.Setenv("COS_CDN_BASE_URL", "https://cdn-media.beeftv.cn")
		t.Setenv("COS_CDN_SIGNING_KEY_FILE", keyPath)
		t.Setenv("COS_CDN_KEY_PREFIXES", badPrefix)
		t.Setenv("COS_CDN_VALID_DURATION_SECONDS", "1800")
		_, err = loadCOSCDNSignerFromEnv()
		require.Error(t, err, "expected error for bad prefix %q", badPrefix)
	}
	for _, badDur := range []string{"-1", "630720001", "notanumber"} {
		clearEnv()
		t.Setenv("COS_CDN_BASE_URL", "https://cdn-media.beeftv.cn")
		t.Setenv("COS_CDN_SIGNING_KEY_FILE", keyPath)
		t.Setenv("COS_CDN_VALID_DURATION_SECONDS", badDur)
		_, err = loadCOSCDNSignerFromEnv()
		require.Error(t, err, "expected error for bad duration %q", badDur)
	}
	// Max Tencent documented valid duration (630720000) is accepted.
	clearEnv()
	t.Setenv("COS_CDN_BASE_URL", "https://cdn-media.beeftv.cn")
	t.Setenv("COS_CDN_SIGNING_KEY_FILE", keyPath)
	t.Setenv("COS_CDN_VALID_DURATION_SECONDS", "630720000")
	maxDurSigner, err := loadCOSCDNSignerFromEnv()
	require.NoError(t, err)
	require.Equal(t, int64(630720000), maxDurSigner.validDurationSeconds)

	// Reject distinct COS_OBJECT_BUCKET vs COS_VIDEO_BUCKET sharing one CDN origin.
	clearEnv()
	t.Setenv("COS_CDN_BASE_URL", "https://cdn-media.beeftv.cn")
	t.Setenv("COS_CDN_SIGNING_KEY_FILE", keyPath)
	t.Setenv("COS_CDN_VALID_DURATION_SECONDS", "1800")
	t.Setenv("COS_OBJECT_BUCKET", "beeftv-obj-1234567890")
	t.Setenv("COS_VIDEO_BUCKET", "beeftv-vid-1234567890")
	_, err = loadCOSCDNSignerFromEnv()
	require.Error(t, err)

	// Valid full config succeeds; segment-boundary matching rejects sibling prefixes when trailing slash omitted.
	clearEnv()
	t.Setenv("COS_OBJECT_BUCKET", "beeftv-test-1234567890")
	t.Setenv("COS_VIDEO_BUCKET", "beeftv-test-1234567890")
	t.Setenv("COS_CDN_BASE_URL", "https://cdn-media.beeftv.cn/")
	t.Setenv("COS_CDN_SIGNING_KEY_FILE", keyPath)
	t.Setenv("COS_CDN_KEY_PREFIXES", " /sync , workspace/ ")
	t.Setenv("COS_CDN_VALID_DURATION_SECONDS", "1800")
	signer, err = loadCOSCDNSignerFromEnv()
	require.NoError(t, err)
	require.NotNil(t, signer)
	require.Equal(t, "https://cdn-media.beeftv.cn", signer.baseURL)
	require.Equal(t, "cdn-media.beeftv.cn", signer.host)
	require.Equal(t, []string{"sync", "workspace/"}, signer.keyPrefixes)
	require.Equal(t, int64(1800), signer.validDurationSeconds)
	require.True(t, signer.MatchesKey("sync/a.png"))
	require.False(t, signer.MatchesKey("sync-legacy/a.png"))
	require.True(t, signer.MatchesKey("workspace/doc.json"))
	require.False(t, signer.MatchesKey("workspace2/doc.json"))

	// Non-matching key cleanly returns matched=false, err=nil for dual-track fallback.
	gotUnmatched, matched, err := signer.Sign("transient/image/v1/abc.png", 5*time.Minute)
	require.NoError(t, err)
	require.False(t, matched)
	require.Empty(t, gotUnmatched)

	// Reject unsafe object keys on prefix-matched keys and wildcard signer, plus out-of-range TTLs.
	for _, badKey := range []string{"sync/a/", "sync/../a.png", "sync/a//b.png", "sync/a?x=1"} {
		_, matched, err = signer.Sign(badKey, 5*time.Minute)
		require.True(t, matched, "expected matched=true for prefixed bad key %q", badKey)
		require.Error(t, err, "expected error for key %q", badKey)
	}
	wildcardSigner, err := newCOSCDNSigner("https://cdn-media.beeftv.cn", "SecretCDNKey2026ForTencentTypeD1", nil, 0)
	require.NoError(t, err)
	for _, badKey := range []string{"", "/sync/a.png", "sync/a/", "sync/../a.png", "sync/a//b.png", "sync/a?x=1"} {
		_, matched, err = wildcardSigner.Sign(badKey, 5*time.Minute)
		require.True(t, matched)
		require.Error(t, err, "expected error for wildcard bad key %q", badKey)
	}
	_, matched, err = signer.Sign("sync/ok.png", 0)
	require.True(t, matched)
	require.Error(t, err)
	_, matched, err = signer.Sign("sync/ok.png", 8*24*time.Hour)
	require.True(t, matched)
	require.Error(t, err)
}

func TestCOSObjectStoreDualTrackCDNRoutingAndOriginIsolation(t *testing.T) {
	store, _, signer := setupCOSObjectFixture(t)
	ctx := context.Background()

	cdn, err := newCOSCDNSigner("https://cdn-media.beeftv.cn", "testcdnkey2026", []string{"artifact/"}, 1800)
	require.NoError(t, err)
	store.cdn = cdn

	artifactKey, err := BuildCOSObjectKey(ObjectKindArtifactImage, bytes.Repeat([]byte{0x11}, 16))
	require.NoError(t, err)
	transientKey, err := BuildCOSObjectKey(ObjectKindTransientImage, bytes.Repeat([]byte{0x22}, 16))
	require.NoError(t, err)
	_, err = store.Put(ctx, artifactKey, strings.NewReader("art"), "image/png")
	require.NoError(t, err)
	_, err = store.Put(ctx, transientKey, strings.NewReader("tmp"), "image/png")
	require.NoError(t, err)

	// 1) Matching prefix on client download -> CDN Type D URL; own CDN host is excluded from direct upstream & transfer fetches.
	gotCDN, err := store.SignedClientURL(ctx, artifactKey, 15*time.Minute)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(gotCDN, "https://cdn-media.beeftv.cn/"+artifactKey+"?sign="), gotCDN)
	require.True(t, IsDirectImageHTTPS(gotCDN))
	require.False(t, IsDirectUpstreamImageURL(gotCDN))
	require.False(t, IsDirectUpstreamVideoURL(gotCDN))
	require.False(t, safeImageTransferSource(gotCDN))
	require.False(t, safeFalUpscaleTransferSource(&model.Task{}, gotCDN))

	// 2) Inline artifact download -> CDN; attachment download -> direct COS SigV4.
	gotInline, err := store.SignedClientDownloadURL(ctx, artifactKey, 15*time.Minute, "inline")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(gotInline, "https://cdn-media.beeftv.cn/"), gotInline)
	gotAttachment, err := store.SignedClientDownloadURL(ctx, artifactKey, 15*time.Minute, "attachment")
	require.NoError(t, err)
	require.Contains(t, gotAttachment, "private.cos.example.invalid/")

	// 3) Non-matching prefix (e.g. desktop transient eating prepaid COS pack) -> direct COS SigV4.
	gotTransient, err := store.SignedClientURL(ctx, transientKey, 15*time.Minute)
	require.NoError(t, err)
	require.Contains(t, gotTransient, "private.cos.example.invalid/")
	require.Equal(t, transientKey, signer.getKey)

	// 4) Internal/origin SignedURL MUST NEVER use CDN even when prefix matches!
	gotOrigin, err := store.SignedURL(ctx, artifactKey, 15*time.Minute)
	require.NoError(t, err)
	require.Contains(t, gotOrigin, "private.cos.example.invalid/")

	// 5) signedClientReadURLNoExtend routes matching prefix via CDN without extending lease,
	// and nonzero ValidDurationSeconds bounds expiry to the caller's exact remaining TTL.
	var beforeLease model.COSObjectLease
	require.NoError(t, model.DB.Where("object_key = ?", transientKey).First(&beforeLease).Error)
	fixedNow := time.Unix(1796821200, 0)
	store.cdn.now = func() time.Time { return fixedNow }
	store.cdn.keyPrefixes = nil // enable CDN for all client keys
	gotNoExtend, err := store.signedClientReadURLNoExtend(ctx, transientKey, 5*time.Minute)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(gotNoExtend, "https://cdn-media.beeftv.cn/"+transientKey+"?sign="), gotNoExtend)
	parsedNoExtend, err := url.Parse(gotNoExtend)
	require.NoError(t, err)
	tVal, err := strconv.ParseInt(parsedNoExtend.Query().Get("t"), 10, 64)
	require.NoError(t, err)
	require.Equal(t, fixedNow.Add(5*time.Minute).Unix(), tVal+1800)
	var afterLease model.COSObjectLease
	require.NoError(t, model.DB.Where("object_key = ?", transientKey).First(&afterLease).Error)
	require.Equal(t, beforeLease.ExpiresAt, afterLease.ExpiresAt)
}

func TestCOSVideoStoreDualTrackCDNAndArchiveIsolation(t *testing.T) {
	ctx := context.Background()
	key, err := BuildOpaqueObjectKey(ObjectKindTransientVideo, []byte("abcdef1234567890"))
	require.NoError(t, err)
	primaryKey := strings.Replace(key, prefixTransientVideo, common.COSPrimaryVideoPrefix, 1)
	genericKeyRaw, err := BuildOpaqueObjectKey(ObjectKindTransientVideo, []byte("1234567890abcdef"))
	require.NoError(t, err)
	genericPrimaryKey := strings.Replace(genericKeyRaw, prefixTransientVideo, common.COSPrimaryVideoPrefix, 1)

	fakeAPI := newFakeS3()
	fakeAPI.objects[primaryKey] = memoryStoredObject{Body: []byte("video-bytes"), ContentType: "video/mp4"}
	fakeAPI.metadata[primaryKey] = map[string]string{"expected-bytes": "11"}
	fakeAPI.objects[genericPrimaryKey] = memoryStoredObject{Body: []byte("video-bytes"), ContentType: "application/octet-stream"}
	fakeAPI.metadata[genericPrimaryKey] = map[string]string{"expected-bytes": "11"}

	client := s3.NewFromConfig(aws.Config{Region: "ap-guangzhou", Credentials: credentials.NewStaticCredentialsProvider("id", "secret", "")}, func(o *s3.Options) {
		o.BaseEndpoint = aws.String("https://cos.ap-guangzhou.myqcloud.com")
	})
	store := NewCOSVideoStoreWithClients(fakeAPI, s3.NewPresignClient(client), "beeftv-test-1234567890")
	cdn, err := newCOSCDNSigner("https://cdn-media.beeftv.cn", "SecretCDNKey2026ForTencentTypeD1", []string{common.COSPrimaryVideoPrefix}, 1800)
	require.NoError(t, err)
	store.cdn = cdn
	t.Cleanup(SetCOSVideoStoreForTest(store))

	// Explicit video/* client delivery uses CDN.
	clientURL, err := ManagedVideoClientDeliveryURL(ctx, primaryKey)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(clientURL, "https://cdn-media.beeftv.cn/"+primaryKey+"?sign="), clientURL)
	require.False(t, IsDirectUpstreamVideoURL(clientURL))

	// Generic application/octet-stream video falls back to direct COS SigV4 so COS enforces response-content-type=video/mp4.
	genericURL, err := ManagedVideoClientDeliveryURL(ctx, genericPrimaryKey)
	require.NoError(t, err)
	require.Contains(t, genericURL, "beeftv-test-1234567890.cos.ap-guangzhou.myqcloud.com/")
	require.Contains(t, genericURL, "response-content-type=video%2Fmp4")

	// Client audio helper also uses CDN for explicit audio/* and falls back for generic MIME.
	audioURL, err := store.signedClientAudioURL(ctx, primaryKey, "audio/mpeg", 15*time.Minute)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(audioURL, "https://cdn-media.beeftv.cn/"+primaryKey+"?sign="), audioURL)
	genericAudioURL, err := store.signedClientAudioURL(ctx, primaryKey, "application/octet-stream", 15*time.Minute)
	require.NoError(t, err)
	require.Contains(t, genericAudioURL, "beeftv-test-1234567890.cos.ap-guangzhou.myqcloud.com/")

	// Origin delivery (used by online_video_archive.go) MUST remain direct COS!
	originURL, err := ManagedVideoDeliveryURL(ctx, primaryKey)
	require.NoError(t, err)
	require.Contains(t, originURL, "beeftv-test-1234567890.cos.ap-guangzhou.myqcloud.com/")
	require.Contains(t, originURL, "response-content-disposition=attachment")

	// Dual-track non-matching prefix falls back to direct COS for client too.
	store.cdn.keyPrefixes = []string{"sync/"}
	fallbackURL, err := ManagedVideoClientDeliveryURL(ctx, primaryKey)
	require.NoError(t, err)
	require.Contains(t, fallbackURL, "beeftv-test-1234567890.cos.ap-guangzhou.myqcloud.com/")
}

func TestCOSInitLoadsAndRollsBackCDNConfig(t *testing.T) {
	dir := t.TempDir()
	for name, value := range map[string]string{
		"COS_SECRET_ID":       strings.Repeat("i", 36),
		"COS_SECRET_KEY":      strings.Repeat("k", 32),
		"COS_CDN_SIGNING_KEY": "SecretCDNKey2026ForTencentTypeD1",
	} {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, []byte(value), 0600))
		t.Setenv(name+"_FILE", p)
	}
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "true")
	t.Setenv("COS_VIDEO_BUCKET", "beeftv-test-1234567890")
	t.Setenv("COS_VIDEO_REGION", "ap-guangzhou")
	t.Setenv("COS_OBJECT_BUCKET", "beeftv-test-1234567890")
	t.Setenv("COS_OBJECT_REGION", "ap-guangzhou")
	t.Setenv("MEDIA_STORAGE_BACKEND", "cos")
	t.Setenv("COS_CDN_BASE_URL", "https://cdn-media.beeftv.cn")
	t.Setenv("COS_CDN_KEY_PREFIXES", "sync/,workspace/")
	t.Setenv("COS_CDN_VALID_DURATION_SECONDS", "1800")
	t.Cleanup(SetCOSVideoStoreForTest(nil))
	t.Cleanup(SetCOSObjectStoreForTest(nil))

	require.NoError(t, initCOSObjectStore(context.Background()))
	require.NotNil(t, cosObjectStore)
	require.NotNil(t, cosObjectStore.cdn)
	require.NoError(t, initCOSVideoStore(context.Background()))
	require.NotNil(t, cosVideoStore)
	require.NotNil(t, cosVideoStore.cdn)

	// Kill-switch rollback: clearing CDN env vars cleanly disables CDN.
	for _, k := range []string{"COS_CDN_BASE_URL", "COS_CDN_SIGNING_KEY_FILE", "COS_CDN_KEY_PREFIXES", "COS_CDN_VALID_DURATION_SECONDS"} {
		t.Setenv(k, "")
	}
	require.NoError(t, initCOSObjectStore(context.Background()))
	require.Nil(t, cosObjectStore.cdn)
	require.NoError(t, initCOSVideoStore(context.Background()))
	require.Nil(t, cosVideoStore.cdn)
}

func TestSyncCOSCDNEnvValidationAndDualTrackPresignWithCI(t *testing.T) {
	clearSyncEnv := func() {
		for _, k := range []string{
			"SYNC_COS_BUCKET",
			"SYNC_COS_REGION",
			"SYNC_COS_SECRET_ID",
			"SYNC_COS_SECRET_ID_FILE",
			"SYNC_COS_SECRET_KEY",
			"SYNC_COS_SECRET_KEY_FILE",
			"SYNC_COS_CDN_BASE_URL",
			"SYNC_COS_CDN_SIGNING_KEY",
			"SYNC_COS_CDN_SIGNING_KEY_FILE",
			"SYNC_COS_CDN_KEY_PREFIXES",
			"SYNC_COS_CDN_VALID_DURATION_SECONDS",
			"SYNC_COS_CI_ENABLED",
			"COS_CDN_BASE_URL",
		} {
			t.Setenv(k, "")
		}
	}
	clearSyncEnv()
	t.Cleanup(SetCloudSyncStoreForTest(nil, nil))

	// 1. Verify server/.env.example leaves all SYNC_COS_CDN_*, SYNC_COS_CI_ENABLED, and BEEFTV_WEB_* empty.
	envExample, err := os.ReadFile(filepath.Join("..", ".env.example"))
	require.NoError(t, err)
	seenKeys := map[string]bool{}
	for _, line := range strings.Split(string(envExample), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "SYNC_COS_CDN_") || trimmed == "SYNC_COS_CI_ENABLED=" || strings.HasPrefix(trimmed, "BEEFTV_WEB_") {
			parts := strings.SplitN(trimmed, "=", 2)
			require.Len(t, parts, 2)
			require.Empty(t, strings.TrimSpace(parts[1]), "expected empty default in .env.example for %s", parts[0])
			seenKeys[parts[0]] = true
		}
	}
	for _, requiredKey := range []string{
		"SYNC_COS_CDN_BASE_URL",
		"SYNC_COS_CDN_SIGNING_KEY_FILE",
		"SYNC_COS_CDN_KEY_PREFIXES",
		"SYNC_COS_CDN_VALID_DURATION_SECONDS",
		"SYNC_COS_CI_ENABLED",
		"BEEFTV_WEB_ALLOWED_REDIRECT_URIS",
		"BEEFTV_WEB_CLIENT_SECRET_FILE",
	} {
		require.True(t, seenKeys[requiredKey], "missing %s in server/.env.example", requiredKey)
	}

	// 2. Empty SYNC_COS_BUCKET disables cleanly even if stale SYNC_COS_CI_ENABLED or SYNC_COS_CDN_* env vars are present.
	t.Setenv("SYNC_COS_CI_ENABLED", "not-a-bool")
	t.Setenv("SYNC_COS_CDN_BASE_URL", "https://stale-cdn.beeftv.cn")
	t.Setenv("SYNC_COS_CDN_SIGNING_KEY", "stale-plaintext-secret-ignored-when-disabled")
	require.NoError(t, InitCloudSyncStorage(context.Background()))
	require.False(t, IsCloudSyncEnabled())

	// 3. When SYNC_COS_BUCKET is configured, plaintext SYNC_COS_CDN_SIGNING_KEY, invalid SYNC_COS_CI_ENABLED, and host conflicts fail closed.
	dir := t.TempDir()
	idFile := filepath.Join(dir, "sync_id")
	keyFile := filepath.Join(dir, "sync_key")
	cdnKeyFile := filepath.Join(dir, "sync_cdn_key")
	require.NoError(t, os.WriteFile(idFile, []byte(strings.Repeat("i", 36)), 0600))
	require.NoError(t, os.WriteFile(keyFile, []byte(strings.Repeat("k", 32)), 0600))
	require.NoError(t, os.WriteFile(cdnKeyFile, []byte("SyncCDNKey2026ForTencentTypeD012"), 0600))

	setBaseBucketEnv := func() {
		clearSyncEnv()
		t.Setenv("SYNC_COS_BUCKET", "sync-test-1234567890")
		t.Setenv("SYNC_COS_REGION", "ap-guangzhou")
		t.Setenv("SYNC_COS_SECRET_ID_FILE", idFile)
		t.Setenv("SYNC_COS_SECRET_KEY_FILE", keyFile)
	}

	setBaseBucketEnv()
	t.Setenv("SYNC_COS_CI_ENABLED", "not-a-bool")
	require.Error(t, InitCloudSyncStorage(context.Background()))

	setBaseBucketEnv()
	t.Setenv("SYNC_COS_CDN_BASE_URL", "https://cdn-sync.beeftv.cn")
	t.Setenv("SYNC_COS_CDN_SIGNING_KEY", "plaintext-sync-cdn-secret-should-not-leak")
	t.Setenv("SYNC_COS_CDN_VALID_DURATION_SECONDS", "1800")
	err = InitCloudSyncStorage(context.Background())
	require.Error(t, err)
	require.NotContains(t, err.Error(), "plaintext-sync-cdn-secret-should-not-leak")

	setBaseBucketEnv()
	t.Setenv("COS_CDN_BASE_URL", "https://cdn-sync.beeftv.cn")
	t.Setenv("SYNC_COS_CDN_BASE_URL", "https://cdn-sync.beeftv.cn")
	t.Setenv("SYNC_COS_CDN_SIGNING_KEY_FILE", cdnKeyFile)
	t.Setenv("SYNC_COS_CDN_VALID_DURATION_SECONDS", "1800")
	require.Error(t, InitCloudSyncStorage(context.Background()))

	// 4. Full InitCloudSyncStorage loads CDN + CI and registers sync CDN host in isOwnCOSCDNHost.
	clearSyncEnv()
	t.Setenv("SYNC_COS_BUCKET", "sync-test-1234567890")
	t.Setenv("SYNC_COS_REGION", "ap-guangzhou")
	t.Setenv("SYNC_COS_SECRET_ID_FILE", idFile)
	t.Setenv("SYNC_COS_SECRET_KEY_FILE", keyFile)
	t.Setenv("SYNC_COS_CDN_BASE_URL", "https://cdn-sync.beeftv.cn")
	t.Setenv("SYNC_COS_CDN_SIGNING_KEY_FILE", cdnKeyFile)
	t.Setenv("SYNC_COS_CDN_KEY_PREFIXES", "sync/blobs/v1/u1/")
	t.Setenv("SYNC_COS_CDN_VALID_DURATION_SECONDS", "1800")
	t.Setenv("SYNC_COS_CI_ENABLED", "true")
	require.NoError(t, InitCloudSyncStorage(context.Background()))
	require.True(t, isOwnCOSCDNHost("cdn-sync.beeftv.cn"))
	require.False(t, isOwnCOSCDNHost("other.example.com"))

	// 5. Real SigV4 + CDN dual-track presign tests.
	s3Client := s3.New(s3.Options{
		BaseEndpoint:               aws.String("https://cos.ap-guangzhou.myqcloud.com"),
		Region:                     "ap-guangzhou",
		UsePathStyle:               false,
		AuthSchemePreference:       []string{"sigv4"},
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
		Credentials:                credentials.NewStaticCredentialsProvider("test-ak", "test-sk", ""),
	})
	store := NewCOSCloudSyncStoreWithClients(s3Client, s3.NewPresignClient(s3Client), "sync-test-1234567890", 10<<20)
	cdnSigner, err := newCOSCDNSigner("https://cdn-sync.beeftv.cn", "SyncCDNKey2026ForTencentTypeD012", []string{"sync/blobs/v1/u1/"}, 1800)
	require.NoError(t, err)
	cdnSigner.now = func() time.Time { return time.Unix(1700000000, 0) }
	store.cdn = cdnSigner
	store.ciEnabled = true

	matchedKey, err := BuildCloudSyncBlobObjectKey(1, strings.Repeat("a", 64))
	require.NoError(t, err)
	unmatchedKey, err := BuildCloudSyncBlobObjectKey(2, strings.Repeat("b", 64))
	require.NoError(t, err)

	// 5a) Matched prefix + preview CI -> CDN Type D URL with &imageMogr2/... (path-only Type D signature stays valid).
	cdnPreviewURL, err := store.PresignGetWithOptions(context.Background(), matchedKey, 15*time.Minute, CloudSyncPresignGetOptions{
		Disposition:  "inline",
		ImageProcess: cloudSyncPreviewImageProcess,
	})
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(cdnPreviewURL, "https://cdn-sync.beeftv.cn/"+matchedKey+"?sign="), cdnPreviewURL)
	require.True(t, strings.HasSuffix(cdnPreviewURL, "&"+cloudSyncPreviewImageProcess), cdnPreviewURL)
	baseCDNOnly, matched, err := cdnSigner.Sign(matchedKey, 15*time.Minute)
	require.NoError(t, err)
	require.True(t, matched)
	require.Equal(t, baseCDNOnly+"&"+cloudSyncPreviewImageProcess, cdnPreviewURL)

	// 5b) Matched prefix + inline (video/audio) -> CDN Type D URL without imageMogr2.
	cdnInlineURL, err := store.PresignGetWithOptions(context.Background(), matchedKey, 15*time.Minute, CloudSyncPresignGetOptions{
		Disposition: "inline",
	})
	require.NoError(t, err)
	require.Equal(t, baseCDNOnly, cdnInlineURL)

	// 5c) Attachment disposition ALWAYS stays on direct COS SigV4 even when CDN prefix matches.
	attachURL, err := store.PresignGetWithOptions(context.Background(), matchedKey, 15*time.Minute, CloudSyncPresignGetOptions{
		Disposition: "attachment",
	})
	require.NoError(t, err)
	parsedAttach, err := url.Parse(attachURL)
	require.NoError(t, err)
	require.Contains(t, parsedAttach.Host, "sync-test-1234567890.cos.ap-guangzhou.myqcloud.com")
	require.Equal(t, "attachment", parsedAttach.Query().Get("response-content-disposition"))
	require.NotEmpty(t, parsedAttach.Query().Get("X-Amz-Signature"))

	// 5d) Unmatched prefix falls back to direct COS SigV4; with ciEnabled=true, imageMogr2 is signed INSIDE SigV4 (never mutated post-signing).
	directCIURL, err := store.PresignGetWithOptions(context.Background(), unmatchedKey, 15*time.Minute, CloudSyncPresignGetOptions{
		Disposition:  "inline",
		ImageProcess: cloudSyncPreviewImageProcess,
	})
	require.NoError(t, err)
	parsedDirectCI, err := url.Parse(directCIURL)
	require.NoError(t, err)
	require.Contains(t, parsedDirectCI.Host, "sync-test-1234567890.cos.ap-guangzhou.myqcloud.com")
	require.Equal(t, "inline", parsedDirectCI.Query().Get("response-content-disposition"))
	require.NotEmpty(t, parsedDirectCI.Query().Get("X-Amz-Signature"))
	require.True(t, parsedDirectCI.Query().Has(cloudSyncPreviewImageProcess), "expected CI param in signed query: %s", parsedDirectCI.RawQuery)

	// Compare against a control SigV4 URL without imageMogr2: signatures MUST differ, proving SigV4 covers the CI query param!
	directNoCIParamURL, err := store.PresignGetWithOptions(context.Background(), unmatchedKey, 15*time.Minute, CloudSyncPresignGetOptions{
		Disposition: "inline",
	})
	require.NoError(t, err)
	parsedDirectNoCIParam, err := url.Parse(directNoCIParamURL)
	require.NoError(t, err)
	require.NotEqual(t, parsedDirectNoCIParam.Query().Get("X-Amz-Signature"), parsedDirectCI.Query().Get("X-Amz-Signature"))

	// 5e) With ciEnabled=false (no CDN or fallback), imageMogr2 is omitted cleanly and a valid inline SigV4 URL is returned.
	store.cdn = nil
	store.ciEnabled = false
	directCIDisabledURL, err := store.PresignGetWithOptions(context.Background(), unmatchedKey, 15*time.Minute, CloudSyncPresignGetOptions{
		Disposition:  "inline",
		ImageProcess: cloudSyncPreviewImageProcess,
	})
	require.NoError(t, err)
	parsedDisabled, err := url.Parse(directCIDisabledURL)
	require.NoError(t, err)
	require.Equal(t, "inline", parsedDisabled.Query().Get("response-content-disposition"))
	require.NotEmpty(t, parsedDisabled.Query().Get("X-Amz-Signature"))
	require.False(t, parsedDisabled.Query().Has(cloudSyncPreviewImageProcess))
	require.NotContains(t, directCIDisabledURL, "imageMogr2")
	// 5f) VideoPoster with ciEnabled=true appends snapshot query cleanly on CDN and signs inside SigV4 on direct COS.
	store.cdn = cdnSigner
	store.ciEnabled = true
	cdnPosterURL, err := store.PresignGetWithOptions(context.Background(), matchedKey, 15*time.Minute, CloudSyncPresignGetOptions{
		Disposition: "inline",
		VideoPoster: true,
	})
	require.NoError(t, err)
	require.Equal(t, baseCDNOnly+"&"+cloudSyncVideoPosterProcess, cdnPosterURL)

	directPosterURL, err := store.PresignGetWithOptions(context.Background(), unmatchedKey, 15*time.Minute, CloudSyncPresignGetOptions{
		Disposition: "inline",
		VideoPoster: true,
	})
	require.NoError(t, err)
	parsedPoster, err := url.Parse(directPosterURL)
	require.NoError(t, err)
	require.Equal(t, "snapshot", parsedPoster.Query().Get("ci-process"))
	require.Equal(t, "jpg", parsedPoster.Query().Get("format"))
	require.Equal(t, "720", parsedPoster.Query().Get("width"))
	require.NotEqual(t, parsedDirectNoCIParam.Query().Get("X-Amz-Signature"), parsedPoster.Query().Get("X-Amz-Signature"))

	store.cdn = nil
	store.ciEnabled = false
	directPosterDisabledURL, err := store.PresignGetWithOptions(context.Background(), unmatchedKey, 15*time.Minute, CloudSyncPresignGetOptions{
		Disposition: "inline",
		VideoPoster: true,
	})
	require.NoError(t, err)
	require.NotContains(t, directPosterDisabledURL, "ci-process")
}

func TestCOSCDNSignerVerify(t *testing.T) {
	now := time.Unix(1700000000, 0)
	signer, err := newCOSCDNSigner("https://cdn-media.beeftv.cn", "SecretCDNKey2026ForTencentTypeD1", []string{"transient/"}, 900)
	require.NoError(t, err)
	signer.now = func() time.Time { return now }

	validURL, matched, err := signer.Sign("transient/image/v1/abc.png", 600*time.Second)
	require.NoError(t, err)
	require.True(t, matched)

	key, ok := signer.Verify(validURL)
	require.True(t, ok)
	require.Equal(t, "transient/image/v1/abc.png", key)

	// Expired URL rejected.
	signer.now = func() time.Time { return now.Add(601 * time.Second) }
	_, ok = signer.Verify(validURL)
	require.False(t, ok)
	signer.now = func() time.Time { return now }

	// Tampered path, sign, timestamp, host, and prefix rejected.
	_, ok = signer.Verify(strings.Replace(validURL, "abc.png", "def.png", 1))
	require.False(t, ok)
	_, ok = signer.Verify(strings.Replace(validURL, "sign=", "sign=0", 1))
	require.False(t, ok)
	_, ok = signer.Verify(strings.Replace(validURL, "cdn-media.beeftv.cn", "evil.example.com", 1))
	require.False(t, ok)
	_, ok = signer.Verify("http://" + strings.TrimPrefix(validURL, "https://"))
	require.False(t, ok)
	_, ok = signer.Verify(validURL + "&extra=1")
	require.True(t, ok) // extra benign query params ignored when sign+t match

	otherSigner, err := newCOSCDNSigner("https://cdn-media.beeftv.cn", "SecretCDNKey2026ForTencentTypeD1", []string{"other/"}, 900)
	require.NoError(t, err)
	otherSigner.now = func() time.Time { return now }
	_, ok = otherSigner.Verify(validURL)
	require.False(t, ok)
}
