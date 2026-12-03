package service

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func TestCOSReferenceRecoveryRetainsOneKeyAndOriginalBytes(t *testing.T) {
	for _, scenario := range []string{"timeout_then_success", "bad_digest", "lost_receipt", "retry_exhausted", "wrong_existing_digest"} {
		t.Run(scenario, func(t *testing.T) {
			db := setupOnlineExperienceVideoSubmitDB(t)
			old := model.DB
			model.DB = db
			t.Cleanup(func() { model.DB = old })
			require.NoError(t, db.AutoMigrate(&model.COSImageReference{}))
			api := primaryCOSFixture(t).api.(*fakeS3)
			data := []byte("\x89PNG\r\n\x1a\nimmutable-reference")
			calls := 0
			firstKey := ""
			configureCOSControlTest(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				var job struct {
					Key string `json:"object_key"`
				}
				metadata, err := base64.RawURLEncoding.DecodeString(r.Header.Get("X-Transfer-Metadata"))
				require.NoError(t, err)
				require.NoError(t, common.Unmarshal(metadata, &job))
				if firstKey == "" {
					firstKey = job.Key
				}
				require.Equal(t, firstKey, job.Key)
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				require.Equal(t, data, body)
				if scenario == "lost_receipt" || scenario == "wrong_existing_digest" || (scenario == "timeout_then_success" && calls == 2) {
					stored := body
					if scenario == "wrong_existing_digest" {
						stored = append([]byte{}, body...)
						stored[len(stored)-1] ^= 1
					}
					api.mu.Lock()
					api.objects[job.Key] = memoryStoredObject{Body: stored, ContentType: "image/png"}
					api.mu.Unlock()
				}
				if scenario == "timeout_then_success" && calls == 2 {
					fmt.Fprintf(w, `{"size":%d}`, len(body))
					return
				}
				w.WriteHeader(502)
				if scenario == "bad_digest" {
					io.WriteString(w, `{"error":"cos_put_failed","storage_status":400,"storage_code":"BadDigest"}`)
					return
				}
				io.WriteString(w, `{"error":"cos_put_failed","storage_status":400,"storage_code":"RequestTimeout","storage_request_id":"NjAxZDExZDdfOTAyNDUzMTVfMTM1YV8xZGMyM2Q="}`)
			})
			value, err := UploadCOSImageReference(context.Background(), data)
			if scenario == "timeout_then_success" || scenario == "lost_receipt" {
				require.NoError(t, err)
				require.NotEmpty(t, value)
			} else {
				require.Error(t, err)
				require.Empty(t, value)
				var prepared *ImageReferenceUploadError
				require.ErrorAs(t, err, &prepared)
			}
			wantCalls := 2
			if scenario == "lost_receipt" || scenario == "bad_digest" {
				wantCalls = 1
			}
			require.Equal(t, wantCalls, calls)
			var rows []model.COSImageReference
			require.NoError(t, db.Find(&rows).Error)
			require.Len(t, rows, 1)
			require.Equal(t, firstKey, rows[0].ObjectKey)
		})
	}
}

func TestReferenceFailurePresentationPreservesEarlierUnknownResult(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		t.Run(fmt.Sprint(unknown), func(t *testing.T) {
			c := presentationCtx(t, "beefapi.com")
			c.Set(ImageResultUnknownKey, unknown)
			err := ImageReferencePreparationAPIError(&ImageReferenceUploadError{Cause: errors.New("private storage diagnostic")})
			ApplyImageRetryPolicy(c, err, 503)
			require.Equal(t, unknown, c.GetBool(ImageResultUnknownKey))
			PresentRelayErrorForProtocolClient(c, err)
			wire := err.ToOpenAIError()
			if unknown {
				require.Equal(t, types.ErrorCode("image_result_unknown"), err.GetErrorCode())
				require.Empty(t, wire.Metadata)
				require.Empty(t, c.Writer.Header().Get("X-Image-Submission-State"))
			} else {
				require.Equal(t, ImageReferenceUploadErrorCode, err.GetErrorCode())
				require.JSONEq(t, `{"submission_state":"not_submitted"}`, string(wire.Metadata))
				require.Equal(t, "not_submitted", c.Writer.Header().Get("X-Image-Submission-State"))
				require.NotContains(t, wire.Message, "private storage")
			}
		})
	}
}

