package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/png"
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

func generatedImageTestJob(data []byte) referenceValidationRequest {
	job := validatorTestJob(data)
	job.Kind, job.UserID, job.TokenID, job.SHA256 = generatedImageValidationKind, 0, 0, ""
	return job
}

func generatedImageTestTransport(t *testing.T, transport validatorRoundTrip) {
	t.Helper()
	old := referenceValidatorTransport
	referenceValidatorTransport = validatorRoundTrip(func(r *http.Request) (*http.Response, error) {
		response, err := transport(r)
		if response != nil && r.URL.Host == validatorTestHost && response.Header.Get("ETag") == "" {
			response.Header.Set("ETag", `"immutable-test-object"`)
		}
		return response, err
	})
	t.Cleanup(func() { referenceValidatorTransport = old })
}

func TestGeneratedImageValidatorDecodesAndSignsCompleteDigest(t *testing.T) {
	keys, key := validatorTestKeys(t)
	handler, err := NewReferenceValidatorHandler(keys, validatorTestHost)
	require.NoError(t, err)
	webp, err := base64.StdEncoding.DecodeString("UklGRiIAAABXRUJQVlA4IBYAAAAwAQCdASoBAAEADsD+JaQAA3AAAAAA")
	require.NoError(t, err)
	var gifBuf bytes.Buffer
	require.NoError(t, gif.EncodeAll(&gifBuf, &gif.GIF{
		Image: []*image.Paletted{image.NewPaletted(image.Rect(0, 0, 2, 2), color.Palette{color.Black, color.White})},
		Delay: []int{10},
	}))
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 8 8"><rect width="8" height="8"/></svg>`)
	for _, tc := range []struct {
		mime      string
		data      []byte
		wantReads int
	}{
		{"image/png", tinyPNG(t), 2},
		{"image/jpeg", tinyJPEG(t), 2},
		{"image/webp", webp, 2},
		{"image/gif", gifBuf.Bytes(), 2},
		{"image/svg+xml", svg, 1},
	} {
		t.Run(tc.mime, func(t *testing.T) {
			job := generatedImageTestJob(tc.data)
			job.Mime = tc.mime
			reads := 0
			generatedImageTestTransport(t, func(r *http.Request) (*http.Response, error) {
				reads++
				require.Equal(t, job.URL, r.URL.String())
				require.Equal(t, http.MethodGet, r.Method)
				require.Empty(t, r.Header.Get("Range"), "complete object must be decoded and hashed")
				require.Equal(t, "identity", r.Header.Get("Accept-Encoding"))
				w := httptest.NewRecorder()
				w.Write(tc.data)
				return w.Result(), nil
			})
			req, body := validatorTestRequest(t, job, key)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			require.Equal(t, http.StatusOK, w.Code)
			require.Equal(t, tc.wantReads, reads)
			var receipt referenceValidationReceipt
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &receipt))
			require.Empty(t, receipt.Error)
			require.Equal(t, tc.mime, receipt.Mime)
			require.EqualValues(t, len(tc.data), receipt.Bytes)
			require.Equal(t, sha256Hex(tc.data), receipt.SHA256)
			require.Equal(t, sha256Hex(body), receipt.RequestSHA256)
			require.Equal(t, job.ExpiresAt, receipt.ExpiresAt)
			require.Equal(t, base64.RawURLEncoding.EncodeToString(referenceValidationMAC(key, referenceValidatorReceiptDomain, w.Body.Bytes())), w.Header().Get("X-Validator-Signature"))
		})
	}
}

