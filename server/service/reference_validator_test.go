package service

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"image"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"
	"golang.org/x/image/tiff"
)

const validatorTestHost = "owned-12345678.cos.ap-guangzhou.myqcloud.com"
const validatorTestKey = "transient/image/v1/cos-object/01010101010101010101010101010101"

type validatorRoundTrip func(*http.Request) (*http.Response, error)

func (f validatorRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func validatorTestKeys(t *testing.T) (string, []byte) {
	t.Helper()
	parent := base64.RawURLEncoding.EncodeToString(testKeyMaterial(0x55))
	derived, err := DeriveReferenceValidatorKeys(parent)
	require.NoError(t, err)
	keys, err := parseDeliveryKeyring(derived)
	require.NoError(t, err)
	require.NotEqual(t, testKeyMaterial(0x55), keys.keys["k1"])
	return derived, keys.keys["k1"]
}

func validatorTestJob(data []byte) referenceValidationRequest {
	sum := sha256.Sum256(data)
	return referenceValidationRequest{UserID: 7, TokenID: 9, Key: validatorTestKey,
		URL:  "https://" + validatorTestHost + "/" + validatorTestKey + "?X-Amz-Signature=synthetic&X-Amz-Expires=120",
		Kind: "image", Bytes: int64(len(data)), SHA256: hex.EncodeToString(sum[:]), Mime: "image/png",
		Nonce: strings.Repeat("01", 16), ExpiresAt: time.Now().Add(time.Minute).Unix()}
}

func validatorTestRequest(t *testing.T, job referenceValidationRequest, key []byte) (*http.Request, []byte) {
	t.Helper()
	body, err := common.Marshal(job)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "https://validator.example.invalid/validate", bytes.NewReader(body))
	req.Header.Set("X-Validator-Key-Id", "k1")
	req.Header.Set("X-Validator-Signature", base64.RawURLEncoding.EncodeToString(referenceValidationMAC(key, referenceValidatorRequestDomain, body)))
	return req, body
}

func TestReferenceValidatorReusesCompleteParsers(t *testing.T) {
	keys, key := validatorTestKeys(t)
	handler, err := NewReferenceValidatorHandler(keys, validatorTestHost)
	require.NoError(t, err)
	video, err := os.ReadFile("testdata/reference-4-seconds.mp4")
	require.NoError(t, err)
	for _, tc := range []struct {
		kind, mime string
		data       []byte
	}{
		{"image", "image/png", tinyPNG(t)}, {"audio", "audio/wav", referenceWAV(2)}, {"video", "video/mp4", video},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			job := validatorTestJob(tc.data)
			job.Kind, job.Mime = tc.kind, tc.mime
			if tc.kind != "image" {
				job.Key = strings.Replace(job.Key, "/image/", "/video/", 1)
				job.URL = strings.Replace(job.URL, "/image/", "/video/", 1)
			}
			old := referenceValidatorTransport
			referenceValidatorTransport = validatorRoundTrip(func(r *http.Request) (*http.Response, error) {
				require.Equal(t, validatorTestHost, r.URL.Host)
				w := httptest.NewRecorder()
				w.Header().Set("ETag", `"immutable-reference-test-object"`)
				http.ServeContent(w, r, "owned", time.Time{}, bytes.NewReader(tc.data))
				return w.Result(), nil
			})
			t.Cleanup(func() { referenceValidatorTransport = old })
			req, raw := validatorTestRequest(t, job, key)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			require.Equal(t, http.StatusOK, w.Code)
			receipt := referenceValidationReceipt{}
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &receipt))
			require.Empty(t, receipt.Error)
			require.Equal(t, tc.mime, receipt.Mime)
			digest := sha256.Sum256(raw)
			require.Equal(t, hex.EncodeToString(digest[:]), receipt.RequestSHA256)
			require.Equal(t, base64.RawURLEncoding.EncodeToString(referenceValidationMAC(key, referenceValidatorReceiptDomain, w.Body.Bytes())), w.Header().Get("X-Validator-Signature"))
		})
	}
}

func TestReferenceValidatorRejectsClaimsBeforeDownload(t *testing.T) {
	keys, key := validatorTestKeys(t)
	handler, err := NewReferenceValidatorHandler(keys, validatorTestHost)
	require.NoError(t, err)
	old := referenceValidatorTransport
	referenceValidatorTransport = validatorRoundTrip(func(*http.Request) (*http.Response, error) { t.Fatal("invalid claims fetched bytes"); return nil, nil })
	t.Cleanup(func() { referenceValidatorTransport = old })
	for name, change := range map[string]func(*referenceValidationRequest){
		"expired":       func(j *referenceValidationRequest) { j.ExpiresAt = time.Now().Unix() },
		"long expiry":   func(j *referenceValidationRequest) { j.ExpiresAt = time.Now().Add(time.Hour).Unix() },
		"cross bucket":  func(j *referenceValidationRequest) { j.URL = strings.Replace(j.URL, "owned-", "other-", 1) },
		"wrong key":     func(j *referenceValidationRequest) { j.Key = strings.Replace(j.Key, "01", "02", 1) },
		"private url":   func(j *referenceValidationRequest) { j.URL = "http://127.0.0.1/private" },
		"malformed URL": func(j *referenceValidationRequest) { j.URL = "%" },
		"credentials":   func(j *referenceValidationRequest) { j.URL = strings.Replace(j.URL, "https://", "https://secret@", 1) },
		"owner":         func(j *referenceValidationRequest) { j.UserID = 0 },
		"size":          func(j *referenceValidationRequest) { j.Bytes = VideoReferenceImageMaxBytes + 1 },
		"digest":        func(j *referenceValidationRequest) { j.SHA256 = "invalid" },
	} {
		t.Run(name, func(t *testing.T) {
			job := validatorTestJob(tinyPNG(t))
			change(&job)
			req, _ := validatorTestRequest(t, job, key)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			require.Equal(t, 400, w.Code)
		})
	}
	req, _ := validatorTestRequest(t, validatorTestJob(tinyPNG(t)), testKeyMaterial(0x55))
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	require.Equal(t, 403, w.Code, "parent key must not authenticate")
}

