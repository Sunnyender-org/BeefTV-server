package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"
)

func TestVideoReferenceTicketNumericBounds(t *testing.T) {
	store, _, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	session := mustCreateImageUpload(t, 7, 9, tinyPNG(t))
	ticket, err := decodeVideoReferenceTicket(store.keyring, session.Ticket)
	require.NoError(t, err)
	for _, size := range []int64{-1, 0, VideoReferenceImageMaxBytes + 1, math.MaxInt64} {
		invalid := ticket
		invalid.Bytes = size
		_, err := encodeVideoReferenceTicket(store.keyring, invalid)
		require.Error(t, err)
	}
	invalid := ticket
	invalid.UserID = -1
	require.Nil(t, videoReferencePublishedID(invalid))
	invalid = ticket
	invalid.TokenID = 0
	require.Nil(t, videoReferencePublishedID(invalid))
	{
		imageTicket := ticket
		imageTicket.Bytes = MaxGeneratedImageBytes
		encodedImage, err := encodeVideoReferenceTicket(store.keyring, imageTicket)
		require.NoError(t, err)
		decodedImage, err := decodeVideoReferenceTicket(store.keyring, encodedImage)
		require.NoError(t, err)
		require.Equal(t, MaxGeneratedImageBytes, decodedImage.Bytes)
	}
	ticket.Kind, ticket.Purpose, ticket.Mime, ticket.Bytes = "video", "", "video/mp4", SeedanceReferenceVideoMaxBytes
	ticket.UserID, ticket.TokenID = math.MaxInt, math.MaxInt
	encoded, err := encodeVideoReferenceTicket(store.keyring, ticket)
	require.NoError(t, err)
	decodedVideo, err := decodeVideoReferenceTicket(store.keyring, encoded)
	require.NoError(t, err)
	require.Equal(t, SeedanceReferenceVideoMaxBytes, decodedVideo.Bytes)
	require.Empty(t, decodedVideo.Purpose)

	ticket.Kind, ticket.Purpose, ticket.Mime, ticket.Bytes = "video", videoReferencePurposeMediaTool, "video/mp4", MediaToolVideoMaxBytes
	encoded, err = encodeVideoReferenceTicket(store.keyring, ticket)
	require.NoError(t, err)
	decodedTool, err := decodeVideoReferenceTicket(store.keyring, encoded)
	require.NoError(t, err)
	require.Equal(t, "video", decodedTool.Kind)
	require.Equal(t, videoReferencePurposeMediaTool, decodedTool.Purpose)
	require.Equal(t, MediaToolVideoMaxBytes, decodedTool.Bytes)
	decoded, err := decodeVideoReferenceTicket(store.keyring, encoded)
	require.NoError(t, err)
	require.Equal(t, ticket.Bytes, decoded.Bytes)
	require.Equal(t, ticket.UserID, decoded.UserID)
	require.Equal(t, ticket.TokenID, decoded.TokenID)
	require.Equal(t, videoReferencePublishedID(ticket), videoReferencePublishedID(decoded))
}

func TestCreateVideoReferenceUploadRejectsInvalidRequests(t *testing.T) {
	store, _, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	pngBytes := tinyPNG(t)
	digest := sha256.Sum256(pngBytes)
	hexDigest := hex.EncodeToString(digest[:])
	for _, req := range []VideoReferenceUploadRequest{
		{Kind: "html", Bytes: int64(len(pngBytes)), SHA256: hexDigest, Mime: "text/html"},
		{Kind: "image", Bytes: VideoReferenceImageMaxBytes + 1, SHA256: hexDigest, Mime: "image/png"},
		{Kind: "video", Bytes: SeedanceReferenceVideoMaxBytes + 1, SHA256: hexDigest, Mime: "video/mp4"},
		{Kind: "video", Purpose: videoReferencePurposeMediaTool, Bytes: MediaToolVideoMaxBytes + 1, SHA256: hexDigest, Mime: "video/mp4"},
		{Kind: "video", Purpose: "unknown", Bytes: int64(len(pngBytes)), SHA256: hexDigest, Mime: "video/mp4"},
		{Kind: "image", Purpose: videoReferencePurposeMediaTool, Bytes: int64(len(pngBytes)), SHA256: hexDigest, Mime: "image/png"},
		{Kind: "audio", Purpose: videoReferencePurposeMediaTool, Bytes: MediaToolAudioMaxBytes + 1, SHA256: hexDigest, Mime: "audio/wav"},
		{Kind: "audio", Bytes: VideoReferenceAudioMaxBytes + 1, SHA256: hexDigest, Mime: "audio/wav"},
		{Kind: "subtitle", Bytes: VideoReferenceSubtitleMaxBytes + 1, SHA256: hexDigest, Mime: "text/plain"},
		{Kind: "subtitle", Purpose: videoReferencePurposeMediaTool, Bytes: int64(len(pngBytes)), SHA256: hexDigest, Mime: "text/plain"},
		{Kind: "image", Bytes: int64(len(pngBytes)), SHA256: "zz", Mime: "image/png"},
		{Kind: "image", Bytes: int64(len(pngBytes)), SHA256: hexDigest, Mime: "text/html"},
		{Kind: "image", Bytes: 0, SHA256: hexDigest, Mime: "image/png"},
	} {
		_, err := CreateVideoReferenceUpload(context.Background(), 7, 9, req)
		require.Error(t, err, req)
	}
	_, err := CreateVideoReferenceUpload(context.Background(), 7, 9, VideoReferenceUploadRequest{
		Kind: "video", Bytes: SeedanceReferenceVideoMaxBytes, SHA256: hexDigest, Mime: "video/mp4",
	})
	require.NoError(t, err)
	_, err = CreateVideoReferenceUpload(context.Background(), 7, 9, VideoReferenceUploadRequest{
		Kind: "video", Purpose: videoReferencePurposeMediaTool, Bytes: MediaToolVideoMaxBytes, SHA256: hexDigest, Mime: "video/mp4",
	})
	require.NoError(t, err)
	_, err = CreateVideoReferenceUpload(context.Background(), 7, 9, VideoReferenceUploadRequest{
		Kind: "audio", Purpose: videoReferencePurposeMediaTool, Bytes: MediaToolAudioMaxBytes, SHA256: hexDigest, Mime: "audio/wav",
	})
	require.NoError(t, err)
	_, err = CreateVideoReferenceUpload(context.Background(), 7, 9, VideoReferenceUploadRequest{
		Kind: "subtitle", Bytes: 128, SHA256: hexDigest, Mime: "application/x-subrip",
	})
	require.NoError(t, err)
	_, err = CreateVideoReferenceUpload(context.Background(), 7, 9, VideoReferenceUploadRequest{
		Kind: "image", Bytes: int64(len(pngBytes)), SHA256: hexDigest, Mime: "image/png",
	})
	require.NoError(t, err)
	require.NotNil(t, store)
}

