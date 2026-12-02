package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
)

const (
	defaultManagedImageAsyncConcurrency = 500
	minManagedImageAsyncConcurrency     = 1
	maxManagedImageAsyncConcurrency     = 10_000

	defaultManagedImageShortWaitSeconds = 15
	maxManagedImageShortWaitSeconds     = 30

	defaultManagedImageDrainSeconds = 90
	maxManagedImageDrainSeconds     = 600
)

var (
	ErrManagedImageDraining        = errors.New("managed image async executor is draining")
	ErrManagedImageCapacityReached = errors.New("managed image async executor capacity reached")
)

type managedImageAsyncPool struct {
	mu                  sync.Mutex
	wg                  sync.WaitGroup
	inFlight            int
	draining            bool
	concurrencyOverride int
	shortWaitOverride   *time.Duration
}

var defaultManagedImagePool managedImageAsyncPool

func managedImageConcurrencyLimitLocked(p *managedImageAsyncPool) int {
	if p.concurrencyOverride > 0 {
		return p.concurrencyOverride
	}
	limit := common.GetRelayIngressLimitConfig().ManagedImageAsyncConcurrency
	if limit <= 0 {
		limit = defaultManagedImageAsyncConcurrency
	}
	if limit < minManagedImageAsyncConcurrency {
		return minManagedImageAsyncConcurrency
	}
	if limit > maxManagedImageAsyncConcurrency {
		return maxManagedImageAsyncConcurrency
	}
	return limit
}

// ManagedImageAsyncConcurrencyLimit returns the effective concurrency cap for
// detached managed image execution.
func ManagedImageAsyncConcurrencyLimit() int {
	defaultManagedImagePool.mu.Lock()
	limit := managedImageConcurrencyLimitLocked(&defaultManagedImagePool)
	defaultManagedImagePool.mu.Unlock()
	return limit
}

// ManagedImageAsyncDrainTimeout returns the bounded graceful shutdown drain
// wait for in-flight detached managed image workers (MANAGED_IMAGE_DRAIN_SECONDS).
func ManagedImageAsyncDrainTimeout() time.Duration {
	raw := strings.TrimSpace(os.Getenv("MANAGED_IMAGE_DRAIN_SECONDS"))
	seconds, err := strconv.Atoi(raw)
	if err != nil || seconds <= 0 {
		seconds = defaultManagedImageDrainSeconds
	}
	if seconds > maxManagedImageDrainSeconds {
		seconds = maxManagedImageDrainSeconds
	}
	return time.Duration(seconds) * time.Second
}

// ManagedImageShortWait returns the bounded short-wait duration before
// POST /v1/media/tasks (media_type="image", async=false, no webhook) returns
// HTTP 202 in_progress while the background worker continues to completion.
func ManagedImageShortWait() time.Duration {
	defaultManagedImagePool.mu.Lock()
	override := defaultManagedImagePool.shortWaitOverride
	defaultManagedImagePool.mu.Unlock()
	if override != nil {
		return *override
	}
	seconds := common.GetEnvOrDefault("MEDIA_IMAGE_SHORT_WAIT_SECONDS", defaultManagedImageShortWaitSeconds)
	if seconds < 0 {
		seconds = 0
	}
	if seconds > maxManagedImageShortWaitSeconds {
		seconds = maxManagedImageShortWaitSeconds
	}
	return time.Duration(seconds) * time.Second
}

// AcquireManagedImageSlot reserves one bounded execution slot and registers
// the worker with the graceful-shutdown WaitGroup atomically under the pool
// lock so BeginManagedImageAsyncDrain and WaitManagedImageAsyncDrain cannot
// race with new admissions.
func AcquireManagedImageSlot() (func(), error) {
	defaultManagedImagePool.mu.Lock()
	if defaultManagedImagePool.draining {
		defaultManagedImagePool.mu.Unlock()
		return nil, ErrManagedImageDraining
	}
	limit := managedImageConcurrencyLimitLocked(&defaultManagedImagePool)
	if defaultManagedImagePool.inFlight >= limit {
		defaultManagedImagePool.mu.Unlock()
		return nil, ErrManagedImageCapacityReached
	}
	defaultManagedImagePool.inFlight++
	defaultManagedImagePool.wg.Add(1)
	defaultManagedImagePool.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			defaultManagedImagePool.mu.Lock()
			defaultManagedImagePool.inFlight--
			defaultManagedImagePool.mu.Unlock()
			defaultManagedImagePool.wg.Done()
		})
	}, nil
}

// ManagedImageAsyncInFlight reports the current number of active detached
// managed image executions.
func ManagedImageAsyncInFlight() int {
	defaultManagedImagePool.mu.Lock()
	n := defaultManagedImagePool.inFlight
	defaultManagedImagePool.mu.Unlock()
	return n
}

// BeginManagedImageAsyncDrain stops admitting new detached managed image tasks
// while allowing already-admitted background workers to finish.
func BeginManagedImageAsyncDrain() {
	defaultManagedImagePool.mu.Lock()
	defaultManagedImagePool.draining = true
	defaultManagedImagePool.mu.Unlock()
}

