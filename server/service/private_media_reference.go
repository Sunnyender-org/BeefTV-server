package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const (
	// PrivateMediaReferencePathPrefix identifies gateway-internal reference URLs
	// returned by /v1/media/uploads/complete. Public GET/HEAD requests to this
	// path are always rejected with HTTP 403; only authenticated generation
	// endpoints expand them into short-lived object-storage URLs for the same user.
	PrivateMediaReferencePathPrefix = "/v1/media/refs/"

	privateMediaRefVersionR2    byte = 0x01
	privateMediaRefVersionCOS   byte = 0x02
	privateMediaRefDomain            = "beeftv-private-media-ref-v1"
	privateMediaResolvedReadTTL      = 2 * time.Hour
	defaultMediaReferenceOrigin      = "https://beeftv.cn"
)

var (
	ErrPrivateMediaReferenceInvalid = errors.New("参考素材链接无效或已过期，请重新上传")
	ErrPrivateMediaReferenceOwner   = errors.New("参考素材链接不属于当前账号，请重新上传")
)

type mediaReferencePublicOriginKey struct{}

// WithMediaReferencePublicOrigin attaches the request's canonical public origin
// (e.g. "https://beeftv.cn") so CompleteVideoReferenceUpload can mint a
// same-origin private reference URL without exposing direct COS/R2 download links.
func WithMediaReferencePublicOrigin(ctx context.Context, origin string) context.Context {
	trimmed := strings.TrimRight(strings.TrimSpace(origin), "/")
	if trimmed == "" {
		return ctx
	}
	return context.WithValue(ctx, mediaReferencePublicOriginKey{}, trimmed)
}

func mediaReferencePublicOrigin(ctx context.Context) string {
	if ctx != nil {
		if origin, ok := ctx.Value(mediaReferencePublicOriginKey{}).(string); ok && strings.TrimSpace(origin) != "" {
			return strings.TrimRight(strings.TrimSpace(origin), "/")
		}
	}
	return defaultMediaReferenceOrigin
}

type privateMediaReference struct {
	COS         bool
	UserID      int
	Kind        string
	Purpose     string
	Bytes       int64
	PublishedID []byte
	Mime        string
	Expiry      time.Time
}

// IsPrivateMediaReferencePath reports whether path targets a private reference handle.
func IsPrivateMediaReferencePath(path string) bool {
	if !strings.HasPrefix(path, PrivateMediaReferencePathPrefix) {
		return false
	}
	token := strings.TrimPrefix(path, PrivateMediaReferencePathPrefix)
	if slash := strings.IndexByte(token, '/'); slash >= 0 {
		token = token[:slash]
	}
	return len(token) >= 16 && strings.Count(token, ".") == 2
}

func isPrivateMediaReferenceHost(host string) bool {
	normalized := canonicalHost(host)
	if normalized == "" {
		return false
	}
	return isOwnMediaHost(normalized) || IsRequestHostAllowed(normalized)
}

