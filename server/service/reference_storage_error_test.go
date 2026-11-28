package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/require"
)

type storageReceiptFailure struct{ error }

func (storageReceiptFailure) HTTPStatusCode() int      { return 403 }
func (storageReceiptFailure) ServiceRequestID() string { return "storage-request-123" }
func (e storageReceiptFailure) Unwrap() error          { return e.error }

func TestReferenceStorageDiagnosticPreservesTypedCauseWithoutSecrets(t *testing.T) {
	raw := storageReceiptFailure{&smithy.GenericAPIError{Code: "AccessDenied", Message: "https://private.invalid/key?X-Amz-Signature=secret payload=private"}}
	err := classifyObjectStoreError(raw)
	var api smithy.APIError
	require.ErrorAs(t, err, &api)
	require.Equal(t, "object store error: AccessDenied", err.Error())
	store, _, _ := setupCOSObjectFixture(t)
	diagnostic := referenceStorageFailure(context.Background(), "put", time.Now().Add(-time.Second), store, err)
	var failure *ReferenceStorageError
	require.ErrorAs(t, diagnostic, &failure)
	require.Equal(t, "cos", failure.Backend)
	require.Equal(t, "AccessDenied", failure.Code)
	require.Equal(t, 403, failure.Status)
	require.Equal(t, "storage-request-123", failure.RequestID)
	require.GreaterOrEqual(t, failure.ElapsedMS, int64(1000))
	require.Equal(t, "could not store reference media; please retry", diagnostic.Error())
	require.Contains(t, failure.diagnostic(), "stage=put backend=cos code=AccessDenied http_status=403 storage_request_id=storage-request-123")
	require.NotContains(t, diagnostic.Error(), "private.invalid")
	require.NotContains(t, diagnostic.Error(), "secret")
	require.NotContains(t, diagnostic.Error(), "payload")
	require.ErrorAs(t, diagnostic, &api)
}

func TestReferenceStorageDiagnosticTimeoutAndUnsafeProviderFields(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
	}{
		{context.DeadlineExceeded, "deadline_exceeded"},
		{context.Canceled, "cancelled"},
		{&net.DNSError{Err: "secret", Name: "private.invalid"}, "dns_error"},
		{fmt.Errorf("tls handshake timeout: https://private.invalid/?secret"), "tls_handshake_timeout"},
		{&smithy.GenericAPIError{Code: "AccessDenied?secret", Message: "secret"}, "storage_error"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			err := classifyObjectStoreError(tc.err)
			require.Equal(t, tc.code, storageDiagnosticCode(err))
			require.True(t, errors.Is(err, tc.err))
			require.NotContains(t, err.Error(), "secret")
		})
	}
}

func TestHostVideoReferenceRetainsFailedPutStage(t *testing.T) {
	store, api, _ := setupCOSObjectFixture(t)
	t.Cleanup(SetManagedVideoObjectStoreForTest(store.R2ObjectStore))
	mediaStorageBackend = ObjectStorageBackendR2
	api.putErr = storageReceiptFailure{&smithy.GenericAPIError{Code: "AccessDenied", Message: "signed-url-secret"}}
	_, err := hostVideoReferenceBytes(context.Background(), []byte("synthetic"), "image/png", ObjectKindTransientVideo)
	var failure *ReferenceStorageError
	require.ErrorAs(t, err, &failure)
	require.Equal(t, "put", failure.Stage)
	require.Equal(t, "storage-request-123", failure.RequestID)
	require.NotContains(t, err.Error(), "signed-url-secret")
}

type failedReferenceSigner struct{ fakeCOSSigner }

func (*failedReferenceSigner) PresignGetObject(context.Context, *s3.GetObjectInput, ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error) {
	return nil, context.DeadlineExceeded
}

func TestHostVideoReferenceRetainsHeadAndSigningFailure(t *testing.T) {
	store, api, _ := setupCOSObjectFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := hostVideoReferenceBytes(ctx, []byte("synthetic-head"), "image/png", ObjectKindTransientImage)
	var failure *ReferenceStorageError
	require.ErrorAs(t, err, &failure)
	require.Equal(t, "head", failure.Stage)
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 0, api.puts)

	signData := []byte("synthetic-sign")
	signID := videoReferenceContentObjectID(ObjectKindTransientVideo, "image/png", signData, videoReferenceNow())
	signKey, err := newMediaObjectKey(ObjectKindTransientVideo, signID)
	require.NoError(t, err)
	api.objects[signKey] = memoryStoredObject{Body: signData, ContentType: "image/png"}
	store.getPresigner = &failedReferenceSigner{}
	_, err = hostVideoReferenceBytes(context.Background(), signData, "image/png", ObjectKindTransientVideo)
	require.ErrorAs(t, err, &failure)
	require.Equal(t, "sign", failure.Stage)
	require.Equal(t, "deadline_exceeded", failure.Code)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

type missingReferenceHead struct {
	*fakeS3
	cancel context.CancelFunc
}

func (f *missingReferenceHead) HeadObject(context.Context, *s3.HeadObjectInput, ...func(*s3.Options)) (*s3.HeadObjectOutput, error) {
	f.cancel()
	return nil, &smithy.GenericAPIError{Code: "NotFound", Message: "missing"}
}

func TestHostVideoReferenceDoesNotMislabelMissingHeadAsCancellation(t *testing.T) {
	store, api, _ := setupCOSObjectFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store.api = &missingReferenceHead{fakeS3: api, cancel: cancel}
	_, err := hostVideoReferenceBytes(ctx, []byte("synthetic-missing-head"), "image/png", ObjectKindTransientImage)
	var failure *ReferenceStorageError
	require.ErrorAs(t, err, &failure)
	require.Equal(t, "put", failure.Stage)
	require.Equal(t, "cancelled", failure.Code)
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 0, api.puts)
}

func TestReferenceStorageErrorStringAndJSONExcludeSignedURLAndObjectPath(t *testing.T) {
	cos, _, _ := setupCOSObjectFixture(t)
	raw := fmt.Errorf("PUT https://bucket.invalid/transient/image/v1/private-object?X-Amz-Signature=unknown-signature X-Amz-Security-Token=unknown-token")
	for _, store := range []ObjectStore{cos, cos.R2ObjectStore} {
		err := referenceStorageFailure(context.Background(), "put", time.Now(), store, classifyObjectStoreError(raw))
		var failure *ReferenceStorageError
		require.ErrorAs(t, err, &failure)
		encoded, encodeErr := common.Marshal(err)
		require.NoError(t, encodeErr)
		for _, fragment := range []string{"bucket.invalid", "private-object", "unknown-signature", "unknown-token", "X-Amz-"} {
			require.NotContains(t, err.Error(), fragment)
			require.NotContains(t, string(encoded), fragment)
			require.NotContains(t, failure.diagnostic(), fragment)
		}
		require.ErrorIs(t, err, raw)
	}
}
