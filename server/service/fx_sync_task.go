package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/bytedance/gopkg/util/gopool"
)

const (
	fxSyncTickInterval = 24 * time.Hour
	fxSyncHTTPTimeout  = 10 * time.Second
	// Frankfurter 是免费、无 key、欧央行汇率源。每天调用 1 次远低于其限速。
	fxSyncSourceURL = "https://api.frankfurter.app/latest?from=USD&to=CNY"
	// USD/CNY 历史区间宽容估计为 [5.0, 10.0]；越界视为脏数据，拒绝写入。
	fxSyncMinRate = 5.0
	fxSyncMaxRate = 10.0
)

var (
	fxSyncOnce    sync.Once
	fxSyncRunning atomic.Bool
)

// frankfurterResponse 仅解析需要的字段。
type frankfurterResponse struct {
	Rates map[string]float64 `json:"rates"`
}

// StartFXSyncTask 启动每日汇率同步后台任务。仅 master node 跑。
// 启动后立刻拉一次，之后每 24h tick 一次。
func StartFXSyncTask() {
	fxSyncOnce.Do(func() {
		if !common.IsMasterNode {
			return
		}

		gopool.Go(func() {
			logger.LogInfo(context.Background(), fmt.Sprintf("fx sync task started: tick=%s source=%s", fxSyncTickInterval, fxSyncSourceURL))

			ticker := time.NewTicker(fxSyncTickInterval)
			defer ticker.Stop()

			runFXSyncOnce()
			for range ticker.C {
				runFXSyncOnce()
			}
		})
	})
}

func runFXSyncOnce() {
	if !fxSyncRunning.CompareAndSwap(false, true) {
		return
	}
	defer fxSyncRunning.Store(false)

	// Kill-switch: admin 关闭自动同步后 cron 跳过写入，保留人工设置的汇率。
	// 在 ticker 触发后再读取 flag（atomic.Bool.Load），使得运行时切换立即生效。
	if !operation_setting.FXSyncEnabled() {
		logger.LogInfo(context.Background(), "fx sync: disabled by FXSyncEnabled=false, skip")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), fxSyncHTTPTimeout)
	defer cancel()

	rate, err := fetchUSDCNYRate(ctx)
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("fx sync: fetch failed, keep old value: %v", err))
		return
	}

	if rate < fxSyncMinRate || rate > fxSyncMaxRate {
		logger.LogWarn(ctx, fmt.Sprintf("fx sync: rate %.4f out of range [%.1f, %.1f], keep old value", rate, fxSyncMinRate, fxSyncMaxRate))
		return
	}

	rateStr := strconv.FormatFloat(rate, 'f', 4, 64)
	if err := model.UpdateOption("USDExchangeRate", rateStr); err != nil {
		logger.LogError(ctx, fmt.Sprintf("fx sync: persist USDExchangeRate failed: %v", err))
		return
	}

	now := time.Now().Unix()
	if err := model.UpdateOption("USDExchangeRateLastSync", strconv.FormatInt(now, 10)); err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("fx sync: persist USDExchangeRateLastSync failed: %v", err))
		// rate 已写入成功，时间戳失败不算致命，继续往下
	}

	logger.LogInfo(ctx, fmt.Sprintf("fx sync: USDExchangeRate updated to %s at %d", rateStr, now))
}

func fetchUSDCNYRate(ctx context.Context) (float64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fxSyncSourceURL, nil)
	if err != nil {
		return 0, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "beefapi-fx-sync/1.0")

	client := &http.Client{Timeout: fxSyncHTTPTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("http: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("http status %d", resp.StatusCode)
	}

	var body frankfurterResponse
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return 0, fmt.Errorf("decode: %w", err)
	}

	rate, ok := body.Rates["CNY"]
	if !ok {
		return 0, fmt.Errorf("response missing rates.CNY")
	}
	if rate <= 0 {
		return 0, fmt.Errorf("non-positive rate %.4f", rate)
	}
	return rate, nil
}
