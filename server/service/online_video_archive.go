package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/model"
)

var errOnlineVideoArchiveTooLarge = errors.New("archived video exceeds workspace artifact limit")

func mapArchiveTransferError(err error) error {
	if err == nil {
		return nil
	}
	var control *videoTransferError
	if errors.As(err, &control) && control.Code == "source_too_large" {
		return fmt.Errorf("%w (%d MiB)", errOnlineVideoArchiveTooLarge, artifactFileObjectCeiling()>>20)
	}
	return err
}

func storeOnlineVideoArchive(ctx context.Context, task *model.Task, targetKey string) (StoredObject, ObjectMeta, error) {
	if destination := artifactR2Store(targetKey); destination != nil {
		if key := strings.TrimSpace(task.PrivateData.ResultObjectKey); key != "" {
			kind, _, err := ParseObjectKey(key)
			if err != nil || kind != ObjectKindTransientVideo {
				return StoredObject{}, ObjectMeta{}, fmt.Errorf("video archive source key invalid")
			}
			source, err := managedVideoDataStore(key)
			if err != nil {
				return StoredObject{}, ObjectMeta{}, err
			}
			// Online workspace artifacts remain bounded by artifactFileObjectCeiling() (100 MiB).
			// Reject oversized (>100 MiB) managed video results upfront across both same-store
			// and cross-store paths so they transition to terminal archive_too_large instead
			// of looping in archive_pending.
			if headerStore, ok := source.(objectHeaderStore); ok {
				if srcMeta, headErr := headerStore.Head(ctx, key); headErr == nil && srcMeta.SizeBytes > artifactFileObjectCeiling() {
					return StoredObject{}, ObjectMeta{}, fmt.Errorf("%w (%d MiB)", errOnlineVideoArchiveTooLarge, artifactFileObjectCeiling()>>20)
				}
			}
			if source == destination {
				stored, meta, err := copyR2MediaArtifact(ctx, destination, key, targetKey, artifactFileObjectCeiling())
				if err == nil && !validVideoContentType(meta.ContentType) {
					err = fmt.Errorf("archived video type invalid")
				}
				return stored, meta, err
			}
			// This includes signed private COS results. Only the short-lived read
			// capability leaves the API; provider credentials never go to CF.
			sourceURL, err := ManagedVideoDeliveryURL(ctx, key)
			if err != nil {
				return StoredObject{}, ObjectMeta{}, err
			}
			stored, meta, err := destination.importVideoArtifact(ctx, sourceURL, targetKey)
			return stored, meta, mapArchiveTransferError(err)
		}
		if task.PrivateData.VideoDeliveryState == "" && !strings.HasPrefix(task.PrivateData.ResultURL, "data:") {
			channel, err := model.GetChannelById(task.ChannelId, true)
			if err != nil {
				return StoredObject{}, ObjectMeta{}, fmt.Errorf("video archive channel unavailable")
			}
			sourceURL, authorization, err := onlineVideoResultLocation(task, channel)
			if err != nil {
				return StoredObject{}, ObjectMeta{}, err
			}
			u, err := url.Parse(sourceURL)
			if err != nil {
				return StoredObject{}, ObjectMeta{}, fmt.Errorf("video archive source invalid")
			}
			if authorization == "" && !videoLocationContainsCredential(u, task.PrivateData.Key) {
				stored, meta, err := destination.importVideoArtifact(ctx, sourceURL, targetKey)
				return stored, meta, mapArchiveTransferError(err)
			}
		}
	}
	// Historical local storage, inline output and authenticated provider content
	// retain their private data path. A failed CF transfer never reaches here.
	body, mime, err := loadOnlineExperienceVideoBytes(ctx, task)
	if err != nil {
		return StoredObject{}, ObjectMeta{}, err
	}
	if len(body) == 0 {
		return StoredObject{}, ObjectMeta{}, fmt.Errorf("archived video size invalid")
	}
	if int64(len(body)) > artifactFileObjectCeiling() {
		return StoredObject{}, ObjectMeta{}, fmt.Errorf("%w (%d MiB)", errOnlineVideoArchiveTooLarge, artifactFileObjectCeiling()>>20)
	}
	if int64(len(body)) > MaxInlineVideoBytes {
		return StoredObject{}, ObjectMeta{}, fmt.Errorf("archived video size invalid")
	}
	if mime == "" {
		mime = "video/mp4"
	}
	if !strings.HasPrefix(strings.ToLower(mime), "video/") && mime != "application/octet-stream" {
		return StoredObject{}, ObjectMeta{}, fmt.Errorf("archived video type invalid")
	}
	stored, err := GetArtifactObjectStore().Put(ctx, targetKey, bytes.NewReader(body), mime)
	if err != nil {
		return StoredObject{}, ObjectMeta{}, err
	}
	var meta ObjectMeta
	if destination := artifactR2Store(stored.Key); destination != nil {
		meta, err = destination.Head(ctx, stored.Key)
	} else {
		reader, got, getErr := GetArtifactObjectStore().Get(ctx, stored.Key)
		err = getErr
		meta = got
		if reader != nil {
			_ = reader.Close()
		}
	}
	if err != nil {
		return StoredObject{}, ObjectMeta{}, err
	}
	if meta.SizeBytes != stored.SizeBytes || meta.SizeBytes <= 0 || (meta.ContentType != "" && !strings.HasPrefix(strings.ToLower(meta.ContentType), "video/") && meta.ContentType != "application/octet-stream") {
		return StoredObject{}, ObjectMeta{}, fmt.Errorf("archived video object invalid")
	}
	return stored, ObjectMeta{SizeBytes: stored.SizeBytes, ContentType: mime}, nil
}