func TestVideoReferenceUploadIsolatesUsersAndRejectsTamperedTickets(t *testing.T) {
	_, api, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	pngBytes := tinyPNG(t)
	session := mustCreateImageUpload(t, 11, 21, pngBytes)
	require.NoError(t, simulateSignedPut(api, session, pngBytes))

	_, err := CompleteVideoReferenceUpload(context.Background(), 12, 21, session.Ticket)
	require.ErrorIs(t, err, errVideoReferenceUploadInvalid)
	_, err = CompleteVideoReferenceUpload(context.Background(), 11, 22, session.Ticket)
	require.ErrorIs(t, err, errVideoReferenceUploadInvalid)

	tampered := session.Ticket
	if tampered[0] == 'A' {
		tampered = "B" + tampered[1:]
	} else {
		tampered = "A" + tampered[1:]
	}
	_, err = CompleteVideoReferenceUpload(context.Background(), 11, 21, tampered)
	require.ErrorIs(t, err, errVideoReferenceUploadInvalid)
	_, err = CompleteVideoReferenceUpload(context.Background(), 11, 21, "not-a-ticket")
	require.ErrorIs(t, err, errVideoReferenceUploadInvalid)
}

func TestVideoReferenceUploadRejectsCompleteBeforePutAndFakeMime(t *testing.T) {
	_, api, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	pngBytes := tinyPNG(t)
	session := mustCreateImageUpload(t, 3, 4, pngBytes)
	_, err := CompleteVideoReferenceUpload(context.Background(), 3, 4, session.Ticket)
	require.ErrorIs(t, err, errVideoReferenceUploadMissing)

	html := []byte("<html><body>not an image</body></html>")
	htmlSession := mustCreateImageUpload(t, 3, 4, html)
	require.NoError(t, simulateSignedPut(api, htmlSession, html))
	_, err = CompleteVideoReferenceUpload(context.Background(), 3, 4, htmlSession.Ticket)
	require.ErrorIs(t, err, errVideoReferenceUploadFormat)
}

func TestVideoReferenceUploadHappyPathAndIdempotentComplete(t *testing.T) {
	store, api, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	pngBytes := tinyPNG(t)
	session := mustCreateImageUpload(t, 8, 9, pngBytes)
	require.Equal(t, http.MethodPut, session.UploadMethod)
	require.Equal(t, strconv.FormatInt(int64(len(pngBytes)), 10), session.RequiredHeaders["Content-Length"])
	require.Equal(t, "image/png", session.RequiredHeaders["Content-Type"])
	require.NotContains(t, session.UploadURL, "/o/")
	require.NoError(t, simulateSignedPut(api, session, pngBytes))

	first, err := CompleteVideoReferenceUpload(context.Background(), 8, 9, session.Ticket)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(first.URL, "https://beeftv.cn"+PrivateMediaReferencePathPrefix))
	require.True(t, IsPrivateMediaReferenceURL(first.URL))
	resolvedFirst, matched, err := ResolvePrivateMediaReferenceURL(context.Background(), 8, first.URL)
	require.NoError(t, err)
	require.True(t, matched)
	require.True(t, strings.HasPrefix(resolvedFirst, "https://images.example.invalid/o/"))
	require.True(t, strings.HasSuffix(resolvedFirst, "/file.png"))
	require.Equal(t, "image", first.Kind)
	require.Equal(t, "image/png", first.Mime)
	require.Equal(t, int64(len(pngBytes)), first.Bytes)
	require.Equal(t, sha256Hex(pngBytes), first.SHA256)
	require.WithinDuration(t, time.Now().UTC().Add(24*time.Hour), first.ExpiresAt, time.Minute)

	second, err := CompleteVideoReferenceUpload(context.Background(), 8, 9, session.Ticket)
	require.NoError(t, err)
	require.Equal(t, first.SHA256, second.SHA256)
	require.Equal(t, first.URL, second.URL)
	require.NotContains(t, first.URL, "transient/")
	require.NotContains(t, second.URL, "transient/")

	ticket, err := decodeVideoReferenceTicket(store.keyring, session.Ticket)
	require.NoError(t, err)
	stagingKey, err := BuildOpaqueObjectKey(ObjectKindTransientImage, ticket.StagingID)
	require.NoError(t, err)
	_, err = store.Head(context.Background(), stagingKey)
	require.Error(t, err)
}

