package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	defaultComputeTelemetryTimeoutMS = 2500
	minComputeTelemetryTimeoutMS     = 500
	maxComputeTelemetryTimeoutMS     = 10000

	defaultComputeTelemetryCacheMS = 2000
	minComputeTelemetryCacheMS     = 500
	maxComputeTelemetryCacheMS     = 15000

	maxComputeTelemetryResponseBytes = 512 * 1024
)

type computeTelemetryConfig struct {
	Endpoint string
	Token    string
	Timeout  time.Duration
	CacheTTL time.Duration
}

type computeH3Cluster struct {
	Name            string `json:"name"`
	Model           string `json:"model"`
	GPUModel        string `json:"gpu_model"`
	GPUCount        int    `json:"gpu_count"`
	HealthyGPUCount int    `json:"healthy_gpu_count"`
	Topology        string `json:"topology"`
	Status          string `json:"status"`
}

type computeH3Queue struct {
	Depth      int `json:"depth"`
	MaxDepth   int `json:"max_depth"`
	ActiveJobs int `json:"active_jobs"`
	ETASeconds int `json:"eta_seconds"`
}

type computeH3GPU struct {
	Index       int    `json:"index"`
	SlotLabel   string `json:"slot_label"`
	Healthy     bool   `json:"healthy"`
	Running     bool   `json:"running"`
	TaskMode    string `json:"task_mode"`
	Resolution  string `json:"resolution"`
	DurationS   int    `json:"duration_s"`
	ProgressPct int    `json:"progress_pct"`
	ETASeconds  int    `json:"eta_seconds"`
	SMUtilPct   *int   `json:"sm_util_pct,omitempty"`
}

// computeH3PublicPayload is the user-visible projection served by /api/compute/h3.
// It deliberately omits daily job totals, revenue/cost estimates, host RAM, and
// any upstream gateway addresses or raw error strings.
type computeH3PublicPayload struct {
	Configured bool              `json:"configured"`
	Available  bool              `json:"available"`
	Cluster    *computeH3Cluster `json:"cluster,omitempty"`
	Queue      *computeH3Queue   `json:"queue,omitempty"`
	GPUs       []computeH3GPU    `json:"gpus,omitempty"`
	UpdatedAt  int64             `json:"updated_at,omitempty"`
}

type computeH3AdminPool struct {
	Pool              string  `json:"pool"`
	Label             string  `json:"label"`
	GPUCount          int     `json:"gpu_count"`
	Jobs              int     `json:"jobs"`
	Succeeded         int     `json:"succeeded"`
	Failed            int     `json:"failed"`
	Seconds           int     `json:"seconds"`
	EstRevenueCNY     float64 `json:"est_revenue_cny"`
	EstCostCNY        float64 `json:"est_cost_cny"`
	GPUUtilizationPct float64 `json:"gpu_utilization_pct"`
}

type computeH3AdminDay struct {
	Date              string               `json:"date"`
	Jobs              int                  `json:"jobs"`
	Succeeded         int                  `json:"succeeded"`
	Failed            int                  `json:"failed"`
	Seconds           int                  `json:"seconds"`
	EstRevenueCNY     float64              `json:"est_revenue_cny"`
	EstCostCNY        float64              `json:"est_cost_cny"`
	GPUUtilizationPct float64              `json:"gpu_utilization_pct"`
	Pools             []computeH3AdminPool `json:"pools,omitempty"`
}

type computeH3AdminPayload struct {
	Today          computeH3AdminDay `json:"today"`
	Yesterday      computeH3AdminDay `json:"yesterday"`
	HostRAMUsedGB  *float64          `json:"host_ram_used_gb,omitempty"`
	HostRAMTotalGB *float64          `json:"host_ram_total_gb,omitempty"`
	Rejected429    int               `json:"rejected_429"`
	LowRejected429 int               `json:"low_rejected_429,omitempty"`
}

// computeH3InternalPayload extends the user projection with operator-only daily
// operational figures and is only served behind middleware.AdminAuth().
type computeH3InternalPayload struct {
	computeH3PublicPayload
	Admin *computeH3AdminPayload `json:"admin,omitempty"`
}

