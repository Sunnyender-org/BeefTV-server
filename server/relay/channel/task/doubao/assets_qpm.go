package doubao

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const (
	defaultArkAssetQPMThrottleWindow  = 90 * time.Second
	defaultArkAssetQPMMinSpacing      = 2 * time.Second
	defaultArkAssetQPMMaxWaitFallback = 25 * time.Second
	defaultArkAssetQPMMaxWaitPortrait = 35 * time.Second
	defaultArkAssetRateLimitRetries   = 4
	defaultArkAssetPortraitQPMRetries = 4
)

var (
	arkAssetQPMThrottleWindow  = defaultArkAssetQPMThrottleWindow
	arkAssetQPMMinSpacing      = defaultArkAssetQPMMinSpacing
	arkAssetQPMMaxWaitFallback = defaultArkAssetQPMMaxWaitFallback
	arkAssetQPMMaxWaitPortrait = defaultArkAssetQPMMaxWaitPortrait

	// errArkCreateQueueSaturated signals that the per-account paced CreateAsset
	// queue already exceeds the caller's wait budget while BytePlus/Ark is
	// rate-limiting writes, so non-portrait calls can fall back immediately
	// without piling up more QPM traffic.
	errArkCreateQueueSaturated = &arkControlError{
		Code:    "QuotaWriteQPMExceeded",
		Message: "Create asset rate limit exceeded, please retry later",
	}
)

type arkFlightContextKey struct{}

type arkAssetFlight struct {
	done         chan struct{}
	cancel       context.CancelFunc
	waiters      int
	assetID      string
	err          error
	rateLimitErr error
}

func isArkPortraitModel(models ...string) bool {
	for _, raw := range models {
		m := strings.ToLower(strings.TrimSpace(raw))
		if m == "" {
			continue
		}
		if ratio_setting.SeedancePortraitBase(m) != "" || strings.Contains(m, "portrait") {
			return true
		}
	}
	return false
}

func requiresArkAssetLibrary(c *gin.Context, bodyModel, originModel, upstreamModel string) bool {
	if isArkPortraitModel(bodyModel, originModel, upstreamModel) {
		return true
	}
	return c != nil && model.SeedanceFallbackRequiresFaces(service.ReservedVideoTask(c), "")
}

func isArkDirectURLFallbackError(err error) bool {
	if err == nil {
		return false
	}
	return isArkRateLimitError(err) || isArkQuotaExceededError(err)
}

func arkAssetRateLimitRetryDelay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	return arkAssetRetryInterval * time.Duration(4*attempt)
}

// doFlight deduplicates concurrent asset registrations for the same flightKey
// while tracking active waiters: if one caller cancels while another still
// waits, the shared flight continues; once the last waiter exits, the flight's
// context is cancelled immediately so orphaned CreateAsset retries never keep
// burning QPM or advancing nextCreateAt in the background.
func (r *arkAssetRegistry) doFlight(ctx context.Context, key string, fn func(flightCtx context.Context) (string, error)) (string, error) {
	if ctx.Err() != nil {
		return "", errors.New("ark asset registration timed out")
	}
	r.mu.Lock()
	if r.flights == nil {
		r.flights = make(map[string]*arkAssetFlight)
	}
	f, exists := r.flights[key]
	if !exists {
		flightCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), arkAssetPrepTimeout)
		f = &arkAssetFlight{
			done:    make(chan struct{}),
			cancel:  cancel,
			waiters: 1,
		}
		flightCtx = context.WithValue(flightCtx, arkFlightContextKey{}, f)
		r.flights[key] = f
		r.activeFlights.Add(1)
		go func() {
			defer r.activeFlights.Done()
			defer cancel()
			id, err := fn(flightCtx)
			r.mu.Lock()
			f.assetID = id
			f.err = err
			if r.flights[key] == f {
				delete(r.flights, key)
			}
			close(f.done)
			r.mu.Unlock()
		}()
	} else {
		f.waiters++
	}
	r.mu.Unlock()

	select {
	case <-f.done:
		r.mu.Lock()
		f.waiters--
		id, err := f.assetID, f.err
		r.mu.Unlock()
		return id, err
	case <-ctx.Done():
		r.mu.Lock()
		f.waiters--
		rlErr := f.rateLimitErr
		shouldCancel := f.waiters == 0
		if shouldCancel && r.flights[key] == f {
			delete(r.flights, key)
		}
		r.mu.Unlock()
		if shouldCancel {
			f.cancel()
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) && rlErr != nil {
			return "", rlErr
		}
		return "", errors.New("ark asset registration timed out")
	}
}

