package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
)

const (
	VideoReferenceImageMaxBytes    int64 = MaxGeneratedImageBytes
	VideoReferenceAudioMaxBytes          = MaxUserAudioUploadBytes
	MediaToolAudioMaxBytes         int64 = 90 << 20
	VideoReferenceSubtitleMaxBytes int64 = 2 << 20

	videoReferenceUploadTTL              = 30 * time.Minute
	previousVideoReferenceUploadTTL      = 15 * time.Minute
	videoReferenceReadTTL                = 24 * time.Hour
	videoReferenceTicketVersion     byte = 0x01
	videoReferenceTicketDomain           = "vr-upload-v1"
	videoReferenceFinalDomain            = "vr-upload-final-v1|"
	videoReferenceKindImage              = 1
	videoReferenceKindVideo              = 2
	videoReferenceKindAudio              = 3
	videoReferenceKindToolVideo          = 4
	videoReferenceKindToolAudio          = 5
	videoReferenceKindSubtitle           = 6
	videoReferencePurposeMediaTool       = "media_tool"
	videoReferenceMaxBodyBytes           = 16 << 10
)

var (
	errVideoReferenceUploadUnavailable = errors.New("video reference upload is unavailable")
	errVideoReferenceUploadInvalid     = errors.New("video reference upload is invalid")
	errVideoReferenceUploadExpired     = errors.New("video reference upload has expired")
	errVideoReferenceUploadMissing     = errors.New("video reference upload is incomplete")
	errVideoReferenceUploadMismatch         = errors.New("video reference upload does not match")
	errVideoReferenceUploadFormat           = errors.New("video reference upload format is invalid")
	errVideoReferenceSyncBlobNotFound       = errors.New("cloud sync blob not found")
	errVideoReferenceSyncHandoffUnavailable = errors.New("cloud sync blob handoff is unavailable")
	videoReferenceNow                       = time.Now
	videoReferenceCompletionSlots      = make(chan struct{}, 2)
)

type VideoReferenceUploadRequest struct {
	Kind      string `json:"kind"`
	Purpose   string `json:"purpose,omitempty"`
	Bytes     int64  `json:"bytes"`
	SHA256    string `json:"sha256"`
	Mime      string `json:"mime"`
	Resumable bool   `json:"resumable,omitempty"`
}

type VideoReferenceUploadSession struct {
	UploadURL       string                       `json:"upload_url"`
	UploadMethod    string                       `json:"upload_method"`
	RequiredHeaders map[string]string            `json:"required_headers"`
	Ticket          string                       `json:"ticket"`
	UploadExpiresAt time.Time                    `json:"upload_expires_at"`
	ExpiresAt       time.Time                    `json:"expires_at"`
	Multipart       *VideoReferenceMultipartPlan `json:"multipart,omitempty"`
}

type VideoReferenceCompleteRequest struct {
	Ticket string `json:"ticket"`
}

type VideoReferenceCompleteResult struct {
	URL       string    `json:"url"`
	Kind      string    `json:"kind"`
	Mime      string    `json:"mime"`
	Bytes     int64     `json:"bytes"`
	SHA256    string    `json:"sha256"`
	ExpiresAt time.Time `json:"expires_at"`
}

type videoReferenceTicket struct {
	UploadID  string
	COS       bool
	UserID    int
	TokenID   int
	Kind      string
	Purpose   string
	Bytes     int64
	SHA256    [32]byte
	Mime      string
	StagingID []byte
	Expiry    time.Time
}

type referenceObjectStore interface {
	ObjectStore
	Head(context.Context, string) (ObjectMeta, error)
	GetRange(context.Context, string, int64, int64) ([]byte, ObjectMeta, error)
	PresignConstrainedPut(context.Context, string, time.Duration, string, int64) (ConstrainedPresignedPut, error)
	Copy(context.Context, string, string, string) error
	CopyIfAbsent(context.Context, string, string, string) (bool, error)
}

func referenceStore(useCOS bool, legacy *R2ObjectStore) (referenceObjectStore, error) {
	if useCOS {
		if cosObjectStore == nil {
			return nil, errVideoReferenceUploadUnavailable
		}
		return cosObjectStore, nil
	}
	if legacy == nil {
		return nil, errVideoReferenceUploadUnavailable
	}
	return legacy, nil
}

func videoReferenceKeyring(legacy *R2ObjectStore) *DeliveryKeyring {
	if legacy != nil {
		return legacy.keyring
	}
	return getImageDelivery().keyring
}

func referenceObjectKey(useCOS bool, kind ObjectKind, id []byte) (string, error) {
	if useCOS {
		return BuildCOSObjectKey(kind, id)
	}
	return BuildOpaqueObjectKey(kind, id)
}

func VideoReferenceMaxJSONBytes() int64 {
	return videoReferenceMaxBodyBytes
}

func VideoReferenceKindMaxBytes(kind string) int64 {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "image":
		return VideoReferenceImageMaxBytes
	case "video":
		return SeedanceReferenceVideoMaxBytes
	case "audio":
		return VideoReferenceAudioMaxBytes
	case "subtitle":
		return VideoReferenceSubtitleMaxBytes
	default:
		return 0
	}
}

func VideoReferenceUploadMaxBytes(kind, purpose string) int64 {
	kind = strings.ToLower(strings.TrimSpace(kind))
	purpose = strings.ToLower(strings.TrimSpace(purpose))
	if purpose == "" {
		return VideoReferenceKindMaxBytes(kind)
	}
	if kind == "video" && purpose == videoReferencePurposeMediaTool {
		return MediaToolVideoMaxBytes
	}
	if kind == "audio" && purpose == videoReferencePurposeMediaTool {
		return MediaToolAudioMaxBytes
	}
	return 0
}

