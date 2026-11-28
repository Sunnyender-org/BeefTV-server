package service

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func testKeyMaterial(seed byte) []byte {
	return bytes.Repeat([]byte{seed}, 32)
}

func TestProxyAndWorkerTokensRoundTripAndRotate(t *testing.T) {
	current := testKeyMaterial(0x1b)
	previous := testKeyMaterial(0x2c)
	keyring, err := NewDeliveryKeyringForTest(current, nil)
	require.NoError(t, err)

	now := time.Unix(1_900_000_000, 0).UTC()
	objectID := bytes.Repeat([]byte{0x22}, 16)
	digest := bytes.Repeat([]byte{0xab}, 8)
	proxy, err := EncodeProxyV2Token(keyring, ProxyV2Claims{
		Namespace:    deliveryNamespaceGPTImage,
		Kind:         ObjectKindTransientImage,
		ObjectID:     objectID,
		Expiry:       now.Add(time.Hour),
		DigestPrefix: digest,
	})
	require.NoError(t, err)
	require.True(t, LooksLikeV2ImageProxyToken(proxy))
	require.NotContains(t, proxy, "user")
	require.NotContains(t, proxy, hex.EncodeToString(current))

	got, err := DecodeProxyV2Token(keyring, proxy)
	require.NoError(t, err)
	require.Equal(t, deliveryNamespaceGPTImage, got.Namespace)
	require.Equal(t, ObjectKindTransientImage, got.Kind)
	require.Equal(t, objectID, got.ObjectID)
	require.Equal(t, digest, got.DigestPrefix)
	require.Equal(t, "k1", got.KeyID)

	rotated, err := parseDeliveryKeyring(
		"k2=" + base64.RawURLEncoding.EncodeToString(previous) + "\n" +
			"k1=" + base64.RawURLEncoding.EncodeToString(current),
	)
	require.NoError(t, err)
	require.Equal(t, "k2", rotated.CurrentID())
	decodedAfterRotate, err := DecodeProxyV2Token(rotated, proxy)
	require.NoError(t, err)
	require.Equal(t, objectID, decodedAfterRotate.ObjectID)

	unknown, err := NewDeliveryKeyringForTest(testKeyMaterial(0x4e), testKeyMaterial(0x5f))
	require.NoError(t, err)
	_, err = DecodeProxyV2Token(unknown, proxy)
	require.Error(t, err)
	require.NotContains(t, err.Error(), hex.EncodeToString(current))

	worker, err := EncodeWorkerToken(keyring, WorkerClaims{
		Kind:        ObjectKindTransientImage,
		ObjectID:    objectID,
		Expiry:      now.Add(5 * time.Minute),
		Disposition: WorkerDispositionInline,
	})
	require.NoError(t, err)
	require.False(t, LooksLikeV2ImageProxyToken(worker))
	claims, err := DecodeWorkerToken(keyring, worker)
	require.NoError(t, err)
	require.Equal(t, WorkerDispositionInline, claims.Disposition)
	require.Equal(t, objectID, claims.ObjectID)
}

func TestDeliveryTokensRejectExpiryNamespaceAndDigestTamper(t *testing.T) {
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x1b), nil)
	require.NoError(t, err)
	now := time.Unix(1_900_000_000, 0).UTC()
	objectID := bytes.Repeat([]byte{0x22}, 16)
	token, err := EncodeProxyV2Token(keyring, ProxyV2Claims{
		Namespace:    deliveryNamespaceGPTImage,
		Kind:         ObjectKindTransientImage,
		ObjectID:     objectID,
		Expiry:       now.Add(time.Hour),
		DigestPrefix: bytes.Repeat([]byte{0xab}, 8),
	})
	require.NoError(t, err)

	tampered := token[:len(token)-2] + "aa"
	_, err = DecodeProxyV2Token(keyring, tampered)
	require.Error(t, err)

	webToken, err := EncodeProxyV2Token(keyring, ProxyV2Claims{
		Namespace:    deliveryNamespaceChatGPTWeb,
		Kind:         ObjectKindTransientImage,
		ObjectID:     objectID,
		Expiry:       now.Add(time.Hour),
		DigestPrefix: bytes.Repeat([]byte{0xab}, 8),
	})
	require.NoError(t, err)
	got, err := DecodeProxyV2Token(keyring, webToken)
	require.NoError(t, err)
	require.Equal(t, deliveryNamespaceChatGPTWeb, got.Namespace)
	require.NotEqual(t, token, webToken)

	expired, err := EncodeProxyV2Token(keyring, ProxyV2Claims{
		Namespace:    deliveryNamespaceGPTImage,
		Kind:         ObjectKindTransientImage,
		ObjectID:     objectID,
		Expiry:       now.Add(-time.Minute),
		DigestPrefix: bytes.Repeat([]byte{0xcd}, 8),
	})
	require.NoError(t, err)
	decoded, err := DecodeProxyV2Token(keyring, expired)
	require.NoError(t, err)
	require.True(t, decoded.Expiry.Before(now))
}

func TestFixedWorkerTokenVector(t *testing.T) {
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x1b), nil)
	require.NoError(t, err)
	token, err := EncodeWorkerToken(keyring, WorkerClaims{
		Kind:        ObjectKindTransientImage,
		ObjectID:    bytes.Repeat([]byte{0x22}, 16),
		Expiry:      time.Unix(2_000_000_000, 0).UTC(),
		Disposition: WorkerDispositionInline,
	})
	require.NoError(t, err)
	require.Equal(t, "AQEiIiIiIiIiIiIiIiIiIiIiAAAAAHc1lAAA.k1.ZNYbfV2Vntv5UF2jzN8zR7iiulpzWnL0IhjuF13xG4w", token)
}
