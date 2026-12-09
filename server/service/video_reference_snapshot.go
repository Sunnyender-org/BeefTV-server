package service

import (
	"bytes"
	"context"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// SnapshotReferenceVideo publishes precisely the measured bytes. A fresh opaque
// key is never exposed for writing to the client or reused for another input.
func SnapshotReferenceVideo(ctx context.Context, data []byte) (key, readURL string, err error) {
	id, err := newObjectID()
	if err != nil {
		return "", "", err
	}
	key, err = newMediaObjectKey(ObjectKindTransientVideo, id)
	if err != nil {
		return "", "", err
	}
	store := mediaObjectStoreForKey(key)
	if store == nil {
		return "", "", fmt.Errorf("reference video storage unavailable")
	}
	if cos, ok := store.(*COSObjectStore); ok {
		err = cos.putReferenceImage(ctx, key, data, "video/mp4")
	} else {
		_, err = store.Put(ctx, key, bytes.NewReader(data), "video/mp4")
	}
	if err == nil {
		readURL, err = signedReferenceMediaURL(ctx, key, "video/mp4", videoReferenceReadTTL)
	}
	if err != nil {
		CleanupReferenceVideos([]string{key})
		return "", "", fmt.Errorf("could not store reference video snapshot")
	}
	return key, readURL, nil
}

// Cleanup failure must not delay a customer's refund or hide a generated video.
// Keys remain in private task data for operator reconciliation; Delete is
// idempotent, matching the existing managed-video cleanup policy.
// CleanupReferenceVideos deletes the given managed objects and reports whether
// every delete was attempted without a storage error, so a caller that tracks
// ownership does not silently forget an object that storage refused to release.
// referenceVideoCleanup lets a test observe the release decision without an
// object store; production always deletes through DeleteManagedVideoObject.
var referenceVideoCleanup func(keys []string) bool

// SetReferenceVideoCleanupForTest replaces the object deletion used when a task
// releases its reference media.
func SetReferenceVideoCleanupForTest(fn func(keys []string) bool) func() {
	previous := referenceVideoCleanup
	referenceVideoCleanup = fn
	return func() { referenceVideoCleanup = previous }
}

func CleanupReferenceVideos(keys []string) bool {
	if referenceVideoCleanup != nil {
		return referenceVideoCleanup(keys)
	}
	if len(keys) == 0 {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	released := true
	for _, key := range keys {
		if err := DeleteManagedVideoObject(ctx, key); err != nil {
			common.SysError("reference video cleanup failed for object " + key)
			released = false
		}
	}
	return released
}
