package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/require"
)

type importMemoryS3 struct {
	mu          sync.Mutex
	objects     map[string][]byte
	contentType map[string]string
	copyCalls   int
	deleted     []string
}

func newImportMemoryS3() *importMemoryS3 {
	return &importMemoryS3{
		objects:     map[string][]byte{},
		contentType: map[string]string{},
	}
}

func (m *importMemoryS3) HeadObject(_ context.Context, in *s3.HeadObjectInput, _ ...func(*s3.Options)) (*s3.HeadObjectOutput, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := aws.ToString(in.Key)
	data, ok := m.objects[key]
	if !ok {
		return nil, &types.NotFound{}
	}
	ct := m.contentType[key]
	return &s3.HeadObjectOutput{ContentLength: aws.Int64(int64(len(data))), ContentType: aws.String(ct)}, nil
}

func (m *importMemoryS3) DeleteObject(_ context.Context, in *s3.DeleteObjectInput, _ ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := aws.ToString(in.Key)
	delete(m.objects, key)
	delete(m.contentType, key)
	m.deleted = append(m.deleted, key)
	return &s3.DeleteObjectOutput{}, nil
}

func (m *importMemoryS3) CopyObject(_ context.Context, in *s3.CopyObjectInput, _ ...func(*s3.Options)) (*s3.CopyObjectOutput, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.copyCalls++
	src := aws.ToString(in.CopySource)
	if idx := strings.IndexByte(src, '/'); idx >= 0 {
		src = src[idx+1:]
	}
	data, ok := m.objects[src]
	if !ok {
		return nil, &types.NoSuchKey{}
	}
	dst := aws.ToString(in.Key)
	if _, exists := m.objects[dst]; exists {
		return nil, &smithy.GenericAPIError{Code: "PreconditionFailed", Message: "object already exists"}
	}
	copied := make([]byte, len(data))
	copy(copied, data)
	m.objects[dst] = copied
	m.contentType[dst] = aws.ToString(in.ContentType)
	return &s3.CopyObjectOutput{}, nil
}

type importFakePresigner struct {
	host string
}

func (p *importFakePresigner) PresignPutObject(_ context.Context, in *s3.PutObjectInput, _ ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error) {
	key := aws.ToString(in.Key)
	u := "https://" + p.host + "/" + key + "?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Expires=600&X-Amz-Signature=deadbeef&X-Amz-SignedHeaders=host%3Bx-cos-forbid-overwrite"
	return &v4.PresignedHTTPRequest{
		URL:    u,
		Method: http.MethodPut,
		SignedHeader: http.Header{
			"x-cos-forbid-overwrite": {"true"},
		},
	}, nil
}

func (p *importFakePresigner) PresignGetObject(_ context.Context, in *s3.GetObjectInput, _ ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error) {
	key := aws.ToString(in.Key)
	u := "https://" + p.host + "/" + key + "?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Expires=600&X-Amz-Signature=feedbeef&X-Amz-SignedHeaders=host"
	return &v4.PresignedHTTPRequest{URL: u, Method: http.MethodGet}, nil
}

type testRTFunc func(*http.Request) (*http.Response, error)

