package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

type onlineExperienceTaskRunnerFunc func(context.Context) (bool, error)

func (f onlineExperienceTaskRunnerFunc) RunOnce(ctx context.Context) (bool, error) {
	return f(ctx)
}

func TestOnlineExperienceWorkerRuntimeDefaultsInjectExecutorAndUniqueIDs(t *testing.T) {
	var executorCalls atomic.Int32
	executor := func(context.Context, OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
		executorCalls.Add(1)
		return OnlineExperienceImageExecutionResult{Bytes: []byte("executor-injected"), MimeType: "image/png"}, nil
	}
	config := newOnlineExperienceTaskWorkerRuntimeConfig(executor)
	require.True(t, config.Master)
	require.Equal(t, 2, config.WorkerCount)
	require.Equal(t, 10*time.Minute, config.LeaseDuration)
	require.Equal(t, time.Second, config.PollInterval)
	require.NotEmpty(t, config.WorkerIDPrefix)

	var mu sync.Mutex
	workerIDs := make([]string, 0, config.WorkerCount)
	leaseDurations := make([]time.Duration, 0, config.WorkerCount)
	config.RunnerFactory = func(workerID string, leaseDuration time.Duration, injected OnlineExperienceImageExecutor) onlineExperienceTaskRunner {
		result, apiErr := injected(context.Background(), OnlineExperienceImageExecutionInput{})
		require.Nil(t, apiErr)
		require.Equal(t, "executor-injected", string(result.Bytes))
		mu.Lock()
		workerIDs = append(workerIDs, workerID)
		leaseDurations = append(leaseDurations, leaseDuration)
		mu.Unlock()
		return onlineExperienceTaskRunnerFunc(func(ctx context.Context) (bool, error) {
			<-ctx.Done()
			return false, ctx.Err()
		})
	}

	stop, err := startOnlineExperienceTaskWorkerRuntime(context.Background(), config)
	require.NoError(t, err)
	stopOnlineExperienceRuntimeWithin(t, stop, time.Second)

	require.EqualValues(t, config.WorkerCount, executorCalls.Load())
	require.Len(t, workerIDs, config.WorkerCount)
	require.Len(t, leaseDurations, config.WorkerCount)
	require.NotEqual(t, workerIDs[0], workerIDs[1])
	for index, workerID := range workerIDs {
		require.NotEmpty(t, workerID)
		require.LessOrEqual(t, len(workerID), 64)
		require.Equal(t, 10*time.Minute, leaseDurations[index])
	}
}

func TestOnlineExperienceWorkerRuntimeNonMasterDoesNotStart(t *testing.T) {
	executor := func(context.Context, OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
		return OnlineExperienceImageExecutionResult{}, nil
	}
	config := newOnlineExperienceTaskWorkerRuntimeConfig(executor)
	config.Master = false
	var factoryCalls atomic.Int32
	config.RunnerFactory = func(string, time.Duration, OnlineExperienceImageExecutor) onlineExperienceTaskRunner {
		factoryCalls.Add(1)
		return onlineExperienceTaskRunnerFunc(func(context.Context) (bool, error) { return false, nil })
	}

	stop, err := startOnlineExperienceTaskWorkerRuntime(context.Background(), config)
	require.NoError(t, err)
	stopOnlineExperienceRuntimeWithin(t, stop, time.Second)
	require.Zero(t, factoryCalls.Load())
}

