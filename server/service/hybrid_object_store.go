package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

// HybridObjectStore routes by key shape: opaque R2 keys use the R2 backend,
// historical local keys stay on the local disk store. It is the Artifact
// ObjectStore when OBJECT_STORAGE_BACKEND=r2; transient image delivery still
// talks to R2 directly because those keys are always opaque.
type HybridObjectStore struct {
	local ObjectStore
	r2    ObjectStore
	cos   ObjectStore
	// Unmarked image receipts predate backend markers and followed the artifact
	// backend. Keep that configured owner while new marked receipts use COS.
	receiptWrites ObjectStore
	legacyOpaque  ObjectStore
}

func NewHybridObjectStore(local ObjectStore, r2 ObjectStore) *HybridObjectStore {
	return &HybridObjectStore{local: local, r2: r2}
}

func (s *HybridObjectStore) backendForKey(key string) (ObjectStore, error) {
	if s == nil {
		return nil, fmt.Errorf("object store is not configured")
	}
	if isCOSObjectKey(key) {
		if s.cos == nil {
			return nil, fmt.Errorf("COS object store is not configured")
		}
		return s.cos, nil
	}
	if _, _, err := ParseObjectKey(key); err == nil {
		if s.legacyOpaque != nil {
			return s.legacyOpaque, nil
		}
		kind, _, _ := ParseObjectKey(key)
		if kind == ObjectKindImageReceipt && s.receiptWrites != nil {
			return s.receiptWrites, nil
		}
		if s.r2 == nil {
			return nil, fmt.Errorf("r2 object store is not configured")
		}
		return s.r2, nil
	}
	if s.local == nil {
		return nil, fmt.Errorf("local object store is not configured")
	}
	return s.local, nil
}

func (s *HybridObjectStore) Put(ctx context.Context, key string, r io.Reader, contentType string) (StoredObject, error) {
	backend, err := s.backendForKey(key)
	if err != nil {
		return StoredObject{}, err
	}
	return backend.Put(ctx, key, r, contentType)
}

func (s *HybridObjectStore) Get(ctx context.Context, key string) (io.ReadCloser, ObjectMeta, error) {
	backend, err := s.backendForKey(key)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	backend = s.receiptReadOwner(ctx, key, backend)
	return backend.Get(ctx, key)
}

func (s *HybridObjectStore) Delete(ctx context.Context, key string) error {
	backend, err := s.backendForKey(key)
	if err != nil {
		return err
	}
	backend = s.receiptReadOwner(ctx, key, backend)
	return backend.Delete(ctx, key)
}

// Before backend markers, receipt keys could belong to either local or R2
// artifact storage. Probe only these legacy receipts, and only fall through on
// confirmed absence; a cloud/network failure must never change their owner.
func (s *HybridObjectStore) receiptReadOwner(ctx context.Context, key string, primary ObjectStore) ObjectStore {
	kind, _, err := ParseObjectKey(key)
	if err != nil || kind != ObjectKindImageReceipt || isCOSObjectKey(key) || s.receiptWrites == nil {
		return primary
	}
	if header, ok := primary.(objectHeaderStore); ok {
		_, err = header.Head(ctx, key)
	} else {
		var body io.ReadCloser
		body, _, err = primary.Get(ctx, key)
		if body != nil {
			_ = body.Close()
		}
	}
	if !isVideoReferenceObjectMissing(err) && !errors.Is(err, os.ErrNotExist) {
		return primary
	}
	if primary == s.local && s.r2 != nil {
		return s.r2
	}
	if primary == s.r2 && s.local != nil {
		return s.local
	}
	return primary
}

func (s *HybridObjectStore) SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	backend, err := s.backendForKey(key)
	if err != nil {
		return "", err
	}
	return backend.SignedURL(ctx, key, ttl)
}
