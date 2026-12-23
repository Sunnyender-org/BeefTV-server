package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func sampleUpstreamTelemetryBody() map[string]any {
	return map[string]any{
		"cluster": map[string]any{
			"name":              "MiniMax H3",
			"model":             "MiniMax-H3",
			"gpu_model":         "RTX PRO 5000 72GB",
			"gpu_count":         2,
			"healthy_gpu_count": 2,
			"topology":          "hybrid",
			"status":            "running",
		},
		"queue": map[string]any{
			"depth":       1,
			"max_depth":   20,
			"active_jobs": 1,
			"eta_seconds": 48,
		},
		"gpus": []map[string]any{
			{
				"index":        0,
				"slot_label":   "GPU 01",
				"healthy":      true,
				"running":      true,
				"task_mode":    "ref2va",
				"resolution":   "768p",
				"duration_s":   5,
				"progress_pct": 72,
				"eta_seconds":  24,
				"sm_util_pct":  94,
			},
			{
				"index":        1,
				"slot_label":   "GPU 02",
				"healthy":      true,
				"running":      false,
				"task_mode":    "leaked-when-idle",
				"resolution":   "768p",
				"duration_s":   5,
				"progress_pct": 50,
				"eta_seconds":  10,
				"sm_util_pct":  0,
			},
		},
		"updated_at": 1795823400,
		"admin": map[string]any{
			"today": map[string]any{
				"date":                "2026-11-28",
				"jobs":                19,
				"succeeded":           18,
				"failed":              1,
				"seconds":             126,
				"est_revenue_cny":     10.08,
				"est_cost_cny":        100.00,
				"gpu_utilization_pct": 7.4,
				"pools": []map[string]any{
					{
						"pool":                "pro5000",
						"label":               "ignored-upstream-label",
						"gpu_count":           2,
						"jobs":                12,
						"succeeded":           11,
						"failed":              1,
						"seconds":             86,
						"est_revenue_cny":     6.88,
						"est_cost_cny":        193.19,
						"gpu_utilization_pct": 9.2,
					},
					{
						"pool":                "b70",
						"label":               "B70",
						"gpu_count":           2,
						"jobs":                7,
						"succeeded":           7,
						"failed":              0,
						"seconds":             40,
						"est_revenue_cny":     3.20,
						"est_cost_cny":        -5.0,
						"gpu_utilization_pct": 140.0,
					},
					{
						"pool":      "secret-internal-node",
						"gpu_count": 1,
					},
				},
			},
			"yesterday": map[string]any{
				"date":                "2026-11-27",
				"jobs":                22,
				"succeeded":           21,
				"failed":              1,
				"seconds":             140,
				"est_revenue_cny":     11.2,
				"est_cost_cny":        100.00,
				"gpu_utilization_pct": 8.9,
			},
			"host_ram_used_gb":  108.4,
			"host_ram_total_gb": 192.0,
			"rejected_429":      2,
			"low_rejected_429":  5,
		},
	}
}