func TestReferenceValidatorRejectsInvalidBytes(t *testing.T) {
	keys, key := validatorTestKeys(t)
	handler, err := NewReferenceValidatorHandler(keys, validatorTestHost)
	require.NoError(t, err)
	for _, mode := range []string{"digest", "short", "long", "format", "truncated image", "redirect"} {
		t.Run(mode, func(t *testing.T) {
			data := tinyPNG(t)
			job := validatorTestJob(data)
			switch mode {
			case "digest":
				job.SHA256 = strings.Repeat("00", 32)
			case "short":
				data = data[:len(data)-1]
			case "long":
				data = append(data, 0)
			case "format":
				data = []byte("not an image")
				job = validatorTestJob(data)
			case "truncated image":
				data = data[:len(data)/2]
				job = validatorTestJob(data)
			}
			old := referenceValidatorTransport
			referenceValidatorTransport = validatorRoundTrip(func(r *http.Request) (*http.Response, error) {
				w := httptest.NewRecorder()
				if mode == "redirect" {
					w.Header().Set("Location", "https://attacker.example.invalid/")
					w.WriteHeader(302)
				} else {
					w.Write(data)
				}
				return w.Result(), nil
			})
			t.Cleanup(func() { referenceValidatorTransport = old })
			req, _ := validatorTestRequest(t, job, key)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			require.Equal(t, 200, w.Code)
			var receipt referenceValidationReceipt
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &receipt))
			require.NotEmpty(t, receipt.Error)
			require.Empty(t, receipt.Mime)
		})
	}
}

func TestReferenceValidatorReceiptCannotBeForgedOrReplayed(t *testing.T) {
	_, key := validatorTestKeys(t)
	_, body := validatorTestRequest(t, validatorTestJob(tinyPNG(t)), key)
	requestHash := sha256.Sum256(body)
	for _, mode := range []string{"ok", "unsigned", "other request", "expired", "wrong mime", "204", "oversized", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			var job referenceValidationRequest
			require.NoError(t, common.Unmarshal(body, &job))
			receipt := referenceValidationReceipt{RequestSHA256: hex.EncodeToString(requestHash[:]), Mime: "image/png", ExpiresAt: job.ExpiresAt}
			if mode == "other request" {
				receipt.RequestSHA256 = strings.Repeat("ab", 32)
			}
			if mode == "expired" {
				receipt.ExpiresAt = time.Now().Unix() - 1
			}
			if mode == "wrong mime" {
				receipt.Mime = "audio/wav"
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := common.Marshal(receipt)
				if mode == "oversized" {
					raw = bytes.Repeat([]byte{'x'}, 4097)
				}
				if mode != "unsigned" {
					w.Header().Set("X-Validator-Signature", base64.RawURLEncoding.EncodeToString(referenceValidationMAC(key, referenceValidatorReceiptDomain, raw)))
				}
				if mode == "204" {
					w.WriteHeader(204)
					return
				}
				w.Write(raw)
			}))
			defer srv.Close()
			req, err := http.NewRequest(http.MethodPost, srv.URL, bytes.NewReader(body))
			require.NoError(t, err)
			if mode == "cancel" {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				req = req.WithContext(ctx)
			}
			mime, err := callReferenceValidator(req, key, body)
			if mode == "ok" {
				require.NoError(t, err)
				require.Equal(t, "image/png", mime)
			} else {
				require.ErrorIs(t, err, errVideoReferenceUploadUnavailable)
			}
		})
	}
}

type validatorCOSSigner struct{ *fakeCOSSigner }

func (s *validatorCOSSigner) PresignGetObject(ctx context.Context, in *s3.GetObjectInput, opts ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error) {
	options := s3.PresignOptions{Expires: 120 * time.Second}
	for _, apply := range opts {
		apply(&options)
	}
	return &v4.PresignedHTTPRequest{URL: "https://" + validatorTestHost + "/" + aws.ToString(in.Key) + fmt.Sprintf("?X-Amz-Signature=synthetic&X-Amz-Expires=%d", int64(options.Expires/time.Second))}, nil
}

type noAPIReferenceRead struct {
	*fakeS3
	t *testing.T
}

func (s *noAPIReferenceRead) GetObject(context.Context, *s3.GetObjectInput, ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	s.t.Fatal("API must not read media on remote validation path")
	return nil, nil
}

