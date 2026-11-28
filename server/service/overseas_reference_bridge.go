package service

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"golang.org/x/sync/singleflight"
)

const (
	overseasReferenceBridgeCacheTTL = 6 * time.Hour
	overseasReferenceBridgeCacheMax = 2048
)

var imageJSONReferenceFields = [...]string{
	"image",
	"images",
	"reference_images",
	"ref_assets",
	"mask",
	"mask_image_url",
}

// OverseasReferenceReplacement records one COS -> R2 reference URL rewrite so
// downstream error attribution can still resolve the 1-based input slot even if
// the retried R2 request is rejected for content/dimension reasons.
type OverseasReferenceReplacement struct {
	OriginalURL string
	BridgedURL  string
}

type overseasCachedBridgeEntry struct {
	contentType string
	expiresAt   time.Time
}

type overseasReferenceBridgeCache struct {
	mu      sync.RWMutex
	entries map[string]overseasCachedBridgeEntry
}

func (c *overseasReferenceBridgeCache) key(store *R2ObjectStore, cosKey string) string {
	return fmt.Sprintf("%p\x00%s", store, cosKey)
}

func (c *overseasReferenceBridgeCache) get(store *R2ObjectStore, cosKey string, now time.Time) (string, bool) {
	if store == nil || cosKey == "" {
		return "", false
	}
	k := c.key(store, cosKey)
	c.mu.RLock()
	entry, ok := c.entries[k]
	c.mu.RUnlock()
	if !ok || !now.Before(entry.expiresAt) {
		return "", false
	}
	return entry.contentType, true
}

func (c *overseasReferenceBridgeCache) put(store *R2ObjectStore, cosKey, contentType string, now time.Time) {
	if store == nil || cosKey == "" || contentType == "" {
		return
	}
	k := c.key(store, cosKey)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]overseasCachedBridgeEntry)
	}
	if len(c.entries) >= overseasReferenceBridgeCacheMax {
		for existingKey, existing := range c.entries {
			if !now.Before(existing.expiresAt) {
				delete(c.entries, existingKey)
			}
		}
		if len(c.entries) >= overseasReferenceBridgeCacheMax {
			for existingKey := range c.entries {
				delete(c.entries, existingKey)
				break
			}
		}
	}
	c.entries[k] = overseasCachedBridgeEntry{
		contentType: contentType,
		expiresAt:   now.Add(overseasReferenceBridgeCacheTTL),
	}
}

var (
	overseasBridgeCache  overseasReferenceBridgeCache
	overseasBridgeFlight singleflight.Group
)

func activeR2ReferenceStore() (*R2ObjectStore, bool) {
	r2Store, ok := transientObjectStore.(*R2ObjectStore)
	if !ok || r2Store == nil || r2Store.api == nil || r2Store.keyring == nil || strings.TrimSpace(r2Store.deliveryBaseURL) == "" {
		return nil, false
	}
	return r2Store, true
}

func isTrustedCOSReferenceHost(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" {
		return false
	}
	if strings.Contains(h, ".cos.") && strings.HasSuffix(h, ".invalid") {
		return true
	}
	if !strings.HasSuffix(h, ".myqcloud.com") && !strings.HasSuffix(h, ".tencentcos.cn") {
		return false
	}
	if cosObjectStore != nil && cosObjectStore.R2ObjectStore != nil {
		bucket := strings.ToLower(strings.TrimSpace(cosObjectStore.bucket))
		if bucket != "" {
			return strings.HasPrefix(h, bucket+".cos.")
		}
	}
	return strings.Contains(h, ".cos.")
}

func parseSignedCOSTransientReference(sourceURL string) (cosKey, r2Key string, err error) {
	u, parseErr := url.Parse(strings.TrimSpace(sourceURL))
	if parseErr != nil || u.Scheme != "https" || !isTrustedCOSReferenceHost(u.Hostname()) || u.User != nil || u.Fragment != "" {
		return "", "", fmt.Errorf("invalid reference source URL")
	}
	q := u.Query()
	if q.Get("X-Amz-Signature") == "" && q.Get("q-signature") == "" && q.Get("signature") == "" {
		return "", "", fmt.Errorf("unsigned reference source URL")
	}
	cosKey = strings.TrimPrefix(u.EscapedPath(), "/")
	kind, objectID, keyErr := ParseObjectKey(cosKey)
	if keyErr != nil || !isCOSObjectKey(cosKey) || (kind != ObjectKindTransientImage && kind != ObjectKindTransientVideo) {
		return "", "", fmt.Errorf("unsupported reference object key")
	}
	r2Key, keyErr = BuildOpaqueObjectKey(kind, objectID)
	if keyErr != nil {
		return "", "", keyErr
	}
	return cosKey, r2Key, nil
}