func (f testRTFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func setupImportTestEnv(t *testing.T, quotaBytes, maxBlobBytes int64) (*importMemoryS3, *COSCloudSyncStore, *COSObjectStore, *httptest.Server, *atomic.Int32) {
	t.Helper()
	db := setupCloudSyncServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.BeefTVMediaJob{}))

	const syncHost = "sync-test-1250000000.cos.ap-guangzhou.myqcloud.com"
	const objHost = "obj-test-1250000000.cos.ap-guangzhou.myqcloud.com"
	parentKey := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x42}, 32))
	keyring, err := parseDeliveryKeyring("k1=" + parentKey)
	require.NoError(t, err)
	derivedKeys, err := DeriveReferenceValidatorKeys("k1=" + parentKey)
	require.NoError(t, err)

	prevDelivery := imageDelivery
	imageDelivery = &ImageDelivery{keyring: keyring}
	t.Cleanup(func() { imageDelivery = prevDelivery })

	s3Mem := newImportMemoryS3()
	syncStore := NewCOSCloudSyncStoreWithClients(s3Mem, &importFakePresigner{host: syncHost}, "sync-test-1250000000", maxBlobBytes)
	syncStore.region = "ap-guangzhou"

	objCDN, err := newCOSCDNSigner("https://cdn-media.beeftv.cn", "SecretCDNKey2026ForTencentTypeD1", []string{"transient/"}, 900)
	require.NoError(t, err)
	objStore := &COSObjectStore{
		R2ObjectStore: &R2ObjectStore{bucket: "obj-test-1250000000"},
		getPresigner:  &importFakePresigner{host: objHost},
		region:        "ap-guangzhou",
		cdn:           objCDN,
	}
	restoreObj := SetCOSObjectStoreForTest(objStore)
	t.Cleanup(restoreObj)

	restoreSync := SetCloudSyncStoreForTest(syncStore, &CloudSyncConfig{
		AccessMode:                  CloudSyncAccessModeOpen,
		DefaultQuotaBytes:           quotaBytes,
		DefaultMonthlyDownloadBytes: DefaultCloudSyncMonthlyDownloadBytes,
		MaxBlobBytes:                maxBlobBytes,
	})
	t.Cleanup(restoreSync)

	valHandler, err := NewReferenceValidatorHandler(derivedKeys, syncHost)
	require.NoError(t, err)
	valCalls := &atomic.Int32{}
	valSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		valCalls.Add(1)
		valHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(valSrv.Close)

	t.Setenv("REFERENCE_VALIDATOR_URL", "https://validator.internal.test")
	t.Setenv("R2_DELIVERY_BASE_URL", "https://media.beeftv.app")

	// Route validator RPC + COS GET/PUT directly in-memory without touching real networks.
	prevValRT := referenceValidatorTransport
	prevSrcRT := referenceValidatorSourceTransport
	prevImportSrcRT := cloudSyncImportSourceTransport
	prevLookup := validatorTransferLookupIP
	t.Cleanup(func() {
		referenceValidatorTransport = prevValRT
		referenceValidatorSourceTransport = prevSrcRT
		cloudSyncImportSourceTransport = prevImportSrcRT
		validatorTransferLookupIP = prevLookup
	})

	// Simulate Guangzhou ECS VPC DNS resolving *.cos.ap-guangzhou.myqcloud.com to 169.254.0.47.
	validatorTransferLookupIP = func(_ context.Context, _ string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("169.254.0.47")}}, nil
	}

	inMemRT := testRTFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Hostname() {
		case "validator.internal.test":
			rec := httptest.NewRecorder()
			valSrv.Config.Handler.ServeHTTP(rec, req)
			return rec.Result(), nil
		case syncHost, objHost:
			key := strings.TrimPrefix(req.URL.EscapedPath(), "/")
			if req.Method == http.MethodGet {
				s3Mem.mu.Lock()
				data, ok := s3Mem.objects[key]
				ct := s3Mem.contentType[key]
				s3Mem.mu.Unlock()
				if !ok {
					return &http.Response{StatusCode: http.StatusNotFound, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}, nil
				}
				h := make(http.Header)
				h.Set("Content-Type", ct)
				h.Set("Content-Length", strconv.Itoa(len(data)))
				return &http.Response{StatusCode: http.StatusOK, Header: h, ContentLength: int64(len(data)), Body: io.NopCloser(bytes.NewReader(data))}, nil
			}
			if req.Method == http.MethodPut {
				body, _ := io.ReadAll(req.Body)
				s3Mem.mu.Lock()
				s3Mem.objects[key] = body
				s3Mem.contentType[key] = req.Header.Get("Content-Type")
				s3Mem.mu.Unlock()
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}, nil
			}
		case "domestic-src-1250000000.cos.ap-guangzhou.myqcloud.com":
			pngBytes := makeTestPNG(t, 12, 8)
			h := make(http.Header)
			h.Set("Content-Type", "image/png")
			h.Set("Content-Length", strconv.Itoa(len(pngBytes)))
			return &http.Response{StatusCode: http.StatusOK, Header: h, ContentLength: int64(len(pngBytes)), Body: io.NopCloser(bytes.NewReader(pngBytes))}, nil
		case "evil-redirect-1250000000.cos.ap-guangzhou.myqcloud.com":
			h := make(http.Header)
			h.Set("Location", "https://overseas.example.com/steal.png")
			return &http.Response{StatusCode: http.StatusFound, Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
		case "evil-internal-redirect-1250000000.cos.ap-guangzhou.myqcloud.com":
			h := make(http.Header)
			h.Set("Location", "https://"+syncHost+"/sync/blobs/v1/u1/aa/bb")
			return &http.Response{StatusCode: http.StatusFound, Header: h, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		return &http.Response{StatusCode: http.StatusBadGateway, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	referenceValidatorTransport = inMemRT
	referenceValidatorSourceTransport = inMemRT
	cloudSyncImportSourceTransport = inMemRT

	return s3Mem, syncStore, objStore, valSrv, valCalls
}

func TestCloudSyncImportMPSOutputAndIsolation(t *testing.T) {
	s3Mem, _, _, _, _ := setupImportTestEnv(t, 10<<20, 5<<20)

	userA := &model.User{Id: 101, Username: "alice", AffCode: "aff101", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	userB := &model.User{Id: 102, Username: "bob", AffCode: "aff102", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(userA).Error)
	require.NoError(t, model.DB.Create(userB).Error)

	pngBytes := makeTestPNG(t, 16, 12)
	sum := sha256.Sum256(pngBytes)
	wantSHA := hex.EncodeToString(sum[:])

	outKey := "sync/mps-out/v1/u101/mjob_abc123/render.png"
	s3Mem.objects[outKey] = pngBytes
	s3Mem.contentType[outKey] = "image/png"
	outsJSON, _ := json.Marshal([]BeefTVMediaOutputBlob{{ObjectKey: outKey, SizeBytes: int64(len(pngBytes)), MimeType: "image/png"}})
	job := &model.BeefTVMediaJob{
		PublicID:        "mjob_abc123",
		UserID:          userA.Id,
		ScopeType:       model.BeefTVMediaScopePersonal,
		ScopeID:         userA.Id,
		Operation:       model.BeefTVMediaOpCompose,
		Status:          model.BeefTVMediaStatusSucceeded,
		OutputBlobsJSON: string(outsJSON),
	}
	require.NoError(t, model.DB.Create(job).Error)

	// Cross-user isolation: userB cannot import userA's MPS output.
	_, err := ImportCloudSyncBlobForSpace(context.Background(), userB.Id, "", CloudSyncBlobImportRequest{
		SourceType: CloudSyncImportSourceMPSOutput,
		JobID:      job.PublicID,
		ObjectKey:  outKey,
	})
	require.Error(t, err)
	var syncErr *CloudSyncError
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusNotFound, syncErr.HTTPStatus)

	// Happy path: inspects via validator + copies into sync/blobs/v1/u101/...
	resp, err := ImportCloudSyncBlobForSpace(context.Background(), userA.Id, "", CloudSyncBlobImportRequest{
		SourceType: CloudSyncImportSourceMPSOutput,
		JobID:      job.PublicID,
		ObjectKey:  outKey,
		MediaType:  "image",
		FileName:   "render.png",
	})
	require.NoError(t, err)
	require.Equal(t, wantSHA, resp.SHA256)
	require.Equal(t, int64(len(pngBytes)), resp.SizeBytes)
	require.Equal(t, "image/png", resp.MimeType)
	require.Equal(t, 16, resp.Width)
	require.Equal(t, 12, resp.Height)
	require.False(t, resp.Reused)
	require.Equal(t, 1, s3Mem.copyCalls)

	// Repeat call hits fast-path dedup with 0 additional COS copy.
	resp2, err := ImportCloudSyncBlobForSpace(context.Background(), userA.Id, "", CloudSyncBlobImportRequest{
		SourceType: CloudSyncImportSourceMPSOutput,
		JobID:      job.PublicID,
		ObjectKey:  outKey,
	})
	require.NoError(t, err)
	require.True(t, resp2.Reused)
	require.Equal(t, 1, s3Mem.copyCalls)
}

func TestCloudSyncImportRemoteURLTiersAndCleanup(t *testing.T) {
	s3Mem, _, objStore, _, valCalls := setupImportTestEnv(t, 10<<20, 5<<20)

	user := &model.User{Id: 201, Username: "carol", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(user).Error)

	pngBytes := makeTestPNG(t, 20, 10)
	sum := sha256.Sum256(pngBytes)
	wantSHA := hex.EncodeToString(sum[:])

	objID := bytes.Repeat([]byte{0xab}, 16)
	objKey, err := BuildCOSObjectKey(ObjectKindTransientImage, objID)
	require.NoError(t, err)
	s3Mem.objects[objKey] = pngBytes
	s3Mem.contentType[objKey] = "image/png"

	// Tier 1a: signed CDN Type D URL -> rewritten to internal COS GET -> copied -> temp cleaned up.
	cdnURL, matched, err := objStore.cdn.Sign(objKey, 10*time.Minute)
	require.NoError(t, err)
	require.True(t, matched)
	resp, err := ImportCloudSyncBlobForSpace(context.Background(), user.Id, "", CloudSyncBlobImportRequest{
		SourceType: CloudSyncImportSourceRemoteURL,
		SourceURL:  cdnURL,
		MediaType:  "image",
	})
	require.NoError(t, err)
	require.Equal(t, wantSHA, resp.SHA256)
	require.Equal(t, 20, resp.Width)
	require.Equal(t, 10, resp.Height)
	for k := range s3Mem.objects {
		require.False(t, strings.HasPrefix(k, "sync/import-tmp/"), "temp key leaked: %s", k)
	}

	// Tier 1c: /v1/images/proxy?t=v2... -> verified & rewritten to internal COS GET.
	proxyToken, err := EncodeProxyV2Token(getImageDelivery().keyring, ProxyV2Claims{
		Namespace:    deliveryNamespaceGPTImage,
		Kind:         ObjectKindTransientImage,
		ObjectID:     objID,
		COS:          true,
		DigestPrefix: []byte{1, 2, 3, 4, 5, 6, 7, 8},
		Expiry:       time.Now().Add(10 * time.Minute),
	})
	require.NoError(t, err)
	respProxy, err := ImportCloudSyncBlobForSpace(context.Background(), user.Id, "", CloudSyncBlobImportRequest{
		SourceType: CloudSyncImportSourceRemoteURL,
		SourceURL:  "https://beeftv.cn/v1/images/proxy?t=" + url.QueryEscape(proxyToken),
	})
	require.NoError(t, err)
	require.True(t, respProxy.Reused)

	// Tier 3: overseas unmanaged URL returns 422 without hitting validator.
	callsBefore := valCalls.Load()
	_, err = ImportCloudSyncBlobForSpace(context.Background(), user.Id, "", CloudSyncBlobImportRequest{
		SourceType: CloudSyncImportSourceRemoteURL,
		SourceURL:  "https://cdn.openai.com/generated/foo.png",
	})
	require.Error(t, err)
	var syncErr *CloudSyncError
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusUnprocessableEntity, syncErr.HTTPStatus)
	require.Equal(t, "sync_import_source_unsupported", syncErr.Code)
	require.Equal(t, callsBefore, valCalls.Load())

	// Tier 3: arbitrary .cn host (which could resolve overseas) is refused without calling validator.
	_, err = ImportCloudSyncBlobForSpace(context.Background(), user.Id, "", CloudSyncBlobImportRequest{
		SourceType: CloudSyncImportSourceRemoteURL,
		SourceURL:  "https://arbitrary-user-domain.cn/file.png",
	})
	require.Error(t, err)
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusUnprocessableEntity, syncErr.HTTPStatus)
	require.Equal(t, "sync_import_source_unsupported", syncErr.Code)
	require.Equal(t, callsBefore, valCalls.Load())

	// Tier 2 redirect guard: Guangzhou COS host redirecting to overseas host is rejected.
	_, err = ImportCloudSyncBlobForSpace(context.Background(), user.Id, "", CloudSyncBlobImportRequest{
		SourceType: CloudSyncImportSourceRemoteURL,
		SourceURL:  "https://evil-redirect-1250000000.cos.ap-guangzhou.myqcloud.com/start.png",
	})
	require.Error(t, err)
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusUnprocessableEntity, syncErr.HTTPStatus)

	// Tier 2 redirect guard: external Guangzhou COS host redirecting into our internal COS host is rejected.
	_, err = ImportCloudSyncBlobForSpace(context.Background(), user.Id, "", CloudSyncBlobImportRequest{
		SourceType: CloudSyncImportSourceRemoteURL,
		SourceURL:  "https://evil-internal-redirect-1250000000.cos.ap-guangzhou.myqcloud.com/start.png",
	})
	require.Error(t, err)
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusUnprocessableEntity, syncErr.HTTPStatus)
}

