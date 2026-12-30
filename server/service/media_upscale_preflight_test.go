package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestManagedUpscaleValidatorImageAndVideoStayOffAPI(t *testing.T) {
	keys, _ := validatorTestKeys(t)
	handler, err := NewReferenceValidatorHandler(keys, validatorTestHost)
	require.NoError(t, err)
	video, err := os.ReadFile("testdata/reference-4-seconds.mp4")
	require.NoError(t, err)
	for _, spec := range []struct {
		kind, mime string
		data       []byte
	}{{"upscale_image", "image/png", tinyPNG(t)}, {"upscale_video", "video/mp4", video}, {"media_video", "video/mp4", video}, {"media_audio", "audio/wav", referenceWAV(2)}, {"billing_video", "video/mp4", video}} {
		t.Run(spec.kind, func(t *testing.T) {
			job := validatorTestJob(spec.data)
			job.Kind = spec.kind
			job.Bytes = falUpscaleMaxImageBytes
			if spec.kind != "upscale_image" {
				job.Key = strings.Replace(job.Key, "/image/", "/video/", 1)
				job.Bytes = SeedanceReferenceVideoMaxBytes
				if spec.kind == "upscale_video" {
					job.Bytes = MediaToolVideoMaxBytes
				}
				if spec.kind == "media_audio" {
					job.Bytes = VideoReferenceAudioMaxBytes
				}
				if spec.kind == "billing_video" {
					job.Bytes = 50 << 20
				}
			}
			job.URL = "https://" + validatorTestHost + "/" + job.Key + "?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=synthetic&X-Amz-Expires=3600"
			job.SHA256 = ""
			job.Mime = ""
			original := referenceValidatorTransport
			defer func() { referenceValidatorTransport = original }()
			dataReads, controlRequests := 0, 0
			referenceValidatorTransport = validatorRoundTrip(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host == "validator.example.invalid" {
					controlRequests++
					w := httptest.NewRecorder()
					handler.ServeHTTP(w, r)
					return w.Result(), nil
				}
				require.Equal(t, validatorTestHost, r.URL.Host)
				dataReads++
				w := httptest.NewRecorder()
				w.Header().Set("ETag", `"immutable-upscale-source"`)
				w.Header().Set("Content-Type", spec.mime)
				http.ServeContent(w, r, "source", time.Time{}, bytes.NewReader(spec.data))
				return w.Result(), nil
			})
			req, _ := validatorTestRequest(t, job, validatorKey(t, keys))
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			require.Equal(t, 200, w.Code)
			var receipt referenceValidationReceipt
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &receipt))
			require.Empty(t, receipt.Error)
			require.Equal(t, spec.mime, receipt.Mime)
			require.Positive(t, dataReads)
			// Now call through the API-side signed control function. Only the validator
			// host is contacted by that function; source reads happen in handler above.
			previous := imageDelivery
			imageDelivery = newLegacyImageDelivery()
			ring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x55), nil)
			require.NoError(t, err)
			imageDelivery.keyring = ring
			defer func() { imageDelivery = previous }()
			t.Setenv("REFERENCE_VALIDATOR_URL", "https://validator.example.invalid/validate")
			imageURL, videoURL := job.URL, ""
			if spec.kind == "upscale_video" {
				imageURL, videoURL = "", job.URL
			}
			switch spec.kind {
			case "media_video":
				meta, err := LoadManagedReferenceVideo(context.Background(), job.URL)
				require.NoError(t, err)
				require.InDelta(t, 4, meta.DurationSeconds, .1)
			case "media_audio":
				meta, err := LoadManagedReferenceAudio(context.Background(), job.URL)
				require.NoError(t, err)
				require.InDelta(t, 2, meta.DurationSeconds, .1)
			case "billing_video":
				meta, err := LoadManagedBillingReferenceVideo(context.Background(), job.URL)
				require.NoError(t, err)
				require.Equal(t, 5, meta.Seconds) // Legacy format-duration includes the fixture audio tail before rounding up.
				require.Empty(t, meta.Data)
				require.EqualValues(t, len(video), meta.SizeBytes)
				require.Equal(t, job.URL, meta.SourceURL)
			default:
				require.NoError(t, ValidateManagedUpscaleSource(context.Background(), imageURL, videoURL))
			}
			require.Equal(t, 1, controlRequests)
			forged := job
			forged.URL = strings.Replace(job.URL, validatorTestHost, "evil.example", 1)
			require.False(t, validUpscaleValidationRequest(forged, validatorTestHost))
			forged = job
			forged.Bytes++
			require.False(t, validUpscaleValidationRequest(forged, validatorTestHost))
			if spec.kind == "upscale_video" {
				legacyJob := job
				legacyJob.Bytes = SeedanceReferenceVideoMaxBytes
				require.True(t, validUpscaleValidationRequest(legacyJob, validatorTestHost))
				zeroJob := job
				zeroJob.Bytes = 0
				require.False(t, validUpscaleValidationRequest(zeroJob, validatorTestHost))
			}
		})
	}
}

