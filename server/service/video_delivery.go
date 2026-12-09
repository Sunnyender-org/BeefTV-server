package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
)

var ErrManagedVideoProxyBusy = errors.New("managed video proxy is busy")
var managedVideoProxySlots = make(chan struct{}, 4)

type managedVideoProxyReader struct {
	io.ReadCloser
	once   sync.Once
	cancel context.CancelFunc
}

func (r *managedVideoProxyReader) Close() error {
	err := r.ReadCloser.Close()
	r.once.Do(func() { r.cancel(); <-managedVideoProxySlots })
	return err
}

// OpenManagedVideoProxy reads only an already-owned task's immutable managed
// object. A bounded stream avoids buffering videos or opening an arbitrary URL.
func OpenManagedVideoProxy(ctx context.Context, key string) (io.ReadCloser, ObjectMeta, error) {
	select {
	case managedVideoProxySlots <- struct{}{}:
	default:
		return nil, ObjectMeta{}, ErrManagedVideoProxyBusy
	}
	release := true
	ctx, cancel := context.WithTimeout(ctx, ManagedVideoProxyTimeout)
	defer func() {
		if release {
			cancel()
			<-managedVideoProxySlots
		}
	}()
	if _, err := ValidateManagedVideoObject(ctx, key); err != nil {
		return nil, ObjectMeta{}, err
	}
	store, err := managedVideoStore(key)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	readerStore, ok := store.(interface {
		Get(context.Context, string) (io.ReadCloser, ObjectMeta, error)
	})
	if !ok {
		return nil, ObjectMeta{}, fmt.Errorf("managed video storage does not support streaming")
	}
	reader, meta, err := readerStore.Get(ctx, key)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	if meta.SizeBytes <= 0 || meta.SizeBytes > MaxManagedVideoBytes || (meta.ContentType != "" && meta.ContentType != "application/octet-stream" && !strings.HasPrefix(strings.ToLower(meta.ContentType), "video/")) {
		_ = reader.Close()
		return nil, ObjectMeta{}, fmt.Errorf("managed video object metadata is invalid")
	}
	release = false
	return &managedVideoProxyReader{ReadCloser: reader, cancel: cancel}, meta, nil
}

const (
	// Shared media-transfer timing hierarchy (single owner):
	// stream (840s) < API control client (870s) < COS video PUT (900s) < attempt (16m) < lease (17m) < alert (19m).
	mediaTransferStreamTimeout = 840 * time.Second
	mediaTransferClientTimeout = 870 * time.Second
	mediaTransferVideoPutTTL   = 15 * time.Minute
	mediaTransferAudioPutTTL   = 10 * time.Minute

	managedVideoUploadTTL    = mediaTransferVideoPutTTL
	managedVideoReadTTL      = 15 * time.Minute
	MaxManagedVideoBytes     = 2 << 30
	MaxInlineVideoBytes      = 256 << 20
	ManagedVideoProxyTimeout = 15 * time.Minute
)

type managedVideoObjectStore interface {
	PresignPut(ctx context.Context, key string, ttl time.Duration) (string, error)
	Head(ctx context.Context, key string) (ObjectMeta, error)
	SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error)
	Delete(ctx context.Context, key string) error
}

func managedVideoStore(key string) (managedVideoObjectStore, error) {
	if isCOSObjectKey(key) {
		if cosObjectStore == nil {
			return nil, fmt.Errorf("COS object storage unavailable")
		}
		return cosObjectStore, nil
	}
	if common.IsCOSPrimaryVideoKey(key) {
		if cosVideoStore == nil {
			return nil, fmt.Errorf("COS video storage is not configured")
		}
		return cosVideoStore, nil
	}
	if transientObjectStore == nil {
		return nil, fmt.Errorf("managed R2 video storage is not configured")
	}
	store, ok := transientObjectStore.(managedVideoObjectStore)
	if !ok {
		return nil, fmt.Errorf("managed R2 video storage does not support presigned uploads")
	}
	return store, nil
}

