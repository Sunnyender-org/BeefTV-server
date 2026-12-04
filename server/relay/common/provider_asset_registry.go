package common

import (
	"container/list"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	maxExpiredScanPerPut   = 8
	maxCleanupDrainPerPut  = 4
	maxPendingCleanupQueue = 2048
)

var tokenFallbackSeq atomic.Uint64

// NewProviderAssetToken generates a globally unique hex-suffixed identifier for
// upstream asset groups and idempotency sessions across restarts and instances.
func NewProviderAssetToken(prefix string) string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err == nil {
		return prefix + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("%s%016x%016x", prefix, uint64(time.Now().UnixNano()), tokenFallbackSeq.Add(1))
}

// ProviderAssetEntry represents one cached upstream reference asset.
type ProviderAssetEntry struct {
	ScopeKey, IdentityKey, AssetID, GroupID string
	CreatedAt, LastUsedAt                   time.Time
}

type providerAssetScope struct {
	lru            *list.List
	byIdentity     map[string]*list.Element
	pendingCleanup []ProviderAssetEntry
	groupPins      map[string]int
}

type pinnedAssetGroup struct {
	scopeKey string
	groupID  string
}

// ProviderAssetRegistry is a thread-safe, account-scoped TTL + LRU asset cache
// with singleflight deduplication, active-task pinning, and grace-delayed cleanup.
type ProviderAssetRegistry struct {
	ttl          time.Duration
	cleanupGrace time.Duration
	mu           sync.Mutex
	scopes       map[string]*providerAssetScope
	taskPins     map[string][]pinnedAssetGroup
	flights      singleflight.Group
}

func NewProviderAssetRegistry(ttl time.Duration) *ProviderAssetRegistry {
	return NewProviderAssetRegistryWithGrace(ttl, 0)
}

func NewProviderAssetRegistryWithGrace(ttl, cleanupGrace time.Duration) *ProviderAssetRegistry {
	return &ProviderAssetRegistry{
		ttl:          ttl,
		cleanupGrace: cleanupGrace,
		scopes:       make(map[string]*providerAssetScope),
		taskPins:     make(map[string][]pinnedAssetGroup),
	}
}

func (r *ProviderAssetRegistry) SetCleanupGrace(grace time.Duration) {
	r.mu.Lock()
	r.cleanupGrace = grace
	r.mu.Unlock()
}

func (r *ProviderAssetRegistry) isExpired(entry *ProviderAssetEntry, now time.Time) bool {
	return r.ttl > 0 && now.Sub(entry.CreatedAt) >= r.ttl
}

func (r *ProviderAssetRegistry) ensureScopeLocked(scopeKey string) *providerAssetScope {
	scope, ok := r.scopes[scopeKey]
	if !ok {
		scope = &providerAssetScope{
			lru:        list.New(),
			byIdentity: make(map[string]*list.Element),
			groupPins:  make(map[string]int),
		}
		r.scopes[scopeKey] = scope
	}
	return scope
}

// PinTaskGroup retains groupID in scopeKey on behalf of publicTaskID until
// ReleaseTaskPins(publicTaskID) is called, preventing eviction cleanup while
// a video submission or generation task is still in flight.
func (r *ProviderAssetRegistry) PinTaskGroup(publicTaskID, scopeKey, groupID string) {
	if publicTaskID == "" || scopeKey == "" || groupID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, existing := range r.taskPins[publicTaskID] {
		if existing.scopeKey == scopeKey && existing.groupID == groupID {
			return
		}
	}
	scope := r.ensureScopeLocked(scopeKey)
	scope.groupPins[groupID]++
	r.taskPins[publicTaskID] = append(r.taskPins[publicTaskID], pinnedAssetGroup{
		scopeKey: scopeKey,
		groupID:  groupID,
	})
}