func validatorKey(t *testing.T, keys string) []byte {
	t.Helper()
	ring, err := parseDeliveryKeyring(keys)
	require.NoError(t, err)
	return ring.keys["k1"]
}

func TestManagedUpscaleValidatorRejectsMalformedMediaAndChangedObjects(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprint(changed), func(t *testing.T) {
			data := []byte("invalid image")
			if changed {
				data = tinyPNG(t)
			}
			original := referenceValidatorTransport
			defer func() { referenceValidatorTransport = original }()
			count := 0
			referenceValidatorTransport = validatorRoundTrip(func(r *http.Request) (*http.Response, error) {
				count++
				w := httptest.NewRecorder()
				etag := `"original"`
				if changed && count > 1 {
					etag = `"changed"`
				}
				w.Header().Set("ETag", etag)
				w.Header().Set("Content-Type", "image/png")
				http.ServeContent(w, r, "source", time.Time{}, bytes.NewReader(data))
				return w.Result(), nil
			})
			source := &referenceCapabilitySource{url: "https://" + validatorTestHost + "/" + validatorTestKey, size: falUpscaleMaxImageBytes, client: referenceValidatorClient()}
			_, err := inspectUpscaleValidationSource(context.Background(), source, referenceValidationRequest{Kind: "upscale_image", Key: validatorTestKey, Bytes: falUpscaleMaxImageBytes})
			require.Error(t, err)
		})
	}
}

func TestManagedReferenceLoadersFallbackWhenValidatorUnconfigured(t *testing.T) {
	t.Setenv("REFERENCE_VALIDATOR_URL", "")
	video, err := os.ReadFile("testdata/reference-4-seconds.mp4")
	require.NoError(t, err)
	videoSource := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(video)
	audioSource := "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(referenceWAV(2))

	videoMeta, err := LoadManagedReferenceVideo(context.Background(), videoSource)
	require.NoError(t, err)
	require.InDelta(t, 4, videoMeta.DurationSeconds, .1)

	audioMeta, err := LoadManagedReferenceAudio(context.Background(), audioSource)
	require.NoError(t, err)
	require.InDelta(t, 2, audioMeta.DurationSeconds, .1)

	_, err = LoadManagedBillingReferenceVideo(context.Background(), "http://example.test/video.mp4")
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrUpscaleSourceUnavailable)

	settings := setupProtectedDownloadTest(t)
	settings.ApplyIPFilterForDomain = false
	settings.IpFilterMode = false
	settings.IpList = []string{"127.0.0.1"}
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write(video)
	}))
	defer target.Close()
	httpClient = target.Client()
	httpClient.Transport.(*http.Transport).TLSClientConfig.ServerName = "example.com"
	parsed, err := url.Parse(target.URL)
	require.NoError(t, err)
	settings.AllowedPorts = []string{parsed.Port()}
	downloadTestDNS(t, func(int32) [4]byte { return [4]byte{127, 0, 0, 1} })

	billingURL := "https://download.example.com:" + parsed.Port() + "/reference-4-seconds.mp4"
	billingVideo, err := LoadManagedBillingReferenceVideo(context.Background(), billingURL)
	require.NoError(t, err)
	require.Equal(t, 5, billingVideo.Seconds)
	require.Equal(t, video, billingVideo.Data)
	require.EqualValues(t, len(video), billingVideo.SizeBytes)
	require.EqualValues(t, len(video), ReferenceVideoSize(billingVideo))
	require.Empty(t, billingVideo.SourceURL)
}

