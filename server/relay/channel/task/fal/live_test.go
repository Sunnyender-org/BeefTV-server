package fal

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
)

// Explicit opt-in, synthetic local gateway + real upstream. It exercises the
// production adaptor and price plan but does not debit a production wallet.
// The parent orchestrator alone loads the approved fal key into this process.
func TestFalH3LiveGateway(t *testing.T) {
	key, infoPath := os.Getenv("FAL_H3_LIVE_KEY"), os.Getenv("FAL_H3_LIVE_GATEWAY_INFO")
	if key == "" || infoPath == "" {
		t.Skip("explicit paid canary opt-in required")
	}
	installCatalog(t)
	service.InitHttpClient()
	token := "local-canary-" + fmt.Sprint(time.Now().UnixNano())
	type receipt struct {
		ID, UpstreamID, Resolution, Status string
		Seconds                            float64
		SellCNY, BudgetUpperCNY            float64
	}
	type tracked struct {
		adaptor   *TaskAdaptor
		row       *model.Task
		receipt   receipt
		resultURL string
	}
	var lock sync.Mutex
	rows := map[string]*tracked{}
	reserved := 0.0
	counter := 0
	stop := make(chan struct{}, 1)
	writeReceipts := func() {
		list := []receipt{}
		for _, row := range rows {
			list = append(list, row.receipt)
		}
		data, _ := common.Marshal(map[string]any{"budget_cny": 20, "reserved_upper_cny": reserved, "receipts": list, "production_wallet_debited": false})
		_ = os.WriteFile(filepath.Join(filepath.Dir(infoPath), "gateway-receipts.json"), data, 0600)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/shutdown" {
			stop <- struct{}{}
			w.WriteHeader(200)
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/v1/videos" {
			data, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
			if err != nil {
				w.WriteHeader(400)
				return
			}
			c, info := requestContext(string(data))
			info.ApiKey = key
			a := &TaskAdaptor{}
			a.Init(info)
			if e := a.ValidateRequestAndSetAction(c, info); e != nil {
				http.Error(w, e.Message, 400)
				return
			}
			upperRates := map[string]float64{"480p": 0.025, "768p": 0.04, "1080p": 0.08}
			upper := float64(a.plan.Duration+1) * upperRates[a.plan.Resolution] * 6.7814
			lock.Lock()
			if counter >= 4 || reserved+upper > 20 {
				lock.Unlock()
				http.Error(w, "approved canary budget exhausted", 429)
				return
			}
			reserved += upper
			counter++
			id := fmt.Sprintf("h3-canary-%d", counter)
			lock.Unlock()
			uri, _ := a.BuildRequestURL(info)
			body, _ := a.BuildRequestBody(c, info)
			req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, uri, body)
			if err != nil {
				w.WriteHeader(500)
				return
			}
			a.BuildRequestHeader(c, req, info)
			resp, err := service.GetHttpClient().Do(req)
			if err != nil {
				http.Error(w, "fal submit result unknown; do not retry create", 502)
				return
			}
			defer resp.Body.Close()
			upstream, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			if err != nil {
				w.WriteHeader(502)
				return
			}
			var q queueResponse
			if common.Unmarshal(upstream, &q) != nil || !validID(q.RequestID) {
				http.Error(w, fmt.Sprintf("fal submit HTTP %d returned no request id", resp.StatusCode), 502)
				return
			}
			row := &tracked{adaptor: a, row: &model.Task{TaskID: id}, receipt: receipt{ID: id, UpstreamID: q.RequestID, Resolution: a.plan.Resolution, Seconds: a.plan.Duration, SellCNY: a.plan.Cost, BudgetUpperCNY: upper, Status: q.Status}}
			lock.Lock()
			rows[id] = row
			writeReceipts()
			lock.Unlock()
			info.PublicTaskID = id
			if _, _, e := a.DoResponse(c, &http.Response{StatusCode: resp.StatusCode, Body: io.NopCloser(bytes.NewReader(upstream))}, info); e != nil {
				http.Error(w, "fal refused generation; original request recorded", 502)
				return
			}
			payload, _ := common.Marshal(map[string]any{"id": id, "status": "queued", "model": Model})
			w.Header().Set("Content-Type", "application/json")
			w.Write(payload)
			return
		}
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/videos/") {
			parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/videos/"), "/")
			lock.Lock()
			row := rows[parts[0]]
			lock.Unlock()
			if row == nil {
				w.WriteHeader(404)
				return
			}
			if len(parts) > 1 && parts[1] == "content" {
				if row.row.Status != model.TaskStatusSuccess {
					w.WriteHeader(409)
					return
				}
				req, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, row.resultURL, nil)
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					w.WriteHeader(502)
					return
				}
				defer resp.Body.Close()
				if resp.StatusCode != 200 {
					w.WriteHeader(502)
					return
				}
				w.Header().Set("Content-Type", "video/mp4")
				io.Copy(w, io.LimitReader(resp.Body, 128<<20))
				return
			}
			resp, err := row.adaptor.FetchTaskWithContext(r.Context(), "https://queue.fal.run", key, map[string]any{"task_id": row.receipt.UpstreamID}, "")
			if err != nil {
				w.WriteHeader(502)
				return
			}
			defer resp.Body.Close()
			data, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != 200 {
				w.Header().Set("Retry-After", resp.Header.Get("Retry-After"))
				w.WriteHeader(resp.StatusCode)
				return
			}
			result, err := row.adaptor.ParseTaskResult(data)
			if err != nil {
				http.Error(w, "fal completed without a usable result; original request retained", 502)
				return
			}
			lock.Lock()
			row.row.Status = model.TaskStatus(result.Status)
			row.receipt.Status = result.Status
			if result.Url != "" {
				row.resultURL = result.Url
			}
			writeReceipts()
			lock.Unlock()
			state := map[string]any{"id": row.row.TaskID, "status": row.row.Status.ToVideoStatus()}
			if result.Status == model.TaskStatusFailure {
				state["error"] = map[string]any{"message": result.Reason}
			}
			payload, _ := common.Marshal(state)
			w.Header().Set("Content-Type", "application/json")
			w.Write(payload)
			return
		}
		w.WriteHeader(404)
	}))
	defer server.Close()
	info, _ := common.Marshal(map[string]string{"base_url": server.URL, "token": token})
	if err := os.WriteFile(infoPath, info, 0600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(infoPath) })
	select {
	case <-stop:
	case <-time.After(8 * time.Minute):
		t.Error("canary timed out; recorded upstream IDs must be queried before any new create")
	}
	lock.Lock()
	writeReceipts()
	lock.Unlock()
}
