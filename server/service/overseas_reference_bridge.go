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

type overseasBridgeTarget struct {
	r2Store         *R2ObjectStore
	deliveryBaseURL string
	keyring         *DeliveryKeyring
}

func (c *overseasReferenceBridgeCache) key(target overseasBridgeTarget, cosKey string) string {
	return fmt.Sprintf("%p\x00%s\x00%s", target.r2Store, target.deliveryBaseURL, cosKey)
}

func (c *overseasReferenceBridgeCache) get(target overseasBridgeTarget, cosKey string, now time.Time) (string, bool) {
	if target.keyring == nil || target.deliveryBaseURL == "" || cosKey == "" {
		return "", false
	}
	k := c.key(target, cosKey)
	c.mu.RLock()
	entry, ok := c.entries[k]
	c.mu.RUnlock()
	if !ok || !now.Before(entry.expiresAt) {
		return "", false
	}
	return entry.contentType, true
}

func (c *overseasReferenceBridgeCache) put(target overseasBridgeTarget, cosKey, contentType string, now time.Time) {
	if target.keyring == nil || target.deliveryBaseURL == "" || cosKey == "" || contentType == "" {
		return
	}
	k := c.key(target, cosKey)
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

func (c *overseasReferenceBridgeCache) delete(target overseasBridgeTarget, cosKey string) {
	if target.keyring == nil || target.deliveryBaseURL == "" || cosKey == "" {
		return
	}
	k := c.key(target, cosKey)
	c.mu.Lock()
	delete(c.entries, k)
	c.mu.Unlock()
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

func activeOverseasBridgeTarget() (overseasBridgeTarget, bool) {
	if r2Store, ok := activeR2ReferenceStore(); ok {
		return overseasBridgeTarget{
			r2Store:         r2Store,
			deliveryBaseURL: strings.TrimRight(strings.TrimSpace(r2Store.deliveryBaseURL), "/"),
			keyring:         r2Store.keyring,
		}, true
	}
	if imageDelivery != nil && imageDelivery.keyring != nil && strings.TrimSpace(imageDelivery.deliveryBaseURL) != "" {
		return overseasBridgeTarget{
			deliveryBaseURL: strings.TrimRight(strings.TrimSpace(imageDelivery.deliveryBaseURL), "/"),
			keyring:         imageDelivery.keyring,
		}, true
	}
	return overseasBridgeTarget{}, false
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
	target, ok := activeOverseasBridgeTarget()
	if !ok {
		return "", false
	}
	cosKey, r2Key, err := parseSignedCOSTransientReference(sourceURL)
	if err != nil {
		return "", false
	}
	contentType, cached := overseasBridgeCache.get(target, cosKey, videoReferenceNow())
	if !cached {
		return "", false
	}
	signed, signErr := signedOverseasBridgedURL(ctx, target, r2Key, contentType, videoReferenceReadTTL)
	if signErr != nil || strings.TrimSpace(signed) == "" {
		return "", false
	}
	return signed, true
}

// InvalidateOverseasReferenceBridgeURL evicts a cached COS -> R2 bridge entry
// when an upstream provider fails to fetch the bridged delivery URL (for
// example after a Worker 502/404), preventing 6-hour cache poisoning.
func InvalidateOverseasReferenceBridgeURL(sourceURL string) {
	target, ok := activeOverseasBridgeTarget()
	if !ok {
		return
	}
	cosKey, _, err := parseSignedCOSTransientReference(sourceURL)
	if err != nil {
		return
	}
	overseasBridgeCache.delete(target, cosKey)
}

// InvalidateOverseasReferenceReplacements evicts all COS -> R2 bridge cache
// entries referenced in replacements.
func InvalidateOverseasReferenceReplacements(replacements []OverseasReferenceReplacement) {
	for _, rep := range replacements {
		overseasReferenceCacheInvalidator(rep.OriginalURL)
	}
}

// ShouldInvalidateOverseasBridgeFailure reports whether an upstream error
// indicates a failure to fetch one of the bridged R2 delivery URLs in
// replacements, so callers can immediately evict the cache entry and fall back
// to the original COS URL.
func ShouldInvalidateOverseasBridgeFailure(apiErr *types.NewAPIError, replacements []OverseasReferenceReplacement) bool {
	return shouldInvalidateOverseasBridgeFailure(apiErr, replacements, false)
}

// ShouldInvalidateExplicitOverseasBridgeFailure matches only when the upstream
// error explicitly names one of the bridged R2 URLs in replacements. Mixed
// requests that still contain un-bridged COS references use this check before
// attempting to bridge the remaining COS inputs.
func ShouldInvalidateExplicitOverseasBridgeFailure(apiErr *types.NewAPIError, replacements []OverseasReferenceReplacement) bool {
	return shouldInvalidateOverseasBridgeFailure(apiErr, replacements, true)
}

func shouldInvalidateOverseasBridgeFailure(apiErr *types.NewAPIError, replacements []OverseasReferenceReplacement, explicitURLOnly bool) bool {
	if apiErr == nil || len(replacements) == 0 {
		return false
	}
	slots := make([]relaycommon.ReferenceMediaSlot, 0, len(replacements))
	bridgedNorms := make(map[string]struct{}, len(replacements))
	for i, rep := range replacements {
		if norm := relaycommon.NormalizeReferenceURLIdentity(rep.BridgedURL); norm != "" {
			bridgedNorms[norm] = struct{}{}
		}
		slots = append(slots, relaycommon.ReferenceMediaSlot{
			Kind:    "image",
			Ordinal: i + 1,
			URLs:    []string{rep.BridgedURL},
		})
	}
	cls := relaycommon.ClassifyUpstreamReferenceDownload(string(apiErr.GetErrorCode()), apiErr.RawError(), slots)
	if !cls.IsDownloadTimeout && !cls.IsDownloadFailure && !cls.IsUnreadableMediaFetch {
		return false
	}
	if len(cls.EmbeddedURLs) > 0 {
		if cls.MatchedSlot != nil {
			return true
		}
		for _, embedded := range cls.EmbeddedURLs {
			if _, ok := bridgedNorms[relaycommon.NormalizeReferenceURLIdentity(embedded)]; ok {
				return true
			}
		}
		return false
	}
	if explicitURLOnly {
		return false
	}
	return cls.BlamesInputMedia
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

// IsUpstreamUnreadableMediaFetch recognizes BytePlus/Ark pre-generation 400/422
// rejections ("could not be read or decoded. Check that the URL is accessible")
// that can mask cross-border media fetch timeouts.
func IsUpstreamUnreadableMediaFetch(apiErr *types.NewAPIError, slots []relaycommon.ReferenceMediaSlot) bool {
	if apiErr == nil || (apiErr.StatusCode != http.StatusBadRequest && apiErr.StatusCode != http.StatusUnprocessableEntity) {
		return false
	}
	cls := relaycommon.ClassifyUpstreamReferenceDownload(string(apiErr.GetErrorCode()), apiErr.RawError(), slots)
	if !cls.IsUnreadableMediaFetch {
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

// ShouldRetryUpstreamReferenceDownloadTimeout reports whether an upstream
// 4xx error indicates a transient download timeout on an input reference image
// across any channel (overseas R2-bridgeable or domestic direct COS retry).
func ShouldRetryUpstreamReferenceDownloadTimeout(apiErr *types.NewAPIError, slots []relaycommon.ReferenceMediaSlot) bool {
	return ShouldBridgeOverseasReferenceTimeout(apiErr, slots)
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
		if bridged, ok := overseasReferenceCacheLookup(c, rawURL); ok {
			return bridged, nil
		}
		return "", nil
	})
	return updated, replacements
}

var (
	overseasReferenceBridgeResolver   = BridgeOverseasReferenceMediaURL
	overseasReferenceCacheLookup      = LookupCachedOverseasReferenceMediaURL
	overseasReferenceCacheInvalidator = InvalidateOverseasReferenceBridgeURL
)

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

// SetOverseasReferenceCacheHooksForTest overrides the warm-cache lookup and
// eviction hooks in cross-package relay tests and returns a restore callback.
func SetOverseasReferenceCacheHooksForTest(
	lookup func(context.Context, string) (string, bool),
	invalidate func(string),
) func() {
	prevLookup := overseasReferenceCacheLookup
	prevInvalidate := overseasReferenceCacheInvalidator
	if lookup == nil {
		overseasReferenceCacheLookup = LookupCachedOverseasReferenceMediaURL
	} else {
		overseasReferenceCacheLookup = lookup
	}
	if invalidate == nil {
		overseasReferenceCacheInvalidator = InvalidateOverseasReferenceBridgeURL
	} else {
		overseasReferenceCacheInvalidator = invalidate
	}
	return func() {
		overseasReferenceCacheLookup = prevLookup
		overseasReferenceCacheInvalidator = prevInvalidate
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