func TestManagedReferenceLoadersFallbackWhenRemoteValidatorUnavailableButPreserveSignedFormatRejection(t *testing.T) {
	video, err := os.ReadFile("testdata/reference-4-seconds.mp4")
	require.NoError(t, err)
	wav := referenceWAV(2)
	_, key := validatorTestKeys(t)
	previous := imageDelivery
	imageDelivery = newLegacyImageDelivery()
	ring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x55), nil)
	require.NoError(t, err)
	imageDelivery.keyring = ring
	defer func() { imageDelivery = previous }()
	t.Setenv("REFERENCE_VALIDATOR_URL", "https://validator.example.invalid/validate")

	settings := setupProtectedDownloadTest(t)
	settings.ApplyIPFilterForDomain = false
	settings.IpFilterMode = false
	settings.IpList = []string{"127.0.0.1"}
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.RawQuery, "audio=1") {
			w.Header().Set("Content-Type", "audio/wav")
			http.ServeContent(w, r, "source.wav", time.Time{}, bytes.NewReader(wav))
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		http.ServeContent(w, r, "source.mp4", time.Time{}, bytes.NewReader(video))
	}))
	defer target.Close()
	httpClient = target.Client()
	httpClient.Transport.(*http.Transport).TLSClientConfig.ServerName = "example.com"
	parsed, err := url.Parse(target.URL)
	require.NoError(t, err)
	settings.AllowedPorts = []string{parsed.Port()}
	downloadTestDNS(t, func(int32) [4]byte { return [4]byte{127, 0, 0, 1} })

	videoKey, err := BuildCOSObjectKey(ObjectKindTransientVideo, bytes.Repeat([]byte{0x42}, 16))
	require.NoError(t, err)
	cosVideoURL := "https://download.example.com:" + parsed.Port() + "/" + videoKey + "?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=synthetic&X-Amz-Expires=3600"
	cosAudioURL := cosVideoURL + "&audio=1"

	original := referenceValidatorTransport
	defer func() { referenceValidatorTransport = original }()
	validatorStatus := http.StatusBadRequest
	receiptError := ""
	failureStage := "source_http"
	failureCode := "response_invalid"
	failureStatus := http.StatusServiceUnavailable
	validatorCalls := 0
	referenceValidatorTransport = validatorRoundTrip(func(r *http.Request) (*http.Response, error) {
		validatorCalls++
		w := httptest.NewRecorder()
		if validatorStatus != http.StatusOK {
			w.WriteHeader(validatorStatus)
			return w.Result(), nil
		}
		reqBody, _ := io.ReadAll(r.Body)
		var job referenceValidationRequest
		_ = common.Unmarshal(reqBody, &job)
		digest := sha256Hex(reqBody)
		receipt := referenceValidationReceipt{
			RequestSHA256: digest,
			ExpiresAt:     job.ExpiresAt,
			Error:         receiptError,
		}
		if receiptError == "unavailable" {
			receipt.Failure = &referenceValidationFailure{Stage: failureStage, Code: failureCode, Status: failureStatus}
		}
		body, _ := common.Marshal(receipt)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Validator-Signature", base64.RawURLEncoding.EncodeToString(referenceValidationMAC(key, referenceValidatorReceiptDomain, body)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
		return w.Result(), nil
	})

	videoSource := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(video)
	audioSource := "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(wav)
	meta, err := LoadManagedReferenceVideo(context.Background(), videoSource)
	require.NoError(t, err)
	require.InDelta(t, 4, meta.DurationSeconds, .1)
	audioMeta, err := LoadManagedReferenceAudio(context.Background(), audioSource)
	require.NoError(t, err)
	require.InDelta(t, 2, audioMeta.DurationSeconds, .1)
	require.Zero(t, validatorCalls, "non-COS data URLs must bypass remote validator")

	_, err = LoadManagedReferenceVideo(context.Background(), cosVideoURL)
	require.ErrorContains(t, err, "参考视频下载失败")
	require.False(t, IsUpscaleSourceUnavailable(err))
	require.Equal(t, 1, validatorCalls)

	_, err = LoadManagedReferenceAudio(context.Background(), cosAudioURL)
	require.ErrorContains(t, err, "could not download reference audio within the allowed time and URL policy")
	require.False(t, IsUpscaleSourceUnavailable(err))
	require.Equal(t, 2, validatorCalls)

	billingMeta, err := LoadManagedBillingReferenceVideo(context.Background(), cosVideoURL)
	require.NoError(t, err)
	require.Equal(t, 5, billingMeta.Seconds)
	require.EqualValues(t, len(video), ReferenceVideoSize(billingMeta))
	require.Equal(t, 3, validatorCalls)

	validatorStatus = http.StatusOK
	receiptError = "unavailable"
	billingMeta, err = LoadManagedBillingReferenceVideo(context.Background(), cosVideoURL)
	require.NoError(t, err)
	require.Equal(t, 5, billingMeta.Seconds)
	require.Equal(t, 4, validatorCalls)

	failureStatus = http.StatusPreconditionFailed
	_, err = LoadManagedBillingReferenceVideo(context.Background(), cosVideoURL)
	require.ErrorIs(t, err, ErrManagedReferenceValidationFailed, "changed-object 412 must remain a hard non-retryable rejection")
	require.False(t, IsUpscaleSourceUnavailable(err))
	var failure *referenceValidationFailure
	require.ErrorAs(t, err, &failure)
	require.Equal(t, "source_http", failure.Stage)
	require.Equal(t, http.StatusPreconditionFailed, failure.Status)

	failureCode = "etag_invalid"
	failureStatus = http.StatusOK
	_, err = LoadManagedReferenceAudio(context.Background(), cosAudioURL)
	require.ErrorIs(t, err, ErrManagedReferenceValidationFailed, "etag_invalid must remain a hard non-retryable rejection")
	require.False(t, IsUpscaleSourceUnavailable(err))
	require.ErrorAs(t, err, &failure)
	require.Equal(t, "etag_invalid", failure.Code)

	validatorStatus = http.StatusForbidden
	_, err = LoadManagedBillingReferenceVideo(context.Background(), cosVideoURL)
	require.ErrorIs(t, err, ErrManagedReferenceValidationFailed, "validator auth failure must not fall back or be retryable")
	require.False(t, IsUpscaleSourceUnavailable(err))
	require.ErrorAs(t, err, &failure)
	require.Equal(t, "validator_http", failure.Stage)
	require.Equal(t, http.StatusForbidden, failure.Status)

	validatorStatus = http.StatusOK
	receiptError = ""
	_, err = LoadManagedBillingReferenceVideo(context.Background(), cosVideoURL)
	require.ErrorIs(t, err, ErrManagedReferenceValidationFailed, "signed success receipt with empty payload must fail permanently")
	require.False(t, IsUpscaleSourceUnavailable(err))
	require.ErrorAs(t, err, &failure)
	require.Equal(t, "validator_receipt", failure.Stage)
	require.Equal(t, "result_invalid", failure.Code)

	receiptError = "format"
	_, err = LoadManagedReferenceVideo(context.Background(), cosVideoURL)
	require.ErrorContains(t, err, "source does not meet format, size, pixel or duration limits")
	_, err = LoadManagedReferenceAudio(context.Background(), cosAudioURL)
	require.ErrorContains(t, err, "source does not meet format, size, pixel or duration limits")
	_, err = LoadManagedBillingReferenceVideo(context.Background(), cosVideoURL)
	require.ErrorContains(t, err, "source does not meet format, size, pixel or duration limits")
}

