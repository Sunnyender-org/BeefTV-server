package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/tencentscf"
	"github.com/stretchr/testify/require"
)

func TestInspectBeefTVMediaValidationAndSCFRouting(t *testing.T) {
	_, err := validateBeefTVMediaInspectRequest(BeefTVMediaInspectRequest{
		SHA256:    "bad",
		Operation: "media.overview",
	})
	require.Error(t, err)

	validSHA := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	_, err = validateBeefTVMediaInspectRequest(BeefTVMediaInspectRequest{
		SHA256:    validSHA,
		Operation: "media.inspect",
		StartMs:   0,
		EndMs:     20000,
	})
	require.Error(t, err)

	_, err = validateBeefTVMediaInspectRequest(BeefTVMediaInspectRequest{
		SHA256:    validSHA,
		Operation: "media.inspect",
		StartMs:   0,
		EndMs:     0,
	})
	require.Error(t, err)

	_, err = validateBeefTVMediaInspectRequest(BeefTVMediaInspectRequest{
		SHA256:    validSHA,
		Operation: "media.inspect",
		StartMs:   0,
		EndMs:     2000,
		Mode:      "bogus",
	})
	require.Error(t, err)

	_, err = validateBeefTVMediaInspectRequest(BeefTVMediaInspectRequest{
		SHA256:    validSHA,
		Operation: "media.overview",
		Evidence:  &BeefTVMediaInspectEvidenceSpec{StartMs: 0, EndMs: 5000, Modes: []string{"frames", "frames"}},
	})
	require.Error(t, err)

	got, err := validateBeefTVMediaInspectRequest(BeefTVMediaInspectRequest{
		SHA256:    validSHA,
		Operation: "media.check",
		StartMs:   0,
		EndMs:     120000,
	})
	require.NoError(t, err)
	require.Equal(t, validSHA, got)

	// Verify signed synchronous SCF round-trip and cos_global routing.
	setupCloudSyncExtrasTestDB(t)
	tmpDir := t.TempDir()
	hmacSecret := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	t.Setenv("BEEFTV_GLOBAL_SCF_REGION", "na-siliconvalley")
	t.Setenv("BEEFTV_GLOBAL_SCF_FUNCTION_NAME", "beeftv-ffmpeg-worker")
	t.Setenv("BEEFTV_GLOBAL_SCF_SECRET_ID", "")
	t.Setenv("BEEFTV_GLOBAL_SCF_SECRET_KEY", "")
	t.Setenv("BEEFTV_GLOBAL_SCF_HMAC_SECRET", "")
	t.Setenv("BEEFTV_GLOBAL_SCF_SECRET_ID_FILE", writeSecretFile(t, tmpDir, "sv_id", "AKIDsvtestsecret0123456789abcdef0123"))
	t.Setenv("BEEFTV_GLOBAL_SCF_SECRET_KEY_FILE", writeSecretFile(t, tmpDir, "sv_key", "svtestsecretkey0123456789abcdef012"))
	t.Setenv("BEEFTV_GLOBAL_SCF_HMAC_SECRET_FILE", writeSecretFile(t, tmpDir, "sv_hmac", hmacSecret))

	mockCN := newMockCloudSyncBlobStore()
	mockSV := newMockCloudSyncBlobStore()
	cfg := &CloudSyncConfig{
		DefaultQuotaBytes: 100 << 20,
		MaxBlobBytes:      50 << 20,
		AllowedUserIDs:    map[int]struct{}{1: {}, 2: {}},
	}
	t.Cleanup(SetCloudSyncStoreForTest(mockCN, cfg))
	t.Cleanup(SetGlobalCloudSyncCOSStoreForTest(mockSV))

	objKey, err := BuildCloudSyncBlobObjectKey(1, validSHA)
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.CloudSyncBlob{
		TeamID:         0,
		UserID:         1,
		SHA256:         validSHA,
		ObjectKey:      objKey,
		SizeBytes:      1024,
		MimeType:       "video/mp4",
		StorageBackend: model.CloudSyncStorageBackendCOSGlobal,
		Status:         model.CloudSyncBlobStatusReady,
	}).Error)

	var seenRegion string
	prevSyncFn := mediaSCFSyncInvokeFn
	t.Cleanup(func() { mediaSCFSyncInvokeFn = prevSyncFn })
	mediaSCFSyncInvokeFn = func(_ context.Context, scfCfg tencentscf.Config, rawEnv []byte) ([]byte, error) {
		seenRegion = scfCfg.Region
		var env scfJobEnvelope
		require.NoError(t, json.Unmarshal(rawEnv, &env))
		pBytes, err := base64.StdEncoding.Strict().DecodeString(env.PayloadB64)
		require.NoError(t, err)
		require.True(t, scfVerifyMAC([]byte(hmacSecret), scfRequestHMACDomain, pBytes, env.Signature))
		var reqBody struct {
			JobID string `json:"job_id"`
			Op    string `json:"op"`
		}
		require.NoError(t, json.Unmarshal(pBytes, &reqBody))
		require.Equal(t, "media_inspect", reqBody.Op)
		reqSum := sha256.Sum256(pBytes)
		rec := scfInspectReceipt{
			JobID:         reqBody.JobID,
			RequestSHA256: hex.EncodeToString(reqSum[:]),
			Status:        "succeeded",
			CompletedAt:   time.Now().Unix(),
			Inspect: &BeefTVMediaInspectResult{
				DurationMs: 15000,
				HasVideo:   true,
				HasAudio:   true,
				StartMs:    0,
				EndMs:      15000,
			},
		}
		recBytes, _ := json.Marshal(rec)
		respEnv, _ := json.Marshal(scfJobEnvelope{
			PayloadB64: base64.StdEncoding.EncodeToString(recBytes),
			Signature:  scfSignMAC([]byte(hmacSecret), scfReceiptHMACDomain, recBytes),
		})
		return respEnv, nil
	}

	res, err := InspectBeefTVMedia(context.Background(), 1, "", BeefTVMediaInspectRequest{
		SHA256:    validSHA,
		Operation: "media.overview",
	})
	require.NoError(t, err)
	require.Equal(t, "na-siliconvalley", seenRegion)
	require.Equal(t, int64(15000), res.DurationMs)
	require.True(t, res.HasVideo)
	require.True(t, res.HasAudio)

	// Cross-user rejection -> 404 sync_blob_not_found
	_, err = InspectBeefTVMedia(context.Background(), 2, "", BeefTVMediaInspectRequest{
		SHA256:    validSHA,
		Operation: "media.overview",
	})
	var syncErr *CloudSyncError
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusNotFound, syncErr.HTTPStatus)

	// R2 backend fails closed with 501 media_storage_unsupported
	r2SHA := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	r2Key, err := BuildCloudSyncBlobObjectKey(1, r2SHA)
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.CloudSyncBlob{
		TeamID:         0,
		UserID:         1,
		SHA256:         r2SHA,
		ObjectKey:      r2Key,
		SizeBytes:      1024,
		MimeType:       "video/mp4",
		StorageBackend: model.CloudSyncStorageBackendR2,
		Status:         model.CloudSyncBlobStatusReady,
	}).Error)
	_, err = InspectBeefTVMedia(context.Background(), 1, "", BeefTVMediaInspectRequest{
		SHA256:    r2SHA,
		Operation: "media.overview",
	})
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusNotImplemented, syncErr.HTTPStatus)
	require.Equal(t, "media_storage_unsupported", syncErr.Code)
	_ = common.UserStatusEnabled
}
