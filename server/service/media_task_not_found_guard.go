package service

import (
	"sync"
	"time"
)

const (
	mediaTaskNotFoundCacheTTL          = 30 * time.Second
	mediaTaskNotFoundRateWindow        = 60 * time.Second
	mediaTaskNotFoundRateLimit         = 6
	mediaTaskNotFoundRetryAfterSeconds = 60
	mediaTaskNotFoundMaxEntries        = 8192
)

var mediaTaskNotFoundKinds = [...]string{"", "image", "video", "upscale", "audio"}

type mediaTaskNotFoundCacheKey struct {
	userID  int
	tokenID int
	market  string
	ref     string
	kind    string
}

type mediaTaskNotFoundRateKey struct {
	userID  int
	tokenID int
	market  string
	ref     string
}

type mediaTaskNotFoundRateEntry struct {
	windowStart time.Time
	misses      int
}

type mediaTaskNotFoundGuard struct {
	mu       sync.Mutex
	claimGen uint64
	entries  map[mediaTaskNotFoundCacheKey]time.Time
	misses   map[mediaTaskNotFoundRateKey]mediaTaskNotFoundRateEntry
	now      func() time.Time
}

var defaultMediaTaskNotFoundGuard = &mediaTaskNotFoundGuard{
	entries: make(map[mediaTaskNotFoundCacheKey]time.Time),
	misses:  make(map[mediaTaskNotFoundRateKey]mediaTaskNotFoundRateEntry),
	now:     time.Now,
}

func mediaTaskNotFoundKeysFor(caller MediaTaskCaller, ref, kind string) (mediaTaskNotFoundCacheKey, mediaTaskNotFoundRateKey, bool) {
	if caller.UserID <= 0 || caller.TokenID <= 0 || !ValidMediaTaskRef(ref) {
		return mediaTaskNotFoundCacheKey{}, mediaTaskNotFoundRateKey{}, false
	}
	rateKey := mediaTaskNotFoundRateKey{
		userID:  caller.UserID,
		tokenID: caller.TokenID,
		market:  caller.Market,
		ref:     ref,
	}
	cacheKey := mediaTaskNotFoundCacheKey{
		userID:  caller.UserID,
		tokenID: caller.TokenID,
		market:  caller.Market,
		ref:     ref,
		kind:    kind,
	}
	return cacheKey, rateKey, true
}

// CheckMediaTaskNotFoundGuard checks whether a missing media task query should
// be short-circuited by the negative cache (avoiding redundant DB reads) or
// gently rate-limited after repeated 404 polls within one minute. It returns
// observedGen so RecordMediaTaskNotFound will never store a stale 404 if a
// concurrent submission claimed a task after this check.
func CheckMediaTaskNotFoundGuard(caller MediaTaskCaller, ref, kind string) (cachedMiss bool, rateLimited bool, retryAfterSeconds int, observedGen uint64) {
	return defaultMediaTaskNotFoundGuard.check(caller, ref, kind)
}

// RecordMediaTaskNotFound records a confirmed DB miss for a managed media task
// lookup so subsequent polls within the TTL skip DB reads and repeated misses
// within the rate window trigger a gentle 429 back-off. If a submission claim
// occurred after observedGen, the write is skipped to prevent stale-404 races.
func RecordMediaTaskNotFound(caller MediaTaskCaller, ref, kind string, observedGen uint64) {
	defaultMediaTaskNotFoundGuard.record(caller, ref, kind, observedGen)
}

// InvalidateMediaTaskNotFoundOnClaim clears any cached 404 or miss counter for
// a task reference and advances claimGen so in-flight pre-claim 404 reads
// cannot repopulate the negative cache after the claim commits.
func InvalidateMediaTaskNotFoundOnClaim(caller MediaTaskCaller, ref string) {
	defaultMediaTaskNotFoundGuard.invalidate(caller, ref, true)
}

// InvalidateMediaTaskNotFound clears any cached 404 or miss counter for a task
// reference after a successful lookup.
func InvalidateMediaTaskNotFound(caller MediaTaskCaller, ref string) {
	defaultMediaTaskNotFoundGuard.invalidate(caller, ref, false)
}

