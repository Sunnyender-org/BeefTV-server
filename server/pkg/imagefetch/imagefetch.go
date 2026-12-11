package imagefetch

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	_ "golang.org/x/image/webp"
)

const (
	MaxDecodedImagePixels int64 = 32 * 1024 * 1024
	maxDecodedImagePixels       = MaxDecodedImagePixels
	maxGIFFrames                = 2048
	maxSVGDepth                 = 512
)

var (
	ErrURLBlocked        = errors.New("online image result URL is not allowed")
	ErrTemporaryDownload = errors.New("temporary image download failure")
	ErrDownloadFailed    = errors.New("online image result download failed")
	ErrTooLarge          = errors.New("online image result exceeds allowed size")
	ErrNotImage          = errors.New("online image result is not an image")
)

type Network struct {
	LookupIPAddr    func(context.Context, string) ([]net.IPAddr, error)
	DialContext     func(context.Context, string, string) (net.Conn, error)
	TLSClientConfig *tls.Config
}

var ssrfProtection = &common.SSRFProtection{
	AllowPrivateIp: false,
	IpFilterMode:   false,
}

var blockedAddressPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("2001:db8::/32"),
}

func Download(ctx context.Context, rawURL string, maxBytes int64) ([]byte, string, error) {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	return DownloadWithNetwork(ctx, rawURL, maxBytes, Network{
		LookupIPAddr: net.DefaultResolver.LookupIPAddr,
		DialContext:  dialer.DialContext,
	})
}

// A result GET is safe to repeat; never repeat the generation POST to repair a
// broken download. Every attempt repeats URL/DNS/redirect SSRF validation.
func DownloadWithNetwork(ctx context.Context, rawURL string, maxBytes int64, network Network) ([]byte, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	for attempt := 0; ; attempt++ {
		body, mime, err := downloadOnce(ctx, rawURL, maxBytes, network)
		if err == nil || !errors.Is(err, ErrTemporaryDownload) || attempt == 2 || ctx.Err() != nil {
			return body, mime, err
		}
		timer := time.NewTimer(time.Duration(250*(1<<attempt)) * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, "", ctx.Err()
		case <-timer.C:
		}
	}
}

func downloadOnce(ctx context.Context, rawURL string, maxBytes int64, network Network) ([]byte, string, error) {
	if maxBytes <= 0 || network.LookupIPAddr == nil || network.DialContext == nil {
		return nil, "", ErrDownloadFailed
	}
	parsed, err := validateURL(ctx, rawURL, network.LookupIPAddr)
	if err != nil {
		return nil, "", err
	}

	transport := &http.Transport{
		ForceAttemptHTTP2: true,
		DialContext: func(dialCtx context.Context, networkName string, address string) (net.Conn, error) {
			return dialHost(dialCtx, networkName, address, network)
		},
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		IdleConnTimeout:       30 * time.Second,
	}
	if network.TLSClientConfig != nil {
		transport.TLSClientConfig = network.TLSClientConfig.Clone()
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport,
		Timeout:   60 * time.Second,
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return ErrURLBlocked
			}
			_, redirectErr := validateURL(request.Context(), request.URL.String(), network.LookupIPAddr)
			return redirectErr
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, "", ErrURLBlocked
	}
	req.Header.Set("Accept", "image/avif,image/webp,image/png,image/jpeg,image/*;q=0.8")
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, ErrURLBlocked) {
			return nil, "", ErrURLBlocked
		}
		return nil, "", fmt.Errorf("%w: %w", ErrDownloadFailed, ErrTemporaryDownload)
	}
	defer resp.Body.Close()
	if resp.StatusCode == 429 || resp.StatusCode >= 500 {
		return nil, "", fmt.Errorf("%w: %w: HTTP %d", ErrDownloadFailed, ErrTemporaryDownload, resp.StatusCode)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, "", fmt.Errorf("%w: HTTP %d", ErrDownloadFailed, resp.StatusCode)
	}
	if resp.ContentLength > maxBytes {
		return nil, "", ErrTooLarge
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("%w: %w", ErrDownloadFailed, ErrTemporaryDownload)
	}
	if int64(len(body)) > maxBytes {
		return nil, "", ErrTooLarge
	}
	contentType := strings.TrimSpace(strings.SplitN(http.DetectContentType(body), ";", 2)[0])
	if !strings.HasPrefix(strings.ToLower(contentType), "image/") {
		if LooksLikeSVG(body) {
			contentType = "image/svg+xml"
		} else {
			return nil, "", ErrNotImage
		}
	}
	return body, contentType, nil
}