// ReleaseTaskPins releases all cached-group pins held by publicTaskID.
func (r *ProviderAssetRegistry) ReleaseTaskPins(publicTaskID string) {
	if publicTaskID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	pins := r.taskPins[publicTaskID]
	if len(pins) == 0 {
		return
	}
	delete(r.taskPins, publicTaskID)
	for _, pin := range pins {
		scope, ok := r.scopes[pin.scopeKey]
		if !ok {
			continue
		}
		if n := scope.groupPins[pin.groupID] - 1; n > 0 {
			scope.groupPins[pin.groupID] = n
		} else {
			delete(scope.groupPins, pin.groupID)
		}
	}
}

func (r *ProviderAssetRegistry) enqueueCleanupLocked(scope *providerAssetScope, entry ProviderAssetEntry, now time.Time) {
	if entry.AssetID == "" && entry.GroupID == "" {
		return
	}
	if entry.LastUsedAt.IsZero() {
		entry.LastUsedAt = now
	}
	if len(scope.pendingCleanup) >= maxPendingCleanupQueue {
		scope.pendingCleanup = scope.pendingCleanup[1:]
	}
	scope.pendingCleanup = append(scope.pendingCleanup, entry)
}

func (r *ProviderAssetRegistry) drainMatureScopeLocked(scope *providerAssetScope, now time.Time, limit int) []ProviderAssetEntry {
	if scope == nil || limit <= 0 || len(scope.pendingCleanup) == 0 {
		return nil
	}
	var ready []ProviderAssetEntry
	keep := scope.pendingCleanup[:0]
	for _, ev := range scope.pendingCleanup {
		pinned := ev.GroupID != "" && scope.groupPins[ev.GroupID] > 0
		mature := r.cleanupGrace <= 0 || now.Sub(ev.LastUsedAt) >= r.cleanupGrace
		if len(ready) < limit && !pinned && mature {
			ready = append(ready, ev)
		} else {
			keep = append(keep, ev)
		}
	}
	scope.pendingCleanup = keep
	return ready
}

// DrainMatureEvictions returns up to limit unpinned evicted entries belonging
// strictly to scopeKey whose cleanup grace period since LastUsedAt has elapsed.
func (r *ProviderAssetRegistry) DrainMatureEvictions(scopeKey string, now time.Time, limit int) []ProviderAssetEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.drainMatureScopeLocked(r.scopes[scopeKey], now, limit)
}

func (r *ProviderAssetRegistry) Get(scopeKey, identityKey string, now time.Time) (ProviderAssetEntry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	scope, ok := r.scopes[scopeKey]
	if !ok {
		return ProviderAssetEntry{}, false
	}
	elem, ok := scope.byIdentity[identityKey]
	if !ok {
		return ProviderAssetEntry{}, false
	}
	entry := elem.Value.(*ProviderAssetEntry)
	if r.isExpired(entry, now) {
		scope.lru.MoveToBack(elem)
		return ProviderAssetEntry{}, false
	}
	entry.LastUsedAt = now
	scope.lru.MoveToFront(elem)
	return *entry, true
}

// Put inserts or updates entry in scopeKey, scans a bounded tail of expired
// entries, trims capacity into scopeKey's cleanup queue, and returns at most a
// small batch of mature unpinned entries belonging strictly to scopeKey.
func (r *ProviderAssetRegistry) Put(scopeKey string, entry ProviderAssetEntry, capacity int, now time.Time) []ProviderAssetEntry {
	if entry.ScopeKey == "" {
		entry.ScopeKey = scopeKey
	}
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = now
	}
	if entry.LastUsedAt.IsZero() {
		entry.LastUsedAt = now
	}
	if capacity < 1 {
		capacity = 1
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	scope := r.ensureScopeLocked(scopeKey)

	scanned := 0
	for elem := scope.lru.Back(); elem != nil && scanned < maxExpiredScanPerPut; {
		prev := elem.Prev()
		scanned++
		old := elem.Value.(*ProviderAssetEntry)
		if old.IdentityKey != entry.IdentityKey && r.isExpired(old, now) {
			scope.lru.Remove(elem)
			delete(scope.byIdentity, old.IdentityKey)
			r.enqueueCleanupLocked(scope, *old, now)
		}
		elem = prev
	}

	if elem, ok := scope.byIdentity[entry.IdentityKey]; ok {
		old := elem.Value.(*ProviderAssetEntry)
		if (old.AssetID != "" && old.AssetID != entry.AssetID) && (old.GroupID == "" || old.GroupID != entry.GroupID) {
			r.enqueueCleanupLocked(scope, *old, now)
		}
		*old = entry
		scope.lru.MoveToFront(elem)
	} else {
		stored := entry
		scope.byIdentity[entry.IdentityKey] = scope.lru.PushFront(&stored)
	}

	for scope.lru.Len() > capacity {
		back := scope.lru.Back()
		if back == nil {
			break
		}
		old := back.Value.(*ProviderAssetEntry)
		scope.lru.Remove(back)
		delete(scope.byIdentity, old.IdentityKey)
		if old.IdentityKey != entry.IdentityKey {
			r.enqueueCleanupLocked(scope, *old, now)
		}
	}
	return r.drainMatureScopeLocked(scope, now, maxCleanupDrainPerPut)
}