// ValidateOwnedReferenceVideoMaxBytes ensures a platform-owned transient video
// URL (such as a >200 MiB purpose=media_tool upload) cannot bypass a generative
// video model's reference size limit. External third-party URLs are left to
// their respective adapter/upstream validators without adding external probes.
func ValidateOwnedReferenceVideoMaxBytes(ctx context.Context, rawURL string, maxBytes int64) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" || maxBytes <= 0 {
		return nil
	}
	headCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if token, ok := extractPrivateMediaReferenceToken(rawURL); ok {
		legacy, _ := videoReferenceObjectStore()
		ref, err := decodePrivateMediaReference(videoReferenceKeyring(legacy), token)
		if err != nil {
			return fmt.Errorf("reference video metadata could not be verified")
		}
		if videoReferenceObjectKind(ref.Kind) == ObjectKindTransientVideo && ref.Bytes > maxBytes {
			return fmt.Errorf("reference video exceeds %d MiB limit", maxBytes>>20)
		}
		return nil
	}
	if cosKey, _, err := parseSignedCOSTransientReference(rawURL); err == nil {
		if kind, _, parseErr := ParseObjectKey(cosKey); parseErr == nil && kind == ObjectKindTransientVideo && cosObjectStore != nil {
			meta, headErr := cosObjectStore.Head(headCtx, cosKey)
			if headErr != nil {
				return fmt.Errorf("reference video metadata could not be verified")
			}
			if meta.SizeBytes > maxBytes {
				return fmt.Errorf("reference video exceeds %d MiB limit", maxBytes>>20)
			}
		}
		return nil
	}
	if r2Store, ok := activeR2ReferenceStore(); ok {
		prefix := strings.TrimRight(strings.TrimSpace(r2Store.deliveryBaseURL), "/") + "/o/"
		if strings.HasPrefix(rawURL, prefix) {
			rest := strings.TrimPrefix(rawURL, prefix)
			token := rest
			if slash := strings.IndexByte(token, '/'); slash >= 0 {
				token = token[:slash]
			}
			if q := strings.IndexByte(token, '?'); q >= 0 {
				token = token[:q]
			}
			claims, err := DecodeWorkerToken(r2Store.keyring, token)
			if err != nil {
				return nil
			}
			if claims.Kind == ObjectKindTransientVideo {
				key, keyErr := BuildOpaqueObjectKey(claims.Kind, claims.ObjectID)
				if keyErr == nil {
					meta, headErr := r2Store.Head(headCtx, key)
					if headErr != nil {
						return fmt.Errorf("reference video metadata could not be verified")
					}
					if meta.SizeBytes > maxBytes {
						return fmt.Errorf("reference video exceeds %d MiB limit", maxBytes>>20)
					}
				}
			}
		}
	}
	return nil
}

// ValidateVideoReferenceUploadRequest validates kind, purpose, size, mime, and
// sha256 without touching object storage so callers can reject malformed inputs
// before accounting against usage guards.
func ValidateVideoReferenceUploadRequest(req VideoReferenceUploadRequest) error {
	_, _, _, _, _, err := normalizeVideoReferenceUpload(req)
	return err
}

func CreateVideoReferenceUpload(ctx context.Context, userID, tokenID int, req VideoReferenceUploadRequest) (VideoReferenceUploadSession, error) {
	legacy, err := videoReferenceObjectStore()
	useCOS := mediaStorageBackend == mediaStorageBackendCOS
	if err != nil && !useCOS {
		return VideoReferenceUploadSession{}, err
	}
	store, err := referenceStore(useCOS, legacy)
	if err != nil {
		return VideoReferenceUploadSession{}, err
	}
	kind, purpose, declaredMime, digest, size, err := normalizeVideoReferenceUpload(req)
	if err != nil {
		return VideoReferenceUploadSession{}, err
	}
	if userID <= 0 || tokenID <= 0 {
		return VideoReferenceUploadSession{}, errVideoReferenceUploadInvalid
	}
	stagingID, err := newObjectID()
	if err != nil {
		return VideoReferenceUploadSession{}, errVideoReferenceUploadUnavailable
	}
	objectKind := videoReferenceObjectKind(kind)
	stagingKey, err := referenceObjectKey(useCOS, objectKind, stagingID)
	if err != nil {
		return VideoReferenceUploadSession{}, err
	}
	now := videoReferenceNow().UTC()
	expires := now.Add(videoReferenceUploadTTL)
	if req.Resumable && size > videoReferencePartBytes {
		return createVideoReferenceMultipart(ctx, store, videoReferenceKeyring(legacy), videoReferenceTicket{
			COS: useCOS, UserID: userID, TokenID: tokenID, Kind: kind, Purpose: purpose, Bytes: size,
			SHA256: digest, Mime: declaredMime, StagingID: stagingID, Expiry: expires,
		}, stagingKey)
	}
	put, err := store.PresignConstrainedPut(ctx, stagingKey, videoReferenceUploadTTL, declaredMime, size)
	if err != nil {
		return VideoReferenceUploadSession{}, errVideoReferenceUploadUnavailable
	}
	ticket, err := encodeVideoReferenceTicket(videoReferenceKeyring(legacy), videoReferenceTicket{
		COS:       useCOS,
		UserID:    userID,
		TokenID:   tokenID,
		Kind:      kind,
		Purpose:   purpose,
		Bytes:     size,
		SHA256:    digest,
		Mime:      declaredMime,
		StagingID: stagingID,
		Expiry:    expires,
	})
	if err != nil {
		return VideoReferenceUploadSession{}, errVideoReferenceUploadUnavailable
	}
	method := put.Method
	if method == "" {
		method = http.MethodPut
	}
	return VideoReferenceUploadSession{
		UploadURL:       put.URL,
		UploadMethod:    method,
		RequiredHeaders: put.RequiredHeaders,
		Ticket:          ticket,
		UploadExpiresAt: expires,
		ExpiresAt:       expires,
	}, nil
}