func TestCloudSyncImportMPSSubtitleOutput(t *testing.T) {
	s3Mem, _, _, _, _ := setupImportTestEnv(t, 10<<20, 5<<20)
	user := &model.User{Id: 401, Username: "eve", AffCode: "aff401", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(user).Error)

	srtBytes := []byte("1\n00:00:00,000 --> 00:00:02,000\nHello world\n")
	outKey := "sync/mps-out/v1/u401/mjob_srt1/transcript.srt"
	s3Mem.objects[outKey] = srtBytes
	s3Mem.contentType[outKey] = "application/x-subrip"
	outsJSON, _ := json.Marshal([]BeefTVMediaOutputBlob{{ObjectKey: outKey, SizeBytes: int64(len(srtBytes)), MimeType: "application/x-subrip"}})
	job := &model.BeefTVMediaJob{
		PublicID:        "mjob_srt1",
		UserID:          user.Id,
		ScopeType:       model.BeefTVMediaScopePersonal,
		ScopeID:         user.Id,
		Operation:       model.BeefTVMediaOpTranscribe,
		Status:          model.BeefTVMediaStatusSucceeded,
		OutputBlobsJSON: string(outsJSON),
	}
	require.NoError(t, model.DB.Create(job).Error)

	resp, err := ImportCloudSyncBlobForSpace(context.Background(), user.Id, "", CloudSyncBlobImportRequest{
		SourceType: CloudSyncImportSourceMPSOutput,
		JobID:      job.PublicID,
		ObjectKey:  outKey,
		FileName:   "transcript.srt",
	})
	require.NoError(t, err)
	require.Equal(t, "application/x-subrip", resp.MimeType)
	require.Equal(t, int64(len(srtBytes)), resp.SizeBytes)
}