func TestOnlineExperienceWorkerRuntimeWaitsBetweenIdlePolls(t *testing.T) {
	executor := func(context.Context, OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
		return OnlineExperienceImageExecutionResult{}, nil
	}
	config := newOnlineExperienceTaskWorkerRuntimeConfig(executor)
	config.WorkerCount = 1
	config.PollInterval = 100 * time.Millisecond
	calls := make(chan time.Time, 8)
	config.RunnerFactory = func(string, time.Duration, OnlineExperienceImageExecutor) onlineExperienceTaskRunner {
		return onlineExperienceTaskRunnerFunc(func(context.Context) (bool, error) {
			calls <- time.Now()
			return false, nil
		})
	}

	stop, err := startOnlineExperienceTaskWorkerRuntime(context.Background(), config)
	require.NoError(t, err)
	defer stop()

	first := receiveOnlineExperienceRuntimeCall(t, calls, time.Second)
	select {
	case second := <-calls:
		t.Fatalf("idle runtime polled without waiting: first=%s second=%s", first, second)
	case <-time.After(30 * time.Millisecond):
	}
	second := receiveOnlineExperienceRuntimeCall(t, calls, 300*time.Millisecond)
	require.GreaterOrEqual(t, second.Sub(first), 80*time.Millisecond)

	stopOnlineExperienceRuntimeWithin(t, stop, time.Second)
	select {
	case call := <-calls:
		t.Fatalf("runtime polled after stop: %s", call)
	case <-time.After(130 * time.Millisecond):
	}
}

func TestOnlineExperienceWorkerRuntimeBacksOffAfterRunnerError(t *testing.T) {
	executor := func(context.Context, OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
		return OnlineExperienceImageExecutionResult{}, nil
	}
	config := newOnlineExperienceTaskWorkerRuntimeConfig(executor)
	config.WorkerCount = 1
	config.PollInterval = 100 * time.Millisecond
	config.MaxErrorBackoff = 400 * time.Millisecond
	calls := make(chan time.Time, 8)
	config.RunnerFactory = func(string, time.Duration, OnlineExperienceImageExecutor) onlineExperienceTaskRunner {
		return onlineExperienceTaskRunnerFunc(func(context.Context) (bool, error) {
			calls <- time.Now()
			return false, errors.New("fixture database failure")
		})
	}

	stop, err := startOnlineExperienceTaskWorkerRuntime(context.Background(), config)
	require.NoError(t, err)
	defer stop()

	first := receiveOnlineExperienceRuntimeCall(t, calls, time.Second)
	select {
	case second := <-calls:
		t.Fatalf("erroring runtime retried without backoff: first=%s second=%s", first, second)
	case <-time.After(30 * time.Millisecond):
	}
	second := receiveOnlineExperienceRuntimeCall(t, calls, 300*time.Millisecond)
	require.GreaterOrEqual(t, second.Sub(first), 80*time.Millisecond)
	stopOnlineExperienceRuntimeWithin(t, stop, time.Second)
}

func TestOnlineExperienceWorkerRuntimeStopCancelsBlockedRunner(t *testing.T) {
	executor := func(context.Context, OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
		return OnlineExperienceImageExecutionResult{}, nil
	}
	config := newOnlineExperienceTaskWorkerRuntimeConfig(executor)
	config.WorkerCount = 1
	started := make(chan struct{})
	stopped := make(chan struct{})
	config.RunnerFactory = func(string, time.Duration, OnlineExperienceImageExecutor) onlineExperienceTaskRunner {
		return onlineExperienceTaskRunnerFunc(func(ctx context.Context) (bool, error) {
			close(started)
			<-ctx.Done()
			close(stopped)
			return false, ctx.Err()
		})
	}

	stop, err := startOnlineExperienceTaskWorkerRuntime(context.Background(), config)
	require.NoError(t, err)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("worker runtime did not start")
	}
	stopOnlineExperienceRuntimeWithin(t, stop, time.Second)
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("worker runner did not observe cancellation")
	}
}

func receiveOnlineExperienceRuntimeCall(t *testing.T, calls <-chan time.Time, timeout time.Duration) time.Time {
	t.Helper()
	select {
	case calledAt := <-calls:
		return calledAt
	case <-time.After(timeout):
		t.Fatal("worker runtime did not poll before timeout")
		return time.Time{}
	}
}

func stopOnlineExperienceRuntimeWithin(t *testing.T, stop func(), timeout time.Duration) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(timeout):
		t.Fatal("worker runtime did not stop before timeout")
	}
}