func TestGeneratedImageValidatorRejectsClaimsAndAuthenticationBeforeRead(t *testing.T) {
	keys, key := validatorTestKeys(t)
	handler, err := NewReferenceValidatorHandler(keys, validatorTestHost)
	require.NoError(t, err)
	generatedImageTestTransport(t, func(*http.Request) (*http.Response, error) {
		t.Fatal("invalid claims must not fetch media")
		return nil, nil
	})
	for name, change := range map[string]func(*referenceValidationRequest){
		"zero bytes":        func(j *referenceValidationRequest) { j.Bytes = 0 },
		"oversize":          func(j *referenceValidationRequest) { j.Bytes = generatedImageValidationMaxBytes + 1 },
		"negative size":     func(j *referenceValidationRequest) { j.Bytes = -1 },
		"bad digest":        func(j *referenceValidationRequest) { j.SHA256 = "not-a-digest" },
		"uppercase hash":    func(j *referenceValidationRequest) { j.SHA256 = strings.Repeat("AB", 32) },
		"noncanonical mime": func(j *referenceValidationRequest) { j.Mime = "image/png; charset=utf-8" },
		"unsupported mime":  func(j *referenceValidationRequest) { j.Mime = "text/html" },
		"wrong purpose":     func(j *referenceValidationRequest) { j.Kind = "generated_video" },
		"customer identity": func(j *referenceValidationRequest) { j.UserID = 1 },
		"token identity":    func(j *referenceValidationRequest) { j.TokenID = 1 },
		"negative identity": func(j *referenceValidationRequest) { j.UserID = -1 },
		"wrong host":        func(j *referenceValidationRequest) { j.URL = strings.Replace(j.URL, "owned-", "other-", 1) },
		"host case":         func(j *referenceValidationRequest) { j.URL = strings.Replace(j.URL, "owned-", "OWNED-", 1) },
		"host trailing dot": func(j *referenceValidationRequest) { j.URL = strings.Replace(j.URL, ".com/", ".com./", 1) },
		"host port":         func(j *referenceValidationRequest) { j.URL = strings.Replace(j.URL, ".com/", ".com:443/", 1) },
		"wrong key binding": func(j *referenceValidationRequest) { j.Key = strings.Replace(j.Key, "01", "02", 1) },
		"wrong prefix": func(j *referenceValidationRequest) {
			j.Key = strings.Replace(j.Key, "/image/", "/video/", 1)
			j.URL = strings.Replace(j.URL, "/image/", "/video/", 1)
		},
		"artifact prefix": func(j *referenceValidationRequest) {
			j.Key = strings.Replace(j.Key, "transient/", "artifact/", 1)
			j.URL = strings.Replace(j.URL, "transient/", "artifact/", 1)
		},
		"R2 key": func(j *referenceValidationRequest) {
			j.Key = strings.Replace(j.Key, "cos-object/", "", 1)
			j.URL = strings.Replace(j.URL, "cos-object/", "", 1)
		},
		"escaped path": func(j *referenceValidationRequest) { j.URL = strings.Replace(j.URL, "/image/", "/%69mage/", 1) },
		"expired":      func(j *referenceValidationRequest) { j.ExpiresAt = time.Now().Unix() },
		"long expiry":  func(j *referenceValidationRequest) { j.ExpiresAt = time.Now().Add(16 * time.Minute).Unix() },
		"bad nonce":    func(j *referenceValidationRequest) { j.Nonce = "01" },
		"http":         func(j *referenceValidationRequest) { j.URL = strings.Replace(j.URL, "https:", "http:", 1) },
		"credentials":  func(j *referenceValidationRequest) { j.URL = strings.Replace(j.URL, "https://", "https://user@", 1) },
		"fragment":     func(j *referenceValidationRequest) { j.URL += "#fragment" },
		"unsigned URL": func(j *referenceValidationRequest) { j.URL = strings.Split(j.URL, "?")[0] },
		"long URL TTL": func(j *referenceValidationRequest) { j.URL = strings.Replace(j.URL, "Expires=120", "Expires=3600", 1) },
	} {
		t.Run(name, func(t *testing.T) {
			job := generatedImageTestJob(tinyPNG(t))
			change(&job)
			req, _ := validatorTestRequest(t, job, key)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			require.Equal(t, http.StatusBadRequest, w.Code)
		})
	}
	for _, mode := range []string{"missing signature", "parent key", "tampered body", "unknown key"} {
		t.Run(mode, func(t *testing.T) {
			req, raw := validatorTestRequest(t, generatedImageTestJob(tinyPNG(t)), key)
			switch mode {
			case "missing signature":
				req.Header.Del("X-Validator-Signature")
			case "parent key":
				req.Header.Set("X-Validator-Signature", base64.RawURLEncoding.EncodeToString(referenceValidationMAC(testKeyMaterial(0x55), referenceValidatorRequestDomain, raw)))
			case "tampered body":
				req.Body = io.NopCloser(bytes.NewReader(append(raw, ' ')))
			case "unknown key":
				req.Header.Set("X-Validator-Key-Id", "unknown")
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			require.Equal(t, http.StatusForbidden, w.Code)
		})
	}
}

func TestGeneratedImageValidatorRejectsInvalidCompleteObject(t *testing.T) {
	keys, key := validatorTestKeys(t)
	handler, err := NewReferenceValidatorHandler(keys, validatorTestHost)
	require.NoError(t, err)
	for _, mode := range []string{"hash", "short", "long", "not image", "truncated", "pixels", "mime", "redirect", "upstream error", "body error"} {
		t.Run(mode, func(t *testing.T) {
			data := tinyPNG(t)
			job := generatedImageTestJob(data)
			expectedError := "mismatch"
			switch mode {
			case "hash":
				job.SHA256 = strings.Repeat("00", 32)
			case "short":
				data = data[:len(data)-1]
			case "long":
				data = append(data, 0)
			case "not image":
				data = []byte("not an image")
				job.Bytes, expectedError = int64(len(data)), "format"
			case "truncated":
				data = data[:len(data)/2]
				job.Bytes, expectedError = int64(len(data)), "format"
			case "pixels":
				// Valid IHDR CRC but more than 32 Mi pixels: allocation must be rejected.
				binary.BigEndian.PutUint32(data[16:20], 32768)
				binary.BigEndian.PutUint32(data[20:24], 32768)
				binary.BigEndian.PutUint32(data[29:33], crc32.ChecksumIEEE(data[12:29]))
				expectedError = "format"
			case "mime":
				job.Mime = "image/jpeg"
			case "redirect", "upstream error", "body error":
				expectedError = "unavailable"
			}
			generatedImageTestTransport(t, func(r *http.Request) (*http.Response, error) {
				w := httptest.NewRecorder()
				if mode == "redirect" {
					w.Header().Set("Location", "https://other.example.invalid/image")
					w.WriteHeader(http.StatusFound)
				} else if mode == "upstream error" {
					w.WriteHeader(http.StatusForbidden)
				} else {
					w.Write(data)
				}
				response := w.Result()
				if mode == "body error" {
					response.Body = io.NopCloser(generatedImageErrorReader{})
				}
				return response, nil
			})
			req, _ := validatorTestRequest(t, job, key)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			require.Equal(t, http.StatusOK, w.Code)
			var receipt referenceValidationReceipt
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &receipt))
			require.Equal(t, expectedError, receipt.Error)
			require.Empty(t, receipt.Mime)
			require.Zero(t, receipt.Bytes)
			require.Empty(t, receipt.SHA256)
		})
	}
}

