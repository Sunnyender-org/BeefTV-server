package service

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

type VideoReferenceFromSyncBlobRequest struct {
	Kind    string `json:"kind"`
	Purpose string `json:"purpose,omitempty"`
	Bytes   int64  `json:"bytes"`
	SHA256  string `json:"sha256"`
	Mime    string `json:"mime"`
}

func ValidateVideoReferenceFromSyncBlobRequest(req VideoReferenceFromSyncBlobRequest) error {
	_, _, _, _, _, err := normalizeVideoReferenceUpload(VideoReferenceUploadRequest{
		Kind:    req.Kind,
		Purpose: req.Purpose,
		Bytes:   req.Bytes,
		SHA256:  req.SHA256,
		Mime:    req.Mime,
	})
	return err
}

type cosCloudSyncSource interface {
	Bucket() string
	Region() string
}

var (
	_ cosCloudSyncSource = (*COSCloudSyncStore)(nil)
	// syncBlobValidateRemote enforces remote isolated validation so media bytes
	// never traverse the Go API process on the cloud-sync handoff fast path.
	syncBlobValidateRemote = validateRemoteVideoReference
)

// CreateVideoReferenceFromSyncBlob promotes an owned cloud-sync blob directly
// into the reference object store via same-region server-side COS CopyObject,
// so callers never re-download and re-upload large media bytes through proxy hops.
func CreateVideoReferenceFromSyncBlob(ctx context.Context, userID, tokenID int, teamPublicID string, req VideoReferenceFromSyncBlobRequest) (VideoReferenceCompleteResult, error) {
	if userID <= 0 || tokenID <= 0 {
		return VideoReferenceCompleteResult{}, errVideoReferenceUploadInvalid
	}
	kind, purpose, declaredMime, digest, size, err := normalizeVideoReferenceUpload(VideoReferenceUploadRequest{
		Kind:    req.Kind,
		Purpose: req.Purpose,
		Bytes:   req.Bytes,
		SHA256:  req.SHA256,
		Mime:    req.Mime,
	})
	if err != nil {
		return VideoReferenceCompleteResult{}, err
	}
	shaHex := hex.EncodeToString(digest[:])

	validatorEndpoint := strings.TrimSpace(os.Getenv("REFERENCE_VALIDATOR_URL"))
	if mediaStorageBackend != mediaStorageBackendCOS || cosObjectStore == nil || model.DB == nil || validatorEndpoint == "" {
		return VideoReferenceCompleteResult{}, errVideoReferenceSyncHandoffUnavailable
	}
	syncStore, cfg, err := requireCloudSyncStoreAndUser(userID)
	if err != nil {
		return VideoReferenceCompleteResult{}, err
	}
	space, err := resolveCloudSyncSpace(ctx, userID, teamPublicID, cfg)
	if err != nil {
		return VideoReferenceCompleteResult{}, err
	}
	var blob model.CloudSyncBlob
	if err := model.DB.WithContext(ctx).
		Where("team_id = ? AND user_id = ? AND status = ? AND sha256 = ?", space.TeamID, space.OwnerUserID, model.CloudSyncBlobStatusReady, shaHex).
		First(&blob).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return VideoReferenceCompleteResult{}, errVideoReferenceSyncBlobNotFound
		}
		return VideoReferenceCompleteResult{}, errVideoReferenceSyncHandoffUnavailable
	}
	if !IsValidCloudSyncObjectKey(blob.ObjectKey) || !strings.HasPrefix(blob.ObjectKey, space.objectPrefix()) || !strings.HasSuffix(blob.ObjectKey, "/"+shaHex) {
		return VideoReferenceCompleteResult{}, newCloudSyncError(http.StatusForbidden, "sync_access_denied", "无权访问该素材对象")
	}
	rowBackend := normalizeCloudSyncStorageBackend(blob.StorageBackend)
	if rowBackend == model.CloudSyncStorageBackendR2 {
		return VideoReferenceCompleteResult{}, errVideoReferenceSyncHandoffUnavailable
	}
	rowStore := cloudSyncStoreForBackend(rowBackend, syncStore)
	syncSrc, ok := rowStore.(cosCloudSyncSource)
	if !ok {
		return VideoReferenceCompleteResult{}, errVideoReferenceSyncHandoffUnavailable
	}
	srcBucket := strings.TrimSpace(syncSrc.Bucket())
	srcRegion := strings.TrimSpace(syncSrc.Region())
	dstRegion := strings.TrimSpace(cosObjectStore.Region())
	if !cosVideoBucket.MatchString(srcBucket) || srcRegion == "" || dstRegion == "" || !strings.EqualFold(srcRegion, dstRegion) {
		return VideoReferenceCompleteResult{}, errVideoReferenceSyncHandoffUnavailable
	}
	if blob.SizeBytes != size {
		return VideoReferenceCompleteResult{}, errVideoReferenceUploadMismatch
	}

	now := videoReferenceNow().UTC()
	ticket := videoReferenceTicket{
		COS:     true,
		UserID:  userID,
		TokenID: tokenID,
		Kind:    kind,
		Purpose: purpose,
		Bytes:   size,
		SHA256:  digest,
		Mime:    declaredMime,
		Expiry:  now.Add(videoReferenceUploadTTL),
	}
	objectKind := videoReferenceObjectKind(kind)
	publishedID := videoReferencePublishedID(ticket)
	publishedKey, err := referenceObjectKey(true, objectKind, publishedID)
	if err != nil {
		return VideoReferenceCompleteResult{}, err
	}
	legacy, _ := videoReferenceObjectStore()
	if mime, headErr := publishedVideoReferenceMime(ctx, cosObjectStore, publishedKey, ticket); headErr == nil {
		return signCompletedVideoReference(ctx, legacy, publishedID, publishedKey, ticket, mime)
	} else if !errors.Is(headErr, errVideoReferenceUploadMissing) {
		return VideoReferenceCompleteResult{}, headErr
	}
	if mime, ok, priorErr := promotePriorVideoReference(ctx, cosObjectStore, objectKind, publishedKey, ticket, false); priorErr != nil {
		return VideoReferenceCompleteResult{}, priorErr
	} else if ok {
		return signCompletedVideoReference(ctx, legacy, publishedID, publishedKey, ticket, mime)
	}

	select {
	case videoReferenceCompletionSlots <- struct{}{}:
		defer func() { <-videoReferenceCompletionSlots }()
	case <-ctx.Done():
		return VideoReferenceCompleteResult{}, ctx.Err()
	}

	if ticket.Kind != "image" && !videoReferenceNow().UTC().Before(ticket.Expiry) {
		return VideoReferenceCompleteResult{}, errVideoReferenceUploadExpired
	}
	if mime, existingErr := publishedVideoReferenceMime(ctx, cosObjectStore, publishedKey, ticket); existingErr == nil {
		return signCompletedVideoReference(ctx, legacy, publishedID, publishedKey, ticket, mime)
	} else if !errors.Is(existingErr, errVideoReferenceUploadMissing) {
		return VideoReferenceCompleteResult{}, existingErr
	}
	if mime, ok, priorErr := promotePriorVideoReference(ctx, cosObjectStore, objectKind, publishedKey, ticket, false); priorErr != nil {
		return VideoReferenceCompleteResult{}, priorErr
	} else if ok {
		return signCompletedVideoReference(ctx, legacy, publishedID, publishedKey, ticket, mime)
	}

	candidateID, err := newObjectID()
	if err != nil {
		return VideoReferenceCompleteResult{}, errVideoReferenceSyncHandoffUnavailable
	}
	candidateKey, err := referenceObjectKey(true, objectKind, candidateID)
	if err != nil {
		return VideoReferenceCompleteResult{}, err
	}
	defer cleanupVideoReferenceKeys(cosObjectStore, []string{candidateKey})

	if err := cosObjectStore.CopyFromExternalBucket(ctx, srcBucket, blob.ObjectKey, candidateKey, declaredMime); err != nil {
		if errors.Is(err, errVideoReferenceSyncBlobNotFound) {
			return VideoReferenceCompleteResult{}, errVideoReferenceSyncBlobNotFound
		}
		common.SysError("video reference sync blob copy failed")
		return VideoReferenceCompleteResult{}, errVideoReferenceSyncHandoffUnavailable
	}

	mime, err := syncBlobValidateRemote(ctx, cosObjectStore, candidateKey, ticket, validatorEndpoint)
	if err != nil {
		if errors.Is(err, errVideoReferenceUploadUnavailable) {
			return VideoReferenceCompleteResult{}, errVideoReferenceSyncHandoffUnavailable
		}
		return VideoReferenceCompleteResult{}, err
	}
	created, err := cosObjectStore.CopyIfAbsent(ctx, candidateKey, publishedKey, mime)
	if err != nil {
		return VideoReferenceCompleteResult{}, errVideoReferenceSyncHandoffUnavailable
	}
	if !created {
		mime, err = publishedVideoReferenceMime(ctx, cosObjectStore, publishedKey, ticket)
		if err != nil {
			if errors.Is(err, errVideoReferenceUploadUnavailable) {
				return VideoReferenceCompleteResult{}, errVideoReferenceSyncHandoffUnavailable
			}
			return VideoReferenceCompleteResult{}, err
		}
	}
	return signCompletedVideoReference(ctx, legacy, publishedID, publishedKey, ticket, mime)
}