func TestReferenceValidatorCompletionPublishesWithoutAPIRead(t *testing.T) {
	store, api, signer := setupCOSObjectFixture(t)
	store.bucket = "owned-12345678"
	legacy, _, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	store.getPresigner = &validatorCOSSigner{signer}
	keys, key := validatorTestKeys(t)
	parent, _ := NewDeliveryKeyringForTest(testKeyMaterial(0x55), nil)
	delivery := *getImageDelivery()
	delivery.keyring = parent
	t.Cleanup(SetImageDeliveryForTest(&delivery))
	legacy.keyring = parent
	handler, err := NewReferenceValidatorHandler(keys, validatorTestHost)
	require.NoError(t, err)
	var badReceipt atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		raw := rec.Body.Bytes()
		if badReceipt.Load() {
			var receipt referenceValidationReceipt
			_ = common.Unmarshal(raw, &receipt)
			receipt.RequestSHA256 = strings.Repeat("ab", 32)
			raw, _ = common.Marshal(receipt)
		}
		w.Header().Set("X-Validator-Signature", base64.RawURLEncoding.EncodeToString(referenceValidationMAC(key, referenceValidatorReceiptDomain, raw)))
		w.WriteHeader(rec.Code)
		w.Write(raw)
	}))
	defer srv.Close()
	t.Setenv("REFERENCE_VALIDATOR_URL", srv.URL)
	old := referenceValidatorTransport
	sourceReads := 0
	referenceValidatorTransport = validatorRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == validatorTestHost {
			sourceReads++
			out, err := api.GetObject(r.Context(), &s3.GetObjectInput{Key: aws.String(strings.TrimPrefix(r.URL.Path, "/"))})
			require.NoError(t, err)
			defer out.Body.Close()
			data, err := io.ReadAll(out.Body)
			require.NoError(t, err)
			w := httptest.NewRecorder()
			w.Header().Set("ETag", `"immutable-reference-test-object"`)
			http.ServeContent(w, r, "owned", time.Time{}, bytes.NewReader(data))
			return w.Result(), nil
		}
		return srv.Client().Transport.RoundTrip(r)
	})
	t.Cleanup(func() { referenceValidatorTransport = old })
	// Source reading above belongs to the validator. API SDK reads are forbidden.
	for _, fail := range []bool{false, true} {
		data := tinyPNG(t)
		if fail {
			data = append(data, 1)
		}
		session := mustCreateImageUpload(t, 7, 9, data)
		ticket, err := decodeVideoReferenceTicket(legacy.keyring, session.Ticket)
		require.NoError(t, err)
		staging, _ := BuildCOSObjectKey(ObjectKindTransientImage, ticket.StagingID)
		_, err = api.PutObject(context.Background(), &s3.PutObjectInput{Key: aws.String(staging), Body: bytes.NewReader(data), ContentType: aws.String("image/png")})
		require.NoError(t, err)
		if fail { // Valid signed but wrong-body receipt must never publish.
			badReceipt.Store(true)
		}
		store.R2ObjectStore.api = &noAPIReferenceRead{api, t}
		result, completeErr := CompleteVideoReferenceUpload(context.Background(), 7, 9, session.Ticket)
		store.R2ObjectStore.api = api
		published, _ := BuildCOSObjectKey(ObjectKindTransientImage, videoReferencePublishedID(ticket))
		if fail {
			require.ErrorIs(t, completeErr, errVideoReferenceUploadUnavailable)
			_, err = store.Head(context.Background(), published)
			require.Error(t, err)
		} else {
			require.NoError(t, completeErr)
			require.Equal(t, sha256Hex(data), result.SHA256)
			reads := sourceReads
			_, err = CompleteVideoReferenceUpload(context.Background(), 7, 9, session.Ticket)
			require.NoError(t, err)
			require.Equal(t, reads, sourceReads, "replay uses HEAD only")
		}
	}
}

func TestReferenceValidatorDirectTransportIgnoresEnvironmentProxy(t *testing.T) {
	var proxyCalls atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { proxyCalls.Add(1) }))
	defer proxy.Close()
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		t.Setenv(name, proxy.URL)
	}
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Empty(t, r.Header.Get("Accept-Encoding"), "transport must not negotiate transparent decompression")
		w.Write([]byte("owned"))
	}))
	defer srv.Close()
	transport := referenceValidatorTransport.(*http.Transport).Clone()
	require.Nil(t, transport.Proxy)
	require.True(t, transport.DisableCompression)
	transport.TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		require.Equal(t, "example.com:443", address, "dial must target the HTTPS peer rather than a proxy")
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	defer transport.CloseIdleConnections()
	old := referenceValidatorTransport
	referenceValidatorTransport = transport
	t.Cleanup(func() { referenceValidatorTransport = old })
	resp, err := referenceValidatorClient().Get("https://example.com/")
	require.NoError(t, err)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, "owned", string(data))
	require.Zero(t, proxyCalls.Load())
}

func TestReferenceValidatorFailuresRetainSafeCauseAndStorageStatus(t *testing.T) {
	_, key := validatorTestKeys(t)
	req, body := validatorTestRequest(t, validatorTestJob(tinyPNG(t)), key)
	req.RequestURI = ""
	old := referenceValidatorTransport
	referenceValidatorTransport = validatorRoundTrip(func(*http.Request) (*http.Response, error) { return nil, context.DeadlineExceeded })
	t.Cleanup(func() { referenceValidatorTransport = old })
	_, err := callReferenceValidator(req, key, body)
	require.ErrorIs(t, err, errVideoReferenceUploadUnavailable)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	var failure *referenceValidationFailure
	require.ErrorAs(t, err, &failure)
	require.Equal(t, "validator_transport", failure.Stage)
	require.Equal(t, "deadline_exceeded", failure.Code)
	require.NotContains(t, err.Error(), "https://")

	source := &referenceCapabilitySource{url: "https://" + validatorTestHost + "/private?credential=do-not-log", size: 3, client: &http.Client{Transport: validatorRoundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 403, Header: http.Header{"X-Cos-Request-Id": []string{"safe-request"}}, Body: io.NopCloser(strings.NewReader("secret XML Message"))}, nil
	})}}
	_, _, err = source.Get(context.Background(), "unused")
	require.ErrorIs(t, err, errVideoReferenceUploadUnavailable)
	require.Equal(t, 403, source.failure.Status)
	require.Equal(t, "safe-request", source.failure.RequestID)
	require.NotContains(t, err.Error(), "credential")
	require.NotContains(t, err.Error(), "secret")
	raw, err := common.Marshal(source.failure)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "credential")
	require.NotContains(t, string(raw), "secret")
}