func (r *arkAssetRegistry) noteFlightRateLimit(ctx context.Context, err error) {
	if err == nil || ctx == nil {
		return
	}
	f, ok := ctx.Value(arkFlightContextKey{}).(*arkAssetFlight)
	if !ok || f == nil {
		return
	}
	r.mu.Lock()
	f.rateLimitErr = err
	r.mu.Unlock()
}

func (r *arkAssetRegistry) clearFlightRateLimit(ctx context.Context) {
	if ctx == nil {
		return
	}
	f, ok := ctx.Value(arkFlightContextKey{}).(*arkAssetFlight)
	if !ok || f == nil {
		return
	}
	r.mu.Lock()
	f.rateLimitErr = nil
	r.mu.Unlock()
}

func (r *arkAssetRegistry) noteRateLimited(scopeKey string, now time.Time) {
	if arkAssetQPMThrottleWindow <= 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	state := r.ensureAccountLocked(scopeKey)
	until := now.Add(arkAssetQPMThrottleWindow)
	if until.After(state.rateLimitedUntil) {
		state.rateLimitedUntil = until
	}
	if arkAssetQPMMinSpacing > 0 {
		next := now.Add(arkAssetQPMMinSpacing)
		if next.After(state.nextCreateAt) {
			state.nextCreateAt = next
		}
	}
}

func (r *arkAssetRegistry) isRateLimited(scopeKey string, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	state, ok := r.accounts[scopeKey]
	return ok && !state.rateLimitedUntil.IsZero() && now.Before(state.rateLimitedUntil)
}

// reserveCreateSlot spaces CreateAsset RPCs per account while a rate-limit
// window is active. Healthy (non-throttled) accounts return immediately with
// zero overhead. If ctx is already cancelled, or the queued wait exceeds
// maxWait or ctx's remaining deadline, the slot is NOT reserved so nextCreateAt
// is never polluted.
func (r *arkAssetRegistry) reserveCreateSlot(ctx context.Context, scopeKey string, maxWait time.Duration) (time.Duration, error) {
	if ctx.Err() != nil {
		return 0, errors.New("ark asset registration timed out")
	}
	r.mu.Lock()
	state, ok := r.accounts[scopeKey]
	now := arkAssetNow()
	if !ok || state.rateLimitedUntil.IsZero() || !now.Before(state.rateLimitedUntil) || arkAssetQPMMinSpacing <= 0 {
		r.mu.Unlock()
		return 0, nil
	}
	slot := state.nextCreateAt
	if slot.Before(now) {
		slot = now
	}
	wait := slot.Sub(now)
	if maxWait >= 0 && wait > maxWait {
		r.mu.Unlock()
		return 0, errArkCreateQueueSaturated
	}
	if wait > 0 {
		if deadline, ok := ctx.Deadline(); ok && wait > time.Until(deadline) {
			r.mu.Unlock()
			return 0, errArkCreateQueueSaturated
		}
		if f, ok := ctx.Value(arkFlightContextKey{}).(*arkAssetFlight); ok && f != nil && f.rateLimitErr == nil {
			f.rateLimitErr = errArkCreateQueueSaturated
		}
	}
	state.nextCreateAt = slot.Add(arkAssetQPMMinSpacing)
	r.mu.Unlock()

	if wait <= 0 {
		return 0, nil
	}
	timer := time.NewTimer(wait)
	select {
	case <-ctx.Done():
		timer.Stop()
		return 0, errors.New("ark asset registration timed out")
	case <-timer.C:
		return wait, nil
	}
}

func resetArkAssetRegistryForTest() {
	globalArkAssetRegistry.mu.Lock()
	var cancels []context.CancelFunc
	for k, f := range globalArkAssetRegistry.flights {
		cancels = append(cancels, f.cancel)
		delete(globalArkAssetRegistry.flights, k)
	}
	globalArkAssetRegistry.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	globalArkAssetRegistry.activeFlights.Wait()

	globalArkAssetRegistry.mu.Lock()
	globalArkAssetRegistry.accounts = make(map[string]*arkAssetAccountState)
	globalArkAssetRegistry.flights = make(map[string]*arkAssetFlight)
	globalArkAssetRegistry.mu.Unlock()
	globalArkAssetRegistry.assets.Reset()
}
