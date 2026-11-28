package service

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Opaque artifacts use the same R2 store as transient delivery. A copy gets its
// own lifecycle/key: deleting an audit or workspace artifact cannot remove the
// source result. Local historical artifacts retain their ordinary data path.
type mediaArtifactStore interface {
	ObjectStore
	Head(context.Context, string) (ObjectMeta, error)
	CopyIfAbsent(context.Context, string, string, string) (bool, error)
}

func artifactMediaStore(key string) mediaArtifactStore {
	store := GetArtifactObjectStore()
	if hybrid, ok := store.(*HybridObjectStore); ok {
		var err error
		store, err = hybrid.backendForKey(key)
		if err != nil {
			return nil
		}
	}
	remote, _ := store.(mediaArtifactStore)
	return remote
}

func artifactR2Store(key string) *R2ObjectStore {
	r2, _ := artifactMediaStore(key).(*R2ObjectStore)
	return r2
}

func copyR2MediaArtifact(ctx context.Context, store mediaArtifactStore, sourceKey, targetKey string, maxBytes int64) (StoredObject, ObjectMeta, error) {
	if store == nil {
		return StoredObject{}, ObjectMeta{}, fmt.Errorf("artifact copy unavailable")
	}
	meta, err := store.Head(ctx, sourceKey)
	if err != nil || meta.SizeBytes <= 0 || meta.SizeBytes > maxBytes || meta.SizeBytes > objectPutMaxBytes(targetKey) {
		return StoredObject{}, ObjectMeta{}, fmt.Errorf("artifact source metadata invalid")
	}
	kind, _, parseErr := ParseObjectKey(targetKey)
	if parseErr != nil || (kind == ObjectKindArtifactImage && !strings.HasPrefix(meta.ContentType, "image/")) ||
		(kind == ObjectKindArtifactFile && !validVideoContentType(meta.ContentType)) ||
		(kind != ObjectKindArtifactImage && kind != ObjectKindArtifactFile) {
		return StoredObject{}, ObjectMeta{}, fmt.Errorf("artifact copy type invalid")
	}
	if _, err := store.CopyIfAbsent(ctx, sourceKey, targetKey, meta.ContentType); err != nil {
		return StoredObject{}, ObjectMeta{}, err
	}
	verified, err := store.Head(ctx, targetKey)
	if err != nil || verified != meta {
		return StoredObject{}, ObjectMeta{}, fmt.Errorf("artifact copy verification failed")
	}
	return StoredObject{Key: targetKey, SizeBytes: verified.SizeBytes}, verified, nil
}

func (s *R2ObjectStore) importVideoArtifact(ctx context.Context, sourceURL, targetKey string) (StoredObject, ObjectMeta, error) {
	maxBytes := objectPutMaxBytes(targetKey)
	size, err := transferVideoControl(ctx, s.deliveryBaseURL, s.keyring, "/internal/video-archive", "video-archive-v1", map[string]any{
		"object_key": targetKey, "source_url": sourceURL, "expires_at": time.Now().Unix() + 90, "max_bytes": maxBytes,
	})
	if err != nil {
		return StoredObject{}, ObjectMeta{}, err
	}
	meta, err := s.Head(ctx, targetKey)
	if err != nil || meta.SizeBytes != size || meta.SizeBytes > maxBytes || !validVideoContentType(meta.ContentType) {
		return StoredObject{}, ObjectMeta{}, fmt.Errorf("video archive verification failed")
	}
	return StoredObject{Key: targetKey, SizeBytes: size}, meta, nil
}
