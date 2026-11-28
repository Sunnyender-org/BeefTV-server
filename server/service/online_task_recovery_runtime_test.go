package service

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestOnlineExperienceRecoveryRuntimeRunsImmediatelyAndStops(t *testing.T) {
	var calls atomic.Int32
	called := make(chan struct{}, 4)
	stop := startOnlineExperienceTaskRecoveryRuntime(
		context.Background(),
		true,
		20*time.Millisecond,
		7,
		func(_ context.Context, now int64, limit int) (OnlineExperienceRecoveryResult, error) {
			require.Positive(t, now)
			require.Equal(t, 7, limit)
			calls.Add(1)
			called <- struct{}{}
			return OnlineExperienceRecoveryResult{}, nil
		},
	)
	select {
	case <-called:
	case <-time.After(time.Second):
		t.Fatal("recovery did not run immediately")
	}
	select {
	case <-called:
	case <-time.After(time.Second):
		t.Fatal("recovery did not run periodically")
	}
	stopOnlineExperienceRuntimeWithin(t, stop, time.Second)
	countAfterStop := calls.Load()
	time.Sleep(50 * time.Millisecond)
	require.Equal(t, countAfterStop, calls.Load())
	stopOnlineExperienceRuntimeWithin(t, stop, time.Second)
}

func TestOnlineExperienceRecoveryRuntimeNonMasterDoesNotRun(t *testing.T) {
	var calls atomic.Int32
	stop := startOnlineExperienceTaskRecoveryRuntime(
		context.Background(),
		false,
		time.Millisecond,
		1,
		func(context.Context, int64, int) (OnlineExperienceRecoveryResult, error) {
			calls.Add(1)
			return OnlineExperienceRecoveryResult{}, nil
		},
	)
	stopOnlineExperienceRuntimeWithin(t, stop, time.Second)
	require.Zero(t, calls.Load())
}