func TestComputeH3StatusUnconfiguredReturnsCleanFlag(t *testing.T) {
	resetComputeTelemetryCacheForTest()
	t.Setenv("BEEFTV_H3_TELEMETRY_URL", "")
	t.Setenv("BEEFTV_H3_TELEMETRY_TOKEN", "")

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/compute/h3", nil, 1)
	GetComputeH3Status(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)

	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			Configured bool `json:"configured"`
			Available  bool `json:"available"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &resp))
	require.True(t, resp.Success)
	require.False(t, resp.Data.Configured)
	require.False(t, resp.Data.Available)
}

func TestComputeH3StatusSeparatesPublicAndAdminProjectionsAndCaches(t *testing.T) {
	resetComputeTelemetryCacheForTest()
	var upstreamHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/telemetry/summary", r.URL.Path)
		require.Equal(t, "Bearer secret-h3-token", r.Header.Get("Authorization"))
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(sampleUpstreamTelemetryBody())
	}))
	defer srv.Close()

	t.Setenv("BEEFTV_H3_TELEMETRY_URL", srv.URL)
	t.Setenv("BEEFTV_H3_TELEMETRY_TOKEN", "secret-h3-token")
	t.Setenv("BEEFTV_H3_TELEMETRY_CACHE_MS", "5000")

	// 1. User endpoint must omit admin fields and normalize idle GPU slots.
	pubCtx, pubRec := newAuthenticatedContext(t, http.MethodGet, "/api/compute/h3", nil, 1)
	GetComputeH3Status(pubCtx)
	require.Equal(t, http.StatusOK, pubRec.Code)
	require.Equal(t, "private, no-store", pubRec.Header().Get("Cache-Control"))

	pubBody := pubRec.Body.String()
	for _, forbidden := range []string{
		"admin",
		"est_revenue_cny",
		"est_cost_cny",
		"host_ram_used_gb",
		"rejected_429",
		"low_rejected_429",
		"pools",
		"pro5000",
		"Pro 5000",
		"b70",
		"B70",
		"secret-h3-token",
		"leaked-when-idle",
		"secret-internal-node",
		srv.URL,
	} {
		require.NotContains(t, pubBody, forbidden, "public compute payload leaked %q", forbidden)
	}

	var pubEnvelope struct {
		Success bool                   `json:"success"`
		Data    computeH3PublicPayload `json:"data"`
	}
	require.NoError(t, json.Unmarshal(pubRec.Body.Bytes(), &pubEnvelope))
	require.True(t, pubEnvelope.Success)
	require.True(t, pubEnvelope.Data.Configured)
	require.True(t, pubEnvelope.Data.Available)
	require.NotNil(t, pubEnvelope.Data.Cluster)
	require.Equal(t, "running", pubEnvelope.Data.Cluster.Status)
	require.Len(t, pubEnvelope.Data.GPUs, 2)
	require.Equal(t, "ref2va", pubEnvelope.Data.GPUs[0].TaskMode)
	require.False(t, pubEnvelope.Data.GPUs[1].Running)
	require.Equal(t, "", pubEnvelope.Data.GPUs[1].TaskMode)
	require.Equal(t, 0, pubEnvelope.Data.GPUs[1].ProgressPct)

	// 2. Admin endpoint hits the 5s cache (still 1 upstream call) and includes admin summary.
	admCtx, admRec := newAuthenticatedContext(t, http.MethodGet, "/api/compute/h3/internal", nil, 1)
	admCtx.Set("role", common.RoleAdminUser)
	GetComputeH3StatusInternal(admCtx)
	require.Equal(t, http.StatusOK, admRec.Code)
	require.Equal(t, int32(1), upstreamHits.Load(), "second request within TTL should reuse cache")

	var admEnvelope struct {
		Success bool                     `json:"success"`
		Data    computeH3InternalPayload `json:"data"`
	}
	require.NoError(t, json.Unmarshal(admRec.Body.Bytes(), &admEnvelope))
	require.True(t, admEnvelope.Success)
	require.NotNil(t, admEnvelope.Data.Admin)
	require.Equal(t, 19, admEnvelope.Data.Admin.Today.Jobs)
	require.InDelta(t, 10.08, admEnvelope.Data.Admin.Today.EstRevenueCNY, 0.001)
	require.InDelta(t, 100.00, admEnvelope.Data.Admin.Today.EstCostCNY, 0.001)
	require.Equal(t, 2, admEnvelope.Data.Admin.Rejected429)
	require.Equal(t, 5, admEnvelope.Data.Admin.LowRejected429)
	require.Len(t, admEnvelope.Data.Admin.Today.Pools, 2)
	require.Equal(t, "pro5000", admEnvelope.Data.Admin.Today.Pools[0].Pool)
	require.Equal(t, "Pro 5000", admEnvelope.Data.Admin.Today.Pools[0].Label)
	require.Equal(t, "b70", admEnvelope.Data.Admin.Today.Pools[1].Pool)
	require.Equal(t, "B70", admEnvelope.Data.Admin.Today.Pools[1].Label)
	require.Equal(t, 0.0, admEnvelope.Data.Admin.Today.Pools[1].EstCostCNY)
	require.Equal(t, 100.0, admEnvelope.Data.Admin.Today.Pools[1].GPUUtilizationPct)
	// 3. Public request AFTER admin-populated cache still omits all admin fields.
	pubAfterCtx, pubAfterRec := newAuthenticatedContext(t, http.MethodGet, "/api/compute/h3", nil, 2)
	GetComputeH3Status(pubAfterCtx)
	require.Equal(t, http.StatusOK, pubAfterRec.Code)
	require.Equal(t, int32(1), upstreamHits.Load())
	for _, forbidden := range []string{"admin", "est_revenue_cny", "est_cost_cny", "host_ram_used_gb", "rejected_429", "low_rejected_429", "pools", "pro5000", "Pro 5000", "b70", "B70"} {
		require.NotContains(t, pubAfterRec.Body.String(), forbidden)
	}
}

func TestComputeH3StatusRejectsMalformed200PayloadsInsteadOfFakingIdle(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"empty_object", `{}`},
		{"error_envelope", `{"error":"upstream failed"}`},
		{"unknown_status", `{"cluster":{"name":"MiniMax H3","status":"bogus"},"queue":{"depth":0},"gpus":[],"updated_at":1795823400}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetComputeTelemetryCacheForTest()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			t.Setenv("BEEFTV_H3_TELEMETRY_URL", srv.URL)
			ctx, rec := newAuthenticatedContext(t, http.MethodGet, "/api/compute/h3", nil, 1)
			GetComputeH3Status(ctx)
			require.Equal(t, http.StatusServiceUnavailable, rec.Code)
			require.NotContains(t, rec.Body.String(), "upstream failed")
		})
	}
}

