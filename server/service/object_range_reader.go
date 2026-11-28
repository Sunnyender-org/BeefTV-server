package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

// RangeFetcher reads one bounded byte range of an object. ObjectSize may be -1
// when the caller does not know the size yet.
type RangeFetcher func(ctx context.Context, offset, length int64, objectSize int64) ([]byte, error)

// ErrRangeBudgetExceeded means the reader would have needed more of the object
// than the caller allowed. Callers must treat it as "cannot measure this file",
// never as "zero", so an unmeasurable asset is refused instead of billed.
var ErrRangeBudgetExceeded = errors.New("range read budget exceeded")

// rangeChunkBytes is how much of an object one aligned fetch covers. Parsers seek
// around a container (the moov atom may sit at the end of a non-faststart MP4),
// so a chunk larger than a single header keeps the request count low while the
// budget keeps total transfer bounded.
const rangeChunkBytes int64 = 1 << 16 // 64 KiB

// rangeWholeFileLimit is the size below which one request simply takes the file.
// These fixtures and header-only assets are smaller than a request round trip
// would cost, and charging them per aligned chunk would multiply requests without
// saving bytes.
const rangeWholeFileLimit int64 = 1 << 17 // 128 KiB

// byteRangeReader adapts bounded object reads to io.ReadSeeker so the existing
// container parsers can run without materializing the whole object. Every fetched
// byte counts against the budget; exceeding it fails closed.
type byteRangeReader struct {
	ctx      context.Context
	fetch    RangeFetcher
	size     int64
	budget   int64
	chunk    int64
	fetched  int64
	requests int
	pos      int64

	cacheStart int64
	cache      []byte
	chunks     map[int64][]byte
}

func newByteRangeReader(ctx context.Context, fetch RangeFetcher, size, budget int64) *byteRangeReader {
	if budget <= 0 {
		budget = 16 << 20
	}
	return &byteRangeReader{ctx: ctx, fetch: fetch, size: size, budget: budget, chunk: rangeChunkBytes}
}

func (r *byteRangeReader) BytesFetched() int64 { return r.fetched }
func (r *byteRangeReader) Requests() int       { return r.requests }

func (r *byteRangeReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.size >= 0 && r.pos >= r.size {
		return 0, io.EOF
	}
	if !r.cacheContains(r.pos) {
		if err := r.fill(r.pos); err != nil {
			return 0, err
		}
	}
	offset := r.pos - r.cacheStart
	n := copy(p, r.cache[offset:])
	r.pos += int64(n)
	return n, nil
}

func (r *byteRangeReader) Seek(offset int64, whence int) (int64, error) {
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = r.pos + offset
	case io.SeekEnd:
		if r.size < 0 {
			return 0, fmt.Errorf("byte range reader cannot seek from the end without a known size")
		}
		next = r.size + offset
	default:
		return 0, fmt.Errorf("invalid seek whence %d", whence)
	}
	if next < 0 {
		return 0, fmt.Errorf("invalid seek offset")
	}
	r.pos = next
	return next, nil
}

func (r *byteRangeReader) cacheContains(offset int64) bool {
	return len(r.cache) > 0 && offset >= r.cacheStart && offset < r.cacheStart+int64(len(r.cache))
}

// fill replaces the cache with a chunk that contains the requested offset.
func (r *byteRangeReader) fill(offset int64) error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	start := offset - offset%r.chunk
	length := r.chunk
	if r.size >= 0 && r.size <= rangeWholeFileLimit {
		// Small object: one request covers all of it, which is cheaper than several
		// aligned chunks and cannot transfer meaningfully more than asked.
		start = 0
		length = r.size
	} else if r.size >= 0 && start+length > r.size {
		length = r.size - start
	}
	if length <= 0 {
		return io.EOF
	}
	if cached, ok := r.chunks[start]; ok && offset < start+int64(len(cached)) {
		r.cacheStart = start
		r.cache = cached
		return nil
	}
	if r.fetched+length > r.budget {
		return fmt.Errorf("%w: needed %d more bytes at offset %d after %d", ErrRangeBudgetExceeded, length, start, r.fetched)
	}
	data, err := r.fetch(r.ctx, start, length, r.size)
	if err != nil {
		return err
	}
	r.requests++
	r.fetched += int64(len(data))
	r.cacheStart = start
	r.cache = data
	if len(data) == 0 {
		return io.EOF
	}
	if r.chunks == nil {
		r.chunks = make(map[int64][]byte)
	}
	r.chunks[start] = data
	return nil
}

// byteRangeHeader is the single owner of the HTTP/S3 range spelling.
func byteRangeHeader(offset, length int64) string {
	return "bytes=" + fmt.Sprintf("%d-%d", offset, offset+length-1)
}

func normalizeMediaExtension(name, contentType string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	if idx := strings.LastIndex(lower, "."); idx >= 0 && idx < len(lower)-1 {
		return lower[idx+1:]
	}
	lower = strings.ToLower(strings.TrimSpace(contentType))
	if idx := strings.Index(lower, "/"); idx >= 0 {
		return lower[idx+1:]
	}
	return ""
}
