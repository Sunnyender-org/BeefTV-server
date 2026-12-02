package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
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

	// Default safety-net ceilings are 500 and can be raised live from admin config without a 128 cap.
	prevCfg := common.GetRelayIngressLimitConfig()
	t.Cleanup(func() { common.SetRelayIngressLimitConfig(prevCfg) })

	require.Equal(t, 500, ManagedImageAsyncConcurrencyLimit())
	require.Equal(t, 500, effectiveImageReceiptSpoolSlots())

	cfg := prevCfg
	cfg.ManagedImageAsyncConcurrency = 800
	cfg.ImageReceiptSpoolSlots = 400
	common.SetRelayIngressLimitConfig(cfg)
	require.Equal(t, 800, ManagedImageAsyncConcurrencyLimit())
	require.Equal(t, 800, effectiveImageReceiptSpoolSlots())

	cfg.ManagedImageAsyncConcurrency = 200
	cfg.ImageReceiptSpoolSlots = 600
	common.SetRelayIngressLimitConfig(cfg)
	require.Equal(t, 200, ManagedImageAsyncConcurrencyLimit())
	require.Equal(t, 600, effectiveImageReceiptSpoolSlots())
}

func TestImageReceiptSpoolByteBudgetCapsDiskUsageEvenWithHighSlots(t *testing.T) {
	if !imageReceiptPersistentSpoolSupported() {
		t.Skip("persistent spool only applies on Unix")
	}
	t.Cleanup(SetImageReceiptSpoolRootForTest(t.TempDir() + "/pending"))
	t.Cleanup(SetImageReceiptSpoolMaxBytesForTest(1024))

	key1, err := BuildCOSObjectKey(ObjectKindImageReceipt, []byte("0123456789abcdef"))
	require.NoError(t, err)
	row1 := &model.ImageSubmission{
		ID:          "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		RequestHash: "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210",
		OwnerNonce:  "0123456789abcdef0123456789abcdef",
		StorageKey:  key1,
		CreatedAt:   time.Now().Unix(),
	}
	spool1, err := PrepareImageReceipt(row1)
	require.NoError(t, err)
	defer func() {
		spool1.DiscardIncomplete()
		spool1.Close()
	}()
	_, err = spool1.File().Write(make([]byte, 1024))
	require.NoError(t, err)

	key2, err := BuildCOSObjectKey(ObjectKindImageReceipt, []byte("fedcba9876543210"))
	require.NoError(t, err)
	row2 := *row1
	row2.StorageKey = key2
	_, err = PrepareImageReceipt(&row2)
	require.ErrorIs(t, err, ErrImageReceiptSpoolCapacity)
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