func SetManagedVideoObjectStoreForTest(store ObjectStore) func() {
	previous := transientObjectStore
	transientObjectStore = store
	return func() {
		transientObjectStore = previous
	}
}

func PrepareManagedVideoUpload(ctx context.Context) (string, string, error) {
	objectID, err := newObjectID()
	if err != nil {
		return "", "", err
	}
	key, err := BuildOpaqueObjectKey(ObjectKindTransientVideo, objectID)
	if err != nil {
		return "", "", err
	}
	if common.COSPrimaryVideoEnabled() {
		key = strings.Replace(key, prefixTransientVideo, common.COSPrimaryVideoPrefix, 1)
	}
	store, err := managedVideoStore(key)
	if err != nil {
		return "", "", err
	}
	uploadURL, err := store.PresignPut(ctx, key, managedVideoUploadTTL)
	if err != nil {
		return "", "", err
	}
	return key, uploadURL, nil
}

func ValidateManagedVideoObject(ctx context.Context, key string) (ObjectMeta, error) {
	kind, _, err := ParseObjectKey(key)
	if err != nil || kind != ObjectKindTransientVideo {
		return ObjectMeta{}, fmt.Errorf("invalid managed video object key")
	}
	store, err := managedVideoStore(key)
	if err != nil {
		return ObjectMeta{}, err
	}
	meta, err := store.Head(ctx, key)
	if err != nil {
		return ObjectMeta{}, err
	}
	if meta.SizeBytes <= 0 || meta.SizeBytes > MaxManagedVideoBytes {
		return ObjectMeta{}, fmt.Errorf("managed video object size is invalid")
	}
	contentType := strings.ToLower(strings.TrimSpace(meta.ContentType))
	if contentType != "" && contentType != "application/octet-stream" && !strings.HasPrefix(contentType, "video/") {
		return ObjectMeta{}, fmt.Errorf("managed video object content type is invalid")
	}
	return meta, nil
}

func ManagedVideoDeliveryURL(ctx context.Context, key string) (string, error) {
	return managedVideoDeliveryURL(ctx, key, false)
}

func ManagedVideoClientDeliveryURL(ctx context.Context, key string) (string, error) {
	return managedVideoDeliveryURL(ctx, key, true)
}

func managedVideoDeliveryURL(ctx context.Context, key string, allowCDN bool) (string, error) {
	if _, err := ValidateManagedVideoObject(ctx, key); err != nil {
		return "", err
	}
	store, err := managedVideoStore(key)
	if err != nil {
		return "", err
	}
	if allowCDN {
		switch s := store.(type) {
		case *COSObjectStore:
			return s.SignedClientURL(ctx, key, managedVideoReadTTL)
		case *COSVideoStore:
			return s.SignedClientURL(ctx, key, managedVideoReadTTL)
		}
	}
	return store.SignedURL(ctx, key, managedVideoReadTTL)
}

func DeleteManagedVideoObject(ctx context.Context, key string) error {
	if strings.TrimSpace(key) == "" {
		return nil
	}
	kind, _, err := ParseObjectKey(key)
	if err != nil || kind != ObjectKindTransientVideo {
		return fmt.Errorf("invalid managed video object key")
	}
	store, err := managedVideoStore(key)
	if err != nil {
		return err
	}
	return store.Delete(ctx, key)
}

func managedVideoDataStore(key string) (ObjectStore, error) {
	if isCOSObjectKey(key) {
		if cosObjectStore == nil {
			return nil, fmt.Errorf("COS object storage unavailable")
		}
		return cosObjectStore, nil
	}
	if common.IsCOSPrimaryVideoKey(key) {
		if cosVideoStore == nil {
			return nil, fmt.Errorf("COS video storage is not configured")
		}
		return cosVideoStore, nil
	}
	if transientObjectStore == nil {
		return nil, fmt.Errorf("managed video storage is not configured")
	}
	return transientObjectStore, nil
}