func TestInspectMPSSourceVideoUses1GiBToolVideoProbe(t *testing.T) {
	cosHost := "owned-1234567890.cos.ap-guangzhou.myqcloud.com"
	cosKey, err := BuildCOSObjectKey(ObjectKindTransientVideo, bytes.Repeat([]byte{0xcc}, 16))
	require.NoError(t, err)
	cosVideoURL := "https://" + cosHost + "/" + cosKey + "?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig&X-Amz-Expires=300"

	// Validator request admission: tool_video_probe allows up to 1 GiB while media_video stays strictly 200 MiB.
	for _, tc := range []struct {
		kind   string
		bytes  int64
		wantOK bool
	}{
		{"tool_video_probe", SeedanceReferenceVideoMaxBytes, true},
		{"tool_video_probe", SeedanceReferenceVideoMaxBytes + 1, true},
		{"tool_video_probe", MediaToolVideoMaxBytes, true},
		{"tool_video_probe", MediaToolVideoMaxBytes + 1, false},
		{"media_video", SeedanceReferenceVideoMaxBytes, true},
		{"media_video", SeedanceReferenceVideoMaxBytes + 1, false},
	} {
		ok := validUpscaleValidationRequest(referenceValidationRequest{
			Key:       cosKey,
			URL:       cosVideoURL,
			Kind:      tc.kind,
			Bytes:     tc.bytes,
			Nonce:     strings.Repeat("a", 32),
			ExpiresAt: time.Now().Unix() + 60,
		}, cosHost)
		require.Equal(t, tc.wantOK, ok, "kind=%s bytes=%d", tc.kind, tc.bytes)
	}

	parentKeys := "k1=" + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x44}, 32))
	keyring, err := parseDeliveryKeyring(parentKeys)
	require.NoError(t, err)
	validatorKey := referenceValidationMAC(keyring.keys["k1"], referenceValidatorKeyDomain, nil)

	var seenJob referenceValidationRequest
	validator := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, readErr := io.ReadAll(r.Body)
		require.NoError(t, readErr)
		require.NoError(t, common.Unmarshal(raw, &seenJob))
		digest := sha256.Sum256(raw)
		receipt := referenceValidationReceipt{
			RequestSHA256: hex.EncodeToString(digest[:]),
			ExpiresAt:     seenJob.ExpiresAt,
			Mime:          "video/mp4",
			Video: &ReferenceVideoMetadata{
				Width:           1920,
				Height:          1080,
				DurationSeconds: 180,
				FrameRate:       30,
				SizeBytes:       350 << 20,
				Mime:            "video/mp4",
			},
		}
		body, marshalErr := common.Marshal(receipt)
		require.NoError(t, marshalErr)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Validator-Signature", base64.RawURLEncoding.EncodeToString(referenceValidationMAC(validatorKey, referenceValidatorReceiptDomain, body)))
		_, _ = w.Write(body)
	}))
	defer validator.Close()

	prevTransport := referenceValidatorTransport
	referenceValidatorTransport = validator.Client().Transport
	t.Cleanup(func() { referenceValidatorTransport = prevTransport })
	prevDelivery := imageDelivery
	imageDelivery = newLegacyImageDelivery()
	imageDelivery.keyring = keyring
	t.Cleanup(func() { imageDelivery = prevDelivery })
	t.Setenv("REFERENCE_VALIDATOR_URL", validator.URL)

	meta, err := InspectMPSSourceVideo(context.Background(), cosVideoURL, 300)
	require.NoError(t, err)
	require.Equal(t, "tool_video_probe", seenJob.Kind)
	require.Equal(t, MediaToolVideoMaxBytes, seenJob.Bytes)
	require.Equal(t, 1920, meta.Width)
	require.Equal(t, 1080, meta.Height)
	require.InDelta(t, 180.0, meta.DurationSeconds, 0.01)

	_, err = InspectMPSSourceVideo(context.Background(), cosVideoURL, 120)
	require.ErrorContains(t, err, "180 秒")
	require.ErrorContains(t, err, "120 秒")
}

