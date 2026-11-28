package gpt_image

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
)

// image_cache.go — storage for gpt_image-channel-generated image bytes
// addressed by an HMAC-signed opaque token. Independent Redis namespace and
// HMAC signing key from codex / chatgpt_web so the three channels can coexist
// without their proxy URLs cross-validating.
//
// Backend selection at runtime:
//
//   * common.RedisEnabled && common.RDB != nil → Redis primary store; tokens
//     survive restarts and work across horizontally-scaled instances.
//   * Otherwise → in-process map cache, capped at imageCacheMaxEntries with
//     oldest-first eviction.

const (
	imageCacheTTL        = 7 * 24 * time.Hour
	imageCacheMaxEntries = 256

	// Independent Redis namespace from codex / chatgpt_web. Bump version
	// suffix on stored-record format changes so old keys get ignored.
	redisKeyPrefix = "gpt_image:imgproxy:v1:"
)

type imageCacheEntry struct {
	Bytes       []byte
	ContentType string
	ExpiresAt   time.Time
}

var (
	imageCacheMu sync.Mutex
	imageCache   = map[string]*imageCacheEntry{}
)

func redisBackendAvailable() bool {
	return common.RedisEnabled && common.RDB != nil
}

func redisKey(id string) string {
	return redisKeyPrefix + id
}

const imageDeliveryNamespace = "gpt_image"

// CacheImage stores an image and returns an HMAC-signed token suitable for
// the `t` query param of /v1/images/proxy. Prefers Redis when available;
// falls back to in-process map. When R2 image delivery is enabled, the shared
// delivery service may issue a v2 token instead; v1 tokens remain the default.
func CacheImage(body []byte, contentType string) (string, error) {
	return cacheImageWithKind(service.ObjectKindTransientImage, body, contentType)
}

func CacheJobImage(body []byte, contentType string) (string, error) {
	return cacheImageWithKind(service.ObjectKindTransientImageJob, body, contentType)
}

func cacheImageWithKind(kind service.ObjectKind, body []byte, contentType string) (string, error) {
	token, handled, err := service.CacheTransientImage(imageDeliveryNamespace, kind, body, contentType, cacheImageLegacy)
	if handled {
		return token, err
	}
	return cacheImageLegacy(body, contentType)
}

func cacheImageLegacy(body []byte, contentType string) (string, error) {
	id, err := randomID(16)
	if err != nil {
		return "", err
	}
	exp := time.Now().Add(imageCacheTTL)

	if err := storeImage(id, body, contentType, imageCacheTTL); err != nil {
		return "", err
	}

	tok, err := signToken(id, exp)
	if err != nil {
		return "", err
	}
	return tok, nil
}

// LookupImage verifies the signed token and returns the cached image bytes.
// Returns errors.Is-able ErrInvalidSignature when the signature doesn't match
// — the proxy router uses this to fall through to codex / chatgpt_web's
// LookupImage in turn without logging a noisy error.
func LookupImage(token string) ([]byte, string, error) {
	if body, contentType, handled, err := service.LookupTransientImageBytes(token); handled {
		return body, contentType, err
	}
	id, exp, err := verifyToken(token)
	if err != nil {
		return nil, "", err
	}
	if time.Now().After(exp) {
		return nil, "", errors.New("image token expired")
	}
	return loadImage(id)
}

// ErrInvalidSignature is returned by LookupImage when the HMAC check fails.
// Proxy routers can detect this with errors.Is and try other channels'
// LookupImage in turn before returning a final error to the client.
var ErrInvalidSignature = errors.New("gpt_image proxy: invalid token signature")