func TestVideoReferenceUploadPublishedObjectIgnoresLaterStagingOverwrite(t *testing.T) {
	store, api, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	pngBytes := tinyPNG(t)
	session := mustCreateImageUpload(t, 5, 6, pngBytes)
	require.NoError(t, simulateSignedPut(api, session, pngBytes))
	first, err := CompleteVideoReferenceUpload(context.Background(), 5, 6, session.Ticket)
	require.NoError(t, err)

	ticket, err := decodeVideoReferenceTicket(store.keyring, session.Ticket)
	require.NoError(t, err)
	stagingKey, err := BuildOpaqueObjectKey(ObjectKindTransientImage, ticket.StagingID)
	require.NoError(t, err)
	other := append([]byte(nil), pngBytes...)
	other[len(other)-1] ^= 0xff
	require.Equal(t, len(pngBytes), len(other))
	_, err = api.PutObject(context.Background(), &s3.PutObjectInput{
		Bucket:        aws.String("example-objects"),
		Key:           aws.String(stagingKey),
		Body:          bytes.NewReader(other),
		ContentType:   aws.String("image/png"),
		ContentLength: aws.Int64(int64(len(other))),
	})
	require.NoError(t, err)

	second, err := CompleteVideoReferenceUpload(context.Background(), 5, 6, session.Ticket)
	require.NoError(t, err)
	require.Equal(t, first.SHA256, second.SHA256)
	publishedKey, err := BuildOpaqueObjectKey(ObjectKindTransientImage, videoReferencePublishedID(ticket))
	require.NoError(t, err)
	reader, _, err := store.Get(context.Background(), publishedKey)
	require.NoError(t, err)
	defer reader.Close()
	got, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.Equal(t, pngBytes, got)
}

func TestVideoReferenceUploadSignedPutRejectsOversizeBody(t *testing.T) {
	_, api, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	pngBytes := tinyPNG(t)
	session := mustCreateImageUpload(t, 1, 2, pngBytes)
	err := simulateSignedPut(api, session, append(pngBytes, 0x00))
	require.Error(t, err)

	ticket, err := decodeVideoReferenceTicket(mustVideoReferenceKeyring(), session.Ticket)
	require.NoError(t, err)
	key, err := BuildOpaqueObjectKey(ObjectKindTransientImage, ticket.StagingID)
	require.NoError(t, err)
	_, err = api.PutObject(context.Background(), &s3.PutObjectInput{
		Bucket:        aws.String("example-objects"),
		Key:           aws.String(key),
		Body:          bytes.NewReader(append(pngBytes, 0x00)),
		ContentType:   aws.String("image/png"),
		ContentLength: aws.Int64(int64(len(pngBytes))),
	})
	require.Error(t, err)
}

func TestVideoReferenceUploadRejectsSHA256Mismatch(t *testing.T) {
	store, api, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	pngBytes := tinyPNG(t)
	session := mustCreateImageUpload(t, 19, 20, pngBytes)
	other := append([]byte(nil), pngBytes...)
	other[len(other)-1] ^= 0xff
	require.NoError(t, simulateSignedPut(api, session, other))
	_, err := CompleteVideoReferenceUpload(context.Background(), 19, 20, session.Ticket)
	require.ErrorIs(t, err, errVideoReferenceUploadMismatch)
	ticket, err := decodeVideoReferenceTicket(store.keyring, session.Ticket)
	require.NoError(t, err)
	stagingKey, err := BuildOpaqueObjectKey(ObjectKindTransientImage, ticket.StagingID)
	require.NoError(t, err)
	_, err = store.Head(context.Background(), stagingKey)
	require.Error(t, err)
	publishedKey, err := BuildOpaqueObjectKey(ObjectKindTransientImage, videoReferencePublishedID(ticket))
	require.NoError(t, err)
	_, err = store.Head(context.Background(), publishedKey)
	require.Error(t, err)
}