// IsSignedCOSTransientReferenceURL reports whether sourceURL is a presigned URL
// pointing to a trusted transient image/video object in our managed COS bucket.
func IsSignedCOSTransientReferenceURL(sourceURL string) bool {
	_, _, err := parseSignedCOSTransientReference(sourceURL)
	return err == nil
}

// LookupCachedOverseasReferenceMediaURL returns a freshly signed R2 delivery URL
// with zero network I/O when cosKey was already mirrored to R2 within the local
// process cache TTL.
func LookupCachedOverseasReferenceMediaURL(ctx context.Context, sourceURL string) (string, bool) {
	if cosObjectStore == nil {
		return "", false
	}
	r2Store, ok := activeR2ReferenceStore()
	if !ok {
		return "", false
	}
	cosKey, r2Key, err := parseSignedCOSTransientReference(sourceURL)
	if err != nil {
		return "", false
	}
	contentType, cached := overseasBridgeCache.get(r2Store, cosKey, videoReferenceNow())
	if !cached {
		return "", false
	}
	signed, signErr := signedReferenceMediaURL(ctx, r2Key, contentType, videoReferenceReadTTL)
	if signErr != nil || strings.TrimSpace(signed) == "" {
		return "", false
	}
	return signed, true
}

// IsOverseasUpstreamEndpoint reports whether an upstream API URL targets a
// public non-mainland provider where pulling mainland COS directly can hit
// cross-border jitter and should fall back to the R2 edge store on timeout.
func IsOverseasUpstreamEndpoint(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" || host == "localhost" || host == "image-account-sidecar" || net.ParseIP(host) != nil || !strings.Contains(host, ".") {
		return false
	}
	for _, suffix := range []string{".local", ".localhost", ".internal", ".lan", ".home", ".test", ".invalid"} {
		if strings.HasSuffix(host, suffix) {
			return false
		}
	}
	if strings.HasSuffix(host, ".tencentcloudapi.com") {
		return strings.Contains(host, ".intl.")
	}
	if strings.HasSuffix(host, ".volcengineapi.com") {
		return false
	}
	if strings.HasSuffix(host, ".aliyuncs.com") {
		return strings.Contains(host, "-intl.") ||
			strings.Contains(host, "oss-ap-") ||
			strings.Contains(host, "oss-us-") ||
			strings.Contains(host, "oss-eu-") ||
			strings.Contains(host, "oss-me-")
	}
	return !isDomesticMediaSourceURL(rawURL)
}

// IsUpstreamReferenceDownloadTimeout recognizes pre-generation 4xx rejections
// caused by an upstream provider timing out while fetching an input reference
// media URL (such as BytePlus Ark's 10s image download cap).
func IsUpstreamReferenceDownloadTimeout(apiErr *types.NewAPIError) bool {
	return ShouldBridgeOverseasReferenceTimeout(apiErr, nil)
}