func TestReferenceValidatorTIFFRangesUsePinnedETag(t *testing.T) {
	var encoded bytes.Buffer
	require.NoError(t, tiff.Encode(&encoded, image.NewGray(image.Rect(0, 0, 300, 300)), nil))
	data := encoded.Bytes()
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprint(changed), func(t *testing.T) {
			keys, key := validatorTestKeys(t)
			handler, err := NewReferenceValidatorHandler(keys, validatorTestHost)
			require.NoError(t, err)
			old := referenceValidatorTransport
			t.Cleanup(func() { referenceValidatorTransport = old })
			fullGets, rangeGets := 0, 0
			referenceValidatorTransport = validatorRoundTrip(func(request *http.Request) (*http.Response, error) {
				recorder := httptest.NewRecorder()
				recorder.Header().Set("ETag", `"immutable-reference-tiff"`)
				if request.Header.Get("Range") != "" {
					rangeGets++
					require.Equal(t, `"immutable-reference-tiff"`, request.Header.Get("If-Match"))
					if changed {
						recorder.Header().Set("ETag", `"changed-reference-tiff"`)
					}
				} else {
					fullGets++
					if fullGets > 1 {
						require.Equal(t, `"immutable-reference-tiff"`, request.Header.Get("If-Match"))
					}
				}
				http.ServeContent(recorder, request, "owned", time.Time{}, bytes.NewReader(data))
				return recorder.Result(), nil
			})
			job := validatorTestJob(data)
			job.Mime = "image/tiff"
			request, _ := validatorTestRequest(t, job, key)
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)
			var receipt referenceValidationReceipt
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &receipt))
			require.Greater(t, rangeGets, 0, "TIFF must use the bounded capability range path")
			if changed {
				require.Equal(t, "unavailable", receipt.Error)
				require.NotNil(t, receipt.Failure)
				require.Equal(t, "source_http", receipt.Failure.Stage)
				require.Equal(t, http.StatusPreconditionFailed, receipt.Failure.Status)
			} else {
				require.Empty(t, receipt.Error)
				require.Equal(t, "image/tiff", receipt.Mime)
				require.Equal(t, 2, fullGets)
			}
		})
	}
}

func TestReferenceValidatorImageStartCapabilitySurvivesElapsedUploadTicket(t *testing.T) {
	store, _, signer := setupCOSObjectFixture(t)
	store.getPresigner = &validatorCOSSigner{signer}
	parent, err := NewDeliveryKeyringForTest(testKeyMaterial(0x55), nil)
	require.NoError(t, err)
	t.Cleanup(SetImageDeliveryForTest(&ImageDelivery{keyring: parent}))
	old := referenceValidatorTransport
	t.Cleanup(func() { referenceValidatorTransport = old })
	called := false
	referenceValidatorTransport = validatorRoundTrip(func(request *http.Request) (*http.Response, error) {
		called = true
		raw, err := io.ReadAll(request.Body)
		require.NoError(t, err)
		var job referenceValidationRequest
		require.NoError(t, common.Unmarshal(raw, &job))
		require.Greater(t, job.ExpiresAt, time.Now().Add(800*time.Second).Unix(), "already-started image copy must receive a fresh validator start capability")
		recorder := httptest.NewRecorder()
		recorder.WriteHeader(http.StatusServiceUnavailable)
		return recorder.Result(), nil
	})
	data := tinyPNG(t)
	ticket := videoReferenceTicket{Kind: "image", UserID: 7, TokenID: 9, Bytes: int64(len(data)), Mime: "image/png", SHA256: sha256.Sum256(data), Expiry: time.Now().Add(-time.Second)}
	_, err = validateRemoteVideoReference(context.Background(), store, validatorTestKey, ticket, "https://validator.example.invalid/validate")
	require.Error(t, err)
	require.True(t, called)
}

func TestReferenceValidatorHandlerServesDomesticCOSTransfer(t *testing.T) {
	downloadTestDNS(t, func(int32) [4]byte { return [4]byte{203, 0, 113, 8} })
	store := primaryCOSFixture(t)
	fake := store.api.(*fakeS3)
	keys, _ := validatorTestKeys(t)
	handler, err := NewReferenceValidatorHandler(keys, "owned-1234567890.cos.ap-guangzhou.myqcloud.com")
	require.NoError(t, err)
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	require.True(t, validValidatorTransferTargetHost("beeftv-video-1234567890.cos.ap-guangzhou.myqcloud.com", "owned-1234567890.cos.ap-guangzhou.myqcloud.com", true))
	require.False(t, validValidatorTransferTargetHost("beeftv-video-9999999999.cos.ap-guangzhou.myqcloud.com", "owned-1234567890.cos.ap-guangzhou.myqcloud.com", true))

	oldTransport := referenceValidatorTransport
	oldSrcTransport := referenceValidatorSourceTransport
	t.Cleanup(func() {
		referenceValidatorTransport = oldTransport
		referenceValidatorSourceTransport = oldSrcTransport
	})
	mockTransport := validatorRoundTrip(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		if r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("Content-Length", "14")
			_, _ = io.WriteString(w, "original-video")
			return w.Result(), nil
		}
		require.Equal(t, http.MethodPut, r.Method)
		require.Equal(t, "beeftv-video-1234567890.cos.ap-guangzhou.myqcloud.com", r.URL.Host)
		require.Equal(t, "true", r.Header.Get("x-cos-forbid-overwrite"))
		require.Equal(t, "14", r.Header.Get("x-cos-meta-expected-bytes"))
		body, readErr := io.ReadAll(r.Body)
		require.NoError(t, readErr)
		require.Equal(t, "original-video", string(body))
		key := strings.TrimPrefix(r.URL.Path, "/")
		fake.mu.Lock()
		fake.objects[key] = memoryStoredObject{Body: body, ContentType: r.Header.Get("Content-Type")}
		fake.metadata[key] = map[string]string{"expected-bytes": r.Header.Get("x-cos-meta-expected-bytes")}
		fake.mu.Unlock()
		w.WriteHeader(http.StatusOK)
		return w.Result(), nil
	})
	referenceValidatorTransport = mockTransport
	referenceValidatorSourceTransport = mockTransport

	ring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x55), nil)
	require.NoError(t, err)
	prev := imageDelivery
	imageDelivery = newLegacyImageDelivery()
	imageDelivery.keyring = ring
	imageDelivery.domesticTransferURL = server.URL
	t.Cleanup(func() { imageDelivery = prev })

	key := common.COSPrimaryVideoPrefix + strings.Repeat("d", 32)
	size, err := store.TransferVideo(context.Background(), &model.VideoDelivery{
		ObjectKey: key,
		SourceURL: "https://1250000001.vod2.myqcloud.com/vod/result.mp4",
	})
	require.NoError(t, err)
	require.EqualValues(t, 14, size)

	// MPS staging transfer capability strictly validates mps-transient/v1/<32hex>-in.(mp4|mov) and mainland COS target hosts.
	validStageKey := "mps-transient/v1/" + strings.Repeat("a", 32) + "-in.mp4"
	require.True(t, validMPSStagingInputKey(validStageKey))
	require.False(t, validMPSStagingInputKey("mps-transient/v1/"+strings.Repeat("a", 32)+".mp4"))
	require.False(t, validMPSStagingInputKey(common.COSPrimaryVideoPrefix+strings.Repeat("a", 32)))
	require.True(t, validMPSStageTargetHost("beeftv-prod-1400000001.cos.ap-guangzhou.myqcloud.com"))
	require.False(t, validMPSStageTargetHost("beeftv-prod-1400000001.cos.ap-singapore.myqcloud.com"))
	require.False(t, validMPSStageTargetHost("evil.example.com"))
}

