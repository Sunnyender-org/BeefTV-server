package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/tencentscf"
	"github.com/stretchr/testify/require"
)

type scfMockSyncStore struct {
	*mediaMockSyncStore
}

func (m *scfMockSyncStore) PresignOutputPut(_ context.Context, objectKey, _ string, _ time.Duration) (string, error) {
	return "https://sync-example-1250000000.cos.ap-guangzhou.myqcloud.com/" + objectKey + "?signed=1", nil
}

func TestShouldUseSCFForEditOp(t *testing.T) {
	t.Setenv("BEEFTV_MEDIA_BACKEND_EDIT_OPS", "mps")
	t.Setenv("BEEFTV_MEDIA_SCF_EDIT_OPS", "")
	if shouldUseSCFForEditOp(model.BeefTVMediaOpTranscodePlayback) {
		t.Fatal("expected SCF disabled when backend=mps")
	}

	t.Setenv("BEEFTV_MEDIA_BACKEND_EDIT_OPS", "scf")
	for _, op := range []string{
		model.BeefTVMediaOpTranscodePlayback,
		model.BeefTVMediaOpSeparateAudio,
		model.BeefTVMediaOpCrop,
		model.BeefTVMediaOpTrimBatch,
		model.BeefTVMediaOpMerge,
	} {
		if !shouldUseSCFForEditOp(op) {
			t.Fatalf("expected SCF enabled for %s", op)
		}
	}
	if shouldUseSCFForEditOp(model.BeefTVMediaOpLabel) {
		t.Fatal("label must remain on MPS")
	}
	if shouldUseSCFForEditOp(model.BeefTVMediaOpCompose) {
		t.Fatal("compose must remain on MPS")
	}

	t.Setenv("BEEFTV_MEDIA_SCF_EDIT_OPS", "transcode_playback,separate_audio")
	if !shouldUseSCFForEditOp(model.BeefTVMediaOpTranscodePlayback) || shouldUseSCFForEditOp(model.BeefTVMediaOpCrop) {
		t.Fatal("BEEFTV_MEDIA_SCF_EDIT_OPS allowlist not respected")
	}
}

func writeSecretFile(t *testing.T, dir, name, val string) string {
	t.Helper()
	p := dir + "/" + name
	require.NoError(t, os.WriteFile(p, []byte(val+"\n"), 0o600))
	return p
}

func setTestSCFSecretFiles(t *testing.T, hmacSecret string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("BEEFTV_SCF_SECRET_ID", "")
	t.Setenv("BEEFTV_SCF_SECRET_KEY", "")
	t.Setenv("BEEFTV_SCF_HMAC_SECRET", "")
	t.Setenv("BEEFTV_SCF_SECRET_ID_FILE", writeSecretFile(t, dir, "sid", "AKIDtestsecretid0123456789abcdef0123"))
	t.Setenv("BEEFTV_SCF_SECRET_KEY_FILE", writeSecretFile(t, dir, "skey", "testsecretkey0123456789abcdef012"))
	t.Setenv("BEEFTV_SCF_HMAC_SECRET_FILE", writeSecretFile(t, dir, "hmac", hmacSecret))
}

func TestSCFMACRoundtripAndConfig(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	body := []byte(`{"job_id":"mjob_123"}`)
	sig := scfSignMAC(secret, scfRequestHMACDomain, body)
	if !scfVerifyMAC(secret, scfRequestHMACDomain, body, sig) {
		t.Fatal("valid request signature rejected")
	}
	if scfVerifyMAC(secret, scfReceiptHMACDomain, body, sig) {
		t.Fatal("cross-domain signature accepted")
	}

	setTestSCFSecretFiles(t, "0123456789abcdef0123456789abcdef")
	cfg, err := resolveBeefTVMediaSCFConfig()
	require.NoError(t, err)
	require.Equal(t, "AKIDtestsecretid0123456789abcdef0123", cfg.SecretID)
	require.Equal(t, "testsecretkey0123456789abcdef012", cfg.SecretKey)
	require.Equal(t, "beeftv-ffmpeg-worker", cfg.FunctionName)

	// Plaintext env var must be rejected.
	t.Setenv("BEEFTV_SCF_HMAC_SECRET", "0123456789abcdef0123456789abcdef")
	_, err = resolveBeefTVMediaSCFConfig()
	require.Error(t, err)
}