func isPrivateMediaReferenceSchemeAllowed(u *url.URL) bool {
	if u == nil {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	return u.Scheme == "http" && IsAllowedDedicatedHTTPHost(canonicalHost(u.Host))
}

// MightContainPrivateMediaReference reports whether a raw JSON or multipart
// payload could possibly contain a gateway-issued private reference handle,
// including JSON-escaped slash encodings (\/ or \u002f).
func MightContainPrivateMediaReference(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	if bytes.Contains(body, []byte(PrivateMediaReferencePathPrefix)) {
		return true
	}
	if bytes.Contains(body, []byte(`\/v1\/media\/refs\/`)) {
		return true
	}
	return bytes.Contains(body, []byte("media")) && bytes.Contains(body, []byte("refs"))
}

// IsPrivateMediaReferenceURL reports whether raw is a well-formed HTTPS (or
// localhost HTTP in local preview) private media reference handle URL on a
// recognized platform host.
func IsPrivateMediaReferenceURL(raw string) bool {
	if len(raw) > 16384 || raw != strings.TrimSpace(raw) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.Opaque != "" {
		return false
	}
	if !isPrivateMediaReferenceSchemeAllowed(u) {
		return false
	}
	if !isPrivateMediaReferenceHost(u.Host) {
		return false
	}
	return IsPrivateMediaReferencePath(u.Path)
}

// IsDirectMediaOrPrivateRefHTTPS accepts either an external public HTTPS media
// URL or a gateway-issued private reference handle matching expectedKind on
// pre-Distribute input validation paths. Output validators and post-Distribute
// relay checks must keep using strict IsDirectImageHTTPS.
func IsDirectMediaOrPrivateRefHTTPS(raw, expectedKind string) bool {
	if IsDirectImageHTTPS(raw) {
		return true
	}
	token, ok := extractPrivateMediaReferenceToken(raw)
	if !ok {
		return false
	}
	legacy, _ := videoReferenceObjectStore()
	keyring := videoReferenceKeyring(legacy)
	if keyring == nil {
		return IsPrivateMediaReferenceURL(raw)
	}
	ref, err := decodePrivateMediaReference(keyring, token)
	if err != nil {
		return false
	}
	if expectedKind != "" && !strings.EqualFold(ref.Kind, expectedKind) {
		return false
	}
	return true
}

func extractPrivateMediaReferenceToken(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !strings.Contains(trimmed, PrivateMediaReferencePathPrefix) {
		return "", false
	}
	u, err := url.Parse(trimmed)
	if err != nil || !isPrivateMediaReferenceSchemeAllowed(u) || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.Opaque != "" {
		return "", false
	}
	if !isPrivateMediaReferenceHost(u.Host) {
		return "", false
	}
	if !strings.HasPrefix(u.Path, PrivateMediaReferencePathPrefix) {
		return "", false
	}
	token := strings.TrimPrefix(u.Path, PrivateMediaReferencePathPrefix)
	if slash := strings.IndexByte(token, '/'); slash >= 0 {
		token = token[:slash]
	}
	if token == "" {
		return "", false
	}
	return token, true
}

func encodePrivateMediaReference(keyring *DeliveryKeyring, ref privateMediaReference) (string, error) {
	if keyring == nil {
		return "", errVideoReferenceUploadUnavailable
	}
	userID, userOK := common.SafeInt64ToUint64(int64(ref.UserID))
	size, sizeOK := common.SafeInt64ToUint64(ref.Bytes)
	expUnix, expOK := common.SafeInt64ToUint64(ref.Expiry.UTC().Unix())
	kindCode, kindOK := videoReferenceKindCode(ref.Kind, ref.Purpose)
	if !userOK || !sizeOK || !expOK || !kindOK || userID == 0 || size == 0 || len(ref.PublishedID) != 16 {
		return "", errVideoReferenceUploadInvalid
	}
	mimeType := strings.TrimSpace(ref.Mime)
	if len(mimeType) < 1 || len(mimeType) > 64 {
		return "", errVideoReferenceUploadInvalid
	}
	kid := keyring.currentID
	key, ok := keyring.lookup(kid)
	if !ok {
		return "", errVideoReferenceUploadUnavailable
	}
	payload := make([]byte, 43+len(mimeType))
	payload[0] = privateMediaRefVersionR2
	if ref.COS {
		payload[0] = privateMediaRefVersionCOS
	}
	binary.BigEndian.PutUint64(payload[1:9], userID)
	payload[9] = kindCode
	binary.BigEndian.PutUint64(payload[10:18], size)
	copy(payload[18:34], ref.PublishedID)
	binary.BigEndian.PutUint64(payload[34:42], expUnix)
	payload[42] = byte(len(mimeType))
	copy(payload[43:], mimeType)
	mac := signDeliveryToken(key, privateMediaRefDomain, kid, payload)
	return base64.RawURLEncoding.EncodeToString(payload) + "." + kid + "." + base64.RawURLEncoding.EncodeToString(mac), nil
}

func decodePrivateMediaReference(keyring *DeliveryKeyring, raw string) (privateMediaReference, error) {
	var ref privateMediaReference
	parts := strings.Split(strings.TrimSpace(raw), ".")
	if len(parts) != 3 || keyring == nil {
		return ref, ErrPrivateMediaReferenceInvalid
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || len(payload) < 44 || (payload[0] != privateMediaRefVersionR2 && payload[0] != privateMediaRefVersionCOS) {
		return ref, ErrPrivateMediaReferenceInvalid
	}
	mimeLen := int(payload[42])
	if mimeLen <= 0 || mimeLen > 64 || len(payload) != 43+mimeLen {
		return ref, ErrPrivateMediaReferenceInvalid
	}
	kid := parts[1]
	providedMAC, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return ref, ErrPrivateMediaReferenceInvalid
	}
	key, ok := keyring.lookup(kid)
	if !ok {
		return ref, ErrPrivateMediaReferenceInvalid
	}
	want := signDeliveryToken(key, privateMediaRefDomain, kid, payload)
	if !hmac.Equal(providedMAC, want) {
		return ref, ErrPrivateMediaReferenceInvalid
	}
	userID, userOK := common.SafeUint64ToInt(binary.BigEndian.Uint64(payload[1:9]))
	kind, purpose, kindOK := videoReferenceKindAndPurpose(payload[9])
	size, sizeOK := common.SafeUint64ToInt64(binary.BigEndian.Uint64(payload[10:18]))
	expUnix, expOK := common.SafeUint64ToInt64(binary.BigEndian.Uint64(payload[34:42]))
	if !userOK || !kindOK || !sizeOK || !expOK || userID <= 0 || size <= 0 || size > VideoReferenceUploadMaxBytes(kind, purpose) {
		return ref, ErrPrivateMediaReferenceInvalid
	}
	publishedID := append([]byte(nil), payload[18:34]...)
	if err := validateObjectID(publishedID); err != nil {
		return ref, ErrPrivateMediaReferenceInvalid
	}
	mimeType := string(payload[43 : 43+mimeLen])
	if _, ok := canonicalVideoReferenceMime(kind, mimeType); !ok {
		return ref, ErrPrivateMediaReferenceInvalid
	}
	return privateMediaReference{
		COS:         payload[0] == privateMediaRefVersionCOS,
		UserID:      userID,
		Kind:        kind,
		Purpose:     purpose,
		Bytes:       size,
		PublishedID: publishedID,
		Mime:        mimeType,
		Expiry:      time.Unix(expUnix, 0).UTC(),
	}, nil
}

func mintPrivateMediaReferenceURL(ctx context.Context, keyring *DeliveryKeyring, ticket videoReferenceTicket, publishedID []byte, mime string) (string, time.Time, error) {
	now := videoReferenceNow().UTC()
	// Anchor expiry to ticket issuance so idempotent CompleteVideoReferenceUpload
	// replays always mint the exact same opaque handle URL across second ticks.
	expires := ticket.Expiry.UTC().Add(videoReferenceReadTTL - videoReferenceUploadTTL)
	if !expires.After(now.Add(time.Minute)) {
		expires = now.Add(videoReferenceReadTTL)
	}
	token, err := encodePrivateMediaReference(keyring, privateMediaReference{
		COS:         ticket.COS,
		UserID:      ticket.UserID,
		Kind:        ticket.Kind,
		Purpose:     ticket.Purpose,
		Bytes:       ticket.Bytes,
		PublishedID: publishedID,
		Mime:        mime,
		Expiry:      expires,
	})
	if err != nil {
		return "", time.Time{}, err
	}
	origin := mediaReferencePublicOrigin(ctx)
	return origin + PrivateMediaReferencePathPrefix + token, expires, nil
}

// ResolvePrivateMediaReferenceURL verifies a gateway-issued private reference
// URL against callerUserID and expands it into a short-lived COS/R2 signed GET
// URL for internal upstream model dispatch.
func ResolvePrivateMediaReferenceURL(ctx context.Context, callerUserID int, rawURL string) (string, bool, error) {
	token, matched := extractPrivateMediaReferenceToken(rawURL)
	if !matched {
		return rawURL, false, nil
	}
	legacy, _ := videoReferenceObjectStore()
	keyring := videoReferenceKeyring(legacy)
	ref, err := decodePrivateMediaReference(keyring, token)
	if err != nil {
		return "", true, ErrPrivateMediaReferenceInvalid
	}
	if !videoReferenceNow().UTC().Before(ref.Expiry) {
		return "", true, ErrPrivateMediaReferenceInvalid
	}
	if callerUserID <= 0 || ref.UserID != callerUserID {
		return "", true, ErrPrivateMediaReferenceOwner
	}
	objectKind := videoReferenceObjectKind(ref.Kind)
	key, err := referenceObjectKey(ref.COS, objectKind, ref.PublishedID)
	if err != nil {
		return "", true, ErrPrivateMediaReferenceInvalid
	}
	readURL, err := signedPrivateReferenceMediaURL(ctx, key, ref.Mime, privateMediaResolvedReadTTL)
	if err != nil {
		return "", true, errVideoReferenceUploadUnavailable
	}
	return readURL, true, nil
}

// signedPrivateReferenceMediaURL presigns an internal upstream GET URL without
// repeating COS retention DB writes on every generation request (retention was
// already recorded once for the full 24h+2h window at /complete).
func signedPrivateReferenceMediaURL(ctx context.Context, key, contentType string, ttl time.Duration) (string, error) {
	if backend := mediaObjectStoreForKey(key); backend != nil {
		if cos, ok := backend.(*COSObjectStore); ok {
			return cos.SignedURLWithoutRetain(ctx, key, ttl)
		}
	}
	return signedReferenceMediaURL(ctx, key, contentType, ttl)
}

// ResolvePrivateMediaReferencesInJSON rewrites any private reference URLs
// inside a JSON request payload into fresh short-lived object-storage URLs for
// the authenticated caller. Fast-paths when the path marker is absent.
func ResolvePrivateMediaReferencesInJSON(ctx context.Context, callerUserID int, body []byte) ([]byte, bool, error) {
	if !MightContainPrivateMediaReference(body) {
		return body, false, nil
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var parsed any
	if err := dec.Decode(&parsed); err != nil {
		return body, false, nil
	}
	changed := false
	resolvedCache := map[string]string{}
	var walk func(v any) (any, error)
	walk = func(v any) (any, error) {
		switch node := v.(type) {
		case string:
			if !strings.Contains(node, PrivateMediaReferencePathPrefix) {
				return node, nil
			}
			if cached, ok := resolvedCache[node]; ok {
				changed = true
				return cached, nil
			}
			resolved, matched, err := ResolvePrivateMediaReferenceURL(ctx, callerUserID, node)
			if err != nil {
				return nil, err
			}
			if matched {
				resolvedCache[node] = resolved
				changed = true
				return resolved, nil
			}
			return node, nil
		case []any:
			for i, item := range node {
				next, err := walk(item)
				if err != nil {
					return nil, err
				}
				node[i] = next
			}
			return node, nil
		case map[string]any:
			for k, item := range node {
				next, err := walk(item)
				if err != nil {
					return nil, err
				}
				node[k] = next
			}
			return node, nil
		default:
			return v, nil
		}
	}
	rewrittenVal, err := walk(parsed)
	if err != nil {
		return nil, false, err
	}
	if !changed {
		return body, false, nil
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(rewrittenVal); err != nil {
		return nil, false, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), true, nil
}

// ResolvePrivateMediaReferencesInMultipart rewrites private reference URLs in
// text fields of multipart/form-data payloads while preserving binary file parts.
func ResolvePrivateMediaReferencesInMultipart(ctx context.Context, callerUserID int, contentType string, body []byte) (string, []byte, bool, error) {
	if !MightContainPrivateMediaReference(body) {
		return contentType, body, false, nil
	}
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil || !strings.HasPrefix(strings.ToLower(mediaType), "multipart/") || params["boundary"] == "" {
		return contentType, body, false, nil
	}
	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	var out bytes.Buffer
	writer := multipart.NewWriter(&out)
	changed := false
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return contentType, body, false, nil
		}
		data, readErr := io.ReadAll(part)
		_ = part.Close()
		if readErr != nil {
			return contentType, body, false, nil
		}
		partChanged := false
		if part.FileName() == "" && MightContainPrivateMediaReference(data) {
			val := strings.TrimSpace(string(data))
			if strings.HasPrefix(val, "{") || strings.HasPrefix(val, "[") {
				rewrittenJSON, jsonChanged, jsonErr := ResolvePrivateMediaReferencesInJSON(ctx, callerUserID, data)
				if jsonErr != nil {
					return "", nil, false, jsonErr
				}
				if jsonChanged {
					data = rewrittenJSON
					changed = true
					partChanged = true
				}
			} else {
				resolved, matched, resolveErr := ResolvePrivateMediaReferenceURL(ctx, callerUserID, val)
				if resolveErr != nil {
					return "", nil, false, resolveErr
				}
				if matched {
					data = []byte(resolved)
					changed = true
					partChanged = true
				}
			}
		}
		hdr := make(textproto.MIMEHeader, len(part.Header))
		for k, vals := range part.Header {
			if partChanged && strings.EqualFold(k, "Content-Length") {
				continue
			}
			cp := make([]string, len(vals))
			copy(cp, vals)
			hdr[k] = cp
		}
		dst, createErr := writer.CreatePart(hdr)
		if createErr != nil {
			return "", nil, false, createErr
		}
		if _, writeErr := dst.Write(data); writeErr != nil {
			return "", nil, false, writeErr
		}
	}
	if err := writer.Close(); err != nil {
		return "", nil, false, err
	}
	if !changed {
		return contentType, body, false, nil
	}
	return writer.FormDataContentType(), out.Bytes(), true, nil
}

// PrivateMediaReferenceErrorStatus maps resolution failures to clear HTTP 400/503 responses.
func PrivateMediaReferenceErrorStatus(err error) (int, string, string) {
	switch {
	case errors.Is(err, ErrPrivateMediaReferenceOwner):
		return http.StatusForbidden, "media_reference_forbidden", ErrPrivateMediaReferenceOwner.Error()
	case errors.Is(err, ErrPrivateMediaReferenceInvalid):
		return http.StatusBadRequest, "invalid_media_reference", ErrPrivateMediaReferenceInvalid.Error()
	default:
		return http.StatusServiceUnavailable, "media_reference_unavailable", fmt.Sprintf("暂时无法读取参考素材，请稍后重试")
	}
}
