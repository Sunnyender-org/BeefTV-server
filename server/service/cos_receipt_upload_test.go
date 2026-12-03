package service

import (
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"
)

func receiptWorkerSigner(store *COSObjectStore) {
	client := s3.NewFromConfig(aws.Config{Region: "ap-guangzhou", Credentials: credentials.NewStaticCredentialsProvider("test-id", "test-key", "")}, func(o *s3.Options) {
		o.BaseEndpoint = aws.String("https://cos.ap-guangzhou.myqcloud.com")
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
	})
	store.getPresigner = s3.NewPresignClient(client)
}

func syntheticLargeReceipt() string {
	const size = 7_440_161
	part := strings.Repeat("QUFB", 930_000)
	body := "{\n\"data\":[{\"b64_json\":\"" + part + "\"},{\"b64_json\":\"" + part + "\"}],\"usage\":{\"output_tokens\":9},\"unknown\":true}\n"
	return body + strings.Repeat(" ", size-len(body))
}

// Real HTTP ingress plus the real AWS presigner; the storage double counts every
// SDK PutObject so an API->COS fallback cannot hide behind a successful receipt.
func configureReceiptWorker(t *testing.T, store *COSObjectStore, spool *ImageReceiptSpool, action func(http.ResponseWriter, *http.Request, []byte)) *atomic.Int32 {
	t.Helper()
	receiptWorkerSigner(store)
	calls := &atomic.Int32{}
	configureCOSControlTest(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/internal/cos-receipt-upload", r.URL.Path)
		require.Empty(t, r.Header.Get("Idempotency-Key"))
		require.Empty(t, r.Header.Get("X-Idempotency-Key"))
		require.Equal(t, imageReceiptStorageType, r.Header.Get("Content-Type"))
		raw, err := base64.RawURLEncoding.DecodeString(r.Header.Get("X-Transfer-Metadata"))
		require.NoError(t, err)
		mac := hmac.New(sha256.New, []byte(strings.Repeat("K", 32)))
		mac.Write([]byte("cos-receipt-upload-v1\n"))
		mac.Write(raw)
		require.Equal(t, base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), r.Header.Get("X-Transfer-Signature"))
		var job struct {
			ObjectKey   string `json:"object_key"`
			TargetURL   string `json:"target_url"`
			Size        int64  `json:"size"`
			ContentType string `json:"content_type"`
			ContentMD5  string `json:"content_md5"`
			ExpiresAt   int64  `json:"expires_at"`
		}
		require.NoError(t, common.Unmarshal(raw, &job))
		require.Equal(t, spool.manifest.Submission.StorageKey, job.ObjectKey)
		require.Equal(t, spool.manifest.Size, job.Size)
		require.Equal(t, job.Size, r.ContentLength)
		require.Equal(t, imageReceiptStorageType, job.ContentType)
		require.InDelta(t, time.Now().Unix()+90, job.ExpiresAt, 2)
		target, err := url.Parse(job.TargetURL)
		require.NoError(t, err)
		require.Equal(t, "/"+job.ObjectKey, target.Path)
		require.Equal(t, store.bucket+".cos.ap-guangzhou.myqcloud.com", target.Host)
		require.Contains(t, target.Query().Get("X-Amz-SignedHeaders"), "content-md5")
		require.Contains(t, target.Query().Get("X-Amz-SignedHeaders"), "x-cos-forbid-overwrite")
		require.NotEmpty(t, target.Query().Get("X-Amz-Signature"))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.EqualValues(t, job.Size, len(body))
		md := md5.Sum(body)
		require.Equal(t, base64.StdEncoding.EncodeToString(md[:]), job.ContentMD5)
		require.Equal(t, fmt.Sprintf("%x", md), spool.manifest.MD5)
		require.Equal(t, fmt.Sprintf("%x", sha256.Sum256(body)), spool.manifest.SHA256)
		action(w, r, body)
	})
	return calls
}