func TestReferenceValidatorUpstreamProxyRequiresExplicitHostAllowlist(t *testing.T) {
	t.Setenv("REFERENCE_VALIDATOR_PROXY_ALLOWED_HOSTS", "cdn.trusted-supplier.example,.allowed-media.example")
	require.True(t, isAllowedValidatorProxySourceURL("https://cdn.trusted-supplier.example/out.mp4"))
	require.True(t, isAllowedValidatorProxySourceURL("https://us.allowed-media.example/out.mp4"))
	require.False(t, isAllowedValidatorProxySourceURL("https://allowed-media.example/out.mp4"))
	require.False(t, isAllowedValidatorProxySourceURL("https://evil-rebinding.example/out.mp4"))

	// Prove that even when REFERENCE_VALIDATOR_UPSTREAM_PROXY is configured, an
	// unallowlisted source URL does NOT bypass referenceValidatorSourceTransport.
	oldLookup := validatorTransferLookupIP
	t.Cleanup(func() { validatorTransferLookupIP = oldLookup })
	validatorTransferLookupIP = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.IPv4(203, 0, 113, 9)}}, nil
	}
	proxyHit := atomic.Int32{}
	fakeProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHit.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(fakeProxy.Close)
	t.Setenv("REFERENCE_VALIDATOR_UPSTREAM_PROXY", fakeProxy.URL)
	t.Setenv("REFERENCE_VALIDATOR_PROXY_ALLOWED_HOSTS", "cdn.trusted-supplier.example")

	pinnedHit := atomic.Int32{}
	oldSrc := referenceValidatorSourceTransport
	t.Cleanup(func() { referenceValidatorSourceTransport = oldSrc })
	referenceValidatorSourceTransport = validatorRoundTrip(func(r *http.Request) (*http.Response, error) {
		pinnedHit.Add(1)
		return nil, fmt.Errorf("pinned transport intercepted %s", r.URL.Host)
	})

	keys, key := validatorTestKeys(t)
	handler, err := NewReferenceValidatorHandler(keys, "owned-1234567890.cos.ap-guangzhou.myqcloud.com")
	require.NoError(t, err)

	job := validatorCOSTransferJob{
		ObjectKey: validatorTestKey,
		SourceURL: "https://unallowlisted.example/file.png",
		TargetURL: "https://owned-1234567890.cos.ap-guangzhou.myqcloud.com/" + validatorTestKey + "?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Expires=300&X-Amz-Signature=ok&X-Amz-SignedHeaders=host%3Bx-cos-forbid-overwrite",
		ExpiresAt: time.Now().Add(time.Minute).Unix(),
	}
	body, err := common.Marshal(job)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "https://validator.example.invalid/internal/cos-image-transfer", bytes.NewReader(body))
	req.Header.Set("X-Transfer-Key-Id", "k1")
	req.Header.Set("X-Transfer-Signature", base64.RawURLEncoding.EncodeToString(referenceValidationMAC(key, "cos-image-transfer-v1", body)))
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	require.Equal(t, int32(0), proxyHit.Load(), "unallowlisted source URL must never route through unpinned proxy (status=%d body=%s)", w.Code, w.Body.String())
	require.Equal(t, int32(1), pinnedHit.Load(), "unallowlisted source URL must use pinned source transport (status=%d body=%s)", w.Code, w.Body.String())
}

