package service

import (
	"context"
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFalBillingKeyReadsIsolatedServerSecretFile(t *testing.T) {
	root := t.TempDir()
	t.Setenv("FAL_BILLING_KEY_DIR", root)
	t.Setenv("FAL_BILLING_KEY_445", "")
	require.Empty(t, FalBillingKey(0))
	require.Empty(t, FalBillingKey(444))
	path := filepath.Join(root, "445.key")
	require.NoError(t, os.WriteFile(path, []byte("billing-id:fixture-only\n"), 0600))
	require.Equal(t, "billing-id:fixture-only", FalBillingKey(445))
	require.Empty(t, FalBillingKey(444))
	require.NoError(t, os.Chmod(path, 0644))
	require.Empty(t, FalBillingKey(445))
	require.NoError(t, os.Chmod(path, 0600))
	require.NoError(t, os.WriteFile(path, []byte(strings.Repeat("x", 8193)), 0600))
	require.Empty(t, FalBillingKey(445))
	t.Setenv("FAL_BILLING_KEY_445", "explicit-test-key")
	require.Equal(t, "explicit-test-key", FalBillingKey(445))
}

func TestFalBillingKeyRejectsSymlinksAndNonPrivateFiles(t *testing.T) {
	for _, kind := range []string{"outside-symlink", "inside-symlink", "directory", "group-readable", "world-readable"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("FAL_BILLING_KEY_DIR", dir)
			t.Setenv("FAL_BILLING_KEY_445", "")
			path := filepath.Join(dir, "445.key")
			switch kind {
			case "outside-symlink", "inside-symlink":
				targetDir := dir
				if kind == "outside-symlink" {
					targetDir = t.TempDir()
				}
				target := filepath.Join(targetDir, "other.key")
				require.NoError(t, os.WriteFile(target, []byte("fixture-only-key"), 0600))
				require.NoError(t, os.Symlink(target, path))
			case "directory":
				require.NoError(t, os.Mkdir(path, 0700))
			default:
				mode := os.FileMode(0640)
				if kind == "world-readable" {
					mode = 0604
				}
				require.NoError(t, os.WriteFile(path, []byte("fixture-only-key"), 0600))
				require.NoError(t, os.Chmod(path, mode))
			}
			require.Empty(t, FalBillingKey(445))
		})
	}
}

func TestFalBillingKeyChangedBetweenCheckAndOpen(t *testing.T) {
	for _, change := range []string{"replace-file", "widen-permissions"} {
		t.Run(change, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("FAL_BILLING_KEY_DIR", dir)
			t.Setenv("FAL_BILLING_KEY_445", "")
			path := filepath.Join(dir, "445.key")
			require.NoError(t, os.WriteFile(path, []byte("original-fixture-key"), 0600))
			root, err := os.OpenRoot(dir)
			require.NoError(t, err)
			t.Cleanup(func() { _ = root.Close() })
			checked, err := root.Lstat("445.key")
			require.NoError(t, err)
			if change == "replace-file" {
				replacement := filepath.Join(dir, "replacement.key")
				require.NoError(t, os.WriteFile(replacement, []byte("replacement-fixture-key"), 0600))
				require.NoError(t, os.Rename(replacement, path))
				require.Equal(t, "replacement-fixture-key", FalBillingKey(445))
			} else {
				require.NoError(t, os.Chmod(path, 0644))
			}
			require.Empty(t, readFalBillingSecret(root, "445.key", checked))
		})
	}
}

func TestFalBillingKeyPreservesSizeAndTrimRules(t *testing.T) {
	for _, tc := range []struct{ name, data, want string }{
		{"outer-whitespace", " \tfixture-key\r\n", "fixture-key"},
		{"embedded-space", "fixture key", ""},
		{"embedded-newline", "fixture\nkey", ""},
		{"max-size", strings.Repeat("x", 8192), strings.Repeat("x", 8192)},
		{"oversize", strings.Repeat("x", 8193), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("FAL_BILLING_KEY_DIR", dir)
			t.Setenv("FAL_BILLING_KEY_445", "")
			require.NoError(t, os.WriteFile(filepath.Join(dir, "445.key"), []byte(tc.data), 0600))
			require.Equal(t, tc.want, FalBillingKey(445))
		})
	}
}

type falInvoiceFixtureTransport func(*http.Request) (*http.Response, error)

func (f falInvoiceFixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type falInvoiceFixtureBody struct {
	io.Reader
	closed bool
}

func (body *falInvoiceFixtureBody) Close() error {
	body.closed = true
	return errors.New("fixture close failure")
}

type falInvoiceFixtureReadError struct{}

func (falInvoiceFixtureReadError) Read([]byte) (int, error) {
	return 0, errors.New("fixture read failure")
}

func TestFalInvoiceBodyCloseDoesNotReplacePrimaryResult(t *testing.T) {
	for _, operation := range []string{"workspace", "invoice"} {
		for _, readFails := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/read-fails=%t", operation, readFails), func(t *testing.T) {
				data := `{"keys":[{"key_id":"original"}],"has_more":false}`
				if operation == "invoice" {
					data = `{"billing_events":[{"request_id":"original","cost_estimate_nano_usd":5}],"has_more":false}`
				}
				body := &falInvoiceFixtureBody{Reader: strings.NewReader(data)}
				if readFails {
					body.Reader = falInvoiceFixtureReadError{}
				}
				client := &http.Client{Transport: falInvoiceFixtureTransport(func(req *http.Request) (*http.Response, error) {
					require.Equal(t, http.MethodGet, req.Method)
					return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: body, Request: req}, nil
				})}
				var err error
				if operation == "workspace" {
					err = checkFalBillingWorkspace(t.Context(), client, "https://fixture.invalid/keys", "fixture-key", "original:inference")
				} else {
					var invoice FalInvoice
					invoice, err = readFalInvoice(t.Context(), client, "https://fixture.invalid/invoices", "fixture-key", "original", time.Time{})
					if !readFails {
						require.EqualValues(t, 5, invoice.NanoUSD)
						require.Equal(t, 1, invoice.Rows)
					}
				}
				if readFails {
					require.Error(t, err)
					require.NotContains(t, err.Error(), "close failure")
				} else {
					require.NoError(t, err)
				}
				require.True(t, body.closed)
			})
		}
	}
}