// Validate proves that the complete payload is a supported, decodable image.
// DecodeConfig bounds pixel allocation before the full decode so a small
// compressed payload cannot expand without limit.
func Validate(body []byte) (string, error) {
	contentType, _, _, err := ValidateWithDimensions(body)
	return contentType, err
}

func ValidateWithDimensions(body []byte) (string, int, int, error) {
	config, format, err := image.DecodeConfig(bytes.NewReader(body))
	if err != nil {
		return "", 0, 0, ErrNotImage
	}
	contentType, err := validatedConfigType(config, format)
	if err != nil {
		return "", 0, 0, err
	}
	decoded, decodedFormat, err := image.Decode(bytes.NewReader(body))
	if err != nil || decodedFormat != format || decoded.Bounds().Dx() != config.Width || decoded.Bounds().Dy() != config.Height {
		return "", 0, 0, ErrNotImage
	}
	return contentType, config.Width, config.Height, nil
}

// ValidateGenerated accepts standard raster images as well as animated GIFs
// and sanitized SVG documents produced by image generation channels.
func ValidateGenerated(body []byte) (string, error) {
	if contentType, err := Validate(body); err == nil {
		return contentType, nil
	}
	return ValidateGIFOrSVG(body)
}

// ValidateGIFOrSVG validates animated GIFs and well-formed SVG documents for
// explicit GIF/SVG image generation lanes while keeping Validate raster-only.
func ValidateGIFOrSVG(body []byte) (string, error) {
	if bytes.HasPrefix(body, []byte("GIF87a")) || bytes.HasPrefix(body, []byte("GIF89a")) {
		width, height, err := validateGIFStructure(bytes.NewReader(body), maxDecodedImagePixels)
		if err != nil {
			return "", ErrNotImage
		}
		decoded, err := gif.DecodeAll(bytes.NewReader(body))
		if err != nil || len(decoded.Image) == 0 || int64(width)*int64(height) > maxDecodedImagePixels/int64(len(decoded.Image)) {
			return "", ErrNotImage
		}
		return "image/gif", nil
	}
	if LooksLikeSVG(body) && validateSVGDocument(body) == nil {
		return "image/svg+xml", nil
	}
	return "", ErrNotImage
}

