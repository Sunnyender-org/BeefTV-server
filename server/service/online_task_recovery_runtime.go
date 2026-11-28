package service

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"

	"github.com/bytedance/gopkg/util/gopool"
)

const (
	onlineExperienceRecoveryDefaultInterval = 15 * time.Second
	onlineExperienceRecoveryDefaultLimit    = 100
)

type onlineExperienceRecoveryRunner func(context.Context, int64, int) (OnlineExperienceRecoveryResult, error)

// StartOnlineExperienceTaskRecovery periodically closes durable crash windows
// on the master node. It is independent of rollout state because rollback must
// not strand tasks already accepted by the V3 route.
func StartOnlineExperienceTaskRecovery() func() {
	return startOnlineExperienceTaskRecoveryRuntime(
		context.Background(),
		common.IsMasterNode,
		onlineExperienceRecoveryDefaultInterval,
		onlineExperienceRecoveryDefaultLimit,
		ReconcileStaleOnlineExperienceTasks,
	)
}

func startOnlineExperienceTaskRecoveryRuntime(
	parent context.Context,
	master bool,
	interval time.Duration,
	limit int,
	runner onlineExperienceRecoveryRunner,
) func() {
	if !master || interval <= 0 || limit <= 0 || runner == nil {
		return func() {}
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	var waitGroup sync.WaitGroup
	waitGroup.Add(1)
	gopool.Go(func() {
		defer waitGroup.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			runOnlineExperienceRecoveryOnce(ctx, limit, runner)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	})
	var stopOnce sync.Once
	return func() {
		stopOnce.Do(func() {
			cancel()
			waitGroup.Wait()
		})
	}
}

func runOnlineExperienceRecoveryOnce(ctx context.Context, limit int, runner onlineExperienceRecoveryRunner) {
	result, err := runner(ctx, common.GetTimestamp(), limit)
	if err != nil {
		if ctx.Err() == nil {
			logger.LogWarn(ctx, "online experience task recovery failed")
		}
		return
	}
	changed := result.StaleExecutingFailed + result.CancellingFinalized + result.ExhaustedClaimsFailed
	if changed > 0 {
		logger.LogInfo(ctx, fmt.Sprintf(
			"online experience task recovery completed: stale=%d cancelling=%d exhausted=%d cleanup_attempts=%d",
			result.StaleExecutingFailed,
			result.CancellingFinalized,
			result.ExhaustedClaimsFailed,
			result.ObjectCleanupAttempts,
		))
	}
}