// ResetMediaTaskNotFoundGuardForTest resets the process-local 404 guard state
// and clock hook for deterministic unit tests.
func ResetMediaTaskNotFoundGuardForTest() {
	defaultMediaTaskNotFoundGuard.mu.Lock()
	defer defaultMediaTaskNotFoundGuard.mu.Unlock()
	defaultMediaTaskNotFoundGuard.claimGen = 0
	defaultMediaTaskNotFoundGuard.entries = make(map[mediaTaskNotFoundCacheKey]time.Time)
	defaultMediaTaskNotFoundGuard.misses = make(map[mediaTaskNotFoundRateKey]mediaTaskNotFoundRateEntry)
	defaultMediaTaskNotFoundGuard.now = time.Now
}

func (g *mediaTaskNotFoundGuard) check(caller MediaTaskCaller, ref, kind string) (bool, bool, int, uint64) {
	cacheKey, rateKey, ok := mediaTaskNotFoundKeysFor(caller, ref, kind)
	if !ok {
		return false, false, 0, 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	observedGen := g.claimGen
	rate, hasRate := g.misses[rateKey]
	if hasRate && now.Sub(rate.windowStart) >= mediaTaskNotFoundRateWindow {
		delete(g.misses, rateKey)
		hasRate = false
	}
	if hasRate && rate.misses >= mediaTaskNotFoundRateLimit {
		return false, true, mediaTaskNotFoundRetryAfterSeconds, observedGen
	}
	if expiresAt, hasCache := g.entries[cacheKey]; hasCache {
		if now.Before(expiresAt) {
			if hasRate {
				rate.misses++
				g.misses[rateKey] = rate
			} else {
				if len(g.misses) >= mediaTaskNotFoundMaxEntries {
					g.evictRatesLocked(now)
				}
				g.misses[rateKey] = mediaTaskNotFoundRateEntry{windowStart: now, misses: 1}
			}
			return true, false, 0, observedGen
		}
		delete(g.entries, cacheKey)
	}
	return false, false, 0, observedGen
}

func (g *mediaTaskNotFoundGuard) record(caller MediaTaskCaller, ref, kind string, observedGen uint64) {
	cacheKey, rateKey, ok := mediaTaskNotFoundKeysFor(caller, ref, kind)
	if !ok {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.claimGen != observedGen {
		return
	}
	now := g.now()
	if rate, exists := g.misses[rateKey]; exists && now.Sub(rate.windowStart) < mediaTaskNotFoundRateWindow {
		rate.misses++
		g.misses[rateKey] = rate
	} else {
		if len(g.misses) >= mediaTaskNotFoundMaxEntries {
			g.evictRatesLocked(now)
		}
		g.misses[rateKey] = mediaTaskNotFoundRateEntry{
			windowStart: now,
			misses:      1,
		}
	}
	if len(g.entries) >= mediaTaskNotFoundMaxEntries {
		g.evictCacheLocked(now)
	}
	g.entries[cacheKey] = now.Add(mediaTaskNotFoundCacheTTL)
}

func (g *mediaTaskNotFoundGuard) invalidate(caller MediaTaskCaller, ref string, advanceClaimGen bool) {
	if caller.UserID <= 0 || caller.TokenID <= 0 || !ValidMediaTaskRef(ref) {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if advanceClaimGen {
		g.claimGen++
	}
	if len(g.entries) == 0 && len(g.misses) == 0 {
		return
	}
	delete(g.misses, mediaTaskNotFoundRateKey{
		userID:  caller.UserID,
		tokenID: caller.TokenID,
		market:  caller.Market,
		ref:     ref,
	})
	if len(g.entries) == 0 {
		return
	}
	for _, kind := range mediaTaskNotFoundKinds {
		delete(g.entries, mediaTaskNotFoundCacheKey{
			userID:  caller.UserID,
			tokenID: caller.TokenID,
			market:  caller.Market,
			ref:     ref,
			kind:    kind,
		})
	}
}

func (g *mediaTaskNotFoundGuard) evictCacheLocked(now time.Time) {
	for k, expiresAt := range g.entries {
		if !now.Before(expiresAt) {
			delete(g.entries, k)
		}
	}
	target := mediaTaskNotFoundMaxEntries - mediaTaskNotFoundMaxEntries/10
	for k := range g.entries {
		if len(g.entries) <= target {
			break
		}
		delete(g.entries, k)
	}
}

func (g *mediaTaskNotFoundGuard) evictRatesLocked(now time.Time) {
	for k, v := range g.misses {
		if now.Sub(v.windowStart) >= mediaTaskNotFoundRateWindow {
			delete(g.misses, k)
		}
	}
	target := mediaTaskNotFoundMaxEntries - mediaTaskNotFoundMaxEntries/10
	for k := range g.misses {
		if len(g.misses) <= target {
			break
		}
		delete(g.misses, k)
	}
}