// validateGIFStructure pre-scans GIF block headers in O(1) memory before
// gif.DecodeAll allocates frame buffers, rejecting multi-frame decompression
// bombs whose logical canvas or cumulative frame pixels exceed maxPixels.
func validateGIFStructure(r io.Reader, maxPixels int64) (int, int, error) {
	if maxPixels <= 0 {
		return 0, 0, ErrNotImage
	}
	var header [13]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, 0, ErrNotImage
	}
	if !bytes.Equal(header[:6], []byte("GIF87a")) && !bytes.Equal(header[:6], []byte("GIF89a")) {
		return 0, 0, ErrNotImage
	}
	width := int(binary.LittleEndian.Uint16(header[6:8]))
	height := int(binary.LittleEndian.Uint16(header[8:10]))
	if !validImageDimensions(image.Config{Width: width, Height: height}, maxPixels) {
		return 0, 0, ErrNotImage
	}
	if header[10]&0x80 != 0 {
		gctBytes := int64(3) * (int64(1) << ((header[10] & 0x07) + 1))
		if _, err := io.CopyN(io.Discard, r, gctBytes); err != nil {
			return 0, 0, ErrNotImage
		}
	}
	skipSubBlocks := func() error {
		var lenBuf [1]byte
		for {
			if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
				return ErrNotImage
			}
			n := int64(lenBuf[0])
			if n == 0 {
				return nil
			}
			if _, err := io.CopyN(io.Discard, r, n); err != nil {
				return ErrNotImage
			}
		}
	}
	var intro [1]byte
	var desc [9]byte
	frames := 0
	canvasPixels := int64(width) * int64(height)
	var totalFramePixels int64
	for {
		if _, err := io.ReadFull(r, intro[:]); err != nil {
			return 0, 0, ErrNotImage
		}
		switch intro[0] {
		case 0x3B: // Trailer
			if frames == 0 {
				return 0, 0, ErrNotImage
			}
			return width, height, nil
		case 0x21: // Extension
			if _, err := io.ReadFull(r, intro[:]); err != nil {
				return 0, 0, ErrNotImage
			}
			if err := skipSubBlocks(); err != nil {
				return 0, 0, err
			}
		case 0x2C: // Image Descriptor
			if _, err := io.ReadFull(r, desc[:]); err != nil {
				return 0, 0, ErrNotImage
			}
			frames++
			if frames > maxGIFFrames || canvasPixels > maxPixels/int64(frames) {
				return 0, 0, ErrNotImage
			}
			imgW := int(binary.LittleEndian.Uint16(desc[4:6]))
			imgH := int(binary.LittleEndian.Uint16(desc[6:8]))
			if imgW <= 0 || imgH <= 0 || int64(imgW) > maxPixels/int64(imgH) {
				return 0, 0, ErrNotImage
			}
			framePixels := int64(imgW) * int64(imgH)
			if totalFramePixels > maxPixels-framePixels {
				return 0, 0, ErrNotImage
			}
			totalFramePixels += framePixels
			if desc[8]&0x80 != 0 {
				lctBytes := int64(3) * (int64(1) << ((desc[8] & 0x07) + 1))
				if _, err := io.CopyN(io.Discard, r, lctBytes); err != nil {
					return 0, 0, ErrNotImage
				}
			}
			if _, err := io.ReadFull(r, intro[:]); err != nil { // LZW minimum code size
				return 0, 0, ErrNotImage
			}
			if err := skipSubBlocks(); err != nil {
				return 0, 0, err
			}
		default:
			return 0, 0, ErrNotImage
		}
	}
}

func LooksLikeSVG(body []byte) bool {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(body, []byte("\xef\xbb\xbf")))
	if len(trimmed) < 10 {
		return false
	}
	head := strings.ToLower(string(trimmed[:min(len(trimmed), 512)]))
	return (strings.HasPrefix(head, "<svg") || strings.HasPrefix(head, "<?xml") || strings.HasPrefix(head, "<!doctype svg")) && strings.Contains(head, "<svg")
}

func validateSVGDocument(body []byte) error {
	return validateSVGDocumentReader(bytes.NewReader(body))
}

func isUnsafeSVGElement(name string) bool {
	switch name {
	case "script", "foreignobject", "iframe", "object", "embed", "handler", "applet", "meta", "base", "link":
		return true
	default:
		return false
	}
}

func normalizedSVGPrefix(value string, limit int) string {
	var buf [512]byte
	if limit > len(buf) {
		limit = len(buf)
	}
	n := 0
	for i := 0; i < len(value) && n < limit; i++ {
		b := value[i]
		if b <= 0x20 || b == 0x7f {
			continue
		}
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		buf[n] = b
		n++
	}
	return string(buf[:n])
}

func normalizedSVGText(value string) string {
	buf := make([]byte, 0, len(value))
	for i := 0; i < len(value); i++ {
		b := value[i]
		if b <= 0x20 || b == 0x7f {
			continue
		}
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		buf = append(buf, b)
	}
	return string(buf)
}