type generatedImageErrorReader struct{}

func (generatedImageErrorReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestGeneratedImageValidatorReceiptBindsNonceAndObject(t *testing.T) {
	_, key := validatorTestKeys(t)
	for _, mode := range []string{"ok", "unsigned", "tampered digest", "wrong nonce", "wrong object", "wrong purpose", "expired", "wrong size", "wrong mime", "missing hash", "wrong hash"} {
		t.Run(mode, func(t *testing.T) {
			data := tinyPNG(t)
			job := generatedImageTestJob(data)
			job.SHA256 = sha256Hex(data)
			_, body := validatorTestRequest(t, job, key)
			receipt := referenceValidationReceipt{RequestSHA256: sha256Hex(body), Mime: job.Mime, Bytes: job.Bytes, SHA256: job.SHA256, ExpiresAt: job.ExpiresAt}
			switch mode {
			case "wrong nonce":
				job.Nonce = strings.Repeat("02", 16)
			case "wrong object":
				job.Key = strings.Replace(job.Key, "01", "02", 1)
			case "wrong purpose":
				job.Kind = "image"
			case "expired":
				receipt.ExpiresAt = time.Now().Unix() - 1
			case "wrong size":
				receipt.Bytes++
			case "wrong mime":
				receipt.Mime = "image/jpeg"
			case "missing hash":
				receipt.SHA256 = ""
			case "wrong hash":
				receipt.SHA256 = strings.Repeat("ab", 32)
			}
			body, err := common.Marshal(job)
			require.NoError(t, err)
			generatedImageTestTransport(t, func(*http.Request) (*http.Response, error) {
				w := httptest.NewRecorder()
				raw, marshalErr := common.Marshal(receipt)
				require.NoError(t, marshalErr)
				if mode != "unsigned" {
					w.Header().Set("X-Validator-Signature", base64.RawURLEncoding.EncodeToString(referenceValidationMAC(key, referenceValidatorReceiptDomain, raw)))
				}
				if mode == "tampered digest" {
					receipt.SHA256 = strings.Repeat("cd", sha256.Size)
					raw, marshalErr = common.Marshal(receipt)
					require.NoError(t, marshalErr)
				}
				w.Write(raw)
				return w.Result(), nil
			})
			req, err := http.NewRequest(http.MethodPost, "https://validator.example.invalid/", bytes.NewReader(body))
			require.NoError(t, err)
			result, err := callGeneratedImageValidator(req, key, body)
			if mode == "ok" {
				require.NoError(t, err)
				require.Equal(t, GeneratedImageValidation{SizeBytes: job.Bytes, ContentType: job.Mime, SHA256Hex: job.SHA256}, result)
			} else {
				require.ErrorIs(t, err, errVideoReferenceUploadUnavailable)
				require.Zero(t, result)
			}
		})
	}
}

func TestInspectManagedImageNeverReadsMediaInAPI(t *testing.T) {
	store, api, signer := setupCOSObjectFixture(t)
	store.getPresigner = &validatorCOSSigner{signer}
	store.api = &noAPIReferenceRead{api, t}
	keys, _ := validatorTestKeys(t)
	parent, err := NewDeliveryKeyringForTest(testKeyMaterial(0x55), nil)
	require.NoError(t, err)
	t.Cleanup(SetImageDeliveryForTest(&ImageDelivery{keyring: parent}))
	handler, err := NewReferenceValidatorHandler(keys, validatorTestHost)
	require.NoError(t, err)
	for _, mode := range []string{"ok", "expected hash", "unavailable", "bad receipt", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			data := tinyPNG(t)
			reads := 0
			generatedImageTestTransport(t, func(r *http.Request) (*http.Response, error) {
				w := httptest.NewRecorder()
				if r.URL.Host == validatorTestHost {
					reads++
					w.Write(data)
				} else if mode == "unavailable" {
					w.WriteHeader(http.StatusServiceUnavailable)
				} else if mode == "bad receipt" {
					w.Write([]byte(`{"sha256":"untrusted"}`))
				} else {
					require.Equal(t, "validator.example.invalid", r.URL.Host)
					handler.ServeHTTP(w, r)
				}
				return w.Result(), nil
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if mode == "cancelled" {
				cancel()
			}
			expectedSHA := ""
			if mode == "expected hash" {
				expectedSHA = sha256Hex(data)
			}
			result, err := InspectManagedImage(ctx, store, validatorTestKey, int64(len(data)), "image/png", expectedSHA, "https://validator.example.invalid/validate")
			if mode == "ok" || mode == "expected hash" {
				require.NoError(t, err)
				require.Equal(t, GeneratedImageValidation{SizeBytes: int64(len(data)), ContentType: "image/png", SHA256Hex: sha256Hex(data)}, result)
				require.Equal(t, 2, reads)
			} else {
				require.Error(t, err)
				require.Zero(t, result)
				require.Zero(t, reads, "unavailable validator must not trigger a fallback")
			}
		})
	}
}

func TestGeneratedImagePurposeDoesNotRelaxReferenceRequirements(t *testing.T) {
	job := validatorTestJob(tinyPNG(t))
	require.True(t, validReferenceValidationRequest(job, validatorTestHost))
	for _, change := range []func(*referenceValidationRequest){
		func(j *referenceValidationRequest) { j.UserID = 0 },
		func(j *referenceValidationRequest) { j.TokenID = 0 },
		func(j *referenceValidationRequest) { j.SHA256 = "" },
	} {
		modified := job
		change(&modified)
		require.False(t, validReferenceValidationRequest(modified, validatorTestHost))
	}
	// Optional receipt fields leave the existing signed reference wire body unchanged.
	receipt := referenceValidationReceipt{RequestSHA256: "request", Mime: "image/png", ExpiresAt: 42}
	raw, err := common.Marshal(receipt)
	require.NoError(t, err)
	require.Equal(t, `{"request_sha256":"request","mime":"image/png","expires_at":42}`, string(raw))
	generated := generatedImageTestJob(tinyPNG(t))
	generated.Bytes = generatedImageValidationMaxBytes
	require.True(t, validReferenceValidationRequest(generated, validatorTestHost))
	generated.SHA256 = hex.EncodeToString(make([]byte, sha256.Size))
	require.True(t, validReferenceValidationRequest(generated, validatorTestHost))
}

func TestGeneratedImageValidatorStreamsLarge4KPNG(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 4096, 2160))
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 255
	}
	var encoded bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.NoCompression}
	require.NoError(t, encoder.Encode(&encoded, img))
	data := encoded.Bytes()
	require.Greater(t, len(data), 20<<20)
	keys, key := validatorTestKeys(t)
	handler, err := NewReferenceValidatorHandler(keys, validatorTestHost)
	require.NoError(t, err)
	for _, mode := range []string{"valid", "truncated", "digest"} {
		t.Run(mode, func(t *testing.T) {
			payload := data
			if mode == "truncated" {
				payload = data[:len(data)-16]
			}
			job := generatedImageTestJob(payload)
			job.URL = strings.Replace(job.URL, "Expires=120", "Expires=900", 1)
			job.ExpiresAt = time.Now().Add(899 * time.Second).Unix()
			job.SHA256 = sha256Hex(payload)
			if mode == "digest" {
				job.SHA256 = strings.Repeat("00", 32)
			}
			var streams []*generatedImageCountingBody
			generatedImageTestTransport(t, func(r *http.Request) (*http.Response, error) {
				if len(streams) == 0 {
					require.Empty(t, r.Header.Get("If-Match"))
				} else {
					require.Equal(t, `"immutable-test-object"`, r.Header.Get("If-Match"))
				}
				body := &generatedImageCountingBody{Reader: bytes.NewReader(payload)}
				streams = append(streams, body)
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: body, ContentLength: int64(len(payload))}, nil
			})
			req, _ := validatorTestRequest(t, job, key)
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, req)
			require.Equal(t, http.StatusOK, recorder.Code)
			var receipt referenceValidationReceipt
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &receipt))
			require.Len(t, streams, 2)
			require.Less(t, streams[0].readBytes, int64(128<<10), "header read must close without buffering the whole object")
			require.EqualValues(t, len(payload), streams[1].readBytes)
			for _, stream := range streams {
				require.True(t, stream.closed)
				require.LessOrEqual(t, stream.maxRead, 64<<10)
			}
			switch mode {
			case "valid":
				require.Empty(t, receipt.Error)
				require.EqualValues(t, len(data), receipt.Bytes)
				require.Equal(t, sha256Hex(data), receipt.SHA256)
			case "truncated":
				require.Equal(t, "format", receipt.Error)
			case "digest":
				require.Equal(t, "mismatch", receipt.Error)
			}
		})
	}
}

