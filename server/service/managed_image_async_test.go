package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestManagedImageAsyncPoolCapacityAndGracefulDrain(t *testing.T) {
	restore := SetManagedImageAsyncPoolForTest(2, nil)
	defer restore()

	rel1, err := AcquireManagedImageSlot()
	require.NoError(t, err)
	rel2, err := AcquireManagedImageSlot()
	require.NoError(t, err)
	require.Equal(t, 2, ManagedImageAsyncInFlight())

	_, err = AcquireManagedImageSlot()
	require.ErrorIs(t, err, ErrManagedImageCapacityReached)

	BeginManagedImageAsyncDrain()
	_, err = AcquireManagedImageSlot()
	require.ErrorIs(t, err, ErrManagedImageDraining)

	shortCtx, shortCancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer shortCancel()
	require.ErrorIs(t, WaitManagedImageAsyncDrain(shortCtx), context.DeadlineExceeded)

	go func() {
		time.Sleep(25 * time.Millisecond)
		rel1()
		// Repeated release must be idempotent.
		rel1()
		rel2()
	}()

	drainCtx, drainCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer drainCancel()
	require.NoError(t, WaitManagedImageAsyncDrain(drainCtx))
	require.Zero(t, ManagedImageAsyncInFlight())
}

func TestManagedImageAsyncShortWaitBounds(t *testing.T) {
	restore := SetManagedImageAsyncPoolForTest(0, nil)
	defer restore()

	t.Setenv("MEDIA_IMAGE_SHORT_WAIT_SECONDS", "")
	require.Equal(t, 15*time.Second, ManagedImageShortWait())

	t.Setenv("MEDIA_IMAGE_SHORT_WAIT_SECONDS", "0")
	require.Equal(t, time.Duration(0), ManagedImageShortWait())

	t.Setenv("MEDIA_IMAGE_SHORT_WAIT_SECONDS", "99")
	require.Equal(t, 30*time.Second, ManagedImageShortWait())

	t.Setenv("MANAGED_IMAGE_DRAIN_SECONDS", "")
	require.Equal(t, 90*time.Second, ManagedImageAsyncDrainTimeout())
	t.Setenv("MANAGED_IMAGE_DRAIN_SECONDS", "9999")
	require.Equal(t, 600*time.Second, ManagedImageAsyncDrainTimeout())

	// Spool slot cap stays 32 at default concurrency (24) and scales up when configured > 32.
	t.Setenv("MEDIA_IMAGE_ASYNC_CONCURRENCY", "")
	require.Equal(t, 24, ManagedImageAsyncConcurrencyLimit())
	require.Equal(t, 32, effectiveImageReceiptSpoolSlots())

	t.Setenv("MEDIA_IMAGE_ASYNC_CONCURRENCY", "64")
	require.Equal(t, 64, ManagedImageAsyncConcurrencyLimit())
	require.Equal(t, 64, effectiveImageReceiptSpoolSlots())
}

func TestCloneManagedImageDispatchKeysIsolatesPerRequestState(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/media/tasks", nil)

	payload := []byte(`{"model":"dola-seedream-5-5-261028"}`)
	modelMap := map[string]bool{"dola-seedream-5-5-261028": true}
	c.Set(MediaTaskRequestContextKey, payload)
	c.Set("token_model_limit", modelMap)
	c.Set(common.KeyBodyStorage, "must-not-copy")
	c.Set(common.KeyRequestBody, []byte("must-not-copy"))
	c.Set(string(constant.ContextKeyFileSourcesToCleanup), "must-not-copy")
	c.Set(sessions.DefaultKey, "must-not-copy")

	cloned := CloneManagedImageDispatchKeys(c)
	require.NotContains(t, cloned, common.KeyBodyStorage)
	require.NotContains(t, cloned, common.KeyRequestBody)
	require.NotContains(t, cloned, string(constant.ContextKeyFileSourcesToCleanup))
	require.NotContains(t, cloned, sessions.DefaultKey)

	// Mutating original slices/maps must not affect the detached snapshot.
	payload[0] = 'X'
	modelMap["other"] = true
	require.Equal(t, []byte(`{"model":"dola-seedream-5-5-261028"}`), cloned[MediaTaskRequestContextKey])
	require.Equal(t, map[string]bool{"dola-seedream-5-5-261028": true}, cloned["token_model_limit"])
}
