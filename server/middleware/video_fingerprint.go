package middleware

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// Fingerprints normalize SDK multipart boundaries and JSON formatting without
// converting numbers to float64 (which could alias distinct large integers).
func videoRequestFingerprint(scope, uri, contentType string, body common.BodyStorage) (string, error) {
	if _, err := body.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	defer func() { _, _ = body.Seek(0, io.SeekStart) }()
	media, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return "", fmt.Errorf("invalid content type")
	}
	mac := hmac.New(sha256.New, []byte(scope))
	fmt.Fprintf(mac, "%s\n%s\n", uri, media)
	switch media {
	case "application/json":
		if body.Size() > 1<<20 {
			_, _ = io.WriteString(mac, "raw-large-json\n")
			if _, err := io.Copy(mac, body); err != nil {
				return "", err
			}
			return hex.EncodeToString(mac.Sum(nil)), nil
		}
		raw, err := body.Bytes()
		if err != nil {
			return "", err
		}
		canonical, err := canonicalVideoJSON(raw, 0)
		if err != nil {
			return "", err
		}
		mac.Write(canonical)
	case "multipart/form-data":
		reader := multipart.NewReader(body, params["boundary"])
		type partDigest struct {
			Name, Filename, Type, Hash string
			Size                       int64
		}
		var parts []partDigest
		for {
			p, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				return "", err
			}
			h := sha256.New()
			n, err := io.Copy(h, p)
			closeErr := p.Close()
			if err != nil {
				return "", err
			}
			if closeErr != nil {
				return "", closeErr
			}
			parts = append(parts, partDigest{p.FormName(), p.FileName(), strings.TrimSpace(p.Header.Get("Content-Type")), hex.EncodeToString(h.Sum(nil)), n})
			if len(parts) > 1000 {
				return "", fmt.Errorf("too many multipart fields")
			}
		}
		sort.SliceStable(parts, func(i, j int) bool { return parts[i].Name < parts[j].Name })
		encoded, err := common.Marshal(parts)
		if err != nil {
			return "", err
		}
		mac.Write(encoded)
	default:
		if _, err := io.Copy(mac, body); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func canonicalVideoJSON(raw []byte, depth int) ([]byte, error) {
	if depth > 100 {
		return nil, fmt.Errorf("JSON nesting exceeds limit")
	}
	raw = bytes.TrimSpace(raw)
	switch common.GetJsonType(raw) {
	case "object":
		var fields map[string]json.RawMessage
		if err := common.Unmarshal(raw, &fields); err != nil {
			return nil, err
		}
		for k, v := range fields {
			normalized, err := canonicalVideoJSON(v, depth+1)
			if err != nil {
				return nil, err
			}
			fields[k] = normalized
		}
		return common.Marshal(fields)
	case "array":
		var fields []json.RawMessage
		if err := common.Unmarshal(raw, &fields); err != nil {
			return nil, err
		}
		for i, v := range fields {
			normalized, err := canonicalVideoJSON(v, depth+1)
			if err != nil {
				return nil, err
			}
			fields[i] = normalized
		}
		return common.Marshal(fields)
	case "string":
		var s string
		if err := common.Unmarshal(raw, &s); err != nil {
			return nil, err
		}
		return common.Marshal(s)
	default:
		var valid json.RawMessage
		if err := common.Unmarshal(raw, &valid); err != nil {
			return nil, err
		}
		return raw, nil
	}
}