func TestCOSReceiptWorkerLargeOriginalBytesAndLostAcknowledgement(t *testing.T) {
	for _, mode := range []string{"success", "lost_ack", "cancelled_after_commit"} {
		t.Run(mode, func(t *testing.T) {
			store, api := receiptRecoveryFixture(t)
			body := syntheticLargeReceipt()
			require.Len(t, body, 7_440_161)
			spool := newReceiptSpool(t, body)
			original := spool.manifest
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls := configureReceiptWorker(t, store, spool, func(w http.ResponseWriter, r *http.Request, data []byte) {
				api.mu.Lock()
				api.objects[original.Submission.StorageKey] = memoryStoredObject{Body: data, ContentType: imageReceiptStorageType}
				api.mu.Unlock()
				if mode == "cancelled_after_commit" {
					cancel()
				}
				if mode != "success" {
					conn, _, err := w.(http.Hijacker).Hijack()
					require.NoError(t, err)
					_ = conn.Close()
					return
				}
				_, _ = fmt.Fprintf(w, `{"size":%d}`, len(data))
			})
			require.NoError(t, spool.publish(ctx))
			require.EqualValues(t, 1, calls.Load())
			require.Zero(t, api.attempts)
			require.Equal(t, original, spool.manifest)
			require.Equal(t, body, string(api.objects[original.Submission.StorageKey].Body))
			var row model.ImageSubmission
			require.NoError(t, model.DB.First(&row, "id = ?", original.Submission.ID).Error)
			require.Equal(t, original.Submission, row)
			require.Len(t, api.headContexts, 2)
			for _, err := range api.headContexts {
				require.NoError(t, err)
			}
			// HTTP closed its wrapper, never the descriptor used by recovery.
			_, err := spool.File().Stat()
			require.NoError(t, err)
			spool.Close()
			_, err = os.Stat(spool.dir)
			require.ErrorIs(t, err, os.ErrNotExist)
		})
	}
}