func TestReferenceValidatorCOSTransferAbortsStalledSourceStream(t *testing.T) {
	oldLookup := validatorTransferLookupIP
	t.Cleanup(func() { validatorTransferLookupIP = oldLookup })
	validatorTransferLookupIP = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.IPv4(203, 0, 113, 9)}}, nil
	}

	origStall := validatorImageStallTimeout
	validatorImageStallTimeout = 80 * time.Millisecond
	t.Cleanup(func() { validatorImageStallTimeout = origStall })

	keys, key := validatorTestKeys(t)
	handler, err := NewReferenceValidatorHandler(keys, "owned-1234567890.cos.ap-guangzhou.myqcloud.com")
	require.NoError(t, err)

	makeRequest := func(sourceURL string) *http.Request {
		job := validatorCOSTransferJob{
			ObjectKey: validatorTestKey,
			SourceURL: sourceURL,
			TargetURL: "https://owned-1234567890.cos.ap-guangzhou.myqcloud.com/" + validatorTestKey + "?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Expires=300&X-Amz-Signature=ok&X-Amz-SignedHeaders=host%3Bx-cos-forbid-overwrite",
			ExpiresAt: time.Now().Add(time.Minute).Unix(),
		}
		body, mErr := common.Marshal(job)
		require.NoError(t, mErr)
		req := httptest.NewRequest(http.MethodPost, "https://validator.example.invalid/internal/cos-image-transfer", bytes.NewReader(body))
		req.Header.Set("X-Transfer-Key-Id", "k1")
		req.Header.Set("X-Transfer-Signature", base64.RawURLEncoding.EncodeToString(referenceValidationMAC(key, "cos-image-transfer-v1", body)))
		return req
	}

	// 1. Stalled source stream (sends 1 chunk then freezes) aborts promptly with source_read_timeout.
	oldSrc := referenceValidatorSourceTransport
	oldDst := referenceValidatorTransport
	t.Cleanup(func() {
		referenceValidatorSourceTransport = oldSrc
		referenceValidatorTransport = oldDst
	})

	referenceValidatorSourceTransport = validatorRoundTrip(func(r *http.Request) (*http.Response, error) {
		pr, pw := io.Pipe()
		go func() {
			defer pw.Close()
			_, _ = pw.Write([]byte("12345678"))
			<-r.Context().Done()
			_ = pw.CloseWithError(r.Context().Err())
		}()
		return &http.Response{
			StatusCode:    http.StatusOK,
			ContentLength: 64,
			Header:        http.Header{"Content-Type": []string{"image/png"}},
			Body:          pr,
		}, nil
	})
	referenceValidatorTransport = validatorRoundTrip(func(r *http.Request) (*http.Response, error) {
		_, readErr := io.Copy(io.Discard, r.Body)
		if readErr != nil {
			return nil, readErr
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(""))}, nil
	})

	started := time.Now()
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, makeRequest("https://stalled.example/file.png"))
	require.Equal(t, http.StatusBadGateway, w.Code)
	require.Contains(t, w.Body.String(), `"error":"source_read_timeout"`)
	require.Less(t, time.Since(started), 2*time.Second)

	// 2. Steady stream whose total duration exceeds stall timeout still succeeds because every read resets the watchdog.
	referenceValidatorSourceTransport = validatorRoundTrip(func(r *http.Request) (*http.Response, error) {
		pr, pw := io.Pipe()
		go func() {
			defer pw.Close()
			for i := 0; i < 6; i++ {
				select {
				case <-r.Context().Done():
					_ = pw.CloseWithError(r.Context().Err())
					return
				case <-time.After(25 * time.Millisecond):
				}
				if _, wErr := pw.Write([]byte("12345678")); wErr != nil {
					return
				}
			}
		}()
		return &http.Response{
			StatusCode:    http.StatusOK,
			ContentLength: 48,
			Header:        http.Header{"Content-Type": []string{"image/png"}},
			Body:          pr,
		}, nil
	})
	w2 := httptest.NewRecorder()
	handler.ServeHTTP(w2, makeRequest("https://steady.example/file.png"))
	require.Equal(t, http.StatusOK, w2.Code, w2.Body.String())
	require.Contains(t, w2.Body.String(), `"size":48`)

	// 3. Once 100% of source bytes are read, slow COS PUT finalization (> stallTimeout) must not trip source_read_timeout.
	referenceValidatorSourceTransport = validatorRoundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode:    http.StatusOK,
			ContentLength: 48,
			Header:        http.Header{"Content-Type": []string{"image/png"}},
			Body:          io.NopCloser(bytes.NewReader(bytes.Repeat([]byte("a"), 48))),
		}, nil
	})
	referenceValidatorTransport = validatorRoundTrip(func(r *http.Request) (*http.Response, error) {
		// Simulate net/http's ContentLength LimitReader stopping after exact size without calling Read again.
		_, readErr := io.Copy(io.Discard, io.LimitReader(r.Body, r.ContentLength))
		if readErr != nil {
			return nil, readErr
		}
		select {
		case <-r.Context().Done():
			return nil, r.Context().Err()
		case <-time.After(150 * time.Millisecond):
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	w3 := httptest.NewRecorder()
	handler.ServeHTTP(w3, makeRequest("https://slow-cos-commit.example/file.png"))
	require.Equal(t, http.StatusOK, w3.Code, w3.Body.String())
	require.Contains(t, w3.Body.String(), `"size":48`)
}

func TestReferenceValidatorToolVideoCompleteUsesExtendedTTLAndPublishes(t *testing.T) {
	store, api, signer := setupCOSObjectFixture(t)
	store.bucket = "owned-12345678"
	legacy, _, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	store.getPresigner = &validatorCOSSigner{signer}
	keys, key := validatorTestKeys(t)
	parent, _ := NewDeliveryKeyringForTest(testKeyMaterial(0x55), nil)
	delivery := *getImageDelivery()
	delivery.keyring = parent
	t.Cleanup(SetImageDeliveryForTest(&delivery))
	legacy.keyring = parent
	handler, err := NewReferenceValidatorHandler(keys, validatorTestHost)
	require.NoError(t, err)

	var seenExpires string
	var seenPurpose string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawBody, _ := io.ReadAll(r.Body)
		var reqJob referenceValidationRequest
		_ = common.Unmarshal(rawBody, &reqJob)
		seenPurpose = reqJob.Purpose
		if u, parseErr := url.Parse(reqJob.URL); parseErr == nil {
			seenExpires = u.Query().Get("X-Amz-Expires")
		}
		r.Body = io.NopCloser(bytes.NewReader(rawBody))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		w.Header().Set("X-Validator-Signature", base64.RawURLEncoding.EncodeToString(referenceValidationMAC(key, referenceValidatorReceiptDomain, rec.Body.Bytes())))
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	}))
	defer srv.Close()
	t.Setenv("REFERENCE_VALIDATOR_URL", srv.URL)
	old := referenceValidatorTransport
	referenceValidatorTransport = validatorRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == validatorTestHost {
			out, getErr := api.GetObject(r.Context(), &s3.GetObjectInput{Key: aws.String(strings.TrimPrefix(r.URL.Path, "/"))})
			require.NoError(t, getErr)
			defer out.Body.Close()
			data, readErr := io.ReadAll(out.Body)
			require.NoError(t, readErr)
			w := httptest.NewRecorder()
			http.ServeContent(w, r, "owned", time.Time{}, bytes.NewReader(data))
			return w.Result(), nil
		}
		return srv.Client().Transport.RoundTrip(r)
	})
	t.Cleanup(func() { referenceValidatorTransport = old })

	videoBytes, err := os.ReadFile("testdata/reference-4-seconds.mp4")
	require.NoError(t, err)
	session, err := CreateVideoReferenceUpload(context.Background(), 7, 9, VideoReferenceUploadRequest{
		Kind:    "video",
		Purpose: videoReferencePurposeMediaTool,
		Mime:    "video/mp4",
		Bytes:   int64(len(videoBytes)),
		SHA256:  sha256Hex(videoBytes),
	})
	require.NoError(t, err)
	ticket, err := decodeVideoReferenceTicket(legacy.keyring, session.Ticket)
	require.NoError(t, err)
	staging, err := BuildCOSObjectKey(ObjectKindTransientVideo, ticket.StagingID)
	require.NoError(t, err)
	_, err = api.PutObject(context.Background(), &s3.PutObjectInput{Key: aws.String(staging), Body: bytes.NewReader(videoBytes), ContentType: aws.String("video/mp4")})
	require.NoError(t, err)

	store.R2ObjectStore.api = &noAPIReferenceRead{api, t}
	res, completeErr := CompleteVideoReferenceUpload(context.Background(), 7, 9, session.Ticket)
	store.R2ObjectStore.api = api
	require.NoError(t, completeErr)
	require.Equal(t, videoReferencePurposeMediaTool, seenPurpose)
	require.Equal(t, "360", seenExpires)
	require.Equal(t, sha256Hex(videoBytes), res.SHA256)

	// ValidateOwnedReferenceVideoMaxBytes enforces model ceilings on owned COS/R2 URLs while skipping external URLs.
	require.NoError(t, ValidateOwnedReferenceVideoMaxBytes(context.Background(), "https://external.example.com/big.mp4", 10))
	require.NoError(t, ValidateOwnedReferenceVideoMaxBytes(context.Background(), res.URL, int64(len(videoBytes))))
	require.ErrorContains(t, ValidateOwnedReferenceVideoMaxBytes(context.Background(), res.URL, int64(len(videoBytes))-1), "exceeds")
}

