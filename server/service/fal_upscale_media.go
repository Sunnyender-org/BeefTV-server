package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/imagefetch"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net"
	"net/http"
	"time"

	_ "golang.org/x/image/webp"
)

const (
	falUpscaleMaxImageBytes   int64   = 30 << 20
	FalUpscaleMaxImagePixels  int64   = imagefetch.MaxDecodedImagePixels
	FalUpscaleMaxVideoSeconds float64 = 300.0
)

// ErrUpscaleSourceUnavailable indicates that the source media URL could not be
// verified in time due to a timeout or temporary upstream download error,
// rather than the media itself violating format, dimension, size, or duration
// limits.
var ErrUpscaleSourceUnavailable = errors.New("upscale source could not be verified in time; please retry")

type sourceProbeUnavailableError struct {
	msg   string
	cause error
}

func (e *sourceProbeUnavailableError) Error() string { return e.msg }
func (e *sourceProbeUnavailableError) Unwrap() error { return e.cause }
func (e *sourceProbeUnavailableError) Is(target error) bool {
	return target == ErrUpscaleSourceUnavailable
}

func IsUpscaleSourceUnavailable(err error) bool {
	return errors.Is(err, ErrUpscaleSourceUnavailable)
}

func isTransientMediaProbeError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrUpscaleSourceUnavailable) || errors.Is(err, imagefetch.ErrTemporaryDownload) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return dnsErr.Timeout() || dnsErr.Temporary()
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return false
}

type UpscaleSourceMeta struct {
	Width           int
	Height          int
	DurationSeconds float64
	FrameRate       float64
	Mime            string
}

func validateFalUpscaleImage(ctx context.Context, imageURL string) error {
	_, err := inspectFalUpscaleImage(ctx, imageURL)
	return err
}

func validateFalUpscaleImageWithClient(ctx context.Context, imageURL string, client *http.Client) error {
	_, err := inspectFalUpscaleImageWithClient(ctx, imageURL, client)
	return err
}

func inspectFalUpscaleImage(ctx context.Context, imageURL string) (UpscaleSourceMeta, error) {
	ctx, cancel := context.WithTimeout(ctx, ReferenceAudioProbeTimeout)
	defer cancel()
	s := system_setting.GetFetchSetting()
	policy, err := common.NewSSRFProtection(false, s.DomainFilterMode, s.IpFilterMode, s.DomainList, s.IpList, s.AllowedPorts, true)
	if err != nil {
		return UpscaleSourceMeta{}, &sourceProbeUnavailableError{msg: "upscale source could not be verified in time; please retry", cause: err}
	}
	if err = validateReferenceAudioURL(imageURL, policy); err != nil {
		return UpscaleSourceMeta{}, fmt.Errorf("image input must be a readable public JPEG, PNG or WebP of at most 30 MiB and 32 megapixels")
	}
	client, err := newProtectedDownloadClient(policy)
	if err != nil {
		return UpscaleSourceMeta{}, &sourceProbeUnavailableError{msg: "upscale source could not be verified in time; please retry", cause: err}
	}
	if transport, ok := client.Transport.(*http.Transport); ok {
		transport.DisableKeepAlives = false
		transport.MaxIdleConns = 2
		transport.MaxIdleConnsPerHost = 2
		defer transport.CloseIdleConnections()
	}
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("too many image redirects")
		}
		return validateReferenceAudioURL(next.URL.String(), policy)
	}
	return inspectFalUpscaleImageWithClient(ctx, imageURL, client)
}

type boundedBodyReadCloser struct {
	io.ReadCloser
	r io.Reader
}

func (b *boundedBodyReadCloser) Read(p []byte) (int, error) { return b.r.Read(p) }

func inspectFalUpscaleImageWithClient(ctx context.Context, imageURL string, client *http.Client) (UpscaleSourceMeta, error) {
	invalidErr := fmt.Errorf("image input must be a readable public JPEG, PNG or WebP of at most 30 MiB and 32 megapixels")
	var openErr error
	open := func() (io.ReadCloser, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, imageURL, nil)
		if err != nil {
			openErr = invalidErr
			return nil, invalidErr
		}
		req.Header.Set("Accept", "image/webp,image/png,image/jpeg,image/*;q=0.8")
		resp, err := client.Do(req)
		if err != nil {
			if isTransientMediaProbeError(err) {
				openErr = &sourceProbeUnavailableError{msg: "upscale source could not be verified in time; please retry", cause: err}
				return nil, openErr
			}
			openErr = invalidErr
			return nil, invalidErr
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= http.StatusInternalServerError {
			_ = resp.Body.Close()
			openErr = &sourceProbeUnavailableError{msg: "upscale source could not be verified in time; please retry", cause: ErrUpscaleSourceUnavailable}
			return nil, openErr
		}
		if resp.StatusCode != http.StatusOK || resp.ContentLength > falUpscaleMaxImageBytes {
			_ = resp.Body.Close()
			openErr = invalidErr
			return nil, invalidErr
		}
		return &boundedBodyReadCloser{
			ReadCloser: resp.Body,
			r:          io.LimitReader(resp.Body, falUpscaleMaxImageBytes+1),
		}, nil
	}
	// Stream encoded bytes through the bounded header+decode validator without
	// buffering up to 30 MiB inside the API process.
	result, err := imagefetch.ValidateStreamWithFormats(open, FalUpscaleMaxImagePixels, func(format string) string {
		switch format {
		case "png", "jpeg", "webp":
			return "image/" + format
		}
		return ""
	})
	if openErr != nil {
		return UpscaleSourceMeta{}, openErr
	}
	if err != nil {
		if isTransientMediaProbeError(err) {
			return UpscaleSourceMeta{}, &sourceProbeUnavailableError{msg: "upscale source could not be verified in time; please retry", cause: err}
		}
		return UpscaleSourceMeta{}, invalidErr
	}
	if result.SizeBytes == 0 || result.SizeBytes > falUpscaleMaxImageBytes {
		return UpscaleSourceMeta{}, invalidErr
	}
	return UpscaleSourceMeta{Width: result.Width, Height: result.Height, Mime: result.ContentType}, nil
}