func TestReconcileBeefTVMediaSCFJobLifecycle(t *testing.T) {
	baseStore, _, _ := setupBeefTVMediaTestEnv(t)
	store := &scfMockSyncStore{mediaMockSyncStore: baseStore}
	restoreStore := SetCloudSyncStoreForTest(store, &CloudSyncConfig{
		AccessMode:            CloudSyncAccessModeOpen,
		DefaultQuotaBytes:     50 << 30,
		MaxBlobBytes:          500 << 20,
		MaxCanvasesPerUser:    200,
		MaxCanvasJSONBytes:    256 << 20,
		TrashRetentionSeconds: 86400,
	})
	t.Cleanup(restoreStore)

	shaPro := makeSHA("pro_scf_vid")
	require.NoError(t, uploadConfirmBlobForSpace(t, 2, "", baseStore.mockCloudSyncBlobStore, shaPro, 4096))

	secret := "0123456789abcdef0123456789abcdef"
	t.Setenv("BEEFTV_MEDIA_BACKEND_EDIT_OPS", "scf")
	t.Setenv("BEEFTV_MEDIA_SCF_EDIT_OPS", "transcode_playback")
	setTestSCFSecretFiles(t, secret)

	prevInvoke := mediaSCFInvokeFn
	prevStatus := mediaSCFStatusFn
	t.Cleanup(func() {
		mediaSCFInvokeFn = prevInvoke
		mediaSCFStatusFn = prevStatus
	})

	var capturedEnv scfJobEnvelope
	mediaSCFInvokeFn = func(_ context.Context, _ tencentscf.Config, raw []byte) (string, error) {
		if err := json.Unmarshal(raw, &capturedEnv); err != nil {
			return "", err
		}
		return "scf-req-001", nil
	}
	mediaSCFStatusFn = func(_ context.Context, _ tencentscf.Config, _ string) (*tencentscf.AsyncEventStatus, error) {
		return &tencentscf.AsyncEventStatus{Status: "RUNNING"}, nil
	}

	dur := 30.0
	resp, err := CreateBeefTVMediaEditJob(context.Background(), 2, "", BeefTVMediaEditRequest{
		RequestID:       "scf-edit-1",
		Operation:       model.BeefTVMediaOpTranscodePlayback,
		SHA256:          shaPro,
		OutputName:      "playback_out",
		DurationSeconds: &dur,
	})
	require.NoError(t, err)
	require.Equal(t, model.BeefTVMediaStatusProcessing, resp.Status)
	capturedPayloadBytes, err := base64.StdEncoding.DecodeString(capturedEnv.PayloadB64)
	require.NoError(t, err)
	require.True(t, scfVerifyMAC([]byte(secret), scfRequestHMACDomain, capturedPayloadBytes, capturedEnv.Signature))

	var dispatchedPayload scfJobPayload
	require.NoError(t, json.Unmarshal(capturedPayloadBytes, &dispatchedPayload))
	require.Equal(t, "transcode_playback", dispatchedPayload.Op)
	require.Len(t, dispatchedPayload.Inputs, 1)
	require.Len(t, dispatchedPayload.Outputs, 1)

	// While receipt is missing and status is RUNNING, job stays processing.
	poll1, err := GetBeefTVMediaJobForSpace(context.Background(), 2, "", resp.JobID)
	require.NoError(t, err)
	require.Equal(t, model.BeefTVMediaStatusProcessing, poll1.Status)

	// Upload output object + valid HMAC-signed receipt to fake COS store.
	outKey := "sync/mps-out/v1/u2/" + resp.JobID + "/playback_out.mp4"
	receiptKey := "sync/mps-out/v1/u2/" + resp.JobID + "/_scf_receipt.json"
	baseStore.SetObject(outKey, 12345)
	sum := sha256.Sum256(capturedPayloadBytes)
	recPayload, _ := json.Marshal(scfReceiptPayload{
		JobID:           resp.JobID,
		RequestSHA256:   hex.EncodeToString(sum[:]),
		Status:          "succeeded",
		DurationSeconds: 15.0,
		CompletedAt:     time.Now().Unix(),
	})
	recEnv, _ := json.Marshal(scfJobEnvelope{
		PayloadB64: base64.StdEncoding.EncodeToString(recPayload),
		Signature:  scfSignMAC([]byte(secret), scfReceiptHMACDomain, recPayload),
	})
	baseStore.SetSubtitle(receiptKey, string(recEnv))

	poll2, err := GetBeefTVMediaJobForSpace(context.Background(), 2, "", resp.JobID)
	require.NoError(t, err)
	require.Equal(t, model.BeefTVMediaStatusSucceeded, poll2.Status)
	require.True(t, poll2.BillingSettled)
	require.Len(t, poll2.Outputs, 1)
	require.InDelta(t, 0.25, poll2.ActualMinutes, 0.01)

	// Verify failure receipt refunds properly.
	mediaSCFInvokeFn = func(_ context.Context, _ tencentscf.Config, raw []byte) (string, error) {
		if err := json.Unmarshal(raw, &capturedEnv); err != nil {
			return "", err
		}
		return "scf-req-002", nil
	}
	resp2, err := CreateBeefTVMediaEditJob(context.Background(), 2, "", BeefTVMediaEditRequest{
		RequestID:       "scf-edit-fail",
		Operation:       model.BeefTVMediaOpTranscodePlayback,
		SHA256:          shaPro,
		OutputName:      "playback_fail",
		DurationSeconds: &dur,
	})
	require.NoError(t, err)
	capturedPayloadBytes2, err := base64.StdEncoding.DecodeString(capturedEnv.PayloadB64)
	require.NoError(t, err)
	sum2 := sha256.Sum256(capturedPayloadBytes2)
	failPayload, _ := json.Marshal(scfReceiptPayload{
		JobID:         resp2.JobID,
		RequestSHA256: hex.EncodeToString(sum2[:]),
		Status:        "failed",
		ErrorCode:     "scf_ffmpeg_error",
		ErrorMessage:  "mock decode error",
		CompletedAt:   time.Now().Unix(),
	})
	failEnv, _ := json.Marshal(scfJobEnvelope{
		PayloadB64: base64.StdEncoding.EncodeToString(failPayload),
		Signature:  scfSignMAC([]byte(secret), scfReceiptHMACDomain, failPayload),
	})
	baseStore.SetSubtitle("sync/mps-out/v1/u2/"+resp2.JobID+"/_scf_receipt.json", string(failEnv))

	pollFail, err := GetBeefTVMediaJobForSpace(context.Background(), 2, "", resp2.JobID)
	require.NoError(t, err)
	require.Equal(t, model.BeefTVMediaStatusFailed, pollFail.Status)
	require.True(t, pollFail.BillingSettled)
	require.Equal(t, int64(0), pollFail.SettledQuota)
}