type rawComputeH3Response struct {
	Cluster   *computeH3Cluster      `json:"cluster"`
	Queue     *computeH3Queue        `json:"queue"`
	GPUs      *[]computeH3GPU        `json:"gpus"`
	UpdatedAt int64                  `json:"updated_at"`
	Admin     *computeH3AdminPayload `json:"admin"`
}

type computeTelemetryCall struct {
	done    chan struct{}
	payload *computeH3InternalPayload
	err     error
}

type computeTelemetryCacheState struct {
	mu       sync.Mutex
	endpoint string
	fetched  time.Time
	payload  *computeH3InternalPayload
	inFlight *computeTelemetryCall
}

var computeH3Cache = &computeTelemetryCacheState{}

var errComputeTelemetryUnconfigured = errors.New("compute telemetry upstream is not configured")

func resetComputeTelemetryCacheForTest() {
	computeH3Cache.mu.Lock()
	defer computeH3Cache.mu.Unlock()
	computeH3Cache.endpoint = ""
	computeH3Cache.fetched = time.Time{}
	computeH3Cache.payload = nil
	computeH3Cache.inFlight = nil
}

func parseClampedEnvMS(key string, fallback, minVal, maxVal int) time.Duration {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return time.Duration(fallback) * time.Millisecond
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil {
		return time.Duration(fallback) * time.Millisecond
	}
	if parsed < minVal {
		parsed = minVal
	}
	if parsed > maxVal {
		parsed = maxVal
	}
	return time.Duration(parsed) * time.Millisecond
}

func normalizeComputeTelemetryEndpoint(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errComputeTelemetryUnconfigured
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return "", errors.New("invalid compute telemetry endpoint")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", errors.New("unsupported compute telemetry scheme")
	}
	if parsed.Path == "" || parsed.Path == "/" {
		parsed.Path = "/telemetry/summary"
	}
	return parsed.String(), nil
}

func loadComputeTelemetryConfig() (computeTelemetryConfig, error) {
	endpoint, err := normalizeComputeTelemetryEndpoint(os.Getenv("BEEFTV_H3_TELEMETRY_URL"))
	if err != nil {
		return computeTelemetryConfig{}, err
	}
	return computeTelemetryConfig{
		Endpoint: endpoint,
		Token:    strings.TrimSpace(os.Getenv("BEEFTV_H3_TELEMETRY_TOKEN")),
		Timeout: parseClampedEnvMS(
			"BEEFTV_H3_TELEMETRY_TIMEOUT_MS",
			defaultComputeTelemetryTimeoutMS,
			minComputeTelemetryTimeoutMS,
			maxComputeTelemetryTimeoutMS,
		),
		CacheTTL: parseClampedEnvMS(
			"BEEFTV_H3_TELEMETRY_CACHE_MS",
			defaultComputeTelemetryCacheMS,
			minComputeTelemetryCacheMS,
			maxComputeTelemetryCacheMS,
		),
	}, nil
}

func sanitizeComputeClusterStatus(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "idle", "running", "queuing", "saturated", "offline":
		return strings.ToLower(strings.TrimSpace(raw)), true
	default:
		return "", false
	}
}

func sanitizeComputeTaskMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "ref2va", "fl2va", "i2v", "t2va", "video_edit",
		"upscale", "image_upscale", "video_depth", "matting", "tts":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
}

func sanitizeComputeTopology(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "hybrid", "partitioned":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "hybrid"
	}
}

func clampInt(val, minVal, maxVal int) int {
	if val < minVal {
		return minVal
	}
	if val > maxVal {
		return maxVal
	}
	return val
}

