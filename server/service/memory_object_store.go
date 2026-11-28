package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

type memoryStoredObject struct {
	Body        []byte
	ContentType string
	SHA256      [32]byte
}

// InMemoryObjectStore is a process-local ObjectStore for tests and fail-closed
// local development. It never opens a network connection.
type InMemoryObjectStore struct {
	mu       sync.Mutex
	objects  map[string]memoryStoredObject
	PutErr   error
	GetErr   error
	PutCalls int
	GetCalls int
	MaxBytes int64
}

func NewInMemoryObjectStore() *InMemoryObjectStore {
	return &InMemoryObjectStore{objects: map[string]memoryStoredObject{}}
}

func (s *InMemoryObjectStore) Put(ctx context.Context, key string, r io.Reader, contentType string) (StoredObject, error) {
	if s == nil {
		return StoredObject{}, errors.New("object store is not configured")
	}
	s.mu.Lock()
	s.PutCalls++
	putErr := s.PutErr
	maxBytes := s.MaxBytes
	s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return StoredObject{}, err
	}
	if putErr != nil {
		return StoredObject{}, putErr
	}
	if _, _, err := ParseObjectKey(key); err != nil {
		return StoredObject{}, err
	}
	if maxBytes <= 0 {
		maxBytes = objectPutMaxBytes(key)
	}
	hasher := sha256.New()
	var buf bytes.Buffer
	written, err := io.Copy(io.MultiWriter(&buf, hasher), &contextReader{ctx: ctx, r: io.LimitReader(r, maxBytes+1)})
	if err != nil {
		return StoredObject{}, err
	}
	if written > maxBytes {
		return StoredObject{}, fmt.Errorf("object exceeds size limit")
	}
	if err := ctx.Err(); err != nil {
		return StoredObject{}, err
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	var sum [32]byte
	copy(sum[:], hasher.Sum(nil))
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.objects == nil {
		s.objects = map[string]memoryStoredObject{}
	}
	s.objects[key] = memoryStoredObject{Body: buf.Bytes(), ContentType: contentType, SHA256: sum}
	return StoredObject{Key: key, SizeBytes: written, SHA256Hex: fmt.Sprintf("%x", sum)}, nil
}

func (s *InMemoryObjectStore) Get(ctx context.Context, key string) (io.ReadCloser, ObjectMeta, error) {
	if s == nil {
		return nil, ObjectMeta{}, errors.New("object store is not configured")
	}
	if err := ctx.Err(); err != nil {
		return nil, ObjectMeta{}, err
	}
	s.mu.Lock()
	s.GetCalls++
	getErr := s.GetErr
	obj, ok := s.objects[key]
	s.mu.Unlock()
	if getErr != nil {
		return nil, ObjectMeta{}, getErr
	}
	if !ok {
		return nil, ObjectMeta{}, fmt.Errorf("object not found")
	}
	return io.NopCloser(bytes.NewReader(obj.Body)), ObjectMeta{ContentType: obj.ContentType, SizeBytes: int64(len(obj.Body))}, nil
}

func (s *InMemoryObjectStore) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.objects, key)
	return nil
}

func (s *InMemoryObjectStore) SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	return "", errors.New("signed url is not supported by memory object store")
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