func TestCOSReceiptWorkerFailureRetainsSpoolThenRecoveryUsesSameIdentity(t *testing.T) {
	store, api := receiptRecoveryFixture(t)
	spool := newReceiptSpool(t, receiptMultiJSON)
	original := spool.manifest
	var attempts atomic.Int32
	calls := configureReceiptWorker(t, store, spool, func(w http.ResponseWriter, r *http.Request, data []byte) {
		if attempts.Add(1) == 1 {
			w.WriteHeader(502)
			_, _ = io.WriteString(w, `{"error":"cos_put_failed","storage_status":503,"storage_code":"ServiceUnavailable"}`)
			return
		}
		api.mu.Lock()
		api.objects[original.Submission.StorageKey] = memoryStoredObject{Body: data, ContentType: imageReceiptStorageType}
		api.mu.Unlock()
		_, _ = fmt.Fprintf(w, `{"size":%d}`, len(data))
	})
	require.ErrorContains(t, spool.Publish(), "upload failed")
	require.EqualValues(t, 1, calls.Load(), "one publication sends the body only once")
	require.Zero(t, api.attempts, "worker errors must not fall back to SDK PUT")
	spool.Close()
	body, err := os.ReadFile(filepath.Join(spool.dir, "body"))
	require.NoError(t, err)
	require.Equal(t, receiptMultiJSON, string(body))
	require.NoError(t, RecoverImageReceipts(context.Background(), time.Now()))
	require.EqualValues(t, 2, calls.Load())
	require.Zero(t, api.attempts)
	var row model.ImageSubmission
	require.NoError(t, model.DB.First(&row, "id = ?", original.Submission.ID).Error)
	require.Equal(t, original.Submission, row)
	_, err = os.Stat(spool.dir)
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestCOSReceiptWorkerChecksBeforeAndAfterUpload(t *testing.T) {
	for _, mode := range []string{"conflict_before", "conflict_during", "expired_before", "expired_during", "corrupt_spool", "head_unknown", "fake_success", "bad_mime", "bad_size", "bad_md5", "redirect"} {
		t.Run(mode, func(t *testing.T) {
			store, api := receiptRecoveryFixture(t)
			spool := newReceiptSpool(t, receiptMultiJSON)
			key := spool.manifest.Submission.StorageKey
			calls := configureReceiptWorker(t, store, spool, func(w http.ResponseWriter, r *http.Request, data []byte) {
				if mode == "redirect" {
					w.Header().Set("Location", "/internal/cos-receipt-upload")
					w.WriteHeader(307)
					return
				}
				mime := imageReceiptStorageType
				switch mode {
				case "bad_mime":
					mime = "application/json"
				case "bad_size":
					data = data[:len(data)-1]
				case "conflict_during", "bad_md5":
					data = []byte(strings.Repeat("x", len(data)))
				case "expired_during":
					require.NoError(t, model.DB.Model(&model.ImageSubmission{}).Where("id = ?", spool.manifest.Submission.ID).Update("storage_key", "").Error)
				}
				if mode != "fake_success" {
					api.mu.Lock()
					api.objects[key] = memoryStoredObject{Body: data, ContentType: mime}
					api.mu.Unlock()
				}
				if mode == "conflict_during" {
					w.WriteHeader(502)
					_, _ = io.WriteString(w, `{"error":"cos_put_failed","storage_status":409}`)
					return
				}
				_, _ = fmt.Fprintf(w, `{"size":%d}`, spool.manifest.Size)
			})
			before := true
			switch mode {
			case "conflict_before":
				api.objects[key] = memoryStoredObject{Body: []byte("different"), ContentType: imageReceiptStorageType}
			case "expired_before":
				require.NoError(t, model.DB.Model(&model.ImageSubmission{}).Where("id = ?", spool.manifest.Submission.ID).Update("created_at", time.Now().Add(-25*time.Hour).Unix()).Error)
			case "corrupt_spool":
				require.NoError(t, os.WriteFile(filepath.Join(spool.dir, "body"), []byte("corrupt"), 0600))
			case "head_unknown":
				api.headFailure = fmt.Errorf("unknown head outcome")
			default:
				before = false
			}
			require.Error(t, spool.Publish())
			require.Zero(t, api.attempts)
			if before {
				require.Zero(t, calls.Load())
			} else {
				require.EqualValues(t, 1, calls.Load())
			}
			if strings.HasPrefix(mode, "expired_") {
				require.NotContains(t, api.objects, key)
			} else {
				require.False(t, spool.discard)
				_, err := os.Stat(filepath.Join(spool.dir, "manifest.json"))
				require.NoError(t, err)
			}
			if mode == "conflict_before" {
				require.Equal(t, "different", string(api.objects[key].Body))
			}
			if mode == "conflict_during" {
				require.Equal(t, strings.Repeat("x", len(receiptMultiJSON)), string(api.objects[key].Body))
			}
		})
	}
}

func TestCOSReceiptUnconfiguredWorkerPreservesSDKCompatibility(t *testing.T) {
	for _, mode := range []string{"none", "no_key", "no_url", "r2"} {
		t.Run(mode, func(t *testing.T) {
			store, api := receiptRecoveryFixture(t)
			calls := 0
			configureCOSControlTest(t, func(w http.ResponseWriter, r *http.Request) { calls++; w.WriteHeader(500) })
			switch mode {
			case "none":
				imageDelivery.keyring = nil
				imageDelivery.deliveryBaseURL = ""
			case "no_key":
				imageDelivery.keyring = nil
			case "no_url":
				imageDelivery.deliveryBaseURL = ""
			case "r2":
				t.Cleanup(SetArtifactObjectStoreForTest(store.R2ObjectStore))
			}
			spool := newReceiptSpool(t, receiptMultiJSON)
			require.NoError(t, spool.Publish())
			require.Equal(t, 1, api.attempts)
			require.Zero(t, calls)
		})
	}
}

func TestCOSInlineUploadBaseURLSelection(t *testing.T) {
	cases := []struct {
		name     string
		domestic string
		overseas string
		want     string
	}{
		{
			name:     "prefers loopback domestic validator over overseas worker",
			domestic: "https://127.0.0.1:9443/",
			overseas: "https://media.example.invalid/",
			want:     "https://127.0.0.1:9443",
		},
		{
			name:     "prefers ipv6 loopback domestic validator",
			domestic: "https://[::1]:9443/",
			overseas: "https://media.example.invalid/",
			want:     "https://[::1]:9443",
		},
		{
			name:     "prefers same-vpc private ip domestic validator",
			domestic: "https://10.0.1.5:9443/",
			overseas: "https://media.example.invalid/",
			want:     "https://10.0.1.5:9443",
		},
		{
			name:     "prefers local hostname domestic validator",
			domestic: "https://validator.internal:9443/",
			overseas: "https://media.example.invalid/",
			want:     "https://validator.internal:9443",
		},
		{
			name:     "keeps overseas worker when domestic relay is remote public host",
			domestic: "https://198.51.100.10:9443/",
			overseas: "https://media.example.invalid/",
			want:     "https://media.example.invalid",
		},
		{
			name:     "uses remote domestic relay when overseas worker is unset",
			domestic: "https://198.51.100.10:9443/",
			overseas: "",
			want:     "https://198.51.100.10:9443",
		},
		{
			name:     "uses overseas worker when domestic validator is unset",
			domestic: "",
			overseas: "https://media.example.invalid/",
			want:     "https://media.example.invalid",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := &ImageDelivery{domesticTransferURL: tc.domestic, deliveryBaseURL: tc.overseas}
			require.Equal(t, tc.want, cosInlineUploadBaseURL(d))
		})
	}
	require.Equal(t, "", cosInlineUploadBaseURL(nil))
}