func TestVideoReferenceUploadDetectsRealImageMime(t *testing.T) {
	_, api, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	jpegBytes := tinyJPEG(t)
	session, err := CreateVideoReferenceUpload(context.Background(), 21, 22, VideoReferenceUploadRequest{
		Kind: "image", Bytes: int64(len(jpegBytes)), SHA256: sha256Hex(jpegBytes), Mime: "image/png",
	})
	require.NoError(t, err)
	require.NoError(t, simulateSignedPut(api, session, jpegBytes))
	result, err := CompleteVideoReferenceUpload(context.Background(), 21, 22, session.Ticket)
	require.NoError(t, err)
	require.Equal(t, "image/jpeg", result.Mime)
	resolved, matched, err := ResolvePrivateMediaReferenceURL(context.Background(), 21, result.URL)
	require.NoError(t, err)
	require.True(t, matched)
	require.True(t, strings.HasSuffix(resolved, "/file.jpg"))
}

func TestVideoReferenceUploadExpiredTicketIsRejected(t *testing.T) {
	store, api, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	pngBytes := tinyPNG(t)
	session := mustCreateImageUpload(t, 13, 14, pngBytes)
	require.NoError(t, simulateSignedPut(api, session, pngBytes))
	original := videoReferenceNow
	t.Cleanup(func() { videoReferenceNow = original })
	videoReferenceNow = func() time.Time { return time.Now().UTC().Add(time.Hour) }
	_, err := CompleteVideoReferenceUpload(context.Background(), 13, 14, session.Ticket)
	require.ErrorIs(t, err, errVideoReferenceUploadExpired)
	ticket, err := decodeVideoReferenceTicket(store.keyring, session.Ticket)
	require.NoError(t, err)
	stagingKey, err := BuildOpaqueObjectKey(ObjectKindTransientImage, ticket.StagingID)
	require.NoError(t, err)
	_, err = store.Head(context.Background(), stagingKey)
	require.Error(t, err)
}

func TestVideoReferenceUploadExpiredCompleteDoesNotDeletePublished(t *testing.T) {
	store, api, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	pngBytes := tinyPNG(t)
	session := mustCreateImageUpload(t, 23, 24, pngBytes)
	require.NoError(t, simulateSignedPut(api, session, pngBytes))
	first, err := CompleteVideoReferenceUpload(context.Background(), 23, 24, session.Ticket)
	require.NoError(t, err)
	original := videoReferenceNow
	t.Cleanup(func() { videoReferenceNow = original })
	videoReferenceNow = func() time.Time { return time.Now().UTC().Add(time.Hour) }
	_, err = CompleteVideoReferenceUpload(context.Background(), 23, 24, session.Ticket)
	require.ErrorIs(t, err, errVideoReferenceUploadExpired)
	ticket, err := decodeVideoReferenceTicket(store.keyring, session.Ticket)
	require.NoError(t, err)
	publishedKey, err := BuildOpaqueObjectKey(ObjectKindTransientImage, videoReferencePublishedID(ticket))
	require.NoError(t, err)
	reader, _, err := store.Get(context.Background(), publishedKey)
	require.NoError(t, err)
	defer reader.Close()
	got, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.Equal(t, pngBytes, got)
	require.True(t, strings.HasPrefix(first.URL, "https://beeftv.cn"+PrivateMediaReferencePathPrefix))
}

func TestVideoReferenceUploadFailedCleanupLeavesTransientObject(t *testing.T) {
	_, api, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	html := []byte("<!doctype html><p>nope</p>")
	session := mustCreateImageUpload(t, 15, 16, html)
	require.NoError(t, simulateSignedPut(api, session, html))
	api.deleteErr = errors.New("delete failed")
	_, err := CompleteVideoReferenceUpload(context.Background(), 15, 16, session.Ticket)
	require.ErrorIs(t, err, errVideoReferenceUploadFormat)
	require.NotEmpty(t, api.objects)
}

func TestVideoReferenceUploadAcceptsVideoAndAudioFixtures(t *testing.T) {
	_, api, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)

	video, err := os.ReadFile(filepath.Join("testdata", "reference-4-seconds.mp4"))
	require.NoError(t, err)
	videoSession, err := CreateVideoReferenceUpload(context.Background(), 17, 18, VideoReferenceUploadRequest{
		Kind: "video", Bytes: int64(len(video)), SHA256: sha256Hex(video), Mime: "video/mp4",
	})
	require.NoError(t, err)
	require.NoError(t, simulateSignedPut(api, videoSession, video))
	videoResult, err := CompleteVideoReferenceUpload(context.Background(), 17, 18, videoSession.Ticket)
	require.NoError(t, err)
	require.Equal(t, "video", videoResult.Kind)
	require.Equal(t, "video/mp4", videoResult.Mime)
	resolvedVideo, matched, err := ResolvePrivateMediaReferenceURL(context.Background(), 17, videoResult.URL)
	require.NoError(t, err)
	require.True(t, matched)
	require.True(t, strings.HasSuffix(resolvedVideo, "/video.mp4"))

	wav := tinyWAV(t)
	audioSession, err := CreateVideoReferenceUpload(context.Background(), 17, 18, VideoReferenceUploadRequest{
		Kind: "audio", Bytes: int64(len(wav)), SHA256: sha256Hex(wav), Mime: "audio/wav",
	})
	require.NoError(t, err)
	require.NoError(t, simulateSignedPut(api, audioSession, wav))
	audioResult, err := CompleteVideoReferenceUpload(context.Background(), 17, 18, audioSession.Ticket)
	require.NoError(t, err)
	require.Equal(t, "audio", audioResult.Kind)
	require.Equal(t, "audio/wav", audioResult.Mime)
	resolvedAudio, matched, err := ResolvePrivateMediaReferenceURL(context.Background(), 17, audioResult.URL)
	require.NoError(t, err)
	require.True(t, matched)
	require.True(t, strings.HasSuffix(resolvedAudio, "/audio.wav"))
}

