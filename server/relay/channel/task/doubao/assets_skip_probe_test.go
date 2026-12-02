package doubao

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestArkAssetsColdAccountQuotaFallbackFinalizesSkipProbe(t *testing.T) {
	wire := `{"model":"dreamina-seedance-2-5-260628","content":[` +
		`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/qref1.png"}},` +
		`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/qref2.png"}},` +
		`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/qref3.png"}},` +
		`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/qref4.png"}},` +
		`{"type":"image_url","role":"reference_image","image_url":{"url":"https://cos.example.com/qref5.png"}}` +
		`]}`

	t.Run("quota eviction retry success marks account skip-supported without waiter re-probing", func(t *testing.T) {
		var listCalls, createGroupCalls, skipCalls, nonSkipCalls, deleteCalls atomic.Int32
		var quotaTriggered, waiterSawUnresolvedPolicy atomic.Bool
		var scopeKey string

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v3/contents/generations/tasks" {
				_, _ = io.WriteString(w, `{"id":"cgt-quota-skip-ok"}`)
				return
			}
			var body map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &body))
			switch r.URL.Query().Get("Action") {
			case "ListAssetGroups":
				listCalls.Add(1)
				_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"group-quota-1","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
			case "ListAssets":
				_, _ = io.WriteString(w, `{"Result":{"Items":[]}}`)
			case "CreateAssetGroup":
				createGroupCalls.Add(1)
				_, _ = io.WriteString(w, `{"Result":{"Id":"group-quota-1"}}`)
			case "DeleteAsset":
				deleteCalls.Add(1)
				require.Equal(t, "asset-lru-old", body["Id"])
				_, _ = io.WriteString(w, `{"Result":{}}`)
			case "CreateAsset":
				mod, _ := body["Moderation"].(map[string]any)
				if mod != nil && mod["Strategy"] == "Skip" {
					callNum := skipCalls.Add(1)
					if quotaTriggered.CompareAndSwap(false, true) {
						time.Sleep(15 * time.Millisecond)
						w.WriteHeader(http.StatusBadRequest)
						_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"AssetQuotaExceeded","Message":"asset quota limit exceeded"}}}`)
						return
					}
					if callNum >= 3 {
						// Every waiter CreateAsset must see skipPolicy already resolved to arkSkipSupported
						// (if the probe owner had cleared to arkSkipUnknown, the first waiter would still see unknown).
						globalArkAssetRegistry.mu.Lock()
						if globalArkAssetRegistry.ensureAccountLocked(scopeKey).skipPolicy != arkSkipSupported {
							waiterSawUnresolvedPolicy.Store(true)
						}
						globalArkAssetRegistry.mu.Unlock()
					}
				} else {
					nonSkipCalls.Add(1)
				}
				u := body["URL"].(string)
				id := "asset-" + u[strings.LastIndex(u, "/")+1:]
				_, _ = io.WriteString(w, `{"Result":{"Id":"`+id+`"}}`)
			case "GetAsset":
				_, _ = io.WriteString(w, `{"Result":{"Id":"`+body["Id"].(string)+`","Status":"Active"}}`)
			default:
				t.Fatalf("unexpected action %s", r.URL.Query().Get("Action"))
			}
		}))
		defer server.Close()

		c, info, adaptor := newArkAssetTestContext(t, server.URL)
		cfg, ok := adaptor.resolveArkAssetConfig(info)
		require.True(t, ok)
		scopeKey = cfg.accountScopeKey()
		globalArkAssetRegistry.putAsset(scopeKey, "Image\x00https://cos.example.com/old-lru.png", "asset-lru-old", 10, arkAssetNow())

		resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
		require.NoError(t, err)
		_ = resp.Body.Close()

		require.Equal(t, int32(1), listCalls.Load())
		require.Equal(t, int32(0), createGroupCalls.Load())
		require.Equal(t, int32(1), deleteCalls.Load())
		require.Equal(t, int32(6), skipCalls.Load(), "1 quota-rejected Skip probe + 5 successful Skip creates")
		require.Equal(t, int32(0), nonSkipCalls.Load(), "must never fall back to non-Skip when Skip succeeds after eviction")
		require.False(t, waiterSawUnresolvedPolicy.Load(), "waiters must observe arkSkipSupported immediately without re-probing")

		globalArkAssetRegistry.mu.Lock()
		policy := globalArkAssetRegistry.ensureAccountLocked(scopeKey).skipPolicy
		globalArkAssetRegistry.mu.Unlock()
		require.Equal(t, arkSkipSupported, policy)
	})

	t.Run("quota eviction retry moderation rejection marks account skip-unsupported", func(t *testing.T) {
		var listCalls, skipCalls, nonSkipCalls, deleteCalls atomic.Int32
		var quotaTriggered atomic.Bool

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v3/contents/generations/tasks" {
				_, _ = io.WriteString(w, `{"id":"cgt-quota-skip-unsupported"}`)
				return
			}
			var body map[string]any
			require.NoError(t, common.DecodeJson(r.Body, &body))
			switch r.URL.Query().Get("Action") {
			case "ListAssetGroups":
				listCalls.Add(1)
				_, _ = io.WriteString(w, `{"Result":{"Items":[{"Id":"group-quota-2","Name":"beefapi-shared-aigc","GroupType":"AIGC"}]}}`)
			case "ListAssets":
				_, _ = io.WriteString(w, `{"Result":{"Items":[]}}`)
			case "DeleteAsset":
				deleteCalls.Add(1)
				require.Equal(t, "asset-lru-old-2", body["Id"])
				_, _ = io.WriteString(w, `{"Result":{}}`)
			case "CreateAsset":
				mod, _ := body["Moderation"].(map[string]any)
				if mod != nil && mod["Strategy"] == "Skip" {
					skipCalls.Add(1)
					if quotaTriggered.CompareAndSwap(false, true) {
						time.Sleep(15 * time.Millisecond)
						w.WriteHeader(http.StatusBadRequest)
						_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"AssetQuotaExceeded","Message":"asset quota limit exceeded"}}}`)
						return
					}
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"InvalidParameter","Message":"Moderation.Strategy=Skip is not enabled"}}}`)
					return
				}
				nonSkipCalls.Add(1)
				u := body["URL"].(string)
				id := "asset-" + u[strings.LastIndex(u, "/")+1:]
				_, _ = io.WriteString(w, `{"Result":{"Id":"`+id+`"}}`)
			case "GetAsset":
				_, _ = io.WriteString(w, `{"Result":{"Id":"`+body["Id"].(string)+`","Status":"Active"}}`)
			default:
				t.Fatalf("unexpected action %s", r.URL.Query().Get("Action"))
			}
		}))
		defer server.Close()

		c, info, adaptor := newArkAssetTestContext(t, server.URL)
		cfg, ok := adaptor.resolveArkAssetConfig(info)
		require.True(t, ok)
		scopeKey := cfg.accountScopeKey()
		globalArkAssetRegistry.putAsset(scopeKey, "Image\x00https://cos.example.com/old-lru-2.png", "asset-lru-old-2", 10, arkAssetNow())

		resp, err := adaptor.DoRequest(c, info, strings.NewReader(wire))
		require.NoError(t, err)
		_ = resp.Body.Close()

		require.Equal(t, int32(1), listCalls.Load())
		require.Equal(t, int32(1), deleteCalls.Load())
		require.Equal(t, int32(2), skipCalls.Load(), "1 quota-rejected Skip probe + 1 post-eviction moderation rejection, never re-probed by waiters")
		require.Equal(t, int32(5), nonSkipCalls.Load(), "all 5 assets must register cleanly without Skip")
		require.True(t, globalArkAssetRegistry.isSkipUnsupported(scopeKey))
	})
}