func TestCloudSyncImportQuotaCleanup(t *testing.T) {
	// Quota smaller than PNG (nonzero headroom=10) rejects on Content-Length headers before any COS PUT or copy.
	s3Mem, _, _, _, _ := setupImportTestEnv(t, 10, 5<<20)
	prevValRT := referenceValidatorTransport
	var putCalls atomic.Int32
	referenceValidatorTransport = testRTFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPut {
			putCalls.Add(1)
		}
		return prevValRT.RoundTrip(req)
	})
	t.Cleanup(func() { referenceValidatorTransport = prevValRT })

	user := &model.User{Id: 301, Username: "dave", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(user).Error)

	_, err := ImportCloudSyncBlobForSpace(context.Background(), user.Id, "", CloudSyncBlobImportRequest{
		SourceType: CloudSyncImportSourceRemoteURL,
		SourceURL:  "https://domestic-src-1250000000.cos.ap-guangzhou.myqcloud.com/tiny.png",
		MediaType:  "image",
	})
	require.Error(t, err)
	var syncErr *CloudSyncError
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusRequestEntityTooLarge, syncErr.HTTPStatus)
	require.Equal(t, int32(0), putCalls.Load(), "oversized remote_url must abort on Content-Length before COS PUT")
	for k := range s3Mem.objects {
		require.False(t, strings.HasPrefix(k, "sync/blobs/"), "orphan blob leaked: %s", k)
		require.False(t, strings.HasPrefix(k, "sync/import-tmp/"), "orphan temp leaked: %s", k)
	}
}

