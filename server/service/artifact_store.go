package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type StoredObject struct {
	Key       string
	SizeBytes int64
	SHA256Hex string
}

type ObjectMeta struct {
	ContentType string
	SizeBytes   int64
	ETag        string
}

type ObjectStore interface {
	Put(ctx context.Context, key string, r io.Reader, contentType string) (StoredObject, error)
	Get(ctx context.Context, key string) (io.ReadCloser, ObjectMeta, error)
	Delete(ctx context.Context, key string) error
	SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error)
}

// MaxArtifactUploadFileSize follows the online experience spec's first-version
// user upload cap for image and document artifacts. Generated PPTX outputs are
// created by workers and are not limited by the multipart upload handler.
const MaxArtifactUploadFileSize int64 = 20 << 20

// MaxUserVideoUploadBytes is the user-facing video cap. It stays below the 100 MB
// online workspace, so a single upload can still exhaust the workspace and is then
// rejected by the storage cap instead of silently replacing older work.
const MaxUserVideoUploadBytes int64 = 100 << 20

// MaxUserAudioUploadBytes matches the provider's reference-audio limit (15 MB per
// clip) so the workspace never stores audio the upstream would refuse.
const MaxUserAudioUploadBytes int64 = 15 << 20

type LocalObjectStore struct {
	BaseDir string
}

func NewLocalObjectStore(baseDir string) *LocalObjectStore {
	baseDir = strings.TrimSpace(baseDir)
	if baseDir == "" {
		baseDir = os.Getenv("ARTIFACT_STORAGE_PATH")
	}
	if baseDir == "" {
		baseDir = filepath.Join("data", "artifacts")
	}
	return &LocalObjectStore{BaseDir: baseDir}
}

func (s *LocalObjectStore) fullPath(key string) (string, error) {
	cleanKey := filepath.Clean(strings.TrimSpace(key))
	if cleanKey == "." || cleanKey == "" || !filepath.IsLocal(cleanKey) {
		return "", fmt.Errorf("invalid storage key: %s", key)
	}
	baseDir, err := filepath.Abs(s.BaseDir)
	if err != nil {
		return "", err
	}
	fullPath, err := filepath.Abs(filepath.Join(baseDir, cleanKey))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(baseDir, fullPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("invalid storage key: %s", key)
	}
	return fullPath, nil
}

func (s *LocalObjectStore) Put(ctx context.Context, key string, r io.Reader, contentType string) (StoredObject, error) {
	path, err := s.fullPath(key)
	if err != nil {
		return StoredObject{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return StoredObject{}, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".upload-*")
	if err != nil {
		return StoredObject{}, err
	}
	tmpPath := tmp.Name()
	defer func() {
		_ = os.Remove(tmpPath)
	}()

	written, err := io.Copy(tmp, r)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return StoredObject{}, err
	}
	select {
	case <-ctx.Done():
		return StoredObject{}, ctx.Err()
	default:
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return StoredObject{}, err
	}
	return StoredObject{Key: key, SizeBytes: written}, nil
}

func (s *LocalObjectStore) Get(ctx context.Context, key string) (io.ReadCloser, ObjectMeta, error) {
	path, err := s.fullPath(key)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	select {
	case <-ctx.Done():
		return nil, ObjectMeta{}, ctx.Err()
	default:
	}
	file, err := os.Open(path) // #nosec G304 -- path is confined by LocalObjectStore.fullPath before opening.
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	stat, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, ObjectMeta{}, err
	}
	return file, ObjectMeta{ContentType: mime.TypeByExtension(filepath.Ext(path)), SizeBytes: stat.Size()}, nil
}

// GetRange reads one bounded byte range. Measuring a container's duration needs a
// few header bytes, not the whole object, so the caller never materializes a large
// upload just to read its moov atom.
func (s *LocalObjectStore) GetRange(ctx context.Context, key string, offset, length int64) ([]byte, ObjectMeta, error) {
	if offset < 0 || length <= 0 {
		return nil, ObjectMeta{}, errors.New("invalid byte range")
	}
	path, err := s.fullPath(key)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	select {
	case <-ctx.Done():
		return nil, ObjectMeta{}, ctx.Err()
	default:
	}
	file, err := os.Open(path) // #nosec G304 -- path is confined by LocalObjectStore.fullPath before opening.
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	defer func() { _ = file.Close() }()
	stat, err := file.Stat()
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	meta := ObjectMeta{ContentType: mime.TypeByExtension(filepath.Ext(path)), SizeBytes: stat.Size()}
	if offset >= stat.Size() {
		return nil, meta, io.EOF
	}
	if offset+length > stat.Size() {
		length = stat.Size() - offset
	}
	buf := make([]byte, length)
	n, err := file.ReadAt(buf, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, meta, err
	}
	return buf[:n], meta, nil
}