func CompleteVideoReferenceUpload(ctx context.Context, userID, tokenID int, ticketValue string) (VideoReferenceCompleteResult, error) {
	legacy, err := videoReferenceObjectStore()
	ticket, err := decodeVideoReferenceTicket(videoReferenceKeyring(legacy), ticketValue)
	if err != nil {
		return VideoReferenceCompleteResult{}, err
	}
	if ticket.UserID != userID || ticket.TokenID != tokenID {
		return VideoReferenceCompleteResult{}, errVideoReferenceUploadInvalid
	}
	store, err := referenceStore(ticket.COS, legacy)
	if err != nil {
		return VideoReferenceCompleteResult{}, err
	}
	objectKind := videoReferenceObjectKind(ticket.Kind)
	stagingKey, err := referenceObjectKey(ticket.COS, objectKind, ticket.StagingID)
	if err != nil {
		return VideoReferenceCompleteResult{}, err
	}
	if !videoReferenceNow().UTC().Before(ticket.Expiry) {
		abortVideoReferenceMultipart(ctx, store, stagingKey, ticket)
		cleanupVideoReferenceKeys(store, []string{stagingKey})
		return VideoReferenceCompleteResult{}, errVideoReferenceUploadExpired
	}
	publishedID := videoReferencePublishedID(ticket)
	publishedKey, err := referenceObjectKey(ticket.COS, objectKind, publishedID)
	if err != nil {
		return VideoReferenceCompleteResult{}, err
	}
	// Never repair or overwrite the published object: another finalizer may
	// already have returned its URL. Each attempt validates a private snapshot.
	if mime, headErr := publishedVideoReferenceMime(ctx, store, publishedKey, ticket); headErr == nil {
		abortVideoReferenceMultipart(ctx, store, stagingKey, ticket)
		_ = store.Delete(ctx, stagingKey)
		return signCompletedVideoReference(ctx, legacy, publishedID, publishedKey, ticket, mime)
	} else if !errors.Is(headErr, errVideoReferenceUploadMissing) {
		return VideoReferenceCompleteResult{}, headErr
	}
	if mime, ok, priorErr := promotePriorVideoReference(ctx, store, objectKind, publishedKey, ticket, false); priorErr != nil {
		return VideoReferenceCompleteResult{}, priorErr
	} else if ok {
		abortVideoReferenceMultipart(ctx, store, stagingKey, ticket)
		_ = store.Delete(ctx, stagingKey)
		return signCompletedVideoReference(ctx, legacy, publishedID, publishedKey, ticket, mime)
	}
	if ticket.UploadID != "" {
		if err := finishVideoReferenceMultipart(ctx, store, stagingKey, ticket); err != nil {
			return VideoReferenceCompleteResult{}, err
		}
	}
	// Bound expensive initial copy/hash/decode across callers. Replays of
	// already committed immutable objects above never enter this work queue.
	select {
	case videoReferenceCompletionSlots <- struct{}{}:
		defer func() { <-videoReferenceCompletionSlots }()
	case <-ctx.Done():
		return VideoReferenceCompleteResult{}, ctx.Err()
	}
	if !videoReferenceNow().UTC().Before(ticket.Expiry) {
		return VideoReferenceCompleteResult{}, errVideoReferenceUploadExpired
	}
	if mime, existingErr := publishedVideoReferenceMime(ctx, store, publishedKey, ticket); existingErr == nil {
		_ = store.Delete(ctx, stagingKey)
		return signCompletedVideoReference(ctx, legacy, publishedID, publishedKey, ticket, mime)
	} else if !errors.Is(existingErr, errVideoReferenceUploadMissing) {
		return VideoReferenceCompleteResult{}, existingErr
	}
	if mime, ok, priorErr := promotePriorVideoReference(ctx, store, objectKind, publishedKey, ticket, false); priorErr != nil {
		return VideoReferenceCompleteResult{}, priorErr
	} else if ok {
		_ = store.Delete(ctx, stagingKey)
		return signCompletedVideoReference(ctx, legacy, publishedID, publishedKey, ticket, mime)
	}
	candidateID, err := newObjectID()
	if err != nil {
		return VideoReferenceCompleteResult{}, errVideoReferenceUploadUnavailable
	}
	candidateKey, err := referenceObjectKey(ticket.COS, objectKind, candidateID)
	if err != nil {
		return VideoReferenceCompleteResult{}, err
	}
	defer cleanupVideoReferenceKeys(store, []string{candidateKey})
	if err := store.Copy(ctx, stagingKey, candidateKey, ticket.Mime); err != nil {
		if isVideoReferenceObjectMissing(err) {
			// A concurrent successful finalizer may already have consumed staging.
			if mime, publishedErr := publishedVideoReferenceMime(ctx, store, publishedKey, ticket); publishedErr == nil {
				return signCompletedVideoReference(ctx, legacy, publishedID, publishedKey, ticket, mime)
			}
			// Tickets issued before generation keys or under the previous 15m TTL
			// across a 72h generation boundary can already have consumed staging.
			if mime, ok, priorErr := promotePriorVideoReference(ctx, store, objectKind, publishedKey, ticket, true); priorErr != nil {
				return VideoReferenceCompleteResult{}, priorErr
			} else if ok {
				return signCompletedVideoReference(ctx, legacy, publishedID, publishedKey, ticket, mime)
			}
			return VideoReferenceCompleteResult{}, errVideoReferenceUploadMissing
		}
		return VideoReferenceCompleteResult{}, errVideoReferenceUploadUnavailable
	}
	var mime string
	if endpoint := strings.TrimSpace(os.Getenv("REFERENCE_VALIDATOR_URL")); ticket.COS && endpoint != "" {
		mime, err = validateRemoteVideoReference(ctx, store, candidateKey, ticket, endpoint)
	} else {
		mime, err = validateCandidateVideoReference(ctx, store, candidateKey, ticket)
	}
	if err != nil {
		if !errors.Is(err, errVideoReferenceUploadUnavailable) {
			cleanupVideoReferenceKeys(store, []string{stagingKey})
		}
		return VideoReferenceCompleteResult{}, err
	}
	created, err := store.CopyIfAbsent(ctx, candidateKey, publishedKey, mime)
	if err != nil {
		return VideoReferenceCompleteResult{}, errVideoReferenceUploadUnavailable
	}
	if !created {
		mime, err = publishedVideoReferenceMime(ctx, store, publishedKey, ticket)
		if err != nil {
			return VideoReferenceCompleteResult{}, err
		}
	}
	_ = store.Delete(ctx, stagingKey)
	return signCompletedVideoReference(ctx, legacy, publishedID, publishedKey, ticket, mime)
}