func TestComputeH3StatusUpstreamErrorDoesNotLeakEndpointOrRedirect(t *testing.T) {
	resetComputeTelemetryCacheForTest()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
	}))
	defer srv.Close()

	t.Setenv("BEEFTV_H3_TELEMETRY_URL", srv.URL)
	t.Setenv("BEEFTV_H3_TELEMETRY_TOKEN", "do-not-leak-token")

	ctx, rec := newAuthenticatedContext(t, http.MethodGet, "/api/compute/h3", nil, 1)
	GetComputeH3Status(ctx)
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.NotContains(t, rec.Body.String(), srv.URL)
	require.NotContains(t, rec.Body.String(), "169.254.169.254")
	require.NotContains(t, rec.Body.String(), "do-not-leak-token")
}

func TestComputeH3StatusPreservesUtilityTaskModesAndClearsWhenIdle(t *testing.T) {
	resetComputeTelemetryCacheForTest()
	body := map[string]any{
		"cluster": map[string]any{
			"name":              "MiniMax H3",
			"model":             "MiniMax-H3",
			"gpu_model":         "RTX PRO 5000 72GB",
			"gpu_count":         7,
			"healthy_gpu_count": 7,
			"topology":          "hybrid",
			"status":            "running",
		},
		"queue": map[string]any{
			"depth":       0,
			"max_depth":   20,
			"active_jobs": 6,
			"eta_seconds": 0,
		},
		"gpus": []map[string]any{
			{"index": 0, "slot_label": "GPU 01", "healthy": true, "running": true, "task_mode": "upscale", "resolution": "2k", "duration_s": 12, "progress_pct": 40, "eta_seconds": 30},
			{"index": 1, "slot_label": "GPU 02", "healthy": true, "running": true, "task_mode": "image_upscale", "resolution": "", "duration_s": 0, "progress_pct": 55, "eta_seconds": 6},
			{"index": 2, "slot_label": "GPU 03", "healthy": true, "running": true, "task_mode": " Video_Depth ", "resolution": "source", "duration_s": 18, "progress_pct": 62, "eta_seconds": 19},
			{"index": 3, "slot_label": "GPU 04", "healthy": true, "running": true, "task_mode": "matting", "resolution": "", "duration_s": 0, "progress_pct": 80, "eta_seconds": 2},
			{"index": 4, "slot_label": "GPU 05", "healthy": true, "running": true, "task_mode": "tts", "resolution": "", "duration_s": 0, "progress_pct": 50, "eta_seconds": 3},
			{"index": 5, "slot_label": "GPU 06", "healthy": true, "running": true, "task_mode": "unknown_future_mode", "resolution": "1080p", "duration_s": 5, "progress_pct": 20, "eta_seconds": 10},
			{"index": 6, "slot_label": "GPU 07", "healthy": true, "running": false, "task_mode": "video_depth", "resolution": "source", "duration_s": 10, "progress_pct": 90, "eta_seconds": 5},
		},
		"updated_at": 1795823400,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	}))
	defer srv.Close()

	t.Setenv("BEEFTV_H3_TELEMETRY_URL", srv.URL)
	ctx, rec := newAuthenticatedContext(t, http.MethodGet, "/api/compute/h3", nil, 1)
	GetComputeH3Status(ctx)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Success bool                   `json:"success"`
		Data    computeH3PublicPayload `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.True(t, resp.Success)
	require.Len(t, resp.Data.GPUs, 7)
	require.Equal(t, "upscale", resp.Data.GPUs[0].TaskMode)
	require.Equal(t, "image_upscale", resp.Data.GPUs[1].TaskMode)
	require.Equal(t, "video_depth", resp.Data.GPUs[2].TaskMode)
	require.Equal(t, "source", resp.Data.GPUs[2].Resolution)
	require.Equal(t, 18, resp.Data.GPUs[2].DurationS)
	require.Equal(t, "matting", resp.Data.GPUs[3].TaskMode)
	require.Equal(t, "tts", resp.Data.GPUs[4].TaskMode)
	require.Equal(t, "", resp.Data.GPUs[5].TaskMode)
	require.False(t, resp.Data.GPUs[6].Running)
	require.Equal(t, "", resp.Data.GPUs[6].TaskMode)
	require.Equal(t, "", resp.Data.GPUs[6].Resolution)
	require.Equal(t, 0, resp.Data.GPUs[6].DurationS)
	require.Equal(t, 0, resp.Data.GPUs[6].ProgressPct)
}
