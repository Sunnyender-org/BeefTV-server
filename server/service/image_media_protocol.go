package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const MediaProtocolHeader = constant.MediaProtocolHeader
const ManagedMediaProtocolV1 = constant.ManagedMediaProtocolV1

// This is a control response budget, never an image file-size limit.
const MaxDirectImageResponseBytes int64 = 1 << 20

func DirectImageMedia(c *gin.Context) bool {
	return c != nil && c.Request != nil && c.GetHeader(MediaProtocolHeader) == ManagedMediaProtocolV1
}

func ValidateImageMediaProtocol(c *gin.Context) error {
	values := c.Request.Header.Values(MediaProtocolHeader)
	if len(values) == 0 {
		return nil
	}
	if len(values) != 1 || values[0] != ManagedMediaProtocolV1 {
		return errors.New("unsupported image media protocol")
	}
	return nil
}

// Validate only the small reference JSON; no DNS request or media read occurs.
func ValidateDirectImageRequest(c *gin.Context, request *dto.ImageRequest) error {
	kind, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || kind != "application/json" {
		return errors.New("managed-media-v1 requires application/json")
	}
	for _, raw := range [][]byte{request.Images, request.ReferenceImages, request.RefAssets, request.MaskImageURL, request.ExtraFields} {
		if len(raw) != 0 && string(raw) != "null" {
			return errors.New("managed-media-v1 uses only image HTTPS arrays and a mask HTTPS string")
		}
	}
	refs := []string{}
	if len(request.Image) > 0 {
		if err := common.Unmarshal(request.Image, &refs); err != nil || refs == nil {
			return errors.New("image must be an HTTPS URL array")
		}
		for _, ref := range refs {
			if !IsDirectImageHTTPS(ref) {
				return errors.New("image must contain public HTTPS URLs")
			}
		}
	}
	mask := ""
	if len(request.Mask) > 0 {
		if common.Unmarshal(request.Mask, &mask) != nil || !IsDirectImageHTTPS(mask) {
			return errors.New("mask must be a public HTTPS URL")
		}
	}
	longExtraRefs := 0
	if constant.IsKlingLongImageModel(request.Model) && request.Extra != nil {
		for _, key := range []string{"style_refer_image", "subject_refer_image"} {
			if rawOpt, exists := request.Extra[key]; exists && len(rawOpt) > 0 && string(rawOpt) != "null" {
				var optURL string
				if common.Unmarshal(rawOpt, &optURL) != nil || !IsDirectImageHTTPS(optURL) {
					return fmt.Errorf("%s must be a public HTTPS URL", key)
				}
				longExtraRefs++
			}
		}
	}
	if strings.HasSuffix(c.Request.URL.Path, "/generations") && (len(refs) > 0 || mask != "") {
		return errors.New("image references require /v1/images/edits")
	}
	if strings.HasSuffix(c.Request.URL.Path, "/edits") && len(refs)+longExtraRefs == 0 {
		return errors.New("image edits require at least one HTTPS image reference")
	}
	// A client preference cannot override server-owned delivery on this protocol.
	request.ResponseFormat = "url"
	return nil
}

func IsDirectImageHTTPS(raw string) bool {
	if len(raw) > 16384 || raw != strings.TrimSpace(raw) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.Opaque != "" || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if ip := net.ParseIP(host); ip != nil {
		return false
	}
	if !imageTransferHostname.MatchString(host) {
		return false
	}
	for _, suffix := range []string{".local", ".localhost", ".internal", ".lan", ".home", ".test"} {
		if strings.HasSuffix(host, suffix) {
			return false
		}
	}
	// Public API image proxies download in the gateway; suppliers must consume
	// the finalized direct object URL supplied by the generic upload contract.
	return !isOwnMediaHost(host)
}

type directImageReader struct {
	io.ReadCloser
	remaining int64
}

func (r *directImageReader) Read(p []byte) (int, error) {
	if r.remaining == 0 {
		var probe [1]byte
		n, err := r.ReadCloser.Read(probe[:])
		if n > 0 {
			return 0, errors.New("image supplier exceeded direct-media control response limit")
		}
		return 0, err
	}
	if int64(len(p)) > r.remaining {
		p = p[:r.remaining]
	}
	n, err := r.ReadCloser.Read(p)
	r.remaining -= int64(n)
	return n, err
}
func LimitDirectImageResponse(c *gin.Context, resp *http.Response) {
	if DirectImageMedia(c) && resp != nil && resp.Body != nil {
		resp.Body = &directImageReader{ReadCloser: resp.Body, remaining: MaxDirectImageResponseBytes}
	}
}

// Direct responses never use the legacy API fetch/inline fallback. On COS
// transfer failure the existing outbox preserves the original supplier URL.
// Unknown JSON metadata remains unchanged, including usage and layer fields.
func NormalizeDirectImageResponse(ctx context.Context, requestID string, body []byte) ([]byte, error) {
	if err := ValidateDirectImageResponse(body); err != nil {
		return nil, err
	}
	body = stripGatewayMetaInternalFields(body)
	if !COSImageTransferEnabled() {
		return body, nil
	}
	base, err := url.Parse(strings.TrimRight(strings.TrimSpace(system_setting.ServerAddress), "/"))
	if err != nil || !ValidImagePublicBaseSchemeAndHost(base) {
		return body, nil
	}
	items := gjson.GetBytes(body, "data").Array()
	urls := make([]string, len(items))
	for i, item := range items {
		urls[i] = item.Get("url").String()
	}
	stabilizeCtx, cancelStabilize := StableOpenAIImageContext(ctx)
	defer cancelStabilize()
	results := StabilizeOpenAIImageURLs(WithImageTransferRequest(stabilizeCtx, requestID), urls, nil)
	for i, res := range results {
		if res.Err != nil || !res.Handled || res.Token == "" {
			continue
		}
		stable := base.String() + "/v1/images/proxy?t=" + url.QueryEscape(res.Token)
		var rewriteErr error
		body, rewriteErr = sjson.SetBytes(body, fmt.Sprintf("data.%d.url", i), stable)
		if rewriteErr != nil {
			return nil, errors.New("cannot normalize image URL")
		}
	}
	return body, nil
}

func ValidateDirectImageResponse(body []byte) error {
	if int64(len(body)) > MaxDirectImageResponseBytes || !gjson.ValidBytes(body) {
		return errors.New("invalid direct-media image response")
	}
	data := gjson.GetBytes(body, "data")
	if !data.IsArray() || len(data.Array()) == 0 {
		return errors.New("image supplier returned no URL results")
	}
	for _, item := range data.Array() {
		source := item.Get("url")
		if source.Type != gjson.String || !IsDirectImageHTTPS(source.String()) || item.Get("b64_json").Exists() {
			return errors.New("image supplier violated direct-media URL contract")
		}
	}
	return nil
}

// The token is generated only after the normalizer verified owned COS bytes.
// Passing the locator lets the optional task audit use server-side CopyObject.
func CaptureDirectImageAudit(c *gin.Context, body []byte) {
	if c == nil || c.GetString(SyncImageAuditResultContextKey) != "" {
		return
	}
	for _, item := range gjson.GetBytes(body, "data").Array() {
		u, err := url.Parse(item.Get("url").String())
		if err == nil && u.Path == "/v1/images/proxy" && strings.HasPrefix(u.Query().Get("t"), "v2.") {
			c.Set(SyncImageAuditResultContextKey, u.Query().Get("t"))
			return
		}
	}
}