func (r *ProviderAssetRegistry) Delete(scopeKey, identityKey string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	scope, ok := r.scopes[scopeKey]
	if !ok {
		return
	}
	if elem, ok := scope.byIdentity[identityKey]; ok {
		scope.lru.Remove(elem)
		delete(scope.byIdentity, identityKey)
	}
	if scope.lru.Len() == 0 && len(scope.pendingCleanup) == 0 && len(scope.groupPins) == 0 {
		delete(r.scopes, scopeKey)
	}
}

// DeleteIfAssetID removes identityKey from scopeKey only when its cached
// AssetID still matches assetID, so a stale caller never evicts a fresh asset
// re-registered by a concurrent request.
func (r *ProviderAssetRegistry) DeleteIfAssetID(scopeKey, identityKey, assetID string) bool {
	if scopeKey == "" || identityKey == "" || assetID == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	scope, ok := r.scopes[scopeKey]
	if !ok {
		return false
	}
	elem, ok := scope.byIdentity[identityKey]
	if !ok {
		return false
	}
	entry := elem.Value.(*ProviderAssetEntry)
	if entry.AssetID != assetID {
		return false
	}
	scope.lru.Remove(elem)
	delete(scope.byIdentity, identityKey)
	if scope.lru.Len() == 0 && len(scope.pendingCleanup) == 0 && len(scope.groupPins) == 0 {
		delete(r.scopes, scopeKey)
	}
	return true
}

func (r *ProviderAssetRegistry) ContainsAssetID(scopeKey, assetID string) bool {
	if scopeKey == "" || assetID == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	scope, ok := r.scopes[scopeKey]
	if !ok {
		return false
	}
	for elem := scope.lru.Front(); elem != nil; elem = elem.Next() {
		if entry := elem.Value.(*ProviderAssetEntry); entry.AssetID == assetID {
			return true
		}
	}
	return false
}

func (r *ProviderAssetRegistry) EvictOldest(scopeKey string) (ProviderAssetEntry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	scope, ok := r.scopes[scopeKey]
	if !ok || scope.lru.Back() == nil {
		return ProviderAssetEntry{}, false
	}
	back := scope.lru.Back()
	old := back.Value.(*ProviderAssetEntry)
	scope.lru.Remove(back)
	delete(scope.byIdentity, old.IdentityKey)
	if scope.lru.Len() == 0 && len(scope.pendingCleanup) == 0 && len(scope.groupPins) == 0 {
		delete(r.scopes, scopeKey)
	}
	return *old, true
}

func (r *ProviderAssetRegistry) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.scopes = make(map[string]*providerAssetScope)
	r.taskPins = make(map[string][]pinnedAssetGroup)
}

func (r *ProviderAssetRegistry) DoSingleflight(flightKey string, fn func() (ProviderAssetEntry, error)) (ProviderAssetEntry, error) {
	return r.DoSingleflightContext(context.Background(), flightKey, fn)
}