func TestCloudSyncImportZeroQuotaPreflightRejectsBeforeValidator(t *testing.T) {
	s3Mem, _, _, _, valCalls := setupImportTestEnv(t, 10, 5<<20)
	user := &model.User{Id: 302, Username: "frank", AffCode: "aff302", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(user).Error)
	// Fill remaining quota with an active 10-byte pending reservation.
	require.NoError(t, model.DB.Create(&model.CloudSyncBlob{
		TeamID:         0,
		UserID:         user.Id,
		UploaderUserID: user.Id,
		SHA256:         strings.Repeat("a", 64),
		ObjectKey:      "sync/blobs/v1/u302/aa/" + strings.Repeat("a", 64),
		SizeBytes:      10,
		MimeType:       "image/png",
		Status:         model.CloudSyncBlobStatusPending,
		CreatedAt:      cloudSyncNow().Unix(),
	}).Error)

	pngBytes := makeTestPNG(t, 16, 12)
	outKey := "sync/mps-out/v1/u302/mjob_zero/render.png"
	s3Mem.objects[outKey] = pngBytes
	s3Mem.contentType[outKey] = "image/png"
	outsJSON, _ := json.Marshal([]BeefTVMediaOutputBlob{{ObjectKey: outKey, SizeBytes: int64(len(pngBytes)), MimeType: "image/png"}})
	job := &model.BeefTVMediaJob{
		PublicID:        "mjob_zero",
		UserID:          user.Id,
		ScopeType:       model.BeefTVMediaScopePersonal,
		ScopeID:         user.Id,
		Operation:       model.BeefTVMediaOpCompose,
		Status:          model.BeefTVMediaStatusSucceeded,
		OutputBlobsJSON: string(outsJSON),
	}
	require.NoError(t, model.DB.Create(job).Error)

	callsBefore := valCalls.Load()
	_, err := ImportCloudSyncBlobForSpace(context.Background(), user.Id, "", CloudSyncBlobImportRequest{
		SourceType: CloudSyncImportSourceMPSOutput,
		JobID:      job.PublicID,
		ObjectKey:  outKey,
		MediaType:  "image",
	})
	require.Error(t, err)
	var syncErr *CloudSyncError
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusRequestEntityTooLarge, syncErr.HTTPStatus)
	require.Equal(t, callsBefore, valCalls.Load(), "zero-remaining-quota non-matching mps_output must be rejected before calling validator")
}

