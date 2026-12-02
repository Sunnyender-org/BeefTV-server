package service

import (
	"crypto/md5" // #nosec G501 -- storage transport checksum, never identity hashing.
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const imageReceiptSpoolSlots = 500                     // Default slot floor; scales with admin performance_setting.image_receipt_spool_slots and managed_image_async_concurrency.
const defaultImageReceiptSpoolMaxBytes int64 = 4 << 30 // 4 GiB total pending spool bytes safety bound across all concurrent image receipts.
const imageReceiptManifestLimit = 128 << 10

var ErrImageReceiptSpoolCapacity = errors.New("receipt spool capacity exhausted")

func effectiveImageReceiptSpoolSlots() int {
	slots := common.GetRelayIngressLimitConfig().ImageReceiptSpoolSlots
	if slots <= 0 {
		slots = imageReceiptSpoolSlots
	}
	if limit := ManagedImageAsyncConcurrencyLimit(); limit > slots {
		return limit
	}
	return slots
}

var imageReceiptSpoolMaxBytesOverride int64

func effectiveImageReceiptSpoolMaxBytes() int64 {
	if imageReceiptSpoolMaxBytesOverride > 0 {
		return imageReceiptSpoolMaxBytesOverride
	}
	if raw := strings.TrimSpace(os.Getenv("IMAGE_RECEIPT_SPOOL_MAX_BYTES")); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed > 0 {
			return parsed
		}
	}
	return defaultImageReceiptSpoolMaxBytes
}

// SetImageReceiptSpoolMaxBytesForTest overrides the pending disk byte budget in tests.
func SetImageReceiptSpoolMaxBytesForTest(maxBytes int64) func() {
	old := imageReceiptSpoolMaxBytesOverride
	imageReceiptSpoolMaxBytesOverride = maxBytes
	return func() { imageReceiptSpoolMaxBytesOverride = old }
}

var imageReceiptSpoolRootOverride string

// SetImageReceiptSpoolRootForTest isolates persistent recovery in test fixtures.
func SetImageReceiptSpoolRootForTest(root string) func() {
	old := imageReceiptSpoolRootOverride
	imageReceiptSpoolRootOverride = root
	return func() { imageReceiptSpoolRootOverride = old }
}

func imageReceiptSpoolRoot() string {
	if imageReceiptSpoolRootOverride != "" {
		return imageReceiptSpoolRootOverride
	}
	return filepath.Join(NewLocalObjectStore("").BaseDir, ".image-receipts-pending")
}

type imageReceiptManifest struct {
	Version    int
	Submission model.ImageSubmission
	Size       int64
	SHA256     string
	MD5        string
}

// ImageReceiptSpool is private durable staging, never a replacement for the
// canonical shared object. Close deliberately preserves incomplete/failed work.
type ImageReceiptSpool struct {
	file     *os.File
	dir      string
	manifest imageReceiptManifest
	discard  bool
	legacy   bool
}

func (s *ImageReceiptSpool) File() *os.File { return s.file }
func (s *ImageReceiptSpool) Close() {
	if s.file != nil {
		_ = s.file.Close()
	}
	if s.legacy {
		if s.file != nil {
			_ = os.Remove(s.file.Name())
		}
		return
	}
	if s.discard {
		_ = s.remove()
	}
}

// The lock covers only local directory reservation/removal, never IO to DB/COS.
// Unique immutable entries plus open descriptors permit concurrent publishers.
func withImageReceiptSpoolLock(fn func(string) error) error {
	root := imageReceiptSpoolRoot()
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("unsafe receipt spool directory")
	}
	lock, err := os.OpenFile(filepath.Join(root, ".lock"), os.O_CREATE|os.O_RDWR, 0600) // #nosec G304 -- fixed filename in the configured private root.
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = lockImageReceiptFile(lock); err != nil {
		return err
	}
	defer unlockImageReceiptFile(lock)
	return fn(root)
}

func syncReceiptDir(dir string) error {
	file, err := os.Open(dir) // #nosec G304 -- private generated spool directory.
	if err != nil {
		return err
	}
	defer file.Close()
	return file.Sync()
}