func TestVideoReferenceUploadJSONContractOmitsUnknownPassthrough(t *testing.T) {
	raw := []byte(`{"kind":"image","bytes":12,"sha256":"` + strings.Repeat("ab", 32) + `","mime":"image/png","url":"https://evil.example"}`)
	var req VideoReferenceUploadRequest
	require.NoError(t, DecodeVideoReferenceUploadJSON(raw, &req))
	require.Equal(t, "image", req.Kind)
	require.Equal(t, int64(12), req.Bytes)
	encoded, err := common.Marshal(req)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "evil.example")
}

func TestPresignConstrainedPutSignsContentLength(t *testing.T) {
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x71), nil)
	require.NoError(t, err)
	presigner := &fakeS3Presigner{url: "https://bucket.example.invalid/put"}
	store := NewR2ObjectStoreWithClients(newFakeS3(), presigner, ObjectStorageSettings{
		Bucket: "example-objects", DeliveryBaseURL: "https://images.example.invalid", Keyring: keyring,
	})
	key, err := BuildOpaqueObjectKey(ObjectKindTransientImage, bytes.Repeat([]byte{0x11}, 16))
	require.NoError(t, err)
	put, err := store.PresignConstrainedPut(context.Background(), key, time.Minute, "image/png", 32)
	require.NoError(t, err)
	require.Equal(t, int64(32), presigner.contentLength)
	require.Equal(t, "image/png", presigner.contentType)
	require.Equal(t, "32", put.RequiredHeaders["Content-Length"])
	require.Equal(t, "image/png", put.RequiredHeaders["Content-Type"])
}

func TestVideoReferenceUploadDoesNotImportBilling(t *testing.T) {
	source, err := os.ReadFile("video_reference_upload.go")
	require.NoError(t, err)
	require.NotContains(t, string(source), "PreConsume")
	require.NotContains(t, string(source), "PostConsume")
	require.NotContains(t, string(source), "model.DB")
	require.NotContains(t, string(source), "DecreaseUserQuota")
}

func newVideoReferenceUploadFixture(t *testing.T) (*R2ObjectStore, *fakeS3, func()) {
	t.Helper()
	keyring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x61), nil)
	require.NoError(t, err)
	api := newFakeS3()
	store := NewR2ObjectStoreWithClients(api, &fakeS3Presigner{url: "https://bucket.example.invalid/upload"}, ObjectStorageSettings{
		Bucket: "example-objects", DeliveryBaseURL: "https://images.example.invalid", Keyring: keyring,
	})
	return store, api, SetManagedVideoObjectStoreForTest(store)
}

func mustCreateImageUpload(t *testing.T, userID, tokenID int, data []byte) VideoReferenceUploadSession {
	t.Helper()
	session, err := CreateVideoReferenceUpload(context.Background(), userID, tokenID, VideoReferenceUploadRequest{
		Kind: "image", Bytes: int64(len(data)), SHA256: sha256Hex(data), Mime: "image/png",
	})
	require.NoError(t, err)
	return session
}

func simulateSignedPut(api *fakeS3, session VideoReferenceUploadSession, body []byte) error {
	if session.RequiredHeaders["Content-Length"] != strconv.Itoa(len(body)) {
		return errors.New("signed content-length mismatch")
	}
	ticket, err := decodeVideoReferenceTicket(mustVideoReferenceKeyring(), session.Ticket)
	if err != nil {
		return err
	}
	key, err := BuildOpaqueObjectKey(videoReferenceObjectKind(ticket.Kind), ticket.StagingID)
	if err != nil {
		return err
	}
	_, err = api.PutObject(context.Background(), &s3.PutObjectInput{
		Bucket:        aws.String("example-objects"),
		Key:           aws.String(key),
		Body:          bytes.NewReader(body),
		ContentType:   aws.String(session.RequiredHeaders["Content-Type"]),
		ContentLength: aws.Int64(int64(len(body))),
	})
	return err
}

func mustVideoReferenceKeyring() *DeliveryKeyring {
	store, _ := videoReferenceObjectStore()
	return store.keyring
}

func tinyPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 16, 16))))
	return buf.Bytes()
}

func tinyJPEG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 16, 16)), nil))
	return buf.Bytes()
}

