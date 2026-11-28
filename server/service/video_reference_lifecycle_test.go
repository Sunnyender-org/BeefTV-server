package service

import (
	"bytes"
	"context"
	"io"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"
)

type referencePutCallbackS3 struct {
	*fakeS3
	afterPut func()
}

func (s *referencePutCallbackS3) PutObject(ctx context.Context, input *s3.PutObjectInput, opts ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	out, err := s.fakeS3.PutObject(ctx, input, opts...)
	if err == nil && s.afterPut != nil {
		callback := s.afterPut
		s.afterPut = nil
		callback()
	}
	return out, err
}

func TestHostVideoReferenceCancellationPreservesConcurrentReuse(t *testing.T) {
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x55), nil)
	require.NoError(t, err)
	api := &referencePutCallbackS3{fakeS3: newFakeS3()}
	store := NewR2ObjectStoreWithClients(api, &fakeS3Presigner{}, ObjectStorageSettings{Bucket: "test", DeliveryBaseURL: "https://images.example.invalid", Keyring: keyring})
	t.Cleanup(SetManagedVideoObjectStoreForTest(store))
	now := time.Now().UTC()
	previousNow := videoReferenceNow
	videoReferenceNow = func() time.Time { return now }
	t.Cleanup(func() { videoReferenceNow = previousNow })
	data := tinyPNG(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var returned string
	api.afterPut = func() {
		var nestedErr error
		returned, nestedErr = hostVideoReferenceBytes(context.Background(), data, "image/png", ObjectKindTransientImage)
		require.NoError(t, nestedErr)
		cancel()
	}
	_, err = hostVideoReferenceBytes(ctx, data, "image/png", ObjectKindTransientImage)
	require.Error(t, err)
	require.NotEmpty(t, returned)
	require.Equal(t, 1, api.puts)
	key, err := BuildOpaqueObjectKey(ObjectKindTransientImage, videoReferenceContentObjectID(ObjectKindTransientImage, "image/png", data, now))
	require.NoError(t, err)
	reader, _, err := store.Get(context.Background(), key)
	require.NoError(t, err, "the completed reuse must survive the original uploader's cancellation")
	got, err := io.ReadAll(reader)
	require.NoError(t, reader.Close())
	require.NoError(t, err)
	require.Equal(t, data, got)
}

func TestHostVideoReferenceGenerationsKeepDedupWithinRetention(t *testing.T) {
	store, api, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	start := time.Now().UTC().Truncate(videoReferenceGenerationDuration)
	now := start
	previousNow := videoReferenceNow
	videoReferenceNow = func() time.Time { return now }
	t.Cleanup(func() { videoReferenceNow = previousNow })
	data := tinyPNG(t)
	for _, kind := range []ObjectKind{ObjectKindTransientImage, ObjectKindTransientVideo} {
		now = start
		before := api.puts
		_, err := hostVideoReferenceBytes(context.Background(), data, "image/png", kind)
		require.NoError(t, err)
		oldKey, err := BuildOpaqueObjectKey(kind, videoReferenceContentObjectID(kind, "image/png", data, now))
		require.NoError(t, err)
		now = start.Add(videoReferenceGenerationDuration - time.Second)
		_, err = hostVideoReferenceBytes(context.Background(), data, "image/png", kind)
		require.NoError(t, err)
		require.Equal(t, before+1, api.puts, "same-generation references retain content deduplication")
		require.True(t, now.Add(videoReferenceReadTTL+time.Hour).Before(start.Add(7*24*time.Hour)))
		now = start.Add(6 * 24 * time.Hour)
		_, err = hostVideoReferenceBytes(context.Background(), data, "image/png", kind)
		require.NoError(t, err)
		require.Equal(t, before+2, api.puts, "a near-expiry object must not serve a new 73-hour reference")
		newKey, err := BuildOpaqueObjectKey(kind, videoReferenceContentObjectID(kind, "image/png", data, now))
		require.NoError(t, err)
		require.NotEqual(t, oldKey, newKey)
		require.NoError(t, store.Delete(context.Background(), oldKey)) // Original object's lifecycle.
		_, err = store.Head(context.Background(), newKey)
		require.NoError(t, err)
	}
}

