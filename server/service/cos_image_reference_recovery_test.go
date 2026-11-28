package service

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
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