func signCompletedVideoReference(ctx context.Context, legacy *R2ObjectStore, publishedID []byte, key string, ticket videoReferenceTicket, mime string) (VideoReferenceCompleteResult, error) {
	// CompleteVideoReferenceUpload rejects expired tickets before any published
	// HEAD replay and again before starting queued work. For images, that valid
	// start authorizes completing a long decode; expiry must not discard its
	// already-validated result. Audio/video retain their original final check.
	if ticket.Kind != "image" && !videoReferenceNow().UTC().Before(ticket.Expiry) {
		return VideoReferenceCompleteResult{}, errVideoReferenceUploadExpired
	}
	backend := mediaObjectStoreForKey(key)
	if backend == nil {
		return VideoReferenceCompleteResult{}, errVideoReferenceUploadUnavailable
	}
	if cos, ok := backend.(*COSObjectStore); ok {
		// Record the full retention lease once at completion so subsequent
		// generation-time private-ref expansions presign without Postgres writes.
		if err := cos.RetainReference(ctx, key, videoReferenceReadTTL+privateMediaResolvedReadTTL); err != nil {
			return VideoReferenceCompleteResult{}, errVideoReferenceUploadUnavailable
		}
	}
	refURL, expires, err := mintPrivateMediaReferenceURL(ctx, videoReferenceKeyring(legacy), ticket, publishedID, mime)
	if err != nil {
		return VideoReferenceCompleteResult{}, errVideoReferenceUploadUnavailable
	}
	parsed, parseErr := url.Parse(refURL)
	if parseErr != nil || (parsed.Scheme != "https" && !(parsed.Scheme == "http" && IsAllowedDedicatedHTTPHost(canonicalHost(parsed.Host)))) || parsed.Hostname() == "" || parsed.User != nil {
		return VideoReferenceCompleteResult{}, errVideoReferenceUploadUnavailable
	}
	return VideoReferenceCompleteResult{
		URL:       refURL,
		Kind:      ticket.Kind,
		Mime:      mime,
		Bytes:     ticket.Bytes,
		SHA256:    hex.EncodeToString(ticket.SHA256[:]),
		ExpiresAt: expires,
	}, nil
}

func isVideoReferenceObjectMissing(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "object not found") || strings.Contains(msg, "nosuchkey")
}

// The key binds the ticket digest, and only CopyIfAbsent publishes it after
// candidate validation. No write or delete path can mutate published bytes.
// Replays need Head only, not another full-object hash or decode.
func publishedVideoReferenceMime(ctx context.Context, store referenceObjectStore, key string, ticket videoReferenceTicket) (string, error) {
	meta, err := store.Head(ctx, key)
	if err != nil {
		if isVideoReferenceObjectMissing(err) {
			return "", errVideoReferenceUploadMissing
		}
		return "", errVideoReferenceUploadUnavailable
	}
	if meta.SizeBytes != ticket.Bytes {
		return "", errVideoReferenceUploadMismatch
	}
	mime, ok := canonicalVideoReferenceMime(ticket.Kind, meta.ContentType)
	if !ok {
		return "", errVideoReferenceUploadFormat
	}
	return mime, nil
}

// Both local completion and the isolated validator use these exact parsers.
type referenceValidationSource interface {
	Head(context.Context, string) (ObjectMeta, error)
	Get(context.Context, string) (io.ReadCloser, ObjectMeta, error)
	GetRange(context.Context, string, int64, int64) ([]byte, ObjectMeta, error)
}