func TestDecodeDataURLAndVideoContentSpoolBounds(t *testing.T) {
	// 1. decodeDataURLWithLimit rejects oversized base64 data URLs before decoding.
	small := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))
	got, mime, err := decodeDataURLWithLimit(small, 16)
	require.NoError(t, err)
	require.Equal(t, "video/mp4", mime)
	require.Len(t, got, 16)
	_, _, overErr := decodeDataURLWithLimit(small, 15)
	require.ErrorContains(t, overErr, "inline read limit")

	// 2. storeVideoTaskContent rejects when /tmp free headroom is below required margin
	//    (including conservative 2 GiB reservation for unknown/chunked ContentLength == -1).
	prevFree := videoContentSpoolFreeBytes
	t.Cleanup(func() { videoContentSpoolFreeBytes = prevFree })
	videoContentSpoolFreeBytes = func(string) (uint64, bool) { return 64 << 20, true }
	resp := &http.Response{
		StatusCode:    http.StatusOK,
		ContentLength: 1024,
		Header:        http.Header{"Content-Type": []string{"video/mp4"}},
		Body:          io.NopCloser(bytes.NewReader(make([]byte, 1024))),
	}
	_, err = storeVideoTaskContent(context.Background(), "transient/video/v1/"+strings.Repeat("a", 32), resp)
	require.ErrorContains(t, err, "disk space insufficient")

	videoContentSpoolFreeBytes = func(string) (uint64, bool) { return 1 << 30, true }
	unknownResp := &http.Response{
		StatusCode:    http.StatusOK,
		ContentLength: -1,
		Header:        http.Header{"Content-Type": []string{"video/mp4"}},
		Body:          io.NopCloser(bytes.NewReader(make([]byte, 1024))),
	}
	_, err = storeVideoTaskContent(context.Background(), "transient/video/v1/"+strings.Repeat("c", 32), unknownResp)
	require.ErrorContains(t, err, "disk space insufficient")

	// Non-domestic local_limit MPS staging error reflects the 200 MiB ceiling, not 1 GiB.
	require.Contains(t, FormatMPSStageError(true, &MPSStageError{Kind: "local_limit"}), "200 MiB")
	require.Contains(t, FormatMPSStageError(false, &MPSStageError{Kind: "local_limit"}), "200 MiB")

	// 3. storeVideoTaskContent respects the bounded 2-slot concurrency semaphore and ctx cancellation.
	videoContentSpoolSem <- struct{}{}
	videoContentSpoolSem <- struct{}{}
	t.Cleanup(func() { <-videoContentSpoolSem; <-videoContentSpoolSem })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err = storeVideoTaskContent(ctx, "transient/video/v1/"+strings.Repeat("b", 32), resp)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestReferenceValidatorInlineUploadExtendsServerReadTimeout(t *testing.T) {
	keys, key := validatorTestKeys(t)
	allowedHost := "owned-1234567890.cos.ap-guangzhou.myqcloud.com"
	handler, err := NewReferenceValidatorHandler(keys, allowedHost)
	require.NoError(t, err)

	payload := []byte("streaming-receipt-body-past-default-read-timeout")
	md := md5.Sum(payload)
	keyPath := "receipt/image/v1/cos-object/" + strings.Repeat("b", 32)

	oldTransport := referenceValidatorTransport
	var received []byte
	referenceValidatorTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var readErr error
		received, readErr = io.ReadAll(req.Body)
		require.NoError(t, readErr)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Etag": {fmt.Sprintf(`"%x"`, md)}},
			Body:       io.NopCloser(strings.NewReader("")),
		}, nil
	})
	t.Cleanup(func() { referenceValidatorTransport = oldTransport })

	srv := httptest.NewUnstartedServer(handler)
	srv.Config.ReadHeaderTimeout = 500 * time.Millisecond
	srv.Config.ReadTimeout = 100 * time.Millisecond
	srv.Start()
	t.Cleanup(srv.Close)

	meta, err := common.Marshal(validatorCOSInlineUploadJob{
		ObjectKey:   keyPath,
		TargetURL:   "https://" + allowedHost + "/" + keyPath + "?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Expires=300&X-Amz-Signature=ok",
		Size:        int64(len(payload)),
		ContentType: imageReceiptStorageType,
		ContentMD5:  base64.StdEncoding.EncodeToString(md[:]),
		ExpiresAt:   time.Now().Add(time.Minute).Unix(),
	})
	require.NoError(t, err)

	pr, pw := io.Pipe()
	go func() {
		half := len(payload) / 2
		_, _ = pw.Write(payload[:half])
		time.Sleep(250 * time.Millisecond) // Longer than srv.Config.ReadTimeout (100ms).
		_, _ = pw.Write(payload[half:])
		_ = pw.Close()
	}()

	req, err := http.NewRequest(http.MethodPost, srv.URL+"/internal/cos-receipt-upload", pr)
	require.NoError(t, err)
	req.ContentLength = int64(len(payload))
	req.Header.Set("Content-Type", imageReceiptStorageType)
	req.Header.Set("X-Transfer-Key-Id", "k1")
	req.Header.Set("X-Transfer-Metadata", base64.RawURLEncoding.EncodeToString(meta))
	req.Header.Set("X-Validator-Signature", base64.RawURLEncoding.EncodeToString(referenceValidationMAC(key, "cos-receipt-upload-v1", meta)))

	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", string(respBody))
	require.Equal(t, payload, received)
}