func isAllowedSVGRasterDataPrefix(prefix string) bool {
	return strings.HasPrefix(prefix, "data:image/png;") ||
		strings.HasPrefix(prefix, "data:image/jpeg;") ||
		strings.HasPrefix(prefix, "data:image/jpg;") ||
		strings.HasPrefix(prefix, "data:image/webp;") ||
		strings.HasPrefix(prefix, "data:image/gif;")
}

func containsUnsafeSVGScheme(normalized string) bool {
	return strings.Contains(normalized, "javascript:") ||
		strings.Contains(normalized, "vbscript:") ||
		strings.Contains(normalized, "data:text/html") ||
		strings.Contains(normalized, "data:image/svg+xml") ||
		strings.Contains(normalized, "data:application/")
}

func hasUnsafeSVGStyle(value string) bool {
	normalized := normalizedSVGText(value)
	return containsUnsafeSVGScheme(normalized) ||
		strings.Contains(normalized, "expression(") ||
		strings.Contains(normalized, "@import")
}

func hasUnsafeSVGAttrValue(attrName, value string) bool {
	prefix := normalizedSVGPrefix(value, 512)
	if containsUnsafeSVGScheme(prefix) {
		return true
	}
	switch attrName {
	case "href", "src", "action", "formaction", "from", "to", "values":
		if strings.HasPrefix(prefix, "data:") && !isAllowedSVGRasterDataPrefix(prefix) {
			return true
		}
	case "style":
		return hasUnsafeSVGStyle(value)
	}
	// Embedded raster data URIs in <image href="data:image/png;base64,...">
	// can be tens of megabytes; avoid allocating a full normalized copy once
	// the prefix proves it is a raster image payload.
	if isAllowedSVGRasterDataPrefix(prefix) {
		return false
	}
	if len(value) > 512 {
		return containsUnsafeSVGScheme(normalizedSVGText(value))
	}
	return false
}

func validateSVGDocumentReader(r io.Reader) error {
	decoder := xml.NewDecoder(r)
	seenRoot := false
	depth := 0
	styleDepth := 0
	for {
		tok, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return ErrNotImage
		}
		switch t := tok.(type) {
		case xml.ProcInst:
			if !strings.EqualFold(t.Target, "xml") {
				return ErrNotImage
			}
		case xml.Directive:
			if strings.Contains(strings.ToUpper(string(t)), "ENTITY") {
				return ErrNotImage
			}
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			if !seenRoot {
				if name != "svg" {
					return ErrNotImage
				}
				seenRoot = true
			}
			if isUnsafeSVGElement(name) {
				return ErrNotImage
			}
			depth++
			if depth > maxSVGDepth {
				return ErrNotImage
			}
			if name == "style" {
				styleDepth++
			}
			for _, attr := range t.Attr {
				attrName := strings.ToLower(attr.Name.Local)
				if strings.HasPrefix(attrName, "on") || hasUnsafeSVGAttrValue(attrName, attr.Value) {
					return ErrNotImage
				}
			}
		case xml.CharData:
			if styleDepth > 0 && hasUnsafeSVGStyle(string(t)) {
				return ErrNotImage
			}
		case xml.EndElement:
			if strings.EqualFold(t.Name.Local, "style") && styleDepth > 0 {
				styleDepth--
			}
			depth--
		}
	}
	if !seenRoot || depth != 0 {
		return ErrNotImage
	}
	return nil
}