func ValidateFalUpscaleSource(ctx context.Context, imageURL, videoURL string) error {
	_, err := InspectFalUpscaleSource(ctx, imageURL, videoURL)
	return err
}

func InspectFalUpscaleSource(ctx context.Context, imageURL, videoURL string) (UpscaleSourceMeta, error) {
	return InspectFalUpscaleSourceWithMaxVideoSeconds(ctx, imageURL, videoURL, FalUpscaleMaxVideoSeconds)
}

func InspectFalUpscaleSourceWithMaxVideoSeconds(ctx context.Context, imageURL, videoURL string, maxVideoSeconds float64) (UpscaleSourceMeta, error) {
	if imageURL != "" {
		return inspectFalUpscaleImage(ctx, imageURL)
	}
	if maxVideoSeconds <= 0 {
		maxVideoSeconds = FalUpscaleMaxVideoSeconds
	}
	meta, err := LoadVideoMetadataWithMaxBytes(ctx, videoURL, MediaToolVideoMaxBytes)
	if err != nil {
		if IsUpscaleSourceUnavailable(err) {
			return UpscaleSourceMeta{}, &sourceProbeUnavailableError{msg: "upscale source could not be verified in time; please retry", cause: err}
		}
		return UpscaleSourceMeta{}, fmt.Errorf("视频无法读取或不符合要求，请使用有效 MP4/MOV 视频（最长 %s、1 GiB 以内）", FormatMediaDurationLimitZh(maxVideoSeconds))
	}
	if meta.DurationSeconds <= 0 {
		return UpscaleSourceMeta{}, fmt.Errorf("视频时长无效，请重新导入有效 MP4/MOV 视频后重试")
	}
	if meta.DurationSeconds > maxVideoSeconds {
		return UpscaleSourceMeta{}, fmt.Errorf("视频时长为 %s 秒，超过当前模型上限（最长 %s），请裁剪视频或切换支持更长时长的模型", FormatExceededDurationSecZh(meta.DurationSeconds, maxVideoSeconds), FormatMediaDurationLimitZh(maxVideoSeconds))
	}
	return UpscaleSourceMeta{Width: meta.Width, Height: meta.Height, DurationSeconds: meta.DurationSeconds, FrameRate: meta.FrameRate, Mime: meta.Mime}, nil
}

// Upscaled images can exceed the ordinary image-generation decode limit.
// Validate headers without allocating a decoded pixel buffer, and reuse the
// DNS-pinned download policy (including redirects) rather than following an
// untrusted supplier URL with a general-purpose authenticated client.
func DownloadFalUpscaleImage(ctx context.Context, source string) ([]byte, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	s := system_setting.GetFetchSetting()
	policy, err := common.NewSSRFProtection(false, s.DomainFilterMode, s.IpFilterMode, s.DomainList, s.IpList, s.AllowedPorts, true)
	if err != nil {
		return nil, "", fmt.Errorf("image download policy is unavailable")
	}
	if err = validateReferenceAudioURL(source, policy); err != nil {
		return nil, "", fmt.Errorf("image result URL is not allowed")
	}
	client, err := newProtectedDownloadClient(policy)
	if err != nil {
		return nil, "", fmt.Errorf("image download is unavailable")
	}
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("too many image redirects")
		}
		return validateReferenceAudioURL(next.URL.String(), policy)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil, "", fmt.Errorf("invalid image result URL")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("image result download failed; retrieve the original task again")
	}
	defer resp.Body.Close()
	const limit = 128 << 20
	if resp.StatusCode != 200 || resp.ContentLength > limit {
		return nil, "", fmt.Errorf("image result is unavailable or exceeds 128 MiB")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit {
		return nil, "", fmt.Errorf("image result could not be downloaded completely")
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > 512_000_000 || (format != "png" && format != "jpeg") {
		return nil, "", fmt.Errorf("upscale result is not a valid PNG or JPEG")
	}
	return data, "image/" + format, nil
}