// PrepareImageReceipt reserves bounded persistent space before provider dispatch.
func PrepareImageReceipt(row *model.ImageSubmission) (*ImageReceiptSpool, error) {
	started := time.Now()
	if row == nil || !validReceiptIdentity(*row) {
		return nil, errors.New("image receipt identity invalid")
	}
	if !imageReceiptPersistentSpoolSupported() {
		file, err := os.CreateTemp("", "beefapi-image-response-*")
		if err != nil {
			return nil, receiptPublicationFailure("spool_prepare", started, 0, err)
		}
		return &ImageReceiptSpool{file: file, legacy: true, manifest: imageReceiptManifest{Version: 1, Submission: *row}}, nil
	}
	spool := &ImageReceiptSpool{manifest: imageReceiptManifest{Version: 1, Submission: *row}}
	err := withImageReceiptSpoolLock(func(root string) error {
		entries, err := os.ReadDir(root)
		if err != nil {
			return err
		}
		count := 0
		var pendingBytes int64
		maxBytes := effectiveImageReceiptSpoolMaxBytes()
		for _, entry := range entries {
			if entry.IsDir() {
				count++
				if info, statErr := os.Stat(filepath.Join(root, entry.Name(), "body")); statErr == nil && info.Size() > 0 {
					pendingBytes += info.Size()
				}
			}
		}
		if count >= effectiveImageReceiptSpoolSlots() || (maxBytes > 0 && pendingBytes >= maxBytes) {
			return ErrImageReceiptSpoolCapacity
		}
		spool.dir = filepath.Join(root, fmt.Sprintf("%016x-%s", time.Now().Unix(), common.GetUUID()))
		if err = os.Mkdir(spool.dir, 0700); err != nil {
			return err
		}
		spool.file, err = os.OpenFile(filepath.Join(spool.dir, "body"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600) // #nosec G304 -- generated private directory, fixed filename.
		if err == nil {
			err = spool.file.Sync()
		}
		if err == nil {
			err = syncReceiptDir(spool.dir)
		}
		if err == nil {
			err = syncReceiptDir(root)
		}
		if err != nil {
			spool.Close()
			_ = os.RemoveAll(spool.dir)
		}
		return err
	})
	if err != nil {
		if errors.Is(err, ErrImageReceiptSpoolCapacity) {
			_ = receiptPublicationFailure("spool_prepare", started, 0, err)
			return nil, ErrImageReceiptSpoolCapacity
		}
		return nil, receiptPublicationFailure("spool_prepare", started, 0, err)
	}
	return spool, nil
}

func receiptDigests(file *os.File) (int64, string, string, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return 0, "", "", err
	}
	sha, md := sha256.New(), md5.New() // #nosec G401 -- required Content-MD5 transport integrity.
	size, err := io.Copy(io.MultiWriter(sha, md), io.LimitReader(file, MaxImageReceiptBytes+1))
	if err == nil && size > MaxImageReceiptBytes {
		err = errors.New("receipt too large")
	}
	_, seekErr := file.Seek(0, io.SeekStart)
	return size, hex.EncodeToString(sha.Sum(nil)), hex.EncodeToString(md.Sum(nil)), errors.Join(err, seekErr)
}