func TestCloudSyncImportIdempotentAndPendingRetryAtFullQuota(t *testing.T) {
	pngBytes := makeTestPNG(t, 10, 10)
	sum := sha256.Sum256(pngBytes)
	wantSHA := hex.EncodeToString(sum[:])

	// (a) Full quota == len(pngBytes): initial import succeeds, duplicate re-import returns Reused=true.
	s3Mem, _, _, _, valCalls := setupImportTestEnv(t, int64(len(pngBytes)), 5<<20)
	user := &model.User{Id: 303, Username: "grace", AffCode: "aff303", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(user).Error)

	outKey := "sync/mps-out/v1/u303/mjob_full/render.png"
	s3Mem.objects[outKey] = pngBytes
	s3Mem.contentType[outKey] = "image/png"
	outsJSON, _ := json.Marshal([]BeefTVMediaOutputBlob{{ObjectKey: outKey, SizeBytes: int64(len(pngBytes)), MimeType: "image/png"}})
	job := &model.BeefTVMediaJob{
		PublicID:        "mjob_full",
		UserID:          user.Id,
		ScopeType:       model.BeefTVMediaScopePersonal,
		ScopeID:         user.Id,
		Operation:       model.BeefTVMediaOpCompose,
		Status:          model.BeefTVMediaStatusSucceeded,
		OutputBlobsJSON: string(outsJSON),
	}
	require.NoError(t, model.DB.Create(job).Error)

	resp1, err := ImportCloudSyncBlobForSpace(context.Background(), user.Id, "", CloudSyncBlobImportRequest{
		SourceType: CloudSyncImportSourceMPSOutput,
		JobID:      job.PublicID,
		ObjectKey:  outKey,
		MediaType:  "image",
	})
	require.NoError(t, err)
	require.False(t, resp1.Reused)
	require.Equal(t, wantSHA, resp1.SHA256)

	resp2, err := ImportCloudSyncBlobForSpace(context.Background(), user.Id, "", CloudSyncBlobImportRequest{
		SourceType: CloudSyncImportSourceMPSOutput,
		JobID:      job.PublicID,
		ObjectKey:  outKey,
		MediaType:  "image",
	})
	require.NoError(t, err)
	require.True(t, resp2.Reused)
	require.Equal(t, wantSHA, resp2.SHA256)

	// (c) At full quota, a larger non-matching mps_output is rejected before calling validator.
	bigBytes := makeTestPNG(t, 40, 40)
	bigKey := "sync/mps-out/v1/u303/mjob_big/big.png"
	s3Mem.objects[bigKey] = bigBytes
	s3Mem.contentType[bigKey] = "image/png"
	bigOutsJSON, _ := json.Marshal([]BeefTVMediaOutputBlob{{ObjectKey: bigKey, SizeBytes: int64(len(bigBytes)), MimeType: "image/png"}})
	bigJob := &model.BeefTVMediaJob{
		PublicID:        "mjob_big",
		UserID:          user.Id,
		ScopeType:       model.BeefTVMediaScopePersonal,
		ScopeID:         user.Id,
		Operation:       model.BeefTVMediaOpCompose,
		Status:          model.BeefTVMediaStatusSucceeded,
		OutputBlobsJSON: string(bigOutsJSON),
	}
	require.NoError(t, model.DB.Create(bigJob).Error)

	callsBefore := valCalls.Load()
	_, err = ImportCloudSyncBlobForSpace(context.Background(), user.Id, "", CloudSyncBlobImportRequest{
		SourceType: CloudSyncImportSourceMPSOutput,
		JobID:      bigJob.PublicID,
		ObjectKey:  bigKey,
		MediaType:  "image",
	})
	require.Error(t, err)
	var syncErr *CloudSyncError
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, http.StatusRequestEntityTooLarge, syncErr.HTTPStatus)
	require.Equal(t, callsBefore, valCalls.Load())

	// (b) Pre-existing matching Pending row filling 100% quota can be retried and promoted to Ready.
	userRetry := &model.User{Id: 304, Username: "henry", AffCode: "aff304", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(userRetry).Error)
	dstKey := "sync/blobs/v1/u304/" + wantSHA[:2] + "/" + wantSHA
	require.NoError(t, model.DB.Create(&model.CloudSyncBlob{
		TeamID:         0,
		UserID:         userRetry.Id,
		UploaderUserID: userRetry.Id,
		SHA256:         wantSHA,
		ObjectKey:      dstKey,
		SizeBytes:      int64(len(pngBytes)),
		MimeType:       "image/png",
		Status:         model.CloudSyncBlobStatusPending,
		CreatedAt:      cloudSyncNow().Unix(),
	}).Error)
	retryOutKey := "sync/mps-out/v1/u304/mjob_retry/render.png"
	s3Mem.objects[retryOutKey] = pngBytes
	s3Mem.contentType[retryOutKey] = "image/png"
	retryOutsJSON, _ := json.Marshal([]BeefTVMediaOutputBlob{{ObjectKey: retryOutKey, SizeBytes: int64(len(pngBytes)), MimeType: "image/png"}})
	retryJob := &model.BeefTVMediaJob{
		PublicID:        "mjob_retry",
		UserID:          userRetry.Id,
		ScopeType:       model.BeefTVMediaScopePersonal,
		ScopeID:         userRetry.Id,
		Operation:       model.BeefTVMediaOpCompose,
		Status:          model.BeefTVMediaStatusSucceeded,
		OutputBlobsJSON: string(retryOutsJSON),
	}
	require.NoError(t, model.DB.Create(retryJob).Error)

	respRetry, err := ImportCloudSyncBlobForSpace(context.Background(), userRetry.Id, "", CloudSyncBlobImportRequest{
		SourceType: CloudSyncImportSourceMPSOutput,
		JobID:      retryJob.PublicID,
		ObjectKey:  retryOutKey,
		MediaType:  "image",
	})
	require.NoError(t, err)
	require.False(t, respRetry.Reused)
	require.Equal(t, wantSHA, respRetry.SHA256)
}