func TestReferenceValidatorCOSTransferAcceptsSVGAndGIF(t *testing.T) {
	oldLookup := validatorTransferLookupIP
	oldSrc := referenceValidatorSourceTransport
	oldDst := referenceValidatorTransport
	t.Cleanup(func() {
		validatorTransferLookupIP = oldLookup
		referenceValidatorSourceTransport = oldSrc
		referenceValidatorTransport = oldDst
	})
	validatorTransferLookupIP = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.IPv4(203, 0, 113, 9)}}, nil
	}

	keys, key := validatorTestKeys(t)
	allowedHost := "owned-1234567890.cos.ap-guangzhou.myqcloud.com"
	handler, err := NewReferenceValidatorHandler(keys, allowedHost)
	require.NoError(t, err)

	for _, tc := range []struct {
		name     string
		mime     string
		body     []byte
		wantCode int
	}{
		{name: "svg", mime: "image/svg+xml; charset=utf-8", body: []byte(`<svg xmlns="http://www.w3.org/2000/svg"><rect width="10" height="10"/></svg>`), wantCode: http.StatusOK},
		{name: "gif", mime: "image/gif", body: []byte("GIF89a-synthetic-stream"), wantCode: http.StatusOK},
		{name: "html_rejected", mime: "text/html", body: []byte("<html>nope</html>"), wantCode: http.StatusUnprocessableEntity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var putBody []byte
			var putMime string
			referenceValidatorSourceTransport = validatorRoundTrip(func(r *http.Request) (*http.Response, error) {
				require.Contains(t, r.Header.Get("Accept"), "image/svg+xml")
				require.Contains(t, r.Header.Get("Accept"), "image/gif")
				return &http.Response{
					StatusCode:    http.StatusOK,
					ContentLength: int64(len(tc.body)),
					Header:        http.Header{"Content-Type": []string{tc.mime}},
					Body:          io.NopCloser(bytes.NewReader(tc.body)),
				}, nil
			})
			referenceValidatorTransport = validatorRoundTrip(func(r *http.Request) (*http.Response, error) {
				putMime = r.Header.Get("Content-Type")
				putBody, _ = io.ReadAll(r.Body)
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(""))}, nil
			})

			job := validatorCOSTransferJob{
				ObjectKey: validatorTestKey,
				SourceURL: "https://1250000003.vod2.myqcloud.com/output/" + tc.name,
				TargetURL: "https://" + allowedHost + "/" + validatorTestKey + "?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Expires=300&X-Amz-Signature=ok&X-Amz-SignedHeaders=host%3Bx-cos-forbid-overwrite",
				ExpiresAt: time.Now().Add(time.Minute).Unix(),
			}
			rawJob, err := common.Marshal(job)
			require.NoError(t, err)
			req := httptest.NewRequest(http.MethodPost, "https://validator.example.invalid/internal/cos-image-transfer", bytes.NewReader(rawJob))
			req.Header.Set("X-Transfer-Key-Id", "k1")
			req.Header.Set("X-Transfer-Signature", base64.RawURLEncoding.EncodeToString(referenceValidationMAC(key, "cos-image-transfer-v1", rawJob)))
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			require.Equal(t, tc.wantCode, w.Code, "body=%s", w.Body.String())
			if tc.wantCode == http.StatusOK {
				require.Equal(t, tc.body, putBody)
				require.Equal(t, strings.Split(tc.mime, ";")[0], putMime)
			}
		})
	}
}
