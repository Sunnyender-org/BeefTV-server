package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/go-audio/wav"
)

// ReferenceAudioProbeTimeout bounds all reference-audio work in one submission.
const ReferenceAudioProbeTimeout = 20 * time.Second

type ReferenceAudio struct {
	Format                   string
	DurationSeconds          float64
	PresentedDurationSeconds float64
	SizeBytes                int64
}

// LoadReferenceAudio measures downloaded media, never a client duration field.
// It shares the reference-video transport's DNS pinning but always forbids
// private IPs, even when general administrator-controlled fetching permits them.
func LoadReferenceAudio(ctx context.Context, rawURL string) (ReferenceAudio, error) {
	return LoadReferenceAudioWithMaxBytes(ctx, rawURL, MaxUserAudioUploadBytes)
}

func LoadReferenceAudioWithMaxBytes(ctx context.Context, rawURL string, maxBytes int64) (ReferenceAudio, error) {
	if maxBytes <= 0 {
		maxBytes = MaxUserAudioUploadBytes
	}
	ctx, cancel := context.WithTimeout(ctx, ReferenceAudioProbeTimeout)
	defer cancel()
	if strings.HasPrefix(rawURL, "data:") {
		header, encoded, ok := strings.Cut(rawURL, ",")
		if !ok || !strings.HasPrefix(header, "data:audio/") || !strings.HasSuffix(header, ";base64") {
			return ReferenceAudio{}, fmt.Errorf("reference audio must use an audio base64 data URL")
		}
		// Bound allocation before decoding; whitespace cannot bypass this bound.
		if len(encoded) > base64.StdEncoding.EncodedLen(int(maxBytes)) {
			return ReferenceAudio{}, fmt.Errorf("reference audio must be at most %d MiB", maxBytes>>20)
		}
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || int64(len(data)) > maxBytes {
			return ReferenceAudio{}, fmt.Errorf("reference audio base64 is invalid or exceeds %d MiB", maxBytes>>20)
		}
		return measureReferenceAudioBytes(ctx, data, "", strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64"))
	}
	s := system_setting.GetFetchSetting()
	protection, err := common.NewSSRFProtection(false, s.DomainFilterMode, s.IpFilterMode, s.DomainList, s.IpList, s.AllowedPorts, true)
	if err != nil {
		return ReferenceAudio{}, fmt.Errorf("reference audio download policy is unavailable")
	}
	if err := validateReferenceAudioURL(rawURL, protection); err != nil {
		return ReferenceAudio{}, err
	}
	client, err := newProtectedDownloadClient(protection)
	if err != nil {
		return ReferenceAudio{}, fmt.Errorf("reference audio download is unavailable")
	}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("reference audio has too many redirects")
		}
		return validateReferenceAudioURL(req.URL.String(), protection)
	}
	return loadReferenceAudioWithMaxBytes(ctx, rawURL, client, maxBytes)
}

func validateReferenceAudioURL(rawURL string, protection *common.SSRFProtection) error {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return fmt.Errorf("reference audio must use a public HTTPS URL without credentials")
	}
	// Check URL/domain/port policy without an unbounded preflight DNS lookup.
	// The actual transport always uses the original strict policy and resolves,
	// checks every address, and dials that exact IP under the request deadline.
	urlPolicy := *protection
	urlPolicy.ApplyIPFilterForDomain = false
	if err := urlPolicy.ValidateURL(rawURL); err != nil {
		return fmt.Errorf("reference audio URL is not allowed")
	}
	return nil
}

func loadReferenceAudio(ctx context.Context, rawURL string, client *http.Client) (ReferenceAudio, error) {
	return loadReferenceAudioWithMaxBytes(ctx, rawURL, client, MaxUserAudioUploadBytes)
}