func isCOSTransientReferenceObjectURL(rawURL string) bool {
	trimmed := strings.TrimSpace(rawURL)
	trimmed = strings.TrimRight(trimmed, ".,;:!?)…'\"`]> ")
	if qIdx := strings.IndexAny(trimmed, "?#"); qIdx >= 0 {
		trimmed = trimmed[:qIdx]
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme != "https" || !isTrustedCOSReferenceHost(u.Hostname()) || u.User != nil {
		return false
	}
	cosKey := strings.TrimPrefix(u.EscapedPath(), "/")
	kind, _, keyErr := ParseObjectKey(cosKey)
	return keyErr == nil && isCOSObjectKey(cosKey) && (kind == ObjectKindTransientImage || kind == ObjectKindTransientVideo)
}

// ShouldBridgeOverseasReferenceTimeout reuses the shared download classifier and
// requires any embedded URL in the 4xx error to match one of the request's input
// reference slots (or a trusted COS reference object), preventing retries on
// unrelated or output-side download errors.
func ShouldBridgeOverseasReferenceTimeout(apiErr *types.NewAPIError, slots []relaycommon.ReferenceMediaSlot) bool {
	if apiErr == nil {
		return false
	}
	switch apiErr.StatusCode {
	case http.StatusBadRequest, http.StatusRequestTimeout, http.StatusUnprocessableEntity, http.StatusFailedDependency:
	default:
		return false
	}
	cls := relaycommon.ClassifyUpstreamReferenceDownload(string(apiErr.GetErrorCode()), apiErr.RawError(), slots)
	if !cls.IsDownloadTimeout {
		return false
	}
	if len(cls.EmbeddedURLs) > 0 {
		if cls.MatchedSlot != nil {
			for _, candidate := range cls.MatchedSlot.URLs {
				if _, _, err := parseSignedCOSTransientReference(candidate); err == nil {
					return true
				}
			}
			return false
		}
		for _, embedded := range cls.EmbeddedURLs {
			if isCOSTransientReferenceObjectURL(embedded) {
				return true
			}
		}
		return false
	}
	return cls.BlamesInputMedia
}

// RewriteCachedOverseasReferenceJSON replaces any COS reference URLs in a JSON
// image payload that are already warm in the R2 bridge cache (zero network I/O).
func RewriteCachedOverseasReferenceJSON(ctx context.Context, body []byte) ([]byte, []OverseasReferenceReplacement) {
	return RewriteCachedOverseasReferenceJSONFields(ctx, body, imageJSONReferenceFields[:])
}

// RewriteCachedOverseasReferenceJSONFields replaces signed COS transient
// reference URLs in the named JSON fields using only the local warm R2 bridge
// cache (zero network I/O).
func RewriteCachedOverseasReferenceJSONFields(ctx context.Context, body []byte, fields []string) ([]byte, []OverseasReferenceReplacement) {
	updated, replacements, _ := rewriteOverseasReferenceJSONFields(ctx, body, fields, func(c context.Context, rawURL string) (string, error) {
		if bridged, ok := LookupCachedOverseasReferenceMediaURL(c, rawURL); ok {
			return bridged, nil
		}
		return "", nil
	})
	return updated, replacements
}

var overseasReferenceBridgeResolver = BridgeOverseasReferenceMediaURL

// SetOverseasReferenceBridgeForTest overrides the COS -> R2 reference bridge
// function in cross-package relay tests and returns a restore callback.
func SetOverseasReferenceBridgeForTest(fn func(context.Context, string) (string, error)) func() {
	prev := overseasReferenceBridgeResolver
	if fn == nil {
		overseasReferenceBridgeResolver = BridgeOverseasReferenceMediaURL
	} else {
		overseasReferenceBridgeResolver = fn
	}
	return func() {
		overseasReferenceBridgeResolver = prev
	}
}

// BridgeOverseasReferenceJSON mirrors all signed COS transient reference URLs in
// a JSON image payload to the R2 edge store and rewrites them in place.
func BridgeOverseasReferenceJSON(ctx context.Context, body []byte) ([]byte, []OverseasReferenceReplacement, error) {
	return BridgeOverseasReferenceJSONFields(ctx, body, imageJSONReferenceFields[:])
}

// BridgeOverseasReferenceJSONFields mirrors all signed COS transient reference
// URLs in the named JSON fields to the R2 edge store and rewrites them in place.
func BridgeOverseasReferenceJSONFields(ctx context.Context, body []byte, fields []string) ([]byte, []OverseasReferenceReplacement, error) {
	return rewriteOverseasReferenceJSONFields(ctx, body, fields, overseasReferenceBridgeResolver)
}

func rewriteOverseasReferenceJSONFields(
	ctx context.Context,
	body []byte,
	fields []string,
	resolver func(context.Context, string) (string, error),
) ([]byte, []OverseasReferenceReplacement, error) {
	if len(body) == 0 || len(fields) == 0 || resolver == nil || !gjson.ValidBytes(body) {
		return body, nil, nil
	}
	updated := body
	resolvedBySource := make(map[string]string)
	var replacements []OverseasReferenceReplacement
	var lastErr error

	resolveOne := func(rawURL string) string {
		trimmed := strings.TrimSpace(rawURL)
		if trimmed == "" {
			return ""
		}
		if _, _, err := parseSignedCOSTransientReference(trimmed); err != nil {
			return ""
		}
		if cached, seen := resolvedBySource[trimmed]; seen {
			return cached
		}
		bridged, err := resolver(ctx, trimmed)
		if err != nil {
			lastErr = err
			resolvedBySource[trimmed] = ""
			return ""
		}
		bridged = strings.TrimSpace(bridged)
		resolvedBySource[trimmed] = bridged
		if bridged != "" && bridged != trimmed {
			replacements = append(replacements, OverseasReferenceReplacement{
				OriginalURL: trimmed,
				BridgedURL:  bridged,
			})
			return bridged
		}
		return ""
	}

	for _, field := range fields {
		res := gjson.GetBytes(updated, field)
		if !res.Exists() {
			continue
		}
		switch {
		case res.Type == gjson.String:
			if bridged := resolveOne(res.String()); bridged != "" {
				if next, err := sjson.SetBytes(updated, field, bridged); err == nil {
					updated = next
				}
			}
		case res.IsArray():
			for idx, elem := range res.Array() {
				if elem.Type != gjson.String {
					continue
				}
				if bridged := resolveOne(elem.String()); bridged != "" {
					if next, err := sjson.SetBytes(updated, fmt.Sprintf("%s.%d", field, idx), bridged); err == nil {
						updated = next
					}
				}
			}
		}
	}
	return updated, replacements, lastErr
}