// Seal commits the manifest last. An interrupted body without a manifest is
// never replayed; all metadata and original bytes survive a later publish error.
func (s *ImageReceiptSpool) Seal(status int, contentType, ratios string) error {
	if status < 200 || status > 599 || len(contentType) > 80 || len(ratios) > 64<<10 {
		return errors.New("image receipt metadata invalid")
	}
	if err := s.file.Sync(); err != nil {
		return errors.New("image receipt spool sync failed")
	}
	size, sha, md, err := receiptDigests(s.file)
	if err != nil {
		return errors.New("image receipt hash failed")
	}
	s.manifest.Size, s.manifest.SHA256, s.manifest.MD5 = size, sha, md
	s.manifest.Submission.ResponseCode, s.manifest.Submission.ResponseType, s.manifest.Submission.ResponseRatios = status, contentType, ratios
	if s.legacy {
		return nil
	}
	data, err := common.Marshal(s.manifest)
	if err != nil {
		return errors.New("image receipt manifest failed")
	}
	file, err := os.OpenFile(filepath.Join(s.dir, "manifest.tmp"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600) // #nosec G304 -- private generated path.
	if err != nil {
		return errors.New("image receipt manifest failed")
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	err = errors.Join(err, file.Close())
	if err == nil {
		err = os.Rename(filepath.Join(s.dir, "manifest.tmp"), filepath.Join(s.dir, "manifest.json"))
	}
	if err == nil {
		err = syncReceiptDir(s.dir)
	}
	if err != nil {
		return errors.New("image receipt manifest failed")
	}
	return nil
}

func validReceiptIdentity(row model.ImageSubmission) bool {
	id, err := hex.DecodeString(row.ID)
	hash, hashErr := hex.DecodeString(row.RequestHash)
	owner, ownerErr := hex.DecodeString(row.OwnerNonce)
	kind, _, keyErr := ParseObjectKey(row.StorageKey)
	return err == nil && len(id) == 32 && hashErr == nil && len(hash) == 32 && ownerErr == nil && len(owner) == 16 && keyErr == nil && kind == ObjectKindImageReceipt && row.CreatedAt > 0
}

func openImageReceiptSpool(dir string) (*ImageReceiptSpool, error) {
	data, err := readImageReceiptManifest(dir)
	var m imageReceiptManifest
	if err != nil || len(data) > imageReceiptManifestLimit || common.Unmarshal(data, &m) != nil || m.Version != 1 || !validReceiptIdentity(m.Submission) || m.Submission.ResponseCode < 200 || m.Submission.ResponseCode > 599 || m.Size < 0 || m.Size > MaxImageReceiptBytes {
		return nil, errors.New("image receipt manifest invalid")
	}
	body, err := os.Open(filepath.Join(dir, "body")) // #nosec G304 -- enumerated private spool directory, fixed filename.
	if err != nil {
		return nil, err
	}
	size, sha, md, err := receiptDigests(body)
	if err != nil || size != m.Size || sha != m.SHA256 || md != m.MD5 {
		_ = body.Close()
		return nil, errors.New("image receipt checksum mismatch")
	}
	return &ImageReceiptSpool{file: body, dir: dir, manifest: m}, nil
}

func (s *ImageReceiptSpool) remove() error {
	return withImageReceiptSpoolLock(func(root string) error {
		if filepath.Dir(s.dir) != root {
			return errors.New("invalid receipt spool path")
		}
		if err := os.RemoveAll(s.dir); err != nil {
			return err
		}
		return syncReceiptDir(root)
	})
}

// Oldest-attempt-first keeps one slow/corrupt entry from starving later work.
func imageReceiptSpoolEntries() ([]os.FileInfo, error) {
	entries, err := os.ReadDir(imageReceiptSpoolRoot())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []os.FileInfo
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		_, valid := imageReceiptEntryCreated(entry.Name())
		if !valid {
			continue
		}
		info, e := entry.Info()
		if e == nil {
			out = append(out, info)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModTime().Before(out[j].ModTime()) })
	return out, nil
}

func touchImageReceiptSpool(dir string) { now := time.Now(); _ = os.Chtimes(dir, now, now) }

func imageReceiptEntryCreated(name string) (time.Time, bool) {
	parts := strings.Split(name, "-")
	if len(parts) != 2 || len(parts[0]) != 16 {
		return time.Time{}, false
	}
	stamp, err := strconv.ParseInt(parts[0], 16, 64)
	id, idErr := hex.DecodeString(parts[1])
	return time.Unix(stamp, 0), err == nil && stamp > 0 && idErr == nil && len(id) == 16
}

func readImageReceiptManifest(dir string) ([]byte, error) {
	file, err := os.Open(filepath.Join(dir, "manifest.json")) // #nosec G304 -- enumerated private spool directory, fixed filename.
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, imageReceiptManifestLimit+1))
	if err != nil || len(data) > imageReceiptManifestLimit {
		return nil, errors.New("image receipt manifest invalid")
	}
	return data, nil
}

// DiscardIncomplete releases known failed/oversized responses. Complete sealed
// originals (including uncertain manifest sync) are always retained.
func (s *ImageReceiptSpool) DiscardIncomplete() {
	if _, err := os.Stat(filepath.Join(s.dir, "manifest.json")); errors.Is(err, os.ErrNotExist) {
		s.discard = true
	}
}