func tinyWAV(t *testing.T) []byte {
	t.Helper()
	wav := make([]byte, 44+16000)
	copy(wav, "RIFF")
	binary.LittleEndian.PutUint32(wav[4:], uint32(len(wav)-8))
	copy(wav[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(wav[16:], 16)
	binary.LittleEndian.PutUint16(wav[20:], 1)
	binary.LittleEndian.PutUint16(wav[22:], 1)
	binary.LittleEndian.PutUint32(wav[24:], 8000)
	binary.LittleEndian.PutUint32(wav[28:], 16000)
	binary.LittleEndian.PutUint16(wav[32:], 2)
	binary.LittleEndian.PutUint16(wav[34:], 16)
	copy(wav[36:], "data")
	binary.LittleEndian.PutUint32(wav[40:], 16000)
	return wav
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestVideoReferenceUploadConcurrentCompletionPublishesOnce(t *testing.T) {
	store, api, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	data := tinyPNG(t)
	session := mustCreateImageUpload(t, 7, 8, data)
	require.NoError(t, simulateSignedPut(api, session, data))
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := CompleteVideoReferenceUpload(context.Background(), 7, 8, session.Ticket)
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	for err := range results {
		require.NoError(t, err)
	}
	ticket, err := decodeVideoReferenceTicket(store.keyring, session.Ticket)
	require.NoError(t, err)
	key, err := BuildOpaqueObjectKey(ObjectKindTransientImage, videoReferencePublishedID(ticket))
	require.NoError(t, err)
	// Even an independent caller that validated earlier cannot overwrite an
	// already published key after another finalizer returns its URL.
	staging, err := BuildOpaqueObjectKey(ObjectKindTransientImage, ticket.StagingID)
	require.NoError(t, err)
	other := append([]byte(nil), data...)
	other[len(other)-1] ^= 0xff
	require.NoError(t, simulateSignedPut(api, session, other))
	created, err := store.CopyIfAbsent(context.Background(), staging, key, "image/png")
	require.NoError(t, err)
	require.False(t, created)
	sum, n, err := hashStoredVideoReference(context.Background(), store, key, int64(len(data)))
	require.NoError(t, err)
	require.Equal(t, int64(len(data)), n)
	require.Equal(t, sha256Hex(data), hex.EncodeToString(sum[:]))
}

func TestVideoReferenceCompletionReplayDoesNotReadWholeObject(t *testing.T) {
	store, api, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	data := tinyPNG(t)
	session := mustCreateImageUpload(t, 1, 2, data)
	require.NoError(t, simulateSignedPut(api, session, data))
	first, err := CompleteVideoReferenceUpload(context.Background(), 1, 2, session.Ticket)
	require.NoError(t, err)
	api.getErr = errors.New("full reads forbidden on replay")
	result, err := CompleteVideoReferenceUpload(context.Background(), 1, 2, session.Ticket)
	require.NoError(t, err)
	require.Equal(t, sha256Hex(data), result.SHA256)
	require.Equal(t, first.URL, result.URL)

	// A second upload session by the same user/token for the same file content
	// also reuses the published object and returns the identical delivery URL
	// without downloading the object from R2 again.
	secondSession := mustCreateImageUpload(t, 1, 2, data)
	require.NotEqual(t, session.Ticket, secondSession.Ticket)
	require.NoError(t, simulateSignedPut(api, secondSession, data))
	secondResult, err := CompleteVideoReferenceUpload(context.Background(), 1, 2, secondSession.Ticket)
	require.NoError(t, err)
	require.Equal(t, first.URL, secondResult.URL)
	secondTicket, err := decodeVideoReferenceTicket(store.keyring, secondSession.Ticket)
	require.NoError(t, err)
	secondStagingKey, err := BuildOpaqueObjectKey(ObjectKindTransientImage, secondTicket.StagingID)
	require.NoError(t, err)
	_, err = store.Head(context.Background(), secondStagingKey)
	require.Error(t, err, "redundant staging object should be cleaned up on deduplicated completion")
}

func TestVideoReferenceCompletionQueueHonorsCancellation(t *testing.T) {
	_, api, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	data := tinyPNG(t)
	session := mustCreateImageUpload(t, 1, 2, data)
	require.NoError(t, simulateSignedPut(api, session, data))
	for i := 0; i < cap(videoReferenceCompletionSlots); i++ {
		videoReferenceCompletionSlots <- struct{}{}
	}
	defer func() {
		for i := 0; i < cap(videoReferenceCompletionSlots); i++ {
			<-videoReferenceCompletionSlots
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := CompleteVideoReferenceUpload(ctx, 1, 2, session.Ticket)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Len(t, api.objects, 1, "queued completion must not start copying or decoding")
}

func TestVideoReferenceUploadDetectsAudioFromBytes(t *testing.T) {
	_, api, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	data := tinyWAV(t)
	session, err := CreateVideoReferenceUpload(context.Background(), 3, 4, VideoReferenceUploadRequest{Kind: "audio", Bytes: int64(len(data)), SHA256: sha256Hex(data), Mime: "audio/mpeg"})
	require.NoError(t, err)
	require.NoError(t, simulateSignedPut(api, session, data))
	result, err := CompleteVideoReferenceUpload(context.Background(), 3, 4, session.Ticket)
	require.NoError(t, err)
	require.Equal(t, "audio/wav", result.Mime)
	resolved, matched, err := ResolvePrivateMediaReferenceURL(context.Background(), 3, result.URL)
	require.NoError(t, err)
	require.True(t, matched)
	require.True(t, strings.HasSuffix(resolved, "/audio.wav"))
	invalid := []byte("this is not MP3 or WAV")
	session, err = CreateVideoReferenceUpload(context.Background(), 3, 4, VideoReferenceUploadRequest{Kind: "audio", Bytes: int64(len(invalid)), SHA256: sha256Hex(invalid), Mime: "audio/wav"})
	require.NoError(t, err)
	require.NoError(t, simulateSignedPut(api, session, invalid))
	_, err = CompleteVideoReferenceUpload(context.Background(), 3, 4, session.Ticket)
	require.ErrorIs(t, err, errVideoReferenceUploadFormat)
}

func TestGenericImageReferenceTicketUsesCOSCapacity(t *testing.T) {
	require.Equal(t, MaxGeneratedImageBytes, VideoReferenceImageMaxBytes)
	for _, size := range []int64{31 << 20, MaxGeneratedImageBytes} {
		kind, purpose, mime, _, actual, err := normalizeVideoReferenceUpload(VideoReferenceUploadRequest{Kind: "image", Bytes: size, SHA256: strings.Repeat("00", 32), Mime: "image/png"})
		require.NoError(t, err)
		require.Equal(t, "image", kind)
		require.Empty(t, purpose)
		require.Equal(t, "image/png", mime)
		require.Equal(t, size, actual)
	}
}

func TestVideoReferenceLargeImageStreamsCompleteDecodeAndDigest(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 4096, 2160))
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 127
	}
	var encoded bytes.Buffer
	require.NoError(t, (&png.Encoder{CompressionLevel: png.NoCompression}).Encode(&encoded, img))
	data := encoded.Bytes()
	require.Greater(t, len(data), 30<<20)
	for _, mode := range []string{"valid", "digest", "truncated", "inspect"} {
		t.Run(mode, func(t *testing.T) {
			payload := data
			if mode == "truncated" {
				payload = data[:len(data)-16]
			}
			fixture := &referenceImageStreamFixture{data: payload}
			ticket := videoReferenceTicket{Kind: "image", Bytes: int64(len(payload)), Mime: "image/png", SHA256: sha256.Sum256(payload)}
			if mode == "digest" {
				ticket.SHA256 = [32]byte{}
			}
			var mime string
			var err error
			if mode == "inspect" {
				mime, err = inspectStoredVideoReference(context.Background(), fixture, "immutable", ticket)
			} else {
				mime, err = validateCandidateVideoReference(context.Background(), fixture, "immutable", ticket)
			}
			switch mode {
			case "valid", "inspect":
				require.NoError(t, err)
				require.Equal(t, "image/png", mime)
			case "digest":
				require.ErrorIs(t, err, errVideoReferenceUploadMismatch)
			case "truncated":
				require.ErrorIs(t, err, errVideoReferenceUploadFormat)
			}
			require.Len(t, fixture.streams, 2)
			require.Less(t, fixture.streams[0].readBytes, int64(128<<10))
			require.EqualValues(t, len(payload), fixture.streams[1].readBytes)
			for _, body := range fixture.streams {
				require.True(t, body.closed)
				require.LessOrEqual(t, body.maxRead, 64<<10)
			}
		})
	}
}

type referenceImageStreamFixture struct {
	data       []byte
	streams    []*generatedImageCountingBody
	maxRange   int64
	rangeCalls int
}

func (s *referenceImageStreamFixture) Head(context.Context, string) (ObjectMeta, error) {
	return ObjectMeta{SizeBytes: int64(len(s.data))}, nil
}
func (s *referenceImageStreamFixture) Get(context.Context, string) (io.ReadCloser, ObjectMeta, error) {
	body := &generatedImageCountingBody{Reader: bytes.NewReader(s.data)}
	s.streams = append(s.streams, body)
	return body, ObjectMeta{SizeBytes: int64(len(s.data))}, nil
}
func (s *referenceImageStreamFixture) GetRange(_ context.Context, _ string, offset, length int64) ([]byte, ObjectMeta, error) {
	s.rangeCalls++
	if length > s.maxRange {
		s.maxRange = length
	}
	if offset < 0 || length < 0 || offset > int64(len(s.data))-length {
		return nil, ObjectMeta{}, io.ErrUnexpectedEOF
	}
	return append([]byte(nil), s.data[offset:offset+length]...), ObjectMeta{SizeBytes: int64(len(s.data))}, nil
}

func TestVideoReferenceImageMayFinishAfterTicketExpiryButCannotReplay(t *testing.T) {
	store, api, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	previousNow := videoReferenceNow
	now := time.Now().UTC()
	videoReferenceNow = func() time.Time { return now }
	t.Cleanup(func() { videoReferenceNow = previousNow })
	data := tinyPNG(t)
	session := mustCreateImageUpload(t, 7, 8, data)
	ticket, err := decodeVideoReferenceTicket(store.keyring, session.Ticket)
	require.NoError(t, err)
	require.NoError(t, simulateSignedPut(api, session, data))
	observer := &referenceImageExpiryS3{fakeS3: api, beforeGet: func() { now = ticket.Expiry.Add(time.Second) }}
	store.api = observer
	result, err := CompleteVideoReferenceUpload(context.Background(), 7, 8, session.Ticket)
	require.NoError(t, err, "a validly started image decode must be delivered after upload authorization expires")
	require.Equal(t, sha256Hex(data), result.SHA256)
	require.NotEmpty(t, result.URL)
	require.True(t, result.ExpiresAt.After(now))
	require.Equal(t, 2, observer.gets)
	published, err := BuildOpaqueObjectKey(ObjectKindTransientImage, videoReferencePublishedID(ticket))
	require.NoError(t, err)
	api.mu.Lock()
	_, exists := api.objects[published]
	api.mu.Unlock()
	require.True(t, exists, "expired replay must be tested with an actual published object")
	previousHeads, previousGets := observer.heads, observer.gets
	_, err = CompleteVideoReferenceUpload(context.Background(), 7, 8, session.Ticket)
	require.ErrorIs(t, err, errVideoReferenceUploadExpired)
	require.Equal(t, previousHeads, observer.heads, "expired new Complete must be rejected before the published-object HEAD fast path")
	require.Equal(t, previousGets, observer.gets)
	for _, kind := range []string{"audio", "video"} {
		expired := ticket
		expired.Kind = kind
		_, err := signCompletedVideoReference(context.Background(), store, videoReferencePublishedID(expired), published, expired, "video/mp4")
		require.ErrorIs(t, err, errVideoReferenceUploadExpired, "audio/video retain the final expiry check")
	}
}

type referenceImageExpiryS3 struct {
	*fakeS3
	beforeGet func()
	gets      int
	heads     int
}

func (s *referenceImageExpiryS3) GetObject(ctx context.Context, input *s3.GetObjectInput, opts ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	s.gets++
	s.beforeGet()
	return s.fakeS3.GetObject(ctx, input, opts...)
}
func (s *referenceImageExpiryS3) HeadObject(ctx context.Context, input *s3.HeadObjectInput, opts ...func(*s3.Options)) (*s3.HeadObjectOutput, error) {
	s.heads++
	return s.fakeS3.HeadObject(ctx, input, opts...)
}

func TestVideoReferenceCompletePromotesPrior15mTTLGenerationAcrossBoundary(t *testing.T) {
	store, api, restore := newVideoReferenceUploadFixture(t)
	t.Cleanup(restore)
	previousNow := videoReferenceNow
	// Pick an expiry 20 minutes after an exact 72h generation boundary so Expiry-15m
	// falls in the new generation while Expiry-30m falls in the prior generation.
	boundary := time.Now().UTC().Truncate(videoReferenceGenerationDuration)
	expiry := boundary.Add(20 * time.Minute)
	videoReferenceNow = func() time.Time { return boundary.Add(10 * time.Minute) }
	t.Cleanup(func() { videoReferenceNow = previousNow })

	data := tinyPNG(t)
	sum := sha256.Sum256(data)
	stagingID, err := newObjectID()
	require.NoError(t, err)
	ticket := videoReferenceTicket{
		UserID:    7,
		TokenID:   9,
		Kind:      "image",
		Bytes:     int64(len(data)),
		SHA256:    sum,
		Mime:      "image/png",
		StagingID: stagingID,
		Expiry:    expiry,
	}
	rawTicket, err := encodeVideoReferenceTicket(store.keyring, ticket)
	require.NoError(t, err)

	oldGenKey, err := BuildOpaqueObjectKey(ObjectKindTransientImage, videoReferencePublishedIDWithTTL(ticket, previousVideoReferenceUploadTTL))
	require.NoError(t, err)
	newGenKey, err := BuildOpaqueObjectKey(ObjectKindTransientImage, videoReferencePublishedID(ticket))
	require.NoError(t, err)
	require.NotEqual(t, oldGenKey, newGenKey)

	// Simulate an older 15m-TTL node having already published under oldGenKey and deleted staging.
	api.mu.Lock()
	api.objects[oldGenKey] = memoryStoredObject{Body: data, ContentType: "image/png"}
	api.mu.Unlock()

	result, err := CompleteVideoReferenceUpload(context.Background(), 7, 9, rawTicket)
	require.NoError(t, err)
	require.Equal(t, "image", result.Kind)
	require.Equal(t, sha256Hex(data), result.SHA256)
	api.mu.Lock()
	_, promoted := api.objects[newGenKey]
	api.mu.Unlock()
	require.True(t, promoted, "replay must copy the validated prior-TTL object into the new generation key")
}