func TestMediaTransferDiagnosticsNeverLogSignedURLs(t *testing.T) {
	err := &videoTransferError{Code: "cos_put_failed", WorkerStatus: 502, StorageStatus: 403, StorageCode: "https://secret/?signature=PRIVATE", StorageRequestID: "credential=PRIVATE"}
	require.Contains(t, err.Error(), "storage_status=403")
	require.NotContains(t, err.Error(), "PRIVATE")
}

func TestCOSImageReferencePrefersLocalDomesticValidatorAndFallsBackOnRetry(t *testing.T) {
	for _, domesticFails := range []bool{false, true} {
		name := "local_domestic_succeeds"
		if domesticFails {
			name = "local_domestic_fails_then_overseas_fallback"
		}
		t.Run(name, func(t *testing.T) {
			db := setupOnlineExperienceVideoSubmitDB(t)
			oldDB := model.DB
			model.DB = db
			t.Cleanup(func() { model.DB = oldDB })
			require.NoError(t, db.AutoMigrate(&model.COSImageReference{}))
			store := primaryCOSFixture(t)
			store.bucket = "owned-1234567890"
			api := store.api.(*fakeS3)
			data := []byte("\x89PNG\r\n\x1a\nlocal-validator-reference")

			parentRaw := "k1=" + base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("K", 32)))
			derivedKeys, err := DeriveReferenceValidatorKeys(parentRaw)
			require.NoError(t, err)
			allowedHost := store.bucket + ".cos.ap-guangzhou.myqcloud.com"
			validatorHandler, err := NewReferenceValidatorHandler(derivedKeys, allowedHost)
			require.NoError(t, err)

			oldTransport := referenceValidatorTransport
			referenceValidatorTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				require.Equal(t, http.MethodPut, req.Method)
				require.Equal(t, allowedHost, req.URL.Host)
				require.Equal(t, "true", req.Header.Get("x-cos-forbid-overwrite"))
				body, readErr := io.ReadAll(req.Body)
				require.NoError(t, readErr)
				require.Equal(t, data, body)
				md := md5.Sum(body)
				key := strings.TrimPrefix(req.URL.Path, "/")
				api.mu.Lock()
				api.objects[key] = memoryStoredObject{Body: body, ContentType: req.Header.Get("Content-Type")}
				api.mu.Unlock()
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Etag": {fmt.Sprintf(`"%x"`, md)}},
					Body:       io.NopCloser(strings.NewReader("")),
				}, nil
			})
			t.Cleanup(func() { referenceValidatorTransport = oldTransport })

			var domesticCalls, overseasCalls atomic.Int32
			domesticSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				domesticCalls.Add(1)
				if domesticFails {
					w.WriteHeader(http.StatusBadGateway)
					io.WriteString(w, `{"error":"cos_put_failed","storage_status":503}`)
					return
				}
				validatorHandler.ServeHTTP(w, r)
			}))
			t.Cleanup(domesticSrv.Close)

			overseasSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				overseasCalls.Add(1)
				require.Equal(t, "/internal/cos-image-upload", r.URL.Path)
				var job struct {
					Key string `json:"object_key"`
				}
				meta, err := base64.RawURLEncoding.DecodeString(r.Header.Get("X-Transfer-Metadata"))
				require.NoError(t, err)
				require.NoError(t, common.Unmarshal(meta, &job))
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				require.Equal(t, data, body)
				api.mu.Lock()
				api.objects[job.Key] = memoryStoredObject{Body: body, ContentType: "image/png"}
				api.mu.Unlock()
				fmt.Fprintf(w, `{"size":%d}`, len(body))
			}))
			t.Cleanup(overseasSrv.Close)

			ring, err := parseDeliveryKeyring(parentRaw)
			require.NoError(t, err)
			previous := imageDelivery
			imageDelivery = newLegacyImageDelivery()
			imageDelivery.keyring = ring
			imageDelivery.deliveryBaseURL = overseasSrv.URL
			imageDelivery.domesticTransferURL = domesticSrv.URL
			t.Cleanup(func() { imageDelivery = previous })

			signedURL, err := UploadCOSImageReference(context.Background(), data)
			require.NoError(t, err)
			require.NotEmpty(t, signedURL)
			require.EqualValues(t, 1, domesticCalls.Load())
			if domesticFails {
				require.EqualValues(t, 1, overseasCalls.Load())
			} else {
				require.EqualValues(t, 0, overseasCalls.Load())
			}
		})
	}
}