func (r *ProviderAssetRegistry) DoSingleflightContext(ctx context.Context, flightKey string, fn func() (ProviderAssetEntry, error)) (ProviderAssetEntry, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ProviderAssetEntry{}, err
	}
	ch := r.flights.DoChan(flightKey, func() (any, error) { return fn() })
	select {
	case <-ctx.Done():
		return ProviderAssetEntry{}, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return ProviderAssetEntry{}, res.Err
		}
		entry, _ := res.Val.(ProviderAssetEntry)
		return entry, nil
	}
}

// NormalizedManagedCOSObjectIdentity matches immutable BeefAPI transient COS
// object URLs on the exact configured managed bucket(s) and strips only known
// presign signature parameters. Foreign buckets, unconfigured environments, and
// URLs carrying transform or non-signature query parameters return false.
func NormalizedManagedCOSObjectIdentity(rawURL string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.Port() != "" {
		return "", false
	}
	if !hasOnlyCOSSignatureQuery(u.RawQuery) {
		return "", false
	}
	canonicalHost, ok := matchConfiguredManagedCOSHost(strings.ToLower(u.Hostname()))
	if !ok {
		return "", false
	}
	escapedPath := u.EscapedPath()
	var hexID string
	switch {
	case strings.HasPrefix(escapedPath, "/transient/image/v1/cos-object/"):
		hexID = strings.TrimPrefix(escapedPath, "/transient/image/v1/cos-object/")
	case strings.HasPrefix(escapedPath, "/transient/video/v1/cos-object/"):
		hexID = strings.TrimPrefix(escapedPath, "/transient/video/v1/cos-object/")
	case strings.HasPrefix(escapedPath, "/transient/video/v1/image-reference/"):
		hexID = strings.TrimPrefix(escapedPath, "/transient/video/v1/image-reference/")
	default:
		return "", false
	}
	if !isLowerHex32(hexID) {
		return "", false
	}
	return canonicalHost + escapedPath, true
}

func matchConfiguredManagedCOSHost(host string) (string, bool) {
	pairs := [][2]string{
		{strings.ToLower(strings.TrimSpace(os.Getenv("COS_OBJECT_BUCKET"))), strings.ToLower(strings.TrimSpace(os.Getenv("COS_OBJECT_REGION")))},
		{strings.ToLower(strings.TrimSpace(os.Getenv("COS_VIDEO_BUCKET"))), strings.ToLower(strings.TrimSpace(os.Getenv("COS_VIDEO_REGION")))},
	}
	for _, pair := range pairs {
		bucket, region := pair[0], pair[1]
		if bucket == "" || region == "" {
			continue
		}
		canonical := bucket + ".cos." + region + ".myqcloud.com"
		for _, candidate := range []string{
			canonical,
			bucket + ".cos." + region + ".tencentcos.cn",
			bucket + ".cos-internal." + region + ".myqcloud.com",
			bucket + ".cos-internal." + region + ".tencentcos.cn",
		} {
			if host == candidate {
				return canonical, true
			}
		}
	}
	return "", false
}

func hasOnlyCOSSignatureQuery(rawQuery string) bool {
	if rawQuery == "" {
		return true
	}
	for _, part := range strings.Split(rawQuery, "&") {
		if part == "" {
			return false
		}
		eq := strings.IndexByte(part, '=')
		if eq <= 0 {
			return false
		}
		key, err := url.QueryUnescape(part[:eq])
		if err != nil {
			return false
		}
		lower := strings.ToLower(strings.TrimSpace(key))
		if strings.HasPrefix(lower, "q-sign-") ||
			lower == "q-ak" ||
			lower == "q-key-time" ||
			lower == "q-header-list" ||
			lower == "q-url-param-list" ||
			lower == "q-signature" ||
			lower == "x-cos-security-token" ||
			strings.HasPrefix(lower, "x-amz-") {
			continue
		}
		return false
	}
	return true
}

func isLowerHex32(s string) bool {
	if len(s) != 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !((s[i] >= '0' && s[i] <= '9') || (s[i] >= 'a' && s[i] <= 'f')) {
			return false
		}
	}
	return true
}