type generatedImageCountingBody struct {
	*bytes.Reader
	readBytes int64
	maxRead   int
	closed    bool
}

func (b *generatedImageCountingBody) Read(p []byte) (int, error) {
	if len(p) > b.maxRead {
		b.maxRead = len(p)
	}
	n, err := b.Reader.Read(p)
	b.readBytes += int64(n)
	return n, err
}
func (b *generatedImageCountingBody) Close() error { b.closed = true; return nil }

func TestGeneratedImageValidatorRejectsChangedETagBeforeDecode(t *testing.T) {
	keys, key := validatorTestKeys(t)
	handler, err := NewReferenceValidatorHandler(keys, validatorTestHost)
	require.NoError(t, err)
	calls := 0
	generatedImageTestTransport(t, func(r *http.Request) (*http.Response, error) {
		calls++
		recorder := httptest.NewRecorder()
		recorder.Header().Set("ETag", `"first"`)
		if calls == 2 {
			require.Equal(t, `"first"`, r.Header.Get("If-Match"))
			recorder.Header().Set("ETag", `"changed"`)
		}
		recorder.Write(tinyPNG(t))
		return recorder.Result(), nil
	})
	req, _ := validatorTestRequest(t, generatedImageTestJob(tinyPNG(t)), key)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	var receipt referenceValidationReceipt
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &receipt))
	require.Equal(t, "unavailable", receipt.Error)
	require.Equal(t, "etag_invalid", receipt.Failure.Code)
	require.Equal(t, 2, calls)
}