func TestCloudSyncImportRejectsPublicIPForCOSHost(t *testing.T) {
	setupImportTestEnv(t, 10<<20, 5<<20)
	var srcHits atomic.Int32
	prevSrcRT := cloudSyncImportSourceTransport
	cloudSyncImportSourceTransport = testRTFunc(func(req *http.Request) (*http.Response, error) {
		srcHits.Add(1)
		return prevSrcRT.RoundTrip(req)
	})
	t.Cleanup(func() { cloudSyncImportSourceTransport = prevSrcRT })

	// Override DNS to a public IP instead of Guangzhou internal COS VIP 169.254.0.47.
	validatorTransferLookupIP = func(_ context.Context, _ string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("1.1.1.1")}}, nil
	}

	const cosURL = "https://domestic-src-1250000000.cos.ap-guangzhou.myqcloud.com/tiny.png"
	require.False(t, validCloudSyncInternalCOSDNS(context.Background(), cosURL))
	_, dialErr := dialCloudSyncInternalCOS(context.Background(), "tcp", "domestic-src-1250000000.cos.ap-guangzhou.myqcloud.com:443")
	require.Error(t, dialErr)

	user := &model.User{Id: 305, Username: "iris", AffCode: "aff305", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(user).Error)

	_, err := ImportCloudSyncBlobForSpace(context.Background(), user.Id, "", CloudSyncBlobImportRequest{
		SourceType: CloudSyncImportSourceRemoteURL,
		SourceURL:  cosURL,
		MediaType:  "image",
	})
	require.Error(t, err)
	require.Equal(t, int32(0), srcHits.Load(), "validator must fail closed before dialing public IP for COS host")
}