func validateCandidateVideoReference(ctx context.Context, store referenceValidationSource, key string, ticket videoReferenceTicket) (string, error) {
	meta, err := store.Head(ctx, key)
	if err != nil {
		return "", errVideoReferenceUploadMissing
	}
	if meta.SizeBytes != ticket.Bytes {
		return "", errVideoReferenceUploadMismatch
	}
	if ticket.Kind == "image" {
		return inspectStoredReferenceImage(ctx, store, key, ticket, true)
	}
	if ticket.Kind == "audio" {
		data, err := readStoredVideoReference(ctx, store, key, ticket.Bytes)
		if err != nil {
			return "", err
		}
		sum := sha256.Sum256(data)
		if !hmac.Equal(sum[:], ticket.SHA256[:]) {
			return "", errVideoReferenceUploadMismatch
		}
		return inspectStoredVideoReferenceBytes(ctx, data, ticket.Kind)
	}
	sum, written, err := hashStoredVideoReference(ctx, store, key, ticket.Bytes)
	if err != nil {
		return "", errVideoReferenceUploadUnavailable
	}
	if written != ticket.Bytes || !hmac.Equal(sum[:], ticket.SHA256[:]) {
		return "", errVideoReferenceUploadMismatch
	}
	return inspectStoredVideoReference(ctx, store, key, ticket)
}

func hashStoredVideoReference(ctx context.Context, store referenceValidationSource, key string, expected int64) ([32]byte, int64, error) {
	var sum [32]byte
	reader, _, err := store.Get(ctx, key)
	if err != nil {
		return sum, 0, err
	}
	defer func() { _ = reader.Close() }()
	hasher := sha256.New()
	written, err := io.Copy(hasher, &contextReader{ctx: ctx, r: io.LimitReader(reader, expected+1)})
	if err != nil {
		return sum, 0, err
	}
	copy(sum[:], hasher.Sum(nil))
	return sum, written, nil
}

func inspectStoredVideoReference(ctx context.Context, store referenceValidationSource, key string, ticket videoReferenceTicket) (string, error) {
	switch ticket.Kind {
	case "image":
		return inspectStoredReferenceImage(ctx, store, key, ticket, false)
	case "audio":
		data, err := readStoredVideoReference(ctx, store, key, ticket.Bytes)
		if err != nil {
			return "", err
		}
		return inspectStoredVideoReferenceBytes(ctx, data, ticket.Kind)
	case "subtitle":
		data, err := readStoredVideoReference(ctx, store, key, ticket.Bytes)
		if err != nil {
			return "", err
		}
		return inspectStoredVideoReferenceBytes(ctx, data, ticket.Kind)
	default:
		reader := newByteRangeReader(ctx, func(ctx context.Context, offset, length, _ int64) ([]byte, error) {
			data, _, err := store.GetRange(ctx, key, offset, length)
			return data, err
		}, ticket.Bytes, MediaDurationBudgetBytes)
		if _, err := measureSeedanceVideoMetadata(reader, ticket.Bytes); err != nil {
			return "", errVideoReferenceUploadFormat
		}
		head, _, err := store.GetRange(ctx, key, 0, 16)
		if err != nil {
			return "", errVideoReferenceUploadUnavailable
		}
		return seedanceVideoContentType(head), nil
	}
}

func inspectStoredVideoReferenceBytes(ctx context.Context, data []byte, kind string) (string, error) {
	switch kind {
	case "image":
		mime, err := seedanceReferenceImageType(data)
		if err != nil {
			return "", errVideoReferenceUploadFormat
		}
		return mime, nil
	case "audio":
		probeCtx, cancel := context.WithTimeout(ctx, ReferenceAudioProbeTimeout)
		defer cancel()
		ext := referenceAudioExtension("", "", data)
		// Headerless MP3 starts with an MPEG Layer III frame sync; the strict
		// decoder below still validates the complete stream.
		if ext == "" && len(data) >= 4 && data[0] == 0xff && data[1]&0xe0 == 0xe0 && data[1]&0x06 == 0x02 {
			ext = ".mp3"
		}
		if ext != ".mp3" && ext != ".wav" {
			return "", errVideoReferenceUploadFormat
		}
		audio, err := measureReferenceAudioBytes(probeCtx, data, "audio"+ext, "")
		if err != nil {
			return "", errVideoReferenceUploadFormat
		}
		_ = audio
		if ext == ".wav" {
			return "audio/wav", nil
		}
		return "audio/mpeg", nil
	case "subtitle":
		if len(data) == 0 || int64(len(data)) > VideoReferenceSubtitleMaxBytes || bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
			return "", errVideoReferenceUploadFormat
		}
		if strings.TrimSpace(string(data)) == "" {
			return "", errVideoReferenceUploadFormat
		}
		return "text/plain", nil
	default:
		return "", errVideoReferenceUploadFormat
	}
}

func seedanceVideoContentType(head []byte) string {
	if len(head) >= 12 && string(head[4:8]) == "ftyp" {
		if string(head[8:12]) == "qt  " {
			return "video/quicktime"
		}
		return "video/mp4"
	}
	if http.DetectContentType(head) == "video/mp4" {
		return "video/mp4"
	}
	return "video/quicktime"
}

func readStoredVideoReference(ctx context.Context, store referenceValidationSource, key string, expected int64) ([]byte, error) {
	reader, _, err := store.Get(ctx, key)
	if err != nil {
		return nil, errVideoReferenceUploadUnavailable
	}
	defer func() { _ = reader.Close() }()
	data, err := io.ReadAll(&contextReader{ctx: ctx, r: io.LimitReader(reader, expected+1)})
	if err != nil {
		return nil, errVideoReferenceUploadUnavailable
	}
	if int64(len(data)) != expected {
		return nil, errVideoReferenceUploadMismatch
	}
	return data, nil
}

