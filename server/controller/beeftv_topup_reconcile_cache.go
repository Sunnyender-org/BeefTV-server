package controller

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

const (
	desktopTopUpReconcilePendingCacheTTL = 8 * time.Second
	desktopTopUpReconcilePendingCacheMax = 4096
)

type desktopTopUpReconcileCacheKey struct {
	userID        int
	orderID       int
	tradeNo       string
	paymentMethod string
}

type desktopTopUpReconcileCacheEntry struct {
	expiresAt time.Time
	payload   gin.H
	isError   bool
	errStatus int
	errMsg    string
}

type desktopTopUpReconcileCache struct {
	mu       sync.Mutex
	entries  map[desktopTopUpReconcileCacheKey]desktopTopUpReconcileCacheEntry
	inflight map[desktopTopUpReconcileCacheKey]chan struct{}
	now      func() time.Time
}

var defaultDesktopTopUpReconcileCache = &desktopTopUpReconcileCache{
	entries:  make(map[desktopTopUpReconcileCacheKey]desktopTopUpReconcileCacheEntry),
	inflight: make(map[desktopTopUpReconcileCacheKey]chan struct{}),
	now:      time.Now,
}

func desktopTopUpReconcileKeyFor(order model.TopUp) (desktopTopUpReconcileCacheKey, bool) {
	if order.UserId <= 0 || order.TradeNo == "" {
		return desktopTopUpReconcileCacheKey{}, false
	}
	return desktopTopUpReconcileCacheKey{
		userID:        order.UserId,
		orderID:       order.Id,
		tradeNo:       order.TradeNo,
		paymentMethod: order.PaymentMethod,
	}, true
}