// ValidateGIFOrSVGStream validates and hashes an immutable GIF or SVG stream
// without buffering the complete encoded payload in memory. Intended for
// authenticated upstream generated media (GIF frame count and pixel budgets
// are pre-scanned before gif.DecodeAll allocates frame buffers).
func ValidateGIFOrSVGStream(open func() (io.ReadCloser, error), maxPixels int64) (StreamValidation, error) {
	var empty StreamValidation
	if maxPixels <= 0 {
		return empty, ErrNotImage
	}
	header, err := open()
	if err != nil {
		return empty, err
	}
	bufferedHeader := bufio.NewReaderSize(header, 4096)
	prefix, peekErr := bufferedHeader.Peek(1024)
	if peekErr != nil && !errors.Is(peekErr, io.EOF) && !errors.Is(peekErr, bufio.ErrBufferFull) {
		_ = header.Close()
		return empty, peekErr
	}
	if streamImageFormat(prefix) == "gif" {
		width, height, scanErr := validateGIFStructure(bufferedHeader, maxPixels)
		closeErr := header.Close()
		if scanErr != nil {
			return empty, ErrNotImage
		}
		if closeErr != nil {
			return empty, closeErr
		}
		body, err := open()
		if err != nil {
			return empty, err
		}
		defer body.Close()
		digest := sha256.New()
		counter := &countedReader{reader: io.TeeReader(body, digest)}
		decoded, decodeErr := gif.DecodeAll(counter)
		_, drainErr := io.Copy(io.Discard, counter)
		result := StreamValidation{
			SizeBytes:   counter.bytes,
			ContentType: "image/gif",
			SHA256Hex:   hex.EncodeToString(digest.Sum(nil)),
			Width:       width,
			Height:      height,
		}
		if drainErr != nil {
			return result, drainErr
		}
		if decodeErr != nil || len(decoded.Image) == 0 || int64(width)*int64(height) > maxPixels/int64(len(decoded.Image)) {
			return result, ErrNotImage
		}
		return result, nil
	}
	if !LooksLikeSVG(prefix) {
		_ = header.Close()
		return empty, ErrNotImage
	}
	defer header.Close()
	digest := sha256.New()
	counter := &countedReader{reader: io.TeeReader(bufferedHeader, digest)}
	svgErr := validateSVGDocumentReader(counter)
	_, drainErr := io.Copy(io.Discard, counter)
	result := StreamValidation{
		SizeBytes:   counter.bytes,
		ContentType: "image/svg+xml",
		SHA256Hex:   hex.EncodeToString(digest.Sum(nil)),
	}
	if drainErr != nil {
		return result, drainErr
	}
	if svgErr != nil {
		return result, ErrNotImage
	}
	return result, nil
}

// StreamValidation describes a complete, decoded and hashed immutable image.
type StreamValidation struct {
	SizeBytes   int64
	ContentType string
	SHA256Hex   string
	Width       int
	Height      int
}

// ValidateStream opens the same immutable payload twice. The first read checks
// image dimensions before pixel allocation; it is closed as soon as DecodeConfig
// completes. The second read fully decodes the image, then drains the remaining
// bytes into the hash. The opener must bind both reads to the same object (for
// example, with COS ETag/If-Match), and bound the total bytes at its own limit.
// Encoded media bytes are never retained as a complete in-memory buffer.
func ValidateStream(open func() (io.ReadCloser, error)) (StreamValidation, error) {
	return ValidateStreamWithFormats(open, maxDecodedImagePixels, imageMime)
}