func cleanupVideoReferenceKeys(store referenceObjectStore, keys []string) {
	if store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, key := range keys {
		if strings.TrimSpace(key) == "" {
			continue
		}
		if err := store.Delete(ctx, key); err != nil {
			common.SysError("video reference upload cleanup failed")
		}
	}
}

func videoReferencePublishedID(ticket videoReferenceTicket) []byte {
	return videoReferencePublishedIDWithTTL(ticket, videoReferenceUploadTTL)
}

func videoReferencePublishedIDWithTTL(ticket videoReferenceTicket, ttl time.Duration) []byte {
	legacyID := legacyVideoReferencePublishedID(ticket)
	if legacyID == nil {
		return nil
	}
	hasher := sha256.New()
	_, _ = hasher.Write([]byte("vr-upload-generation-v1|"))
	_, _ = hasher.Write(legacyID)
	// Use signed ticket issuance, not completion time: retries on either side
	// of a generation change must keep the same published identity.
	_, _ = hasher.Write(videoReferenceGeneration(ticket.Expiry.Add(-ttl)))
	return hasher.Sum(nil)[:16]
}

func promotePriorVideoReference(ctx context.Context, store referenceObjectStore, objectKind ObjectKind, publishedKey string, ticket videoReferenceTicket, includeLegacy bool) (string, bool, error) {
	candidates := [][]byte{videoReferencePublishedIDWithTTL(ticket, previousVideoReferenceUploadTTL)}
	if includeLegacy {
		candidates = append(candidates, legacyVideoReferencePublishedID(ticket))
	}
	for _, id := range candidates {
		priorKey, keyErr := referenceObjectKey(ticket.COS, objectKind, id)
		if keyErr != nil || priorKey == publishedKey {
			continue
		}
		mime, priorErr := publishedVideoReferenceMime(ctx, store, priorKey, ticket)
		if priorErr != nil {
			continue
		}
		if _, copyErr := store.CopyIfAbsent(ctx, priorKey, publishedKey, mime); copyErr != nil {
			return "", false, errVideoReferenceUploadUnavailable
		}
		return mime, true, nil
	}
	return "", false, nil
}

func legacyVideoReferencePublishedID(ticket videoReferenceTicket) []byte {
	hasher := sha256.New()
	_, _ = hasher.Write([]byte(videoReferenceFinalDomain))
	var ids [25]byte
	userID, userOK := common.SafeInt64ToUint64(int64(ticket.UserID))
	tokenID, tokenOK := common.SafeInt64ToUint64(int64(ticket.TokenID))
	size, sizeOK := common.SafeInt64ToUint64(ticket.Bytes)
	kindCode, kindOK := videoReferenceKindCode(ticket.Kind, ticket.Purpose)
	if !userOK || !tokenOK || !sizeOK || !kindOK || userID == 0 || tokenID == 0 || size == 0 {
		return nil
	}
	binary.BigEndian.PutUint64(ids[0:8], userID)
	binary.BigEndian.PutUint64(ids[8:16], tokenID)
	binary.BigEndian.PutUint64(ids[16:24], size)
	ids[24] = kindCode
	_, _ = hasher.Write(ids[:])
	_, _ = hasher.Write(ticket.SHA256[:])
	return hasher.Sum(nil)[:16]
}

func videoReferenceObjectKind(kind string) ObjectKind {
	if kind == "image" {
		return ObjectKindTransientImage
	}
	return ObjectKindTransientVideo
}

func videoReferenceObjectStore() (*R2ObjectStore, error) {
	if transientObjectStore == nil {
		return nil, errVideoReferenceUploadUnavailable
	}
	store, ok := transientObjectStore.(*R2ObjectStore)
	if !ok || store.presigner == nil || store.keyring == nil {
		return nil, errVideoReferenceUploadUnavailable
	}
	return store, nil
}

func normalizeVideoReferenceUpload(req VideoReferenceUploadRequest) (string, string, string, [32]byte, int64, error) {
	var digest [32]byte
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	purpose := strings.ToLower(strings.TrimSpace(req.Purpose))
	max := VideoReferenceUploadMaxBytes(kind, purpose)
	if max <= 0 {
		return "", "", "", digest, 0, errVideoReferenceUploadInvalid
	}
	if req.Bytes <= 0 || req.Bytes > max {
		return "", "", "", digest, 0, errVideoReferenceUploadInvalid
	}
	mime, ok := canonicalVideoReferenceMime(kind, req.Mime)
	if !ok {
		return "", "", "", digest, 0, errVideoReferenceUploadFormat
	}
	sum, err := parseVideoReferenceSHA256(req.SHA256)
	if err != nil {
		return "", "", "", digest, 0, err
	}
	return kind, purpose, mime, sum, req.Bytes, nil
}

func canonicalVideoReferenceMime(kind, raw string) (string, bool) {
	mime := strings.ToLower(strings.TrimSpace(raw))
	if slash := strings.IndexByte(mime, ';'); slash >= 0 {
		mime = strings.TrimSpace(mime[:slash])
	}
	switch kind {
	case "image":
		switch mime {
		case "image/png", "image/jpeg", "image/webp", "image/gif", "image/bmp", "image/tiff":
			return mime, true
		case "image/jpg":
			return "image/jpeg", true
		}
	case "video":
		switch mime {
		case "video/mp4", "video/quicktime":
			return mime, true
		}
	case "audio":
		switch mime {
		case "audio/mpeg", "audio/mp3":
			return "audio/mpeg", true
		case "audio/wav", "audio/wave", "audio/x-wav":
			return "audio/wav", true
		}
	case "subtitle":
		switch mime {
		case "text/plain", "application/x-subrip", "text/srt", "text/x-srt":
			return "text/plain", true
		}
	}
	return "", false
}