func TestGeneratedImageValidatorExpiryAndClientCompatibility(t *testing.T) {
	for _, ttl := range []string{"120", "900"} {
		job := generatedImageTestJob(tinyPNG(t))
		job.URL = strings.Replace(job.URL, "Expires=120", "Expires="+ttl, 1)
		if ttl == "900" {
			job.ExpiresAt = time.Now().Add(899 * time.Second).Unix()
		}
		require.True(t, validGeneratedImageValidationRequest(job, validatorTestHost))
	}
	require.Zero(t, referenceValidatorClientForKind(generatedImageValidationKind).Timeout)
	require.Zero(t, referenceValidatorClientForKind("image").Timeout)
	require.Equal(t, 110*time.Second, referenceValidatorClientForKind("video").Timeout)
	require.Equal(t, 110*time.Second, referenceValidatorClientForKind("audio").Timeout)
	require.Equal(t, 110*time.Second, referenceValidatorClient().Timeout)
	reference := validatorTestJob(tinyPNG(t))
	reference.URL = strings.Replace(reference.URL, "Expires=120", "Expires=900", 1)
	require.True(t, validReferenceValidationRequest(reference, validatorTestHost))
	reference.Kind, reference.Mime = "audio", "audio/wav"
	reference.Key = strings.Replace(reference.Key, "/image/", "/video/", 1)
	reference.URL = strings.Replace(reference.URL, "/image/", "/video/", 1)
	require.False(t, validReferenceValidationRequest(reference, validatorTestHost), "audio URLs retain their 120s contract")
}

