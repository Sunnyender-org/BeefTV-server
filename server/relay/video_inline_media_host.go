package relay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

var (
	videoInlineStorageReady = service.VideoReferenceStorageReady
	videoInlineImageHoster  = service.HostVideoReferenceImage
	videoInlineMediaHoster  = service.HostVideoReferenceMedia
)

var nonMediaJSONFields = map[string]struct{}{
	"text":            {},
	"prompt":          {},
	"negative_prompt": {},
	"callback_url":    {},
	"sessioncontext":  {},
	"sessionid":       {},
	"model":           {},
	"modelname":       {},
	"modelversion":    {},
	"user":            {},
	"instruction":     {},
	"style":           {},
	"aspect_ratio":    {},
	"resolution":      {},
	"ratio":           {},
	"size":            {},
}

func inlineReferenceMediaKind(value string) string {
	s := strings.ToLower(strings.TrimSpace(value))
	if !strings.Contains(s, ";base64,") {
		return ""
	}
	switch {
	case strings.HasPrefix(s, "data:image/"):
		return "image"
	case strings.HasPrefix(s, "data:video/"):
		return "video"
	case strings.HasPrefix(s, "data:audio/"):
		return "audio"
	default:
		return ""
	}
}

func bytesContainsASCIIFold(haystack []byte, needle string) bool {
	n := len(needle)
	if n == 0 || len(haystack) < n {
		return false
	}
	for i := 0; i <= len(haystack)-n; i++ {
		matched := true
		for j := 0; j < n; j++ {
			b := haystack[i+j]
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if b != needle[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

// hostInlineVideoSubmitPayloadMedia normalizes any inline base64 image/video/audio
// data URIs in a serialized JSON video submit body into signed COS HTTPS URLs
// before the payload is persisted to video_submit_plans / video_batches or sent
// upstream. This applies uniformly across all video channels without per-channel
// transport flags, leaving non-JSON payloads (such as multipart/form-data) and
// already-URL payloads untouched on a zero-allocation fast path.
func hostInlineVideoSubmitPayloadMedia(ctx context.Context, payload []byte) ([]byte, error) {
	if !videoInlineStorageReady() || len(payload) == 0 || !bytesContainsASCIIFold(payload, "data:") {
		return payload, nil
	}
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return payload, nil
	}
	var root any
	if err := common.UnmarshalUseNumber(trimmed, &root); err != nil {
		return payload, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	hosted := make(map[string]string)
	changed := false
	var walk func(node any) (any, error)
	walk = func(node any) (any, error) {
		switch v := node.(type) {
		case map[string]any:
			keys := make([]string, 0, len(v))
			for key := range v {
				keys = append(keys, key)
			}
			slices.Sort(keys)
			for _, key := range keys {
				if _, skip := nonMediaJSONFields[strings.ToLower(key)]; skip {
					continue
				}
				next, err := walk(v[key])
				if err != nil {
					return nil, err
				}
				v[key] = next
			}
			return v, nil
		case []any:
			for i, child := range v {
				next, err := walk(child)
				if err != nil {
					return nil, err
				}
				v[i] = next
			}
			return v, nil
		case string:
			kind := inlineReferenceMediaKind(v)
			if kind == "" {
				return v, nil
			}
			trimmedVal := strings.TrimSpace(v)
			if header, encoded, ok := strings.Cut(trimmedVal, ","); ok {
				trimmedVal = strings.ToLower(header) + "," + encoded
			}
			cacheKey := kind + "\x00" + trimmedVal
			if cached, ok := hosted[cacheKey]; ok {
				changed = true
				return cached, nil
			}
			var (
				url string
				err error
			)
			if kind == "image" {
				url, err = videoInlineImageHoster(ctx, trimmedVal)
			} else {
				url, err = videoInlineMediaHoster(ctx, trimmedVal, kind)
			}
			if err != nil {
				return nil, fmt.Errorf("reference %s hosting failed: %w", kind, err)
			}
			hosted[cacheKey] = url
			changed = true
			return url, nil
		default:
			return node, nil
		}
	}
	updated, err := walk(root)
	if err != nil {
		return nil, err
	}
	if !changed {
		return payload, nil
	}
	return common.Marshal(updated)
}

func inlineMediaHostTaskError(err error) *dto.TaskError {
	var storageErr *service.ReferenceStorageError
	if errors.As(err, &storageErr) {
		return service.TaskErrorWrapperLocal(err, "reference_media_storage_unavailable", http.StatusServiceUnavailable)
	}
	return service.TaskErrorWrapperLocal(err, "invalid_reference_media", http.StatusBadRequest)
}

func requestContextFromGin(c *gin.Context) context.Context {
	if c != nil && c.Request != nil {
		return c.Request.Context()
	}
	return context.Background()
}