func parseVideoReferenceSHA256(raw string) ([32]byte, error) {
	var digest [32]byte
	value := strings.ToLower(strings.TrimSpace(raw))
	if len(value) != 64 {
		return digest, errVideoReferenceUploadInvalid
	}
	for _, r := range value {
		if !unicode.Is(unicode.ASCII_Hex_Digit, r) {
			return digest, errVideoReferenceUploadInvalid
		}
	}
	decoded, err := hex.DecodeString(value)
	if err != nil || len(decoded) != 32 {
		return digest, errVideoReferenceUploadInvalid
	}
	copy(digest[:], decoded)
	return digest, nil
}

func encodeVideoReferenceTicket(keyring *DeliveryKeyring, ticket videoReferenceTicket) (string, error) {
	if keyring == nil {
		return "", fmt.Errorf("delivery signing key is not configured")
	}
	if err := validateObjectID(ticket.StagingID); err != nil {
		return "", err
	}
	kindCode, ok := videoReferenceKindCode(ticket.Kind, ticket.Purpose)
	if !ok {
		return "", errVideoReferenceUploadInvalid
	}
	expUnix, ok := common.SafeInt64ToUint64(ticket.Expiry.Unix())
	if !ok {
		return "", fmt.Errorf("invalid token expiry")
	}
	userID, ok := common.SafeInt64ToUint64(int64(ticket.UserID))
	if !ok || ticket.UserID <= 0 {
		return "", errVideoReferenceUploadInvalid
	}
	tokenID, ok := common.SafeInt64ToUint64(int64(ticket.TokenID))
	if !ok || ticket.TokenID <= 0 {
		return "", errVideoReferenceUploadInvalid
	}
	size, ok := common.SafeInt64ToUint64(ticket.Bytes)
	if !ok || ticket.Bytes <= 0 || ticket.Bytes > VideoReferenceUploadMaxBytes(ticket.Kind, ticket.Purpose) {
		return "", errVideoReferenceUploadInvalid
	}
	mime := []byte(ticket.Mime)
	mimeLength := len(mime)
	if mimeLength < 1 || mimeLength > 64 {
		return "", errVideoReferenceUploadInvalid
	}
	kid := keyring.currentID
	key, ok := keyring.lookup(kid)
	if !ok {
		return "", fmt.Errorf("delivery signing key is not configured")
	}
	payload := make([]byte, 83+len(mime))
	payload[0] = videoReferenceTicketVersion
	if ticket.COS {
		payload[0] = 0x02
	}
	binary.BigEndian.PutUint64(payload[1:9], userID)
	binary.BigEndian.PutUint64(payload[9:17], tokenID)
	payload[17] = kindCode
	binary.BigEndian.PutUint64(payload[18:26], size)
	copy(payload[26:58], ticket.SHA256[:])
	copy(payload[58:74], ticket.StagingID)
	binary.BigEndian.PutUint64(payload[74:82], expUnix)
	payload[82] = byte(mimeLength)
	copy(payload[83:], mime)
	if ticket.UploadID != "" {
		if len(ticket.UploadID) > 2048 {
			return "", errVideoReferenceUploadInvalid
		}
		payload[0] += 2
		payload = append(payload, []byte(ticket.UploadID)...)
	}
	mac := signDeliveryToken(key, videoReferenceTicketDomain, kid, payload)
	return base64.RawURLEncoding.EncodeToString(payload) + "." + kid + "." + base64.RawURLEncoding.EncodeToString(mac), nil
}

func decodeVideoReferenceTicket(keyring *DeliveryKeyring, raw string) (videoReferenceTicket, error) {
	var ticket videoReferenceTicket
	parts := strings.Split(strings.TrimSpace(raw), ".")
	if len(parts) != 3 {
		return ticket, errVideoReferenceUploadInvalid
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || len(payload) < 84 || payload[0] < 1 || payload[0] > 4 {
		return ticket, errVideoReferenceUploadInvalid
	}
	mimeLen := int(payload[82])
	baseLen := 83 + mimeLen
	if mimeLen <= 0 || mimeLen > 64 || (payload[0] <= 2 && len(payload) != baseLen) || (payload[0] > 2 && (len(payload) <= baseLen || len(payload) > baseLen+2048)) {
		return ticket, errVideoReferenceUploadInvalid
	}
	kid := parts[1]
	providedMAC, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return ticket, errVideoReferenceUploadInvalid
	}
	if keyring == nil {
		return ticket, errVideoReferenceUploadInvalid
	}
	key, ok := keyring.lookup(kid)
	if !ok {
		return ticket, errVideoReferenceUploadInvalid
	}
	want := signDeliveryToken(key, videoReferenceTicketDomain, kid, payload)
	if !hmac.Equal(providedMAC, want) {
		return ticket, errVideoReferenceUploadInvalid
	}
	userID, userOK := common.SafeUint64ToInt(binary.BigEndian.Uint64(payload[1:9]))
	tokenID, tokenOK := common.SafeUint64ToInt(binary.BigEndian.Uint64(payload[9:17]))
	if !userOK || !tokenOK || userID == 0 || tokenID == 0 {
		return ticket, errVideoReferenceUploadInvalid
	}
	kind, purpose, ok := videoReferenceKindAndPurpose(payload[17])
	if !ok {
		return ticket, errVideoReferenceUploadInvalid
	}
	size, ok := common.SafeUint64ToInt64(binary.BigEndian.Uint64(payload[18:26]))
	if !ok || size == 0 || size > VideoReferenceUploadMaxBytes(kind, purpose) {
		return ticket, errVideoReferenceUploadInvalid
	}
	expUnix, ok := common.SafeUint64ToInt64(binary.BigEndian.Uint64(payload[74:82]))
	if !ok {
		return ticket, errVideoReferenceUploadInvalid
	}
	var digest [32]byte
	copy(digest[:], payload[26:58])
	stagingID := append([]byte(nil), payload[58:74]...)
	if err := validateObjectID(stagingID); err != nil {
		return ticket, errVideoReferenceUploadInvalid
	}
	mime := string(payload[83:baseLen])
	if _, ok := canonicalVideoReferenceMime(kind, mime); !ok {
		return ticket, errVideoReferenceUploadInvalid
	}
	ticket = videoReferenceTicket{
		COS:       payload[0] == 0x02 || payload[0] == 0x04,
		UserID:    userID,
		TokenID:   tokenID,
		Kind:      kind,
		Purpose:   purpose,
		Bytes:     size,
		SHA256:    digest,
		Mime:      mime,
		StagingID: stagingID,
		Expiry:    time.Unix(expUnix, 0).UTC(),
	}
	if payload[0] > 2 {
		ticket.UploadID = string(payload[baseLen:])
	}
	return ticket, nil
}