func TestCanInspectManagedUpscaleSourcePredicate(t *testing.T) {
	prevCOS := cosObjectStore
	cosObjectStore = nil
	t.Cleanup(func() { cosObjectStore = prevCOS })

	imgKey, err := BuildCOSObjectKey(ObjectKindTransientImage, bytes.Repeat([]byte{0x11}, 16))
	require.NoError(t, err)
	vidKey, err := BuildCOSObjectKey(ObjectKindTransientVideo, bytes.Repeat([]byte{0x22}, 16))
	require.NoError(t, err)
	artKey, err := BuildCOSObjectKey(ObjectKindArtifactImage, bytes.Repeat([]byte{0x33}, 16))
	require.NoError(t, err)

	cosHost := "owned-1234567890.cos.ap-guangzhou.myqcloud.com"
	sigQuery := "?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=synthetic&X-Amz-Expires=3600"
	cosImgURL := "https://" + cosHost + "/" + imgKey + sigQuery
	cosVidURL := "https://" + cosHost + "/" + vidKey + sigQuery
	artImgURL := "https://" + cosHost + "/" + artKey + sigQuery
	deliveryVidURL := "https://" + cosHost + "/" + common.COSPrimaryVideoPrefix + strings.Repeat("a", 32) + sigQuery
	otherBucketImgURL := "https://other-9999999999.cos.ap-guangzhou.myqcloud.com/" + imgKey + sigQuery

	t.Setenv("REFERENCE_VALIDATOR_URL", "")
	t.Setenv("REFERENCE_VALIDATOR_COS_HOST", "")
	t.Setenv("COS_OBJECT_BUCKET", "")
	t.Setenv("COS_OBJECT_REGION", "")
	require.False(t, CanInspectManagedUpscaleSource(cosImgURL, ""), "validator unconfigured must fall back")
	require.False(t, CanInspectManagedUpscaleSource("", cosVidURL), "validator unconfigured must fall back")

	// Fail closed when validator is configured but managed COS bucket/host cannot be resolved:
	// third-party Guangzhou COS buckets must fall through to bounded direct inspection.
	t.Setenv("REFERENCE_VALIDATOR_URL", "https://validator.example.invalid/validate")
	require.False(t, CanInspectManagedUpscaleSource(cosImgURL, ""))
	require.False(t, CanInspectManagedUpscaleSource("", cosVidURL))
	require.False(t, CanInspectManagedUpscaleSource(otherBucketImgURL, ""))

	// Respect configured COS_OBJECT_BUCKET and COS_OBJECT_REGION.
	t.Setenv("COS_OBJECT_BUCKET", "owned-1234567890")
	t.Setenv("COS_OBJECT_REGION", "ap-shanghai")
	require.False(t, CanInspectManagedUpscaleSource(cosImgURL, ""), "non-guangzhou region must not hit guangzhou validator")
	t.Setenv("COS_OBJECT_REGION", "ap-guangzhou")
	require.True(t, CanInspectManagedUpscaleSource(cosImgURL, ""))
	require.True(t, CanInspectManagedUpscaleSource("", cosVidURL))
	require.False(t, CanInspectManagedUpscaleSource(otherBucketImgURL, ""))

	// Public external HTTPS URLs and generated artifacts must use InspectFalUpscaleSource;
	// COS primary delivery videos now route through the isolated reference-validator.
	require.False(t, CanInspectManagedUpscaleSource("https://cdn.example.com/photo.png", ""))
	require.False(t, CanInspectManagedUpscaleSource("", "https://cdn.example.com/clip.mp4"))
	require.False(t, CanInspectManagedUpscaleSource(artImgURL, ""))
	require.True(t, CanInspectManagedUpscaleSource("", deliveryVidURL))
	// Kind mismatches, unsigned URLs, and missing/ambiguous inputs must not hit validator.
	require.False(t, CanInspectManagedUpscaleSource(cosVidURL, ""))
	require.False(t, CanInspectManagedUpscaleSource("", cosImgURL))
	require.False(t, CanInspectManagedUpscaleSource("https://"+cosHost+"/"+imgKey, ""))
	require.False(t, CanInspectManagedUpscaleSource("", ""))
	require.False(t, CanInspectManagedUpscaleSource(cosImgURL, cosVidURL))

	// Respect in-memory cosObjectStore bucket when env bucket is empty.
	t.Setenv("COS_OBJECT_BUCKET", "")
	cosObjectStore = &COSObjectStore{R2ObjectStore: &R2ObjectStore{bucket: "owned-1234567890"}}
	require.True(t, CanInspectManagedUpscaleSource(cosImgURL, ""))
	require.False(t, CanInspectManagedUpscaleSource(otherBucketImgURL, ""))
	cosObjectStore = nil

	// Respect explicit REFERENCE_VALIDATOR_COS_HOST.
	t.Setenv("REFERENCE_VALIDATOR_COS_HOST", cosHost)
	require.True(t, CanInspectManagedUpscaleSource(cosImgURL, ""))
	require.False(t, CanInspectManagedUpscaleSource(otherBucketImgURL, ""))
}