func cloneDesktopTopUpReconcilePayload(src gin.H) gin.H {
	dst := make(gin.H, len(src)+3)
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

// acquireDesktopTopUpReconcileFlight serializes concurrent reconcile requests
// for the same pending order so simultaneous polls do not fan out to upstream
// payment providers. Waiters observe waited=true and should re-read DB/cache
// before deciding whether an upstream call is still needed.
func acquireDesktopTopUpReconcileFlight(ctx context.Context, order model.TopUp) (release func(), waited bool, err error) {
	key, ok := desktopTopUpReconcileKeyFor(order)
	if !ok {
		return func() {}, false, nil
	}
	for {
		defaultDesktopTopUpReconcileCache.mu.Lock()
		ch, busy := defaultDesktopTopUpReconcileCache.inflight[key]
		if !busy {
			done := make(chan struct{})
			defaultDesktopTopUpReconcileCache.inflight[key] = done
			defaultDesktopTopUpReconcileCache.mu.Unlock()
			var once sync.Once
			return func() {
				once.Do(func() {
					defaultDesktopTopUpReconcileCache.mu.Lock()
					if defaultDesktopTopUpReconcileCache.inflight[key] == done {
						delete(defaultDesktopTopUpReconcileCache.inflight, key)
					}
					defaultDesktopTopUpReconcileCache.mu.Unlock()
					close(done)
				})
			}, waited, nil
		}
		defaultDesktopTopUpReconcileCache.mu.Unlock()
		waited = true
		select {
		case <-ch:
		case <-ctx.Done():
			return func() {}, true, ctx.Err()
		}
	}
}

func lookupDesktopTopUpReconcilePendingCache(order model.TopUp) (desktopTopUpReconcileCacheEntry, bool) {
	key, ok := desktopTopUpReconcileKeyFor(order)
	if !ok {
		return desktopTopUpReconcileCacheEntry{}, false
	}
	defaultDesktopTopUpReconcileCache.mu.Lock()
	defer defaultDesktopTopUpReconcileCache.mu.Unlock()
	now := defaultDesktopTopUpReconcileCache.now()
	entry, exists := defaultDesktopTopUpReconcileCache.entries[key]
	if !exists {
		return desktopTopUpReconcileCacheEntry{}, false
	}
	if !now.Before(entry.expiresAt) {
		delete(defaultDesktopTopUpReconcileCache.entries, key)
		return desktopTopUpReconcileCacheEntry{}, false
	}
	if !entry.isError {
		entry.payload = cloneDesktopTopUpReconcilePayload(entry.payload)
	}
	return entry, true
}

func serveDesktopTopUpReconcileCacheIfPending(c *gin.Context, userID int, order model.TopUp) bool {
	if order.Status != common.TopUpStatusPending {
		invalidateDesktopTopUpReconcilePendingCache(order)
		return false
	}
	entry, ok := lookupDesktopTopUpReconcilePendingCache(order)
	if !ok {
		return false
	}
	if entry.isError {
		if entry.errStatus == 0 || entry.errStatus == http.StatusOK {
			common.ApiErrorMsg(c, entry.errMsg)
		} else {
			c.JSON(entry.errStatus, gin.H{"success": false, "message": entry.errMsg})
		}
		return true
	}
	appendBeefTVWalletFields(entry.payload, userID)
	common.ApiSuccess(c, entry.payload)
	return true
}

func storeDesktopTopUpReconcilePendingCache(order model.TopUp, payload gin.H) {
	status, _ := payload["status"].(string)
	if status != common.TopUpStatusPending {
		invalidateDesktopTopUpReconcilePendingCache(order)
		return
	}
	storeDesktopTopUpReconcileCacheEntry(order, desktopTopUpReconcileCacheEntry{
		payload: cloneDesktopTopUpReconcilePayload(payload),
	})
}

func storeDesktopTopUpReconcileTransientErrorCache(order model.TopUp, errStatus int, errMsg string) {
	if order.Status != common.TopUpStatusPending || errMsg == "" {
		return
	}
	storeDesktopTopUpReconcileCacheEntry(order, desktopTopUpReconcileCacheEntry{
		isError:   true,
		errStatus: errStatus,
		errMsg:    errMsg,
	})
}

func storeDesktopTopUpReconcileCacheEntry(order model.TopUp, entry desktopTopUpReconcileCacheEntry) {
	key, ok := desktopTopUpReconcileKeyFor(order)
	if !ok {
		return
	}
	defaultDesktopTopUpReconcileCache.mu.Lock()
	defer defaultDesktopTopUpReconcileCache.mu.Unlock()
	now := defaultDesktopTopUpReconcileCache.now()
	if len(defaultDesktopTopUpReconcileCache.entries) >= desktopTopUpReconcilePendingCacheMax {
		for k, v := range defaultDesktopTopUpReconcileCache.entries {
			if !now.Before(v.expiresAt) {
				delete(defaultDesktopTopUpReconcileCache.entries, k)
			}
		}
		target := desktopTopUpReconcilePendingCacheMax - desktopTopUpReconcilePendingCacheMax/10
		for k := range defaultDesktopTopUpReconcileCache.entries {
			if len(defaultDesktopTopUpReconcileCache.entries) <= target {
				break
			}
			delete(defaultDesktopTopUpReconcileCache.entries, k)
		}
	}
	entry.expiresAt = now.Add(desktopTopUpReconcilePendingCacheTTL)
	defaultDesktopTopUpReconcileCache.entries[key] = entry
}

func invalidateDesktopTopUpReconcilePendingCache(order model.TopUp) {
	key, ok := desktopTopUpReconcileKeyFor(order)
	if !ok {
		return
	}
	defaultDesktopTopUpReconcileCache.mu.Lock()
	defer defaultDesktopTopUpReconcileCache.mu.Unlock()
	delete(defaultDesktopTopUpReconcileCache.entries, key)
}

func resetDesktopTopUpReconcilePendingCacheForTest() {
	defaultDesktopTopUpReconcileCache.mu.Lock()
	defer defaultDesktopTopUpReconcileCache.mu.Unlock()
	defaultDesktopTopUpReconcileCache.entries = make(map[desktopTopUpReconcileCacheKey]desktopTopUpReconcileCacheEntry)
	defaultDesktopTopUpReconcileCache.inflight = make(map[desktopTopUpReconcileCacheKey]chan struct{})
	defaultDesktopTopUpReconcileCache.now = time.Now
}