// ValidateStreamWithFormats keeps the caller's established format and decoded
// pixel policy while streaming encoded bytes. A source that also implements
// io.ReaderAt preserves bounded random access for formats such as TIFF, whose
// decoder would otherwise buffer all bytes preceding a distant image directory.
func ValidateStreamWithFormats(open func() (io.ReadCloser, error), maxPixels int64, mimeForFormat func(string) string) (StreamValidation, error) {
	var empty StreamValidation
	if maxPixels <= 0 || mimeForFormat == nil {
		return empty, ErrNotImage
	}
	header, err := open()
	if err != nil {
		return empty, err
	}
	// Reject unsupported magic before calling globally registered decoders.
	// TIFF DecodeConfig on an ordinary stream can otherwise buffer a distant
	// directory's entire encoded prefix before the format policy gets a say.
	bufferedHeader := bufio.NewReaderSize(header, 32)
	prefix, _ := bufferedHeader.Peek(12)
	sniffed := streamImageFormat(prefix)
	random, hasRandomAccess := header.(io.ReaderAt)
	if sniffed == "" || mimeForFormat(sniffed) == "" || (sniffed == "tiff" && !hasRandomAccess) {
		_ = header.Close()
		return empty, ErrNotImage
	}
	var configReader io.Reader = bufferedHeader
	if hasRandomAccess {
		configReader = &streamImageReaderAt{Reader: bufferedHeader, ReaderAt: random}
	}
	config, format, configErr := image.DecodeConfig(configReader)
	closeErr := header.Close()
	if configErr != nil || format != sniffed {
		return empty, ErrNotImage
	}
	if closeErr != nil {
		return empty, closeErr
	}
	if !validImageDimensions(config, maxPixels) {
		return empty, ErrNotImage
	}
	contentType := mimeForFormat(format)
	if contentType == "" {
		return empty, ErrNotImage
	}
	body, err := open()
	if err != nil {
		return empty, err
	}
	defer body.Close()
	digest := sha256.New()
	counter := &countedReader{reader: io.TeeReader(body, digest)}
	var decoder io.Reader = counter
	if random, ok := body.(io.ReaderAt); ok {
		decoder = &streamImageReaderAt{Reader: bufio.NewReader(counter), ReaderAt: random}
	}
	decoded, decodedFormat, decodeErr := image.Decode(decoder)
	_, drainErr := io.Copy(io.Discard, counter)
	result := StreamValidation{SizeBytes: counter.bytes, ContentType: contentType, SHA256Hex: hex.EncodeToString(digest.Sum(nil)), Width: config.Width, Height: config.Height}
	if drainErr != nil {
		return result, drainErr
	}
	if decodeErr != nil || decodedFormat != format || decoded.Bounds().Dx() != config.Width || decoded.Bounds().Dy() != config.Height {
		return result, ErrNotImage
	}
	return result, nil
}

type countedReader struct {
	reader io.Reader
	bytes  int64
}

func (r *countedReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	r.bytes += int64(n)
	return n, err
}

func validatedConfigType(config image.Config, format string) (string, error) {
	if !validImageDimensions(config, maxDecodedImagePixels) {
		return "", ErrNotImage
	}
	mime := imageMime(format)
	if mime == "" {
		return "", ErrNotImage
	}
	return mime, nil
}
func validImageDimensions(config image.Config, maxPixels int64) bool {
	// Division avoids integer overflow before enforcing the decoder allocation cap.
	return config.Width > 0 && config.Height > 0 && int64(config.Width) <= maxPixels/int64(config.Height)
}
func StandardImageMime(format string) string {
	return imageMime(format)
}

func imageMime(format string) string {
	switch format {
	case "png":
		return "image/png"
	case "jpeg":
		return "image/jpeg"
	case "webp":
		return "image/webp"
	default:
		return ""
	}
}

// Only the magic is bounded. Supported JPEG APP/EXIF segments may extend
// arbitrarily far within the object; DecodeConfig continues streaming them.
func streamImageFormat(prefix []byte) string {
	switch {
	case bytes.HasPrefix(prefix, []byte("\x89PNG\r\n\x1a\n")):
		return "png"
	case bytes.HasPrefix(prefix, []byte{0xff, 0xd8}):
		return "jpeg"
	case len(prefix) >= 12 && string(prefix[:4]) == "RIFF" && string(prefix[8:12]) == "WEBP":
		return "webp"
	case bytes.HasPrefix(prefix, []byte("GIF87a")) || bytes.HasPrefix(prefix, []byte("GIF89a")):
		return "gif"
	case bytes.HasPrefix(prefix, []byte("BM")):
		return "bmp"
	case bytes.HasPrefix(prefix, []byte{'I', 'I', 42, 0}) || bytes.HasPrefix(prefix, []byte{'M', 'M', 0, 42}):
		return "tiff"
	default:
		return ""
	}
}

