package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"

	"github.com/bytedance/gopkg/util/gopool"
)

const (
	onlineExperienceTaskWorkerDefaultCount        = 2
	onlineExperienceTaskWorkerDefaultLease        = 10 * time.Minute
	onlineExperienceTaskWorkerDefaultPollInterval = time.Second
	onlineExperienceTaskWorkerMaxErrorBackoff     = 30 * time.Second
	onlineExperienceTaskWorkerDrainDelay          = 10 * time.Millisecond
)

type onlineExperienceTaskRunner interface {
	RunOnce(context.Context) (bool, error)
}

type onlineExperienceTaskRunnerFactory func(
	workerID string,
	leaseDuration time.Duration,
	executor OnlineExperienceImageExecutor,
) onlineExperienceTaskRunner

type onlineExperienceTaskWorkerRuntimeConfig struct {
	Master          bool
	WorkerCount     int
	LeaseDuration   time.Duration
	PollInterval    time.Duration
	MaxErrorBackoff time.Duration
	WorkerIDPrefix  string
	Executor        OnlineExperienceImageExecutor
	RunnerFactory   onlineExperienceTaskRunnerFactory
}

func newOnlineExperienceTaskWorkerRuntimeConfig(executor OnlineExperienceImageExecutor) onlineExperienceTaskWorkerRuntimeConfig {
	return onlineExperienceTaskWorkerRuntimeConfig{
		Master:          true,
		WorkerCount:     onlineExperienceTaskWorkerDefaultCount,
		LeaseDuration:   onlineExperienceTaskWorkerDefaultLease,
		PollInterval:    onlineExperienceTaskWorkerDefaultPollInterval,
		MaxErrorBackoff: onlineExperienceTaskWorkerMaxErrorBackoff,
		WorkerIDPrefix:  "oe-image-" + common.GetUUID(),
		Executor:        executor,
		RunnerFactory: func(workerID string, leaseDuration time.Duration, executor OnlineExperienceImageExecutor) onlineExperienceTaskRunner {
			return &OnlineExperienceTaskWorker{
				WorkerID:      workerID,
				LeaseDuration: leaseDuration,
				Executor:      executor,
			}
		},
	}
}

// StartOnlineExperienceTaskWorkers starts the durable image backlog only on
// the master node. It deliberately does not inspect the UI rollout or hard-off
// switches: disabling new V3 submissions must not strand tasks that were
// already committed. The returned stop function is idempotent and waits for
// every worker loop to observe cancellation.
func StartOnlineExperienceTaskWorkers(executor OnlineExperienceImageExecutor) func() {
	config := newOnlineExperienceTaskWorkerRuntimeConfig(executor)
	config.Master = common.IsMasterNode
	stop, err := startOnlineExperienceTaskWorkerRuntime(context.Background(), config)
	if err != nil {
		logger.LogError(context.Background(), fmt.Sprintf("online experience image workers failed to start: %v", err))
		return func() {}
	}
	return stop
}

func startOnlineExperienceTaskWorkerRuntime(parent context.Context, config onlineExperienceTaskWorkerRuntimeConfig) (func(), error) {
	if !config.Master {
		return func() {}, nil
	}
	if config.Executor == nil {
		return nil, errors.New("online experience image executor is unavailable")
	}
	if config.WorkerCount <= 0 || config.WorkerCount > 32 {
		return nil, errors.New("online experience worker count is invalid")
	}
	if config.LeaseDuration <= 0 {
		return nil, errors.New("online experience worker lease is invalid")
	}
	if config.PollInterval <= 0 {
		return nil, errors.New("online experience worker poll interval is invalid")
	}
	if config.MaxErrorBackoff < config.PollInterval {
		config.MaxErrorBackoff = config.PollInterval
	}
	config.WorkerIDPrefix = strings.TrimSpace(config.WorkerIDPrefix)
	if config.WorkerIDPrefix == "" {
		return nil, errors.New("online experience worker id prefix is empty")
	}
	if config.RunnerFactory == nil {
		return nil, errors.New("online experience worker factory is unavailable")
	}
	if parent == nil {
		parent = context.Background()
	}

	type runtimeWorker struct {
		id     string
		runner onlineExperienceTaskRunner
	}
	workers := make([]runtimeWorker, 0, config.WorkerCount)
	workerIDs := make(map[string]struct{}, config.WorkerCount)
	for index := 0; index < config.WorkerCount; index++ {
		workerID := fmt.Sprintf("%s-%02d", config.WorkerIDPrefix, index+1)
		if len(workerID) > 64 {
			return nil, errors.New("online experience worker id exceeds 64 bytes")
		}
		if _, exists := workerIDs[workerID]; exists {
			return nil, errors.New("online experience worker id is not unique")
		}
		runner := config.RunnerFactory(workerID, config.LeaseDuration, config.Executor)
		if runner == nil {
			return nil, errors.New("online experience worker runner is unavailable")
		}
		workerIDs[workerID] = struct{}{}
		workers = append(workers, runtimeWorker{id: workerID, runner: runner})
	}

	ctx, cancel := context.WithCancel(parent)
	var waitGroup sync.WaitGroup
	waitGroup.Add(len(workers))
	// Emit the startup record before workers can report failures. Besides making
	// startup ordering deterministic, this avoids racing the repository's
	// process-wide logger counter during an immediate database failure.
	logger.LogInfo(context.Background(), fmt.Sprintf(
		"online experience image workers started: count=%d lease=%s poll=%s",
		config.WorkerCount,
		config.LeaseDuration,
		config.PollInterval,
	))
	for _, worker := range workers {
		worker := worker
		gopool.Go(func() {
			defer waitGroup.Done()
			runOnlineExperienceTaskWorkerLoop(ctx, worker.id, worker.runner, config.PollInterval, config.MaxErrorBackoff)
		})
	}
	var stopOnce sync.Once
	return func() {
		stopOnce.Do(func() {
			cancel()
			waitGroup.Wait()
		})
	}, nil
}

func runOnlineExperienceTaskWorkerLoop(
	ctx context.Context,
	workerID string,
	runner onlineExperienceTaskRunner,
	pollInterval time.Duration,
	maxErrorBackoff time.Duration,
) {
	delay := time.Duration(0)
	errorBackoff := pollInterval
	for waitOnlineExperienceTaskWorker(ctx, delay) {
		worked, err := runOnlineExperienceTaskWorkerOnce(ctx, runner)
		if ctx.Err() != nil {
			return
		}
		switch {
		case err != nil:
			logger.LogWarn(ctx, fmt.Sprintf("online experience image worker failed worker_id=%s: %v", workerID, err))
			delay = errorBackoff
			errorBackoff *= 2
			if errorBackoff > maxErrorBackoff {
				errorBackoff = maxErrorBackoff
			}
		case !worked:
			delay = pollInterval
			errorBackoff = pollInterval
		default:
			// A small yield keeps a faulty runner that reports phantom work from
			// becoming a busy loop while still draining a real backlog promptly.
			delay = onlineExperienceTaskWorkerDrainDelay
			errorBackoff = pollInterval
		}
	}
}

func runOnlineExperienceTaskWorkerOnce(ctx context.Context, runner onlineExperienceTaskRunner) (worked bool, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			worked = false
			err = fmt.Errorf("online experience image worker panic: %v", recovered)
		}
	}()
	return runner.RunOnce(ctx)
}

func waitOnlineExperienceTaskWorker(ctx context.Context, delay time.Duration) bool {
	if delay <= 0 {
		select {
		case <-ctx.Done():
			return false
		default:
			return true
		}
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