func TestReferenceValidatorWaitsForSlotAndHonorsCancellation(t *testing.T) {
	for _, cancelWaiting := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelWaiting), func(t *testing.T) {
			keys, key := validatorTestKeys(t)
			handler, err := NewReferenceValidatorHandler(keys, validatorTestHost)
			require.NoError(t, err)
			release := make(chan struct{})
			entered := make(chan struct{}, 8)
			var gets atomic.Int32
			data := tinyPNG(t)
			generatedImageTestTransport(t, func(r *http.Request) (*http.Response, error) {
				gets.Add(1)
				entered <- struct{}{}
				select {
				case <-release:
				case <-r.Context().Done():
					return nil, r.Context().Err()
				}
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(data)), ContentLength: int64(len(data))}, nil
			})
			run := func(ctx context.Context) <-chan int {
				completed := make(chan int, 1)
				req, _ := validatorTestRequest(t, generatedImageTestJob(data), key)
				go func() {
					recorder := httptest.NewRecorder()
					handler.ServeHTTP(recorder, req.WithContext(ctx))
					completed <- recorder.Code
				}()
				return completed
			}
			first, second := run(context.Background()), run(context.Background())
			<-entered
			<-entered
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			third := run(ctx)
			select {
			case status := <-third:
				t.Fatalf("busy validator returned early: %d", status)
			case <-time.After(50 * time.Millisecond):
			}
			require.EqualValues(t, 2, gets.Load())
			if cancelWaiting {
				cancel()
				require.Equal(t, http.StatusRequestTimeout, <-third)
			}
			close(release)
			require.Equal(t, http.StatusOK, <-first)
			require.Equal(t, http.StatusOK, <-second)
			if !cancelWaiting {
				require.Equal(t, http.StatusOK, <-third)
				require.EqualValues(t, 6, gets.Load())
			} else {
				require.EqualValues(t, 4, gets.Load())
			}
		})
	}
}