func TestInspectManagedUpscaleSourceMapsRealValidatorOutcomes(t *testing.T) {
	keys, _ := validatorTestKeys(t)
	handler, err := NewReferenceValidatorHandler(keys, validatorTestHost)
	require.NoError(t, err)

	ring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x55), nil)
	require.NoError(t, err)
	prevDelivery := imageDelivery
	imageDelivery = newLegacyImageDelivery()
	imageDelivery.keyring = ring
	t.Cleanup(func() { imageDelivery = prevDelivery })
	t.Setenv("REFERENCE_VALIDATOR_URL", "https://validator.example.invalid/validate")

	imgKey, err := BuildCOSObjectKey(ObjectKindTransientImage, bytes.Repeat([]byte{0x44}, 16))
	require.NoError(t, err)
	sigQuery := "?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=synthetic&X-Amz-Expires=3600"
	cosImgURL := "https://" + validatorTestHost + "/" + imgKey + sigQuery
	otherHostImgURL := "https://other-9999999999.cos.ap-guangzhou.myqcloud.com/" + imgKey + sigQuery

	t.Run("expired, deleted, changed, or oversized managed COS source maps to client 4xx (non-503)", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			respond func(w http.ResponseWriter, r *http.Request)
		}{
			{
				name: "COS 403 expired signature",
				respond: func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusForbidden)
				},
			},
			{
				name: "COS 404 deleted object",
				respond: func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusNotFound)
				},
			},
			{
				name: "COS 410 gone",
				respond: func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusGone)
				},
			},
			{
				name: "COS 200 oversized Content-Length exceeds 30 MiB",
				respond: func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "image/png")
					w.Header().Set("ETag", `"big-object"`)
					w.Header().Set("Content-Length", fmt.Sprintf("%d", falUpscaleMaxImageBytes+1))
					w.WriteHeader(http.StatusOK)
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				prevTransport := referenceValidatorTransport
				referenceValidatorTransport = validatorRoundTrip(func(r *http.Request) (*http.Response, error) {
					if r.URL.Host == "validator.example.invalid" {
						w := httptest.NewRecorder()
						handler.ServeHTTP(w, r)
						return w.Result(), nil
					}
					w := httptest.NewRecorder()
					tc.respond(w, r)
					return w.Result(), nil
				})
				t.Cleanup(func() { referenceValidatorTransport = prevTransport })

				_, inspectErr := InspectManagedUpscaleSource(context.Background(), cosImgURL, "")
				require.Error(t, inspectErr)
				require.False(t, IsUpscaleSourceUnavailable(inspectErr), "client/object failure must map to 4xx, not 503")
				require.Equal(t, "source does not meet format, size, pixel or duration limits", inspectErr.Error())
			})
		}
	})

	t.Run("control-plane validator 400/403/5xx, COS 503/429, and transport timeout stay 503 unavailable", func(t *testing.T) {
		t.Run("non-managed host rejected by NewReferenceValidatorHandler with validator_http 400 stays 503", func(t *testing.T) {
			prevTransport := referenceValidatorTransport
			referenceValidatorTransport = validatorRoundTrip(func(r *http.Request) (*http.Response, error) {
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, r)
				return w.Result(), nil
			})
			t.Cleanup(func() { referenceValidatorTransport = prevTransport })

			_, inspectErr := InspectManagedUpscaleSource(context.Background(), otherHostImgURL, "")
			require.Error(t, inspectErr)
			require.True(t, IsUpscaleSourceUnavailable(inspectErr))
		})

		for _, cosStatus := range []int{http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusServiceUnavailable} {
			t.Run(fmt.Sprintf("COS_HTTP_%d", cosStatus), func(t *testing.T) {
				prevTransport := referenceValidatorTransport
				referenceValidatorTransport = validatorRoundTrip(func(r *http.Request) (*http.Response, error) {
					if r.URL.Host == "validator.example.invalid" {
						w := httptest.NewRecorder()
						handler.ServeHTTP(w, r)
						return w.Result(), nil
					}
					w := httptest.NewRecorder()
					w.WriteHeader(cosStatus)
					return w.Result(), nil
				})
				t.Cleanup(func() { referenceValidatorTransport = prevTransport })

				_, inspectErr := InspectManagedUpscaleSource(context.Background(), cosImgURL, "")
				require.Error(t, inspectErr)
				require.True(t, IsUpscaleSourceUnavailable(inspectErr))
			})
		}

		for _, validatorStatus := range []int{http.StatusBadRequest, http.StatusForbidden, http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusServiceUnavailable} {
			t.Run(fmt.Sprintf("validator_HTTP_%d", validatorStatus), func(t *testing.T) {
				prevTransport := referenceValidatorTransport
				referenceValidatorTransport = validatorRoundTrip(func(*http.Request) (*http.Response, error) {
					w := httptest.NewRecorder()
					w.WriteHeader(validatorStatus)
					return w.Result(), nil
				})
				t.Cleanup(func() { referenceValidatorTransport = prevTransport })

				_, inspectErr := InspectManagedUpscaleSource(context.Background(), cosImgURL, "")
				require.Error(t, inspectErr)
				require.True(t, IsUpscaleSourceUnavailable(inspectErr))
			})
		}

		t.Run("transport_timeout", func(t *testing.T) {
			prevTransport := referenceValidatorTransport
			referenceValidatorTransport = validatorRoundTrip(func(*http.Request) (*http.Response, error) {
				return nil, context.DeadlineExceeded
			})
			t.Cleanup(func() { referenceValidatorTransport = prevTransport })

			_, inspectErr := InspectManagedUpscaleSource(context.Background(), cosImgURL, "")
			require.Error(t, inspectErr)
			require.True(t, IsUpscaleSourceUnavailable(inspectErr))
		})
	})
}