// WaitManagedImageAsyncDrain blocks until all in-flight detached managed image
// executions finish or ctx expires.
func WaitManagedImageAsyncDrain(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		defaultManagedImagePool.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// SetManagedImageAsyncPoolForTest overrides pool concurrency, short-wait
// duration, and drain flag for tests, returning a restore function.
func SetManagedImageAsyncPoolForTest(concurrency int, shortWait *time.Duration) func() {
	defaultManagedImagePool.mu.Lock()
	prevConc := defaultManagedImagePool.concurrencyOverride
	prevWait := defaultManagedImagePool.shortWaitOverride
	prevDrain := defaultManagedImagePool.draining
	defaultManagedImagePool.concurrencyOverride = concurrency
	defaultManagedImagePool.shortWaitOverride = shortWait
	defaultManagedImagePool.draining = false
	defaultManagedImagePool.mu.Unlock()
	return func() {
		defaultManagedImagePool.mu.Lock()
		defaultManagedImagePool.concurrencyOverride = prevConc
		defaultManagedImagePool.shortWaitOverride = prevWait
		defaultManagedImagePool.draining = prevDrain
		defaultManagedImagePool.mu.Unlock()
	}
}

type detachedImageDispatchKey struct{}

type detachedImageDispatchState struct {
	keys          map[string]any
	resultUnknown atomic.Bool
	panicked      atomic.Bool
}

// ManagedImageAsyncDispatcher runs the downstream managed-image Gin chain
// (MediaTaskRelayInput -> Distribute -> Relay) on an isolated Gin engine so
// background workers never touch the caller's pooled *gin.Context or live
// http.ResponseWriter after the HTTP response is sent.
type ManagedImageAsyncDispatcher struct {
	engine *gin.Engine
}

// NewManagedImageAsyncDispatcher builds a reusable isolated Gin engine for
// detached managed image execution.
func NewManagedImageAsyncDispatcher(handlers ...gin.HandlerFunc) *ManagedImageAsyncDispatcher {
	engine := gin.New()
	_ = engine.SetTrustedProxies(common.TrustedProxyCIDRs)
	engine.TrustedPlatform = ""
	engine.RemoteIPHeaders = []string{"X-Forwarded-For", "X-Real-IP"}
	engine.Use(func(c *gin.Context) {
		state, _ := c.Request.Context().Value(detachedImageDispatchKey{}).(*detachedImageDispatchState)
		defer func() {
			if r := recover(); r != nil {
				if state != nil {
					state.panicked.Store(true)
				}
				common.SysError(fmt.Sprintf("managed_image_async_panic: %v", r))
			}
			if state != nil && c.GetBool(ImageResultUnknownKey) {
				state.resultUnknown.Store(true)
			}
			common.CleanupBodyStorage(c)
			CleanupFileSources(c)
		}()
		if state != nil {
			for k, v := range state.keys {
				c.Set(k, v)
			}
		}
		c.Next()
	})
	engine.POST("/v1/media/tasks", handlers...)
	return &ManagedImageAsyncDispatcher{engine: engine}
}

// CloneManagedImageDispatchKeys makes a race-safe snapshot of orig.Keys before
// spawning a detached worker goroutine, stripping per-connection body storage,
// file cleanup slices, and cookie sessions and cloning mutable slices/maps.
func CloneManagedImageDispatchKeys(orig *gin.Context) map[string]any {
	if orig == nil || len(orig.Keys) == 0 {
		return map[string]any{}
	}
	fileSourcesKey := string(constant.ContextKeyFileSourcesToCleanup)
	out := make(map[string]any, len(orig.Keys))
	for k, v := range orig.Keys {
		switch k {
		case common.KeyBodyStorage, common.KeyRequestBody, fileSourcesKey, sessions.DefaultKey:
			continue
		}
		switch typed := v.(type) {
		case []byte:
			out[k] = bytes.Clone(typed)
		case map[string]bool:
			out[k] = maps.Clone(typed)
		case map[string]string:
			out[k] = maps.Clone(typed)
		case []string:
			cp := make([]string, len(typed))
			copy(cp, typed)
			out[k] = cp
		default:
			out[k] = v
		}
	}
	return out
}

// CloneManagedImageRequest clones the incoming HTTP request onto a detached
// timeout-bounded context with an empty body (MediaTaskRelayInput populates the
// validated normalized JSON body inside the worker).
func CloneManagedImageRequest(orig *gin.Context, execLimit time.Duration) (*http.Request, context.CancelFunc) {
	execCtx, cancel := context.WithTimeout(context.WithoutCancel(orig.Request.Context()), execLimit)
	reqClone := orig.Request.Clone(execCtx)
	reqClone.Method = http.MethodPost
	reqClone.URL.Path = "/v1/media/tasks"
	reqClone.URL.RawPath = ""
	reqClone.Body = io.NopCloser(bytes.NewReader(nil))
	reqClone.ContentLength = 0
	reqClone.GetBody = nil
	return reqClone, cancel
}

// Dispatch executes the isolated downstream chain synchronously inside the
// caller's background goroutine, returning whether the attempt produced an
// unconfirmed result or panicked.
func (d *ManagedImageAsyncDispatcher) Dispatch(w http.ResponseWriter, req *http.Request, keys map[string]any) (resultUnknown bool, panicked bool) {
	if d == nil || d.engine == nil || req == nil {
		return true, false
	}
	state := &detachedImageDispatchState{keys: keys}
	reqWithState := req.WithContext(context.WithValue(req.Context(), detachedImageDispatchKey{}, state))
	d.engine.ServeHTTP(w, reqWithState)
	return state.resultUnknown.Load(), state.panicked.Load()
}