func loadReferenceAudioWithMaxBytes(ctx context.Context, rawURL string, client *http.Client, maxBytes int64) (ReferenceAudio, error) {
	if maxBytes <= 0 {
		maxBytes = MaxUserAudioUploadBytes
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return ReferenceAudio{}, fmt.Errorf("invalid reference audio URL")
	}
	resp, err := client.Do(req)
	if err != nil {
		return ReferenceAudio{}, fmt.Errorf("could not download reference audio within the allowed time and URL policy")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ReferenceAudio{}, fmt.Errorf("reference audio download returned HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > maxBytes {
		return ReferenceAudio{}, fmt.Errorf("reference audio must be at most %d MiB", maxBytes>>20)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return ReferenceAudio{}, fmt.Errorf("reference audio could not be downloaded completely within the allowed time")
	}
	if int64(len(data)) > maxBytes {
		return ReferenceAudio{}, fmt.Errorf("reference audio must be at most %d MiB", maxBytes>>20)
	}
	return measureReferenceAudioBytes(ctx, data, req.URL.Path, resp.Header.Get("Content-Type"))
}

func measureReferenceAudioBytes(ctx context.Context, data []byte, name, contentType string) (ReferenceAudio, error) {
	ext := referenceAudioExtension(name, contentType, data)
	var duration, presented float64
	var err error
	if ext == ".m4a" || ext == ".mp4" {
		duration, presented, err = referenceMP4AudioDuration(ctx, data)
	} else {
		duration, err = referenceAudioDuration(ctx, data, ext)
		presented = duration
	}
	if err != nil {
		return ReferenceAudio{}, fmt.Errorf("reference audio duration could not be measured: %w", err)
	}
	return ReferenceAudio{Format: ext, DurationSeconds: duration, PresentedDurationSeconds: presented, SizeBytes: int64(len(data))}, nil
}

func referenceAudioExtension(name, contentType string, data []byte) string {
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".mp3", ".wav", ".m4a", ".mp4", ".aac", ".flac", ".ogg", ".oga", ".opus", ".aiff", ".aif", ".aifc":
		return ext
	}
	mediaType, _, _ := mime.ParseMediaType(contentType)
	if mediaType == "" || mediaType == "application/octet-stream" {
		mediaType = http.DetectContentType(data)
	}
	switch mediaType {
	case "audio/mpeg", "audio/mp3":
		return ".mp3"
	case "audio/wav", "audio/wave", "audio/x-wav":
		return ".wav"
	case "audio/mp4", "audio/x-m4a", "audio/m4a", "video/mp4", "application/mp4":
		return ".m4a"
	case "audio/aac", "audio/aacp":
		return ".aac"
	case "audio/flac", "audio/x-flac":
		return ".flac"
	case "audio/ogg", "application/ogg":
		return ".ogg"
	case "audio/opus":
		return ".opus"
	case "audio/aiff", "audio/x-aiff":
		return ".aiff"
	}
	// Object stores often use opaque keys and an unhelpful MIME. Inspect only
	// complete leading boxes in the first 512 bytes, then use the strict probe.
	for offset := 0; offset+16 <= len(data) && offset+16 <= 512; {
		size := int(binary.BigEndian.Uint32(data[offset:]))
		if size < 8 || size > len(data)-offset || size > 512-offset {
			break
		}
		kind := string(data[offset+4 : offset+8])
		if kind == "ftyp" && size >= 16 && size%4 == 0 {
			return ".m4a"
		}
		if kind != "free" && kind != "skip" && kind != "wide" {
			break
		}
		offset += size
	}
	return ""
}

func referenceAudioDuration(ctx context.Context, data []byte, ext string) (float64, error) {
	reader := &referenceAudioReader{Reader: bytes.NewReader(data), ctx: ctx}
	if ext == ".aac" {
		return referenceADTSAudioDuration(ctx, data)
	}
	if ext == ".ogg" || ext == ".oga" || ext == ".opus" {
		return referenceOGGAudioDuration(ctx, data)
	}
	if ext == ".wav" {
		decoder := wav.NewDecoder(reader)
		if !decoder.IsValidFile() || decoder.FwdToPCM() != nil {
			return 0, fmt.Errorf("invalid WAV audio")
		}
		position, err := reader.Seek(0, io.SeekCurrent)
		if err != nil || int64(decoder.PCMSize) > int64(len(data))-position {
			return 0, fmt.Errorf("truncated WAV audio")
		}
		if _, err := reader.Seek(0, io.SeekStart); err != nil {
			return 0, err
		}
	}
	if ext == ".m4a" || ext == ".mp4" {
		duration, _, err := referenceMP4AudioDuration(ctx, data)
		return duration, err
	}
	if ext == "" || ext == ".flac" || ext == ".aiff" || ext == ".aif" || ext == ".aifc" {
		return 0, fmt.Errorf("audio duration is unsupported; use MP3, WAV or M4A audio")
	}
	duration, err := common.GetAudioDuration(ctx, reader, ext)
	if err != nil {
		return 0, fmt.Errorf("invalid or unsupported audio file")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return validateMeasuredDuration(duration)
}

// The shared legacy splitter can panic or loop on truncated/zero-length ADTS
// frames. Walk only complete frames and check the deadline between each one.
func referenceADTSAudioDuration(ctx context.Context, data []byte) (float64, error) {
	rates := [...]int{96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350}
	duration := 0.0
	for len(data) > 0 {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if len(data) < 7 || data[0] != 0xff || data[1]&0xf6 != 0xf0 {
			return 0, fmt.Errorf("invalid AAC audio frame")
		}
		rateIndex := int(data[2]>>2) & 15
		if rateIndex < 0 || rateIndex >= len(rates) {
			return 0, fmt.Errorf("invalid or truncated AAC audio frame")
		}
		size := int(data[3]&3)<<11 | int(data[4])<<3 | int(data[5]>>5)
		header := 7
		if data[1]&1 == 0 {
			header = 9
		}
		if size <= header || size > len(data) {
			return 0, fmt.Errorf("invalid or truncated AAC audio frame")
		}
		duration += float64(1024*(int(data[6]&3)+1)) / float64(rates[rateIndex])
		data = data[size:]
	}
	return validateMeasuredDuration(duration)
}

type referenceAudioReader struct {
	*bytes.Reader
	ctx context.Context
}

func (r *referenceAudioReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

func (r *referenceAudioReader) Seek(offset int64, whence int) (int64, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Seek(offset, whence)
}