func sanitizeComputeAdminPools(raw []computeH3AdminPool) []computeH3AdminPool {
	if len(raw) == 0 {
		return nil
	}
	out := make([]computeH3AdminPool, 0, len(raw))
	for _, p := range raw {
		pool := strings.ToLower(strings.TrimSpace(p.Pool))
		var label string
		switch pool {
		case "pro5000":
			label = "Pro 5000"
		case "b70":
			label = "B70"
		default:
			continue
		}
		item := computeH3AdminPool{
			Pool:              pool,
			Label:             label,
			GPUCount:          clampInt(p.GPUCount, 0, 1024),
			Jobs:              clampInt(p.Jobs, 0, 1<<30),
			Succeeded:         clampInt(p.Succeeded, 0, 1<<30),
			Failed:            clampInt(p.Failed, 0, 1<<30),
			Seconds:           clampInt(p.Seconds, 0, 1<<30),
			EstRevenueCNY:     p.EstRevenueCNY,
			EstCostCNY:        p.EstCostCNY,
			GPUUtilizationPct: p.GPUUtilizationPct,
		}
		if item.EstRevenueCNY < 0 {
			item.EstRevenueCNY = 0
		}
		if item.EstCostCNY < 0 {
			item.EstCostCNY = 0
		}
		if item.GPUUtilizationPct < 0 {
			item.GPUUtilizationPct = 0
		} else if item.GPUUtilizationPct > 100 {
			item.GPUUtilizationPct = 100
		}
		out = append(out, item)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func normalizeRawComputeH3Response(raw *rawComputeH3Response) (*computeH3InternalPayload, error) {
	if raw == nil || raw.Cluster == nil || raw.Queue == nil || raw.GPUs == nil || raw.UpdatedAt <= 0 {
		return nil, errors.New("upstream telemetry response missing required fields")
	}

	cluster := *raw.Cluster
	status, ok := sanitizeComputeClusterStatus(cluster.Status)
	if !ok {
		return nil, errors.New("upstream telemetry response has invalid cluster status")
	}
	cluster.Name = strings.TrimSpace(cluster.Name)
	if cluster.Name == "" {
		cluster.Name = "MiniMax H3"
	}
	cluster.Model = strings.TrimSpace(cluster.Model)
	if cluster.Model == "" {
		cluster.Model = "MiniMax-H3"
	}
	cluster.GPUModel = strings.TrimSpace(cluster.GPUModel)
	cluster.Topology = sanitizeComputeTopology(cluster.Topology)
	cluster.Status = status
	if cluster.GPUCount < 0 {
		cluster.GPUCount = 0
	}
	if cluster.HealthyGPUCount < 0 {
		cluster.HealthyGPUCount = 0
	}

	queue := *raw.Queue
	if queue.Depth < 0 {
		queue.Depth = 0
	}
	if queue.MaxDepth < 0 {
		queue.MaxDepth = 0
	}
	if queue.ActiveJobs < 0 {
		queue.ActiveJobs = 0
	}
	if queue.ETASeconds < 0 {
		queue.ETASeconds = 0
	}

	rawGPUs := *raw.GPUs
	gpus := make([]computeH3GPU, 0, len(rawGPUs))
	for i, gpu := range rawGPUs {
		slotLabel := strings.TrimSpace(gpu.SlotLabel)
		if slotLabel == "" {
			slotLabel = "GPU " + strconv.Itoa(i+1)
		}
		item := computeH3GPU{
			Index:       gpu.Index,
			SlotLabel:   slotLabel,
			Healthy:     gpu.Healthy,
			Running:     gpu.Running,
			TaskMode:    sanitizeComputeTaskMode(gpu.TaskMode),
			Resolution:  strings.TrimSpace(gpu.Resolution),
			DurationS:   clampInt(gpu.DurationS, 0, 600),
			ProgressPct: clampInt(gpu.ProgressPct, 0, 100),
			ETASeconds:  clampInt(gpu.ETASeconds, 0, 86400),
		}
		if gpu.SMUtilPct != nil {
			v := clampInt(*gpu.SMUtilPct, 0, 100)
			item.SMUtilPct = &v
		}
		if !item.Running {
			item.TaskMode = ""
			item.Resolution = ""
			item.DurationS = 0
			item.ProgressPct = 0
			item.ETASeconds = 0
		}
		gpus = append(gpus, item)
	}

	out := &computeH3InternalPayload{
		computeH3PublicPayload: computeH3PublicPayload{
			Configured: true,
			Available:  true,
			Cluster:    &cluster,
			Queue:      &queue,
			GPUs:       gpus,
			UpdatedAt:  raw.UpdatedAt,
		},
	}
	if raw.Admin != nil {
		adminCopy := *raw.Admin
		if adminCopy.Rejected429 < 0 {
			adminCopy.Rejected429 = 0
		}
		if adminCopy.LowRejected429 < 0 {
			adminCopy.LowRejected429 = 0
		}
		adminCopy.Today.Pools = sanitizeComputeAdminPools(adminCopy.Today.Pools)
		adminCopy.Yesterday.Pools = sanitizeComputeAdminPools(adminCopy.Yesterday.Pools)
		out.Admin = &adminCopy
	}
	return out, nil
}

func fetchComputeH3Upstream(ctx context.Context, cfg computeTelemetryConfig) (*computeH3InternalPayload, error) {
	reqCtx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, cfg.Endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
	}

	client := &http.Client{
		Timeout: cfg.Timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("upstream telemetry returned non-200 status")
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxComputeTelemetryResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxComputeTelemetryResponseBytes {
		return nil, errors.New("upstream telemetry response too large")
	}

	var decoded rawComputeH3Response
	if err := json.Unmarshal(body, &decoded); err != nil {
		return nil, err
	}
	return normalizeRawComputeH3Response(&decoded)
}

func getCachedComputeH3Telemetry(ctx context.Context, cfg computeTelemetryConfig) (*computeH3InternalPayload, error) {
	now := time.Now()
	computeH3Cache.mu.Lock()
	if computeH3Cache.endpoint == cfg.Endpoint && computeH3Cache.payload != nil && now.Sub(computeH3Cache.fetched) < cfg.CacheTTL {
		cached := computeH3Cache.payload
		computeH3Cache.mu.Unlock()
		return cached, nil
	}
	if computeH3Cache.inFlight != nil && computeH3Cache.endpoint == cfg.Endpoint {
		call := computeH3Cache.inFlight
		computeH3Cache.mu.Unlock()
		select {
		case <-call.done:
			return call.payload, call.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	call := &computeTelemetryCall{done: make(chan struct{})}
	computeH3Cache.endpoint = cfg.Endpoint
	computeH3Cache.inFlight = call
	computeH3Cache.mu.Unlock()

	defer func() {
		if r := recover(); r != nil {
			call.err = errors.New("telemetry fetch panic")
		}
		computeH3Cache.mu.Lock()
		if computeH3Cache.inFlight == call {
			computeH3Cache.inFlight = nil
		}
		if call.err == nil && call.payload != nil && computeH3Cache.endpoint == cfg.Endpoint {
			computeH3Cache.payload = call.payload
			computeH3Cache.fetched = time.Now()
		}
		close(call.done)
		computeH3Cache.mu.Unlock()
	}()

	// Use a detached context bounded by cfg.Timeout so a single cancelled caller
	// does not abort the shared singleflight fetch for other waiting callers.
	call.payload, call.err = fetchComputeH3Upstream(context.Background(), cfg)
	return call.payload, call.err
}

func serveComputeH3Telemetry(c *gin.Context, includeAdmin bool) {
	c.Header("Cache-Control", "private, no-store")
	cfg, err := loadComputeTelemetryConfig()
	if err != nil {
		if errors.Is(err, errComputeTelemetryUnconfigured) {
			unconfigured := computeH3PublicPayload{
				Configured: false,
				Available:  false,
			}
			if includeAdmin {
				c.JSON(http.StatusOK, gin.H{
					"success": true,
					"message": "",
					"data":    computeH3InternalPayload{computeH3PublicPayload: unconfigured},
				})
				return
			}
			c.JSON(http.StatusOK, gin.H{
				"success": true,
				"message": "",
				"data":    unconfigured,
			})
			return
		}
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"success": false,
			"message": "算力状态源配置无效，请联系管理员检查。",
		})
		return
	}

	snapshot, err := getCachedComputeH3Telemetry(c.Request.Context(), cfg)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"success": false,
			"message": "暂无法连接算力集群状态，请稍后重试。",
		})
		return
	}

	if includeAdmin {
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"message": "",
			"data":    snapshot,
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    snapshot.computeH3PublicPayload,
	})
}

// GetComputeH3Status returns the user-safe real-time status of BeefTV's self-hosted H3 pool.
func GetComputeH3Status(c *gin.Context) {
	serveComputeH3Telemetry(c, false)
}

// GetComputeH3StatusInternal returns the operator view (including daily volume, revenue/cost,
// and host RAM) behind middleware.AdminAuth().
func GetComputeH3StatusInternal(c *gin.Context) {
	serveComputeH3Telemetry(c, true)
}