func TestGeneratedImageValidationCanFinishAfterStartCapabilityExpires(t *testing.T) {
	keys, key := validatorTestKeys(t)
	handler, err := NewReferenceValidatorHandler(keys, validatorTestHost)
	require.NoError(t, err)
	data := tinyPNG(t)
	job := generatedImageTestJob(data)
	job.ExpiresAt = time.Now().Add(2 * time.Second).Unix()
	first := true
	generatedImageTestTransport(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == validatorTestHost {
			_, hasDeadline := r.Context().Deadline()
			require.False(t, hasDeadline, "generated execution must follow caller context, not capability expiry")
			if first {
				first = false
				timer := time.NewTimer(time.Until(time.Unix(job.ExpiresAt, 0)) + 20*time.Millisecond)
				defer timer.Stop()
				select {
				case <-timer.C:
				case <-r.Context().Done():
					return nil, r.Context().Err()
				}
			}
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(data)), ContentLength: int64(len(data))}, nil
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, r)
		return recorder.Result(), nil
	})
	request, raw := validatorTestRequest(t, job, key)
	request.URL.Scheme, request.URL.Host = "https", "validator.example.invalid"
	request.RequestURI = ""
	result, err := callGeneratedImageValidator(request, key, raw)
	require.NoError(t, err)
	require.EqualValues(t, len(data), result.SizeBytes)
	require.Equal(t, sha256Hex(data), result.SHA256Hex)
	require.GreaterOrEqual(t, time.Now().Unix(), job.ExpiresAt)
	// The same expired start capability cannot initiate another source read.
	replay, _ := validatorTestRequest(t, job, key)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, replay)
	require.Equal(t, http.StatusBadRequest, recorder.Code)
}

func TestGeneratedImageSourceRequiresStrongETag(t *testing.T) {
	for _, etag := range []string{"", "unquoted", `W/"weak"`} {
		t.Run(etag, func(t *testing.T) {
			data := tinyPNG(t)
			stream := &generatedImageCountingBody{Reader: bytes.NewReader(data)}
			source := &referenceCapabilitySource{url: "https://" + validatorTestHost + "/" + validatorTestKey, size: int64(len(data)), client: &http.Client{Transport: validatorRoundTrip(func(*http.Request) (*http.Response, error) {
				header := make(http.Header)
				header.Set("ETag", etag)
				return &http.Response{StatusCode: http.StatusOK, Header: header, Body: stream, ContentLength: int64(len(data))}, nil
			})}}
			_, err := inspectGeneratedImageSource(context.Background(), source, generatedImageTestJob(data))
			require.Error(t, err)
			require.Equal(t, "etag_invalid", source.failure.Code)
			require.Zero(t, stream.readBytes)
			require.True(t, stream.closed)
		})
	}
}

func TestGeneratedImageValidatorRejectsVirtualFiveGiBTIFFBeforeReadAhead(t *testing.T) {
	keys, key := validatorTestKeys(t)
	handler, err := NewReferenceValidatorHandler(keys, validatorTestHost)
	require.NoError(t, err)
	job := generatedImageTestJob(tinyPNG(t))
	job.Bytes = MaxGeneratedImageBytes
	body := &generatedImageVirtualTIFFBody{prefix: bytes.NewReader([]byte{'I', 'I', 42, 0, 0, 0, 0, 0xff})}
	calls := 0
	generatedImageTestTransport(t, func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: body, ContentLength: MaxGeneratedImageBytes}, nil
	})
	request, _ := validatorTestRequest(t, job, key)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	var receipt referenceValidationReceipt
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &receipt))
	require.Equal(t, 1, calls)
	require.LessOrEqual(t, body.readBytes, int64(32))
	require.True(t, body.closed)
	require.Equal(t, "format", receipt.Error)
}

type generatedImageVirtualTIFFBody struct {
	prefix    *bytes.Reader
	readBytes int64
	closed    bool
}

func (r *generatedImageVirtualTIFFBody) Read(p []byte) (int, error) {
	// Keep this regression safe against the old buggy decoder too: it must fail
	// the byte-count assertion rather than really buffering a multi-GiB prefix.
	if r.readBytes >= 128<<10 {
		return 0, io.ErrUnexpectedEOF
	}
	limit := min(len(p), int((128<<10)-r.readBytes))
	n, _ := r.prefix.Read(p[:limit])
	clear(p[n:limit])
	r.readBytes += int64(limit)
	return limit, nil
}
func (r *generatedImageVirtualTIFFBody) Close() error { r.closed = true; return nil }