func videoReferenceKindCode(kind, purpose string) (byte, bool) {
	switch kind {
	case "image":
		if purpose == "" {
			return videoReferenceKindImage, true
		}
	case "video":
		switch purpose {
		case "":
			return videoReferenceKindVideo, true
		case videoReferencePurposeMediaTool:
			return videoReferenceKindToolVideo, true
		}
	case "audio":
		switch purpose {
		case "":
			return videoReferenceKindAudio, true
		case videoReferencePurposeMediaTool:
			return videoReferenceKindToolAudio, true
		}
	case "subtitle":
		if purpose == "" {
			return videoReferenceKindSubtitle, true
		}
	}
	return 0, false
}

func videoReferenceKindAndPurpose(code byte) (string, string, bool) {
	switch code {
	case videoReferenceKindImage:
		return "image", "", true
	case videoReferenceKindVideo:
		return "video", "", true
	case videoReferenceKindAudio:
		return "audio", "", true
	case videoReferenceKindToolVideo:
		return "video", videoReferencePurposeMediaTool, true
	case videoReferenceKindToolAudio:
		return "audio", videoReferencePurposeMediaTool, true
	case videoReferenceKindSubtitle:
		return "subtitle", "", true
	default:
		return "", "", false
	}
}

func VideoReferenceUploadErrorStatus(err error) (int, string, string) {
	switch {
	case errors.Is(err, errVideoReferenceUploadUnavailable):
		return http.StatusServiceUnavailable, "video_reference_upload_unavailable", "暂时无法接收文件，请稍后重试"
	case errors.Is(err, errVideoReferenceUploadExpired):
		return http.StatusBadRequest, "video_reference_upload_expired", "上传已过期，请重新上传"
	case errors.Is(err, errVideoReferenceUploadMissing):
		return http.StatusBadRequest, "video_reference_upload_incomplete", "还没有收到文件，请先把文件传完再确认"
	case errors.Is(err, errVideoReferenceUploadMismatch):
		return http.StatusBadRequest, "video_reference_upload_mismatch", "文件内容和声明不一致，请重新上传"
	case errors.Is(err, errVideoReferenceUploadFormat):
		return http.StatusBadRequest, "video_reference_upload_invalid", "无法识别文件。图片用 PNG、JPEG、WebP、GIF、BMP 或 TIFF。视频用 MP4 或 MOV。音频用 MP3 或 WAV。"
	case errors.Is(err, errVideoReferenceSyncBlobNotFound):
		return http.StatusNotFound, "sync_blob_not_found", "云端素材记录不存在或尚未就绪"
	case errors.Is(err, errVideoReferenceSyncHandoffUnavailable):
		return http.StatusServiceUnavailable, "sync_handoff_unavailable", "同区素材直转暂不可用，请改用常规上传"
	default:
		var syncErr *CloudSyncError
		if errors.As(err, &syncErr) {
			if syncErr.HTTPStatus == http.StatusServiceUnavailable && (syncErr.Code == "sync_not_configured" || syncErr.Code == "sync_disabled") {
				return http.StatusServiceUnavailable, "sync_handoff_unavailable", "同区素材直转暂不可用，请改用常规上传"
			}
			status := syncErr.HTTPStatus
			if status <= 0 {
				status = http.StatusBadRequest
			}
			code := strings.TrimSpace(syncErr.Code)
			if code == "" {
				code = "invalid_request_error"
			}
			return status, code, syncErr.Message
		}
		return http.StatusBadRequest, "invalid_request_error", "请检查文件类型、大小和校验后再上传"
	}
}

func DecodeVideoReferenceUploadJSON(data []byte, dest any) error {
	if int64(len(data)) > videoReferenceMaxBodyBytes {
		return errVideoReferenceUploadInvalid
	}
	if bytes.ContainsRune(bytes.TrimSpace(data), 0) {
		return errVideoReferenceUploadInvalid
	}
	return common.Unmarshal(data, dest)
}
