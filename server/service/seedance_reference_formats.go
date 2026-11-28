package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"image"
	_ "image/gif"
	"io"

	"github.com/QuantumNous/new-api/pkg/imagefetch"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
)

// Keep expanded Seedance formats local: other image-generation providers have
// different contracts. DecodeConfig bounds allocation before full decoding.
func seedanceReferenceImageType(data []byte) (string, error) {
	if mime, err := imagefetch.Validate(data); err == nil {
		return mime, nil
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > 36_000_000 {
		return "", fmt.Errorf("reference image cannot be decoded")
	}
	mime := map[string]string{"png": "image/png", "jpeg": "image/jpeg", "webp": "image/webp", "gif": "image/gif", "bmp": "image/bmp", "tiff": "image/tiff"}[format]
	if mime == "" {
		return "", fmt.Errorf("reference image format requires conversion to PNG, JPEG or WebP")
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return "", fmt.Errorf("reference image cannot be decoded")
	}
	return mime, nil
}

// Generic reference-image validation uses the same 36M-pixel and six-format
// policy as the existing inline Seedance compatibility path. Candidate object
// keys are immutable snapshots; the remote capability source additionally pins
// every full/range read to a strong ETag.
func inspectStoredReferenceImage(ctx context.Context, store referenceValidationSource, key string, ticket videoReferenceTicket, verifyDigest bool) (string, error) {
	var sourceErr error
	if remote, ok := store.(*referenceCapabilitySource); ok {
		remote.pinImageETag = true
	}
	result, err := imagefetch.ValidateStreamWithFormats(func() (io.ReadCloser, error) {
		body, _, err := store.Get(ctx, key)
		if err != nil {
			sourceErr = err
			return nil, err
		}
		bounded := &contextReader{ctx: ctx, r: io.LimitReader(body, ticket.Bytes+1)}
		return &referenceImageObjectReader{Reader: bufio.NewReader(&referenceImageTrackedReader{reader: bounded, sourceErr: &sourceErr}), Closer: body,
			ctx: ctx, store: store, key: key, size: ticket.Bytes, sourceErr: &sourceErr}, nil
	}, 36_000_000, referenceImageMime)
	if remote, ok := store.(*referenceCapabilitySource); ok && remote.failure != nil {
		return "", remote.failure
	}
	if sourceErr != nil {
		return "", errVideoReferenceUploadUnavailable
	}
	if result.SizeBytes > 0 && result.SizeBytes != ticket.Bytes {
		return "", errVideoReferenceUploadMismatch
	}
	if verifyDigest && result.SizeBytes > 0 && result.SHA256Hex != hex.EncodeToString(ticket.SHA256[:]) {
		return "", errVideoReferenceUploadMismatch
	}
	if err != nil {
		return "", errVideoReferenceUploadFormat
	}
	return result.ContentType, nil
}

func referenceImageMime(format string) string {
	switch format {
	case "png", "jpeg", "webp", "gif", "bmp", "tiff":
		return "image/" + format
	default:
		return ""
	}
}

// Preserve Peek and ReaderAt so image.Decode can pass bounded random reads to
// TIFF without its decoder materializing the encoded object's full prefix.
// Only the most recent 64 KiB range is retained; there is no growing cache.
type referenceImageObjectReader struct {
	*bufio.Reader
	io.Closer
	ctx        context.Context
	store      referenceValidationSource
	key        string
	size       int64
	sourceErr  *error
	cacheStart int64
	cache      []byte
}

func (r *referenceImageObjectReader) ReadAt(p []byte, offset int64) (int, error) {
	if offset < 0 {
		return 0, io.ErrUnexpectedEOF
	}
	copied := 0
	for len(p) > 0 {
		if err := r.ctx.Err(); err != nil {
			*r.sourceErr = err
			return copied, err
		}
		if offset >= r.size {
			return copied, io.EOF
		}
		if len(r.cache) == 0 || offset < r.cacheStart || offset >= r.cacheStart+int64(len(r.cache)) {
			start := offset - offset%rangeChunkBytes
			length := min(rangeChunkBytes, r.size-start)
			data, _, err := r.store.GetRange(r.ctx, r.key, start, length)
			if err != nil {
				*r.sourceErr = err
				return copied, err
			}
			if int64(len(data)) != length {
				*r.sourceErr = io.ErrUnexpectedEOF
				return copied, io.ErrUnexpectedEOF
			}
			r.cacheStart, r.cache = start, data
		}
		n := copy(p, r.cache[offset-r.cacheStart:])
		copied += n
		offset += int64(n)
		p = p[n:]
	}
	return copied, nil
}

type referenceImageTrackedReader struct {
	reader    io.Reader
	sourceErr *error
}

func (r *referenceImageTrackedReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if err != nil && err != io.EOF {
		*r.sourceErr = err
	}
	return n, err
}