func storeImage(id string, body []byte, contentType string, ttl time.Duration) error {
	if redisBackendAvailable() {
		encoded := contentType + "\n" + base64.StdEncoding.EncodeToString(body)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := common.RDB.Set(ctx, redisKey(id), encoded, ttl).Err(); err != nil {
			common.SysError("gpt_image proxy: redis set failed, falling back to in-memory: " + err.Error())
		} else {
			return nil
		}
	}

	imageCacheMu.Lock()
	defer imageCacheMu.Unlock()
	if len(imageCache) >= imageCacheMaxEntries {
		evictOldestLocked()
	}
	imageCache[id] = &imageCacheEntry{
		Bytes:       body,
		ContentType: contentType,
		ExpiresAt:   time.Now().Add(ttl),
	}
	return nil
}

func loadImage(id string) ([]byte, string, error) {
	if redisBackendAvailable() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		val, err := common.RDB.Get(ctx, redisKey(id)).Result()
		if err == nil {
			nl := strings.IndexByte(val, '\n')
			if nl <= 0 {
				return nil, "", errors.New("redis cache entry malformed")
			}
			ct := val[:nl]
			body, derr := base64.StdEncoding.DecodeString(val[nl+1:])
			if derr != nil {
				return nil, "", fmt.Errorf("redis cache entry base64 decode: %w", derr)
			}
			return body, ct, nil
		}
	}

	imageCacheMu.Lock()
	entry, ok := imageCache[id]
	imageCacheMu.Unlock()
	if !ok {
		return nil, "", errors.New("image no longer cached (expired or served by another instance)")
	}
	if time.Now().After(entry.ExpiresAt) {
		imageCacheMu.Lock()
		delete(imageCache, id)
		imageCacheMu.Unlock()
		return nil, "", errors.New("image cache entry expired")
	}
	return entry.Bytes, entry.ContentType, nil
}

func evictOldestLocked() {
	var oldestID string
	var oldestAt time.Time
	for id, e := range imageCache {
		if oldestID == "" || e.ExpiresAt.Before(oldestAt) {
			oldestID = id
			oldestAt = e.ExpiresAt
		}
	}
	if oldestID != "" {
		delete(imageCache, oldestID)
	}
}

func randomID(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// signingKey returns a per-process HMAC key derived from the server's global
// crypto secret. The "gpt_image_proxy|" prefix gives this channel its own
// signature domain — codex / chatgpt_web tokens won't verify here and vice
// versa, which the proxy router relies on for token-based routing.
var signingKeyOnce sync.Once
var signingKeyCache []byte

func signingKey() []byte {
	signingKeyOnce.Do(func() {
		if k := strings.TrimSpace(common.CryptoSecret); k != "" {
			signingKeyCache = []byte("gpt_image_proxy|" + k)
			return
		}
		b := make([]byte, 32)
		_, _ = rand.Read(b)
		signingKeyCache = b
	})
	return signingKeyCache
}

func signToken(id string, exp time.Time) (string, error) {
	var buf [8]byte
	expUnix, ok := common.SafeInt64ToUint64(exp.Unix())
	if !ok {
		return "", fmt.Errorf("invalid token expiry")
	}
	binary.BigEndian.PutUint64(buf[:], expUnix)
	payload := id + "." + base64.RawURLEncoding.EncodeToString(buf[:])
	mac := hmac.New(sha256.New, signingKey())
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payload + "." + sig, nil
}

func verifyToken(token string) (string, time.Time, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", time.Time{}, fmt.Errorf("invalid token shape")
	}
	id, expB64, providedSig := parts[0], parts[1], parts[2]
	payload := id + "." + expB64
	mac := hmac.New(sha256.New, signingKey())
	mac.Write([]byte(payload))
	wantSig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(providedSig), []byte(wantSig)) {
		return "", time.Time{}, ErrInvalidSignature
	}
	expBytes, err := base64.RawURLEncoding.DecodeString(expB64)
	if err != nil || len(expBytes) != 8 {
		return "", time.Time{}, fmt.Errorf("invalid token expiry")
	}
	expUnix, ok := common.SafeUint64ToInt64(binary.BigEndian.Uint64(expBytes))
	if !ok {
		return "", time.Time{}, fmt.Errorf("invalid token expiry")
	}
	exp := time.Unix(expUnix, 0)
	return id, exp, nil
}