type streamImageReaderAt struct {
	*bufio.Reader
	io.ReaderAt
}

func validateURL(ctx context.Context, rawURL string, lookupIPAddr func(context.Context, string) ([]net.IPAddr, error)) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.Hostname() == "" || parsed.User != nil {
		return nil, ErrURLBlocked
	}
	if port := parsed.Port(); port != "" && port != "443" {
		return nil, ErrURLBlocked
	}
	addresses, err := resolveHost(ctx, parsed.Hostname(), lookupIPAddr)
	if err != nil || len(addresses) == 0 {
		return nil, ErrURLBlocked
	}
	for _, address := range addresses {
		if !ipAllowedForHost(parsed.Hostname(), address.IP) {
			return nil, ErrURLBlocked
		}
	}
	return parsed, nil
}

func dialHost(ctx context.Context, networkName string, address string, network Network) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" {
		return nil, ErrURLBlocked
	}
	addresses, err := resolveHost(ctx, host, network.LookupIPAddr)
	if err != nil || len(addresses) == 0 {
		return nil, ErrURLBlocked
	}
	for _, resolved := range addresses {
		if !ipAllowedForHost(host, resolved.IP) {
			return nil, ErrURLBlocked
		}
	}
	for _, resolved := range addresses {
		connection, dialErr := network.DialContext(ctx, networkName, net.JoinHostPort(resolved.IP.String(), port))
		if dialErr == nil {
			return connection, nil
		}
	}
	return nil, ErrDownloadFailed
}

func resolveHost(ctx context.Context, host string, lookupIPAddr func(context.Context, string) ([]net.IPAddr, error)) ([]net.IPAddr, error) {
	if parsedIP := net.ParseIP(strings.TrimSpace(host)); parsedIP != nil {
		return []net.IPAddr{{IP: parsedIP}}, nil
	}
	return lookupIPAddr(ctx, host)
}

func ipAllowedForHost(host string, ip net.IP) bool {
	if common.IsAllowedGuangzhouInternalCOS(host, ip) {
		return true
	}
	return ipAllowed(ip)
}

func ipAllowed(ip net.IP) bool {
	if ip == nil || !ip.IsGlobalUnicast() || !ssrfProtection.IsIPAccessAllowed(ip) {
		return false
	}
	address, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	address = address.Unmap()
	for _, prefix := range blockedAddressPrefixes {
		if prefix.Contains(address) {
			return false
		}
	}
	return true
}

// IsPublicIP reports whether ip is a globally routable unicast address outside
// private, loopback, link-local, CGNAT, and reserved ranges.
func IsPublicIP(ip net.IP) bool {
	return ipAllowed(ip)
}

// DialPublicHTTPS resolves host, verifies every resolved IP strictly with
// IsPublicIP (never allowing Guangzhou internal COS or private ranges),
// enforces port 443, and connects only to verified public IPs.
func DialPublicHTTPS(ctx context.Context, networkName string, address string, network Network) (net.Conn, error) {
	if network.LookupIPAddr == nil {
		network.LookupIPAddr = net.DefaultResolver.LookupIPAddr
	}
	if network.DialContext == nil {
		dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
		network.DialContext = dialer.DialContext
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" {
		return nil, ErrURLBlocked
	}
	addresses, err := resolveHost(ctx, host, network.LookupIPAddr)
	if err != nil || len(addresses) == 0 {
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrDownloadFailed, err)
		}
		return nil, ErrDownloadFailed
	}
	for _, resolved := range addresses {
		if !ipAllowed(resolved.IP) {
			return nil, ErrURLBlocked
		}
	}
	for _, resolved := range addresses {
		connection, dialErr := network.DialContext(ctx, networkName, net.JoinHostPort(resolved.IP.String(), port))
		if dialErr == nil {
			return connection, nil
		}
	}
	return nil, ErrDownloadFailed
}