func TestCOSReceiptUploadPrefersLocalDomesticValidatorEndToEnd(t *testing.T) {
	store, api := receiptRecoveryFixture(t)
	store.bucket = "owned-1234567890"
	receiptWorkerSigner(store)

	parentRaw := "k1=" + base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("K", 32)))
	derivedKeys, err := DeriveReferenceValidatorKeys(parentRaw)
	require.NoError(t, err)
	allowedHost := store.bucket + ".cos.ap-guangzhou.myqcloud.com"
	validatorHandler, err := NewReferenceValidatorHandler(derivedKeys, allowedHost)
	require.NoError(t, err)

	var overseasCalls atomic.Int32
	overseasSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		overseasCalls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(overseasSrv.Close)

	var domesticCalls atomic.Int32
	domesticSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		domesticCalls.Add(1)
		validatorHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(domesticSrv.Close)

	var cosPutCalls atomic.Int32
	oldTransport := referenceValidatorTransport
	referenceValidatorTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		cosPutCalls.Add(1)
		require.Equal(t, http.MethodPut, req.Method)
		require.Equal(t, allowedHost, req.URL.Host)
		require.Equal(t, "true", req.Header.Get("x-cos-forbid-overwrite"))
		require.Equal(t, imageReceiptStorageType, req.Header.Get("Content-Type"))
		data, readErr := io.ReadAll(req.Body)
		require.NoError(t, readErr)
		md := md5.Sum(data)
		require.Equal(t, base64.StdEncoding.EncodeToString(md[:]), req.Header.Get("Content-MD5"))
		key := strings.TrimPrefix(req.URL.Path, "/")
		api.mu.Lock()
		api.objects[key] = memoryStoredObject{Body: data, ContentType: req.Header.Get("Content-Type")}
		api.mu.Unlock()
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Etag": {fmt.Sprintf(`"%x"`, md)}},
			Body:       io.NopCloser(strings.NewReader("")),
		}, nil
	})
	t.Cleanup(func() { referenceValidatorTransport = oldTransport })

	ring, err := parseDeliveryKeyring(parentRaw)
	require.NoError(t, err)
	previous := imageDelivery
	imageDelivery = newLegacyImageDelivery()
	imageDelivery.keyring = ring
	imageDelivery.deliveryBaseURL = overseasSrv.URL
	imageDelivery.domesticTransferURL = domesticSrv.URL
	t.Cleanup(func() { imageDelivery = previous })

	spool := newReceiptSpool(t, receiptMultiJSON)
	require.NoError(t, spool.Publish())
	require.EqualValues(t, 1, domesticCalls.Load())
	require.EqualValues(t, 0, overseasCalls.Load(), "co-located domestic validator must handle receipt upload instead of overseas worker")
	require.EqualValues(t, 1, cosPutCalls.Load())
	require.Zero(t, api.attempts)
	require.Equal(t, receiptMultiJSON, string(api.objects[spool.manifest.Submission.StorageKey].Body))
	spool.Close()
	_, err = os.Stat(spool.dir)
	require.ErrorIs(t, err, os.ErrNotExist)
}