func TestInspectFalUpscaleSourcePublicHTTPSImageAndVideo(t *testing.T) {
	pngBytes := tinyPNG(t)
	mp4Bytes, err := os.ReadFile("testdata/reference-4-seconds.mp4")
	require.NoError(t, err)

	var videoRangeSeen bool
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/photo.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		case "/clip.mp4":
			if r.Header.Get("Range") != "" {
				videoRangeSeen = true
			}
			w.Header().Set("Content-Type", "video/mp4")
			http.ServeContent(w, r, "clip.mp4", time.Time{}, bytes.NewReader(mp4Bytes))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer target.Close()

	settings := setupProtectedDownloadTest(t)
	parsed, err := url.Parse(target.URL)
	require.NoError(t, err)
	settings.AllowedPorts = []string{parsed.Port()}
	httpClient = target.Client()
	httpClient.Transport.(*http.Transport).TLSClientConfig.ServerName = "example.com"
	// Resolve media.example.com to a public unicast IP so strict SSRF policy passes,
	// then dial the local TLS test server through the test dial hook.
	downloadTestDNS(t, func(int32) [4]byte { return [4]byte{93, 184, 216, 34} })
	prevDial := protectedDownloadDial
	protectedDownloadDial = func() func(context.Context, string, string) (net.Conn, error) {
		return func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, target.Listener.Addr().String())
		}
	}
	t.Cleanup(func() { protectedDownloadDial = prevDial })

	imgMeta, err := InspectFalUpscaleSource(context.Background(), "https://media.example.com:"+parsed.Port()+"/photo.png", "")
	require.NoError(t, err)
	require.Positive(t, imgMeta.Width)
	require.Positive(t, imgMeta.Height)
	require.Equal(t, "image/png", imgMeta.Mime)

	vidMeta, err := InspectFalUpscaleSource(context.Background(), "", "https://media.example.com:"+parsed.Port()+"/clip.mp4")
	require.NoError(t, err)
	require.True(t, videoRangeSeen, "external video inspection must probe via HTTP Range requests")
	require.Positive(t, vidMeta.Width)
	require.Positive(t, vidMeta.Height)
	require.InDelta(t, 4.0, vidMeta.DurationSeconds, 0.2)
	require.Equal(t, "video/mp4", vidMeta.Mime)
}