func TestVideoReferenceUploadGenerationKeepsTicketStableAndRenewsOldContent(t *testing.T) {
	store, api, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	start := time.Now().UTC().Truncate(videoReferenceGenerationDuration)
	now := start
	previousNow := videoReferenceNow
	videoReferenceNow = func() time.Time { return now }
	t.Cleanup(func() { videoReferenceNow = previousNow })
	data := tinyPNG(t)
	first := mustCreateImageUpload(t, 8, 9, data)
	require.NoError(t, simulateSignedPut(api, first, data))
	_, err := CompleteVideoReferenceUpload(context.Background(), 8, 9, first.Ticket)
	require.NoError(t, err)
	firstTicket, err := decodeVideoReferenceTicket(store.keyring, first.Ticket)
	require.NoError(t, err)
	oldID := videoReferencePublishedID(firstTicket)
	oldKey, err := BuildOpaqueObjectKey(ObjectKindTransientImage, oldID)
	require.NoError(t, err)

	// A fresh ticket at the end of the generation still deduplicates. Complete
	// after the boundary, then retry: signed issuance fixes the object identity.
	now = start.Add(videoReferenceGenerationDuration - time.Minute)
	boundary := mustCreateImageUpload(t, 8, 9, data)
	boundaryTicket, err := decodeVideoReferenceTicket(store.keyring, boundary.Ticket)
	require.NoError(t, err)
	require.Equal(t, oldID, videoReferencePublishedID(boundaryTicket))
	now = boundaryTicket.Expiry.Add(-time.Second)
	result, err := CompleteVideoReferenceUpload(context.Background(), 8, 9, boundary.Ticket)
	require.NoError(t, err)
	require.True(t, result.ExpiresAt.Add(time.Hour).Before(start.Add(7*24*time.Hour)), "even rounded token expiry must precede the earliest object lifecycle")
	_, err = CompleteVideoReferenceUpload(context.Background(), 8, 9, boundary.Ticket)
	require.NoError(t, err, "cross-generation replay must not require consumed staging")

	now = start.Add(6 * 24 * time.Hour)
	fresh := mustCreateImageUpload(t, 8, 9, data)
	freshTicket, err := decodeVideoReferenceTicket(store.keyring, fresh.Ticket)
	require.NoError(t, err)
	require.NotEqual(t, oldID, videoReferencePublishedID(freshTicket))
	_, err = CompleteVideoReferenceUpload(context.Background(), 8, 9, fresh.Ticket)
	require.ErrorIs(t, err, errVideoReferenceUploadMissing, "the six-day-old generation is not reused")
	require.NoError(t, simulateSignedPut(api, fresh, data))
	_, err = CompleteVideoReferenceUpload(context.Background(), 8, 9, fresh.Ticket)
	require.NoError(t, err)
	require.NoError(t, store.Delete(context.Background(), oldKey))
	freshKey, err := BuildOpaqueObjectKey(ObjectKindTransientImage, videoReferencePublishedID(freshTicket))
	require.NoError(t, err)
	_, err = store.Head(context.Background(), freshKey)
	require.NoError(t, err, "deleting the original generation must not invalidate the fresh reference")
}

func TestVideoReferenceUploadLegacyReplayCopiesIntoFreshGeneration(t *testing.T) {
	store, _, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	data := tinyPNG(t)
	session := mustCreateImageUpload(t, 8, 9, data)
	ticket, err := decodeVideoReferenceTicket(store.keyring, session.Ticket)
	require.NoError(t, err)
	legacyKey, err := BuildOpaqueObjectKey(ObjectKindTransientImage, legacyVideoReferencePublishedID(ticket))
	require.NoError(t, err)
	_, err = store.Put(context.Background(), legacyKey, bytes.NewReader(data), "image/png")
	require.NoError(t, err)
	// An already completed pre-deployment ticket no longer has staging bytes.
	_, err = CompleteVideoReferenceUpload(context.Background(), 8, 9, session.Ticket)
	require.NoError(t, err)
	newKey, err := BuildOpaqueObjectKey(ObjectKindTransientImage, videoReferencePublishedID(ticket))
	require.NoError(t, err)
	require.NotEqual(t, legacyKey, newKey)
	require.NoError(t, store.Delete(context.Background(), legacyKey))
	reader, _, err := store.Get(context.Background(), newKey)
	require.NoError(t, err)
	got, err := io.ReadAll(reader)
	require.NoError(t, reader.Close())
	require.NoError(t, err)
	require.Equal(t, data, got)
}