func (s *LocalObjectStore) Delete(ctx context.Context, key string) error {
	path, err := s.fullPath(key)
	if err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *LocalObjectStore) SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	return "", errors.New("signed url is not supported by local object store")
}

var artifactObjectStore ObjectStore = NewLocalObjectStore("")

func GetArtifactObjectStore() ObjectStore {
	return artifactObjectStore
}

func SetArtifactObjectStoreForTest(store ObjectStore) func() {
	prev := artifactObjectStore
	artifactObjectStore = store
	return func() {
		artifactObjectStore = prev
	}
}

func SetObjectStorageBackendForTest(backend string) func() {
	prev := objectStorageBackend
	objectStorageBackend = backend
	return func() {
		objectStorageBackend = prev
	}
}

func SanitizeArtifactFilename(filename string) string {
	base := filepath.Base(strings.TrimSpace(filename))
	if base == "." || base == string(filepath.Separator) || base == "" {
		base = "artifact"
	}
	var builder strings.Builder
	for _, r := range base {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '-' || r == '_' {
			builder.WriteRune(r)
			continue
		}
		builder.WriteByte('_')
	}
	cleaned := strings.Trim(builder.String(), "._")
	if cleaned == "" {
		return "artifact"
	}
	if len(cleaned) > 120 {
		ext := filepath.Ext(cleaned)
		stem := strings.TrimSuffix(cleaned, ext)
		if len(ext) > 16 {
			ext = ""
		}
		limit := 120 - len(ext)
		if limit < 1 {
			limit = 120
		}
		cleaned = stem[:min(len(stem), limit)] + ext
	}
	return cleaned
}

func BuildArtifactStorageKey(userId int, artifactPublicID string, filename string) (string, error) {
	if objectStorageBackend == ObjectStorageBackendR2 || objectStorageBackend == ObjectStorageBackendCOS {
		detected := mime.TypeByExtension(strings.ToLower(filepath.Ext(filename)))
		kind := ArtifactObjectKind(InferArtifactType("", detected, filename))
		objectID, err := newObjectID()
		if err != nil {
			return "", err
		}
		if objectStorageBackend == ObjectStorageBackendCOS {
			return BuildCOSObjectKey(kind, objectID)
		}
		return BuildOpaqueObjectKey(kind, objectID)
	}
	cleanFilename := SanitizeArtifactFilename(filename)
	key := filepath.Join(strconv.Itoa(userId), artifactPublicID, cleanFilename)
	if len(key) > 512 {
		return "", fmt.Errorf("artifact storage key too long")
	}
	return key, nil
}

func InferArtifactType(requestedType string, mimeType string, filename string) string {
	requestedType = strings.TrimSpace(requestedType)
	if requestedType != "" {
		return requestedType
	}
	mimeType = strings.ToLower(strings.TrimSpace(mimeType))
	ext := strings.ToLower(filepath.Ext(filename))
	switch {
	case strings.HasPrefix(mimeType, "image/"):
		return "image"
	case strings.HasPrefix(mimeType, "video/") || ext == ".mp4" || ext == ".webm" || ext == ".mov":
		return "video"
	case strings.HasPrefix(mimeType, "audio/") || ext == ".mp3" || ext == ".wav" || ext == ".m4a" || ext == ".aac" || ext == ".flac" || ext == ".ogg":
		return "audio"
	case mimeType == "application/vnd.openxmlformats-officedocument.presentationml.presentation" || ext == ".pptx":
		return "pptx"
	case mimeType == "text/html" || ext == ".html" || ext == ".htm":
		return "html"
	case strings.HasPrefix(mimeType, "text/"):
		return "text"
	default:
		return "document"
	}
}

func DetectArtifactContentType(filename string, sample []byte) string {
	contentType := http.DetectContentType(sample)
	ext := strings.ToLower(filepath.Ext(filename))
	if (contentType == "application/zip" || contentType == "application/octet-stream") && bytes.HasPrefix(sample, []byte("PK")) {
		switch ext {
		case ".pptx":
			return "application/vnd.openxmlformats-officedocument.presentationml.presentation"
		case ".docx":
			return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
		case ".xlsx":
			return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
		}
	}
	if contentType == "text/plain; charset=utf-8" {
		if byExt := mime.TypeByExtension(ext); byExt != "" {
			if strings.HasPrefix(byExt, "text/") {
				return byExt
			}
		}
	}
	return contentType
}

// ArtifactUploadLimitForType is the per-object upload ceiling. The workspace cap
// (ArtifactStorageLimitBytes) is enforced separately and remains the smaller bound
// whenever a user is near it.
func ArtifactUploadLimitForType(artifactType string) int64 {
	switch strings.TrimSpace(artifactType) {
	case "video":
		return MaxUserVideoUploadBytes
	case "audio":
		return MaxUserAudioUploadBytes
	default:
		return MaxArtifactUploadFileSize
	}
}