func TestFalInvoiceMonetaryPagination(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		require.Equal(t, "Key test-billing-key", r.Header.Get("Authorization"))
		require.Equal(t, "original", r.URL.Query().Get("request_id"))
		require.Equal(t, "billed", r.URL.Query().Get("source"))
		if requests == 1 {
			fmt.Fprint(w, `{"billing_events":[{"request_id":"original","quantity":99999,"unit":"compute seconds","cost_total":0.02,"cost_estimate_nano_usd":20000000}],"has_more":true,"next_cursor":"next"}`)
		} else {
			require.Equal(t, "next", r.URL.Query().Get("cursor"))
			fmt.Fprint(w, `{"billing_events":[{"request_id":"original","cost_total":0.03,"cost_estimate_nano_usd":30000000}],"has_more":false}`)
		}
	}))
	defer server.Close()
	invoice, err := readFalInvoice(context.Background(), server.Client(), server.URL, "test-billing-key", "original", time.Now())
	require.NoError(t, err)
	require.Equal(t, int64(50000000), invoice.NanoUSD)
	require.Equal(t, 2, invoice.Rows)
	cny, err := invoice.SellCNY(6.7814, 1.5)
	require.NoError(t, err)
	require.InDelta(t, .508605, cny, 1e-10)
}

func TestFalInvoiceRejectsAnotherWorkspaceBeforeInference(t *testing.T) {
	for _, tc := range []struct {
		response string
		allowed  bool
	}{
		{`{"keys":[{"key_id":"our-key"}],"has_more":false}`, true},
		{`{"keys":[{"key_id":"other-key"}],"has_more":false}`, false},
	} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, tc.response) }))
		err := checkFalBillingWorkspace(context.Background(), s.Client(), s.URL, "billing-test", "our-key:inference-secret")
		s.Close()
		if tc.allowed {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, ErrFalInvoiceAccess)
		}
	}
}

func TestFalInvoiceMissingAccessAndMalformedMoneyDoNotSettle(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		kind       error
	}{
		{"empty", `{"billing_events":[],"has_more":false}`, 200, ErrFalInvoicePending},
		{"permission", `{}`, 403, ErrFalInvoiceAccess},
		{"identity", `{"billing_events":[{"request_id":"other","cost_estimate_nano_usd":1}]}`, 200, nil},
		{"usage-only", `{"billing_events":[{"request_id":"original","quantity":12}]}`, 200, nil},
		{"negative", `{"billing_events":[{"request_id":"original","cost_estimate_nano_usd":-1}]}`, 200, nil},
		{"disagreement", `{"billing_events":[{"request_id":"original","cost_total":1,"cost_estimate_nano_usd":1}]}`, 200, nil},
		{"incomplete", `{"billing_events":[{"request_id":"original","cost_estimate_nano_usd":1}],"has_more":true}`, 200, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(tc.status); fmt.Fprint(w, tc.body) }))
			defer s.Close()
			invoice, err := readFalInvoice(context.Background(), s.Client(), s.URL, "test", "original", time.Time{})
			require.Error(t, err)
			require.Zero(t, invoice.Rows)
			if tc.kind != nil {
				require.ErrorIs(t, err, tc.kind)
			}
		})
	}
}

func TestFalInvoiceFinalQuotaUsesFrozenCNYAndExplicitZero(t *testing.T) {
	task := &model.Task{TaskID: "public", Platform: constant.TaskPlatform("66"), PrivateData: model.TaskPrivateData{UpstreamTaskID: "original", BillingContext: &model.TaskBillingContext{BillingCurrency: "CNY", PerCallBilling: true, OriginModelName: "minimax-h3-max", VideoSecondBilling: map[string]any{"billing_mode": "fal_invoice", "usd_cny": 6.7814, "markup": 1.5}}}}
	amount := int64(50000000)
	result := &rc.TaskInfo{TaskID: "original", SupplierInvoiceNanoUSD: &amount}
	require.True(t, isFalInvoiceTask(task))
	q, err := falInvoiceFinalQuota(task, result)
	require.NoError(t, err)
	require.Equal(t, common.QuotaFromFloat(.508605*common.QuotaPerUnit), q)
	task.PrivateData.BillingContext.VideoSecondBilling["markup"] = 2.0
	_, err = falInvoiceFinalQuota(task, result)
	require.Error(t, err, "Topaz markup must not change H3 invoice settlement")
	task.PrivateData.BillingContext.VideoSecondBilling["markup"] = 1.5
	amount = 0
	q, err = falInvoiceFinalQuota(task, result)
	require.NoError(t, err)
	require.Zero(t, q, "a confirmed zero invoice must refund the reservation")
	result.SupplierInvoiceNanoUSD = nil
	_, err = falInvoiceFinalQuota(task, result)
	require.Error(t, err)
	result.SupplierInvoiceNanoUSD = &amount
	result.TaskID = "other"
	_, err = falInvoiceFinalQuota(task, result)
	require.Error(t, err)
}