func TestLoadManagedReferenceVideoForReserveFailsClosedAndSumsOnlyImmutableAssets(t *testing.T) {
	prevCOS := cosObjectStore
	cosObjectStore = nil
	t.Cleanup(func() { cosObjectStore = prevCOS })

	vidKey, err := BuildCOSObjectKey(ObjectKindTransientVideo, bytes.Repeat([]byte{0x44}, 16))
	require.NoError(t, err)
	vidKey2, err := BuildCOSObjectKey(ObjectKindTransientVideo, bytes.Repeat([]byte{0x55}, 16))
	require.NoError(t, err)
	cosHost := validatorTestHost
	sigQuery := "?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=synthetic&X-Amz-Expires=3600"
	managedURL := "https://" + cosHost + "/" + vidKey + sigQuery
	managedURL2 := "https://" + cosHost + "/" + vidKey2 + sigQuery
	externalURL := "https://attacker.example.com/clip.mp4"

	keys, _ := validatorTestKeys(t)
	handler, err := NewReferenceValidatorHandler(keys, cosHost)
	require.NoError(t, err)

	ring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x55), nil)
	require.NoError(t, err)
	prevDelivery := imageDelivery
	imageDelivery = newLegacyImageDelivery()
	imageDelivery.keyring = ring
	t.Cleanup(func() { imageDelivery = prevDelivery })

	mp4Bytes, err := os.ReadFile("testdata/reference-4-seconds.mp4")
	require.NoError(t, err)
	prevTransport := referenceValidatorTransport
	referenceValidatorTransport = validatorRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "validator.example.invalid" {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			return w.Result(), nil
		}
		w := httptest.NewRecorder()
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("ETag", `"etag-reserve-1"`)
		http.ServeContent(w, r, "clip.mp4", time.Time{}, bytes.NewReader(mp4Bytes))
		return w.Result(), nil
	})
	t.Cleanup(func() { referenceValidatorTransport = prevTransport })

	t.Setenv("REFERENCE_VALIDATOR_URL", "https://validator.example.invalid/validate")
	t.Setenv("REFERENCE_VALIDATOR_COS_HOST", cosHost)

	// 1. Managed COS URL succeeds via the isolated intranet validator.
	meta, err := LoadManagedReferenceVideoForReserve(context.Background(), managedURL)
	require.NoError(t, err)
	require.InDelta(t, 4.0, meta.DurationSeconds, 0.2)

	// 2. External third-party URL fails closed immediately with zero outbound calls.
	externalHits := 0
	extSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		externalHits++
		w.WriteHeader(http.StatusOK)
	}))
	defer extSrv.Close()
	_, err = LoadManagedReferenceVideoForReserve(context.Background(), extSrv.URL+"/clip.mp4")
	require.ErrorIs(t, err, ErrManagedReferenceValidationFailed)
	require.Zero(t, externalHits, "reserve probe must never fetch external URLs")

	// 3. Intranet validator outage fails closed with NO public HTTP fallback.
	publicHits := 0
	prevHTTP := httpClient
	httpClient = &http.Client{
		Transport: validatorRoundTrip(func(*http.Request) (*http.Response, error) {
			publicHits++
			return nil, errors.New("public fallback forbidden")
		}),
	}
	t.Cleanup(func() { httpClient = prevHTTP })
	referenceValidatorTransport = validatorRoundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader("unavailable"))}, nil
	})
	_, err = LoadManagedReferenceVideoForReserve(context.Background(), managedURL)
	require.Error(t, err)
	require.Zero(t, publicHits, "validator outage must fail closed without public HTTP fallback")

	// 4. SumMeasuredReferenceVideoSeconds trusts only immutable managed COS URLs / inline data URIs.
	cache := map[string]ReferenceVideoMetadata{
		managedURL:               {DurationSeconds: 8.0},
		managedURL2:              {DurationSeconds: 6.0},
		externalURL:              {DurationSeconds: 4.0},
		"data:video/mp4;base64,": {DurationSeconds: 5.0},
	}
	sumManaged := SumMeasuredReferenceVideoSeconds(cache, []string{managedURL, managedURL2})
	require.NotNil(t, sumManaged)
	require.InDelta(t, 14.0, *sumManaged, 1e-9)

	sumInline := SumMeasuredReferenceVideoSeconds(cache, []string{"data:video/mp4;base64,"})
	require.NotNil(t, sumInline)
	require.InDelta(t, 5.0, *sumInline, 1e-9)

	require.Nil(t, SumMeasuredReferenceVideoSeconds(cache, []string{externalURL}), "external URL must never tighten reservations")
	require.Nil(t, SumMeasuredReferenceVideoSeconds(cache, []string{managedURL, externalURL}), "mixed managed+external must fall back to ceiling")
	require.Nil(t, SumMeasuredReferenceVideoSeconds(cache, []string{managedURL, ""}), "empty URL must fall back to ceiling")
}