func TestReconcileBeefTVMediaSCFEdgeCases(t *testing.T) {
	baseStore, _, _ := setupBeefTVMediaTestEnv(t)
	store := &scfMockSyncStore{mediaMockSyncStore: baseStore}
	restoreStore := SetCloudSyncStoreForTest(store, &CloudSyncConfig{
		AccessMode:            CloudSyncAccessModeOpen,
		DefaultQuotaBytes:     50 << 30,
		MaxBlobBytes:          500 << 20,
		MaxCanvasesPerUser:    200,
		MaxCanvasJSONBytes:    256 << 20,
		TrashRetentionSeconds: 86400,
	})
	t.Cleanup(restoreStore)

	shaPro := makeSHA("pro_scf_edge")
	require.NoError(t, uploadConfirmBlobForSpace(t, 2, "", baseStore.mockCloudSyncBlobStore, shaPro, 4096))

	secret := "0123456789abcdef0123456789abcdef"
	t.Setenv("BEEFTV_MEDIA_BACKEND_EDIT_OPS", "scf")
	t.Setenv("BEEFTV_MEDIA_SCF_EDIT_OPS", "transcode_playback")
	t.Setenv("BEEFTV_SCF_RECEIPT_TIMEOUT_SECONDS", "60")
	setTestSCFSecretFiles(t, secret)

	prevInvoke := mediaSCFInvokeFn
	prevStatus := mediaSCFStatusFn
	prevNow := cloudSyncNow
	t.Cleanup(func() {
		mediaSCFInvokeFn = prevInvoke
		mediaSCFStatusFn = prevStatus
		cloudSyncNow = prevNow
	})

	// 1. Pre-prehold validation rejects invalid transcode_playback width/fps.
	dur := 10.0
	_, err := CreateBeefTVMediaEditJob(context.Background(), 2, "", BeefTVMediaEditRequest{
		RequestID:       "scf-bad-dim",
		Operation:       model.BeefTVMediaOpTranscodePlayback,
		SHA256:          shaPro,
		Width:           5000,
		DurationSeconds: &dur,
	})
	require.Error(t, err)
	_, err = CreateBeefTVMediaEditJob(context.Background(), 2, "", BeefTVMediaEditRequest{
		RequestID:       "scf-bad-fps",
		Operation:       model.BeefTVMediaOpTranscodePlayback,
		SHA256:          shaPro,
		Fps:             120,
		DurationSeconds: &dur,
	})
	require.Error(t, err)

	// 2. FINISHED grace window uses completion time, NOT submission time (job.UpdatedAt).
	nowTime := time.Unix(1700000000, 0)
	cloudSyncNow = func() time.Time { return nowTime }
	var capturedEnv scfJobEnvelope
	mediaSCFInvokeFn = func(_ context.Context, _ tencentscf.Config, raw []byte) (string, error) {
		_ = json.Unmarshal(raw, &capturedEnv)
		return "scf-req-grace", nil
	}
	mediaSCFStatusFn = func(_ context.Context, _ tencentscf.Config, _ string) (*tencentscf.AsyncEventStatus, error) {
		return &tencentscf.AsyncEventStatus{Status: "FINISHED"}, nil
	}
	respGrace, err := CreateBeefTVMediaEditJob(context.Background(), 2, "", BeefTVMediaEditRequest{
		RequestID:       "scf-grace-1",
		Operation:       model.BeefTVMediaOpTranscodePlayback,
		SHA256:          shaPro,
		OutputName:      "grace_out",
		DurationSeconds: &dur,
	})
	require.NoError(t, err)
	// Advance 45s (>30s since submit), first poll observing FINISHED must stay processing.
	nowTime = nowTime.Add(45 * time.Second)
	pollGrace1, err := GetBeefTVMediaJobForSpace(context.Background(), 2, "", respGrace.JobID)
	require.NoError(t, err)
	require.Equal(t, model.BeefTVMediaStatusProcessing, pollGrace1.Status)
	// Rollback backend to mps; in-flight SCF job must still route to SCF reconciler.
	t.Setenv("BEEFTV_MEDIA_BACKEND_EDIT_OPS", "mps")
	nowTime = nowTime.Add(35 * time.Second)
	pollGrace2, err := GetBeefTVMediaJobForSpace(context.Background(), 2, "", respGrace.JobID)
	require.NoError(t, err)
	require.Equal(t, model.BeefTVMediaStatusFailed, pollGrace2.Status)
	require.Equal(t, "scf_missing_receipt", pollGrace2.ErrorCode)

	// 3. Invalid HMAC receipt fails and refunds cleanly.
	t.Setenv("BEEFTV_MEDIA_BACKEND_EDIT_OPS", "scf")
	mediaSCFStatusFn = func(_ context.Context, _ tencentscf.Config, _ string) (*tencentscf.AsyncEventStatus, error) {
		return &tencentscf.AsyncEventStatus{Status: "RUNNING"}, nil
	}
	respBadSig, err := CreateBeefTVMediaEditJob(context.Background(), 2, "", BeefTVMediaEditRequest{
		RequestID:       "scf-badsig-1",
		Operation:       model.BeefTVMediaOpTranscodePlayback,
		SHA256:          shaPro,
		DurationSeconds: &dur,
	})
	require.NoError(t, err)
	badRecPayload, _ := json.Marshal(scfReceiptPayload{JobID: respBadSig.JobID, Status: "succeeded"})
	badRecEnv, _ := json.Marshal(scfJobEnvelope{
		PayloadB64: base64.StdEncoding.EncodeToString(badRecPayload),
		Signature:  "tampered-signature",
	})
	baseStore.SetSubtitle("sync/mps-out/v1/u2/"+respBadSig.JobID+"/_scf_receipt.json", string(badRecEnv))
	pollBadSig, err := GetBeefTVMediaJobForSpace(context.Background(), 2, "", respBadSig.JobID)
	require.NoError(t, err)
	require.Equal(t, model.BeefTVMediaStatusFailed, pollBadSig.Status)
	require.Equal(t, "scf_invalid_receipt", pollBadSig.ErrorCode)

	// 4. Zero-byte output must NOT settle as succeeded.
	respZero, err := CreateBeefTVMediaEditJob(context.Background(), 2, "", BeefTVMediaEditRequest{
		RequestID:       "scf-zero-1",
		Operation:       model.BeefTVMediaOpTranscodePlayback,
		SHA256:          shaPro,
		OutputName:      "zero_out",
		DurationSeconds: &dur,
	})
	require.NoError(t, err)
	zeroPayloadBytes, err := base64.StdEncoding.DecodeString(capturedEnv.PayloadB64)
	require.NoError(t, err)
	zeroSum := sha256.Sum256(zeroPayloadBytes)
	baseStore.SetObject("sync/mps-out/v1/u2/"+respZero.JobID+"/zero_out.mp4", 0)
	zRec, _ := json.Marshal(scfReceiptPayload{
		JobID:           respZero.JobID,
		RequestSHA256:   hex.EncodeToString(zeroSum[:]),
		Status:          "succeeded",
		DurationSeconds: 5.0,
	})
	zEnv, _ := json.Marshal(scfJobEnvelope{
		PayloadB64: base64.StdEncoding.EncodeToString(zRec),
		Signature:  scfSignMAC([]byte(secret), scfReceiptHMACDomain, zRec),
	})
	baseStore.SetSubtitle("sync/mps-out/v1/u2/"+respZero.JobID+"/_scf_receipt.json", string(zEnv))
	_, err = GetBeefTVMediaJobForSpace(context.Background(), 2, "", respZero.JobID)
	require.Error(t, err)
}
