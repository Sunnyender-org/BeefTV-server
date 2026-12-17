package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

// ReferenceVideo retains the measured MP4 bytes for immutable upstream delivery.
// Use the existing DNS-pinned download transport and validate every redirect.
type ReferenceVideo struct {
	Data            []byte `json:"-"`
	SourceURL       string `json:"-"`
	SizeBytes       int64
	Seconds         int
	DurationSeconds float64
	Resolution      string
}

func LoadReferenceVideo(ctx context.Context, rawURL string) (ReferenceVideo, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return ReferenceVideo{}, fmt.Errorf("reference video must be a public HTTPS MP4 URL")
	}
	s := system_setting.GetFetchSetting()
	protection, err := common.NewSSRFProtection(false, s.DomainFilterMode, s.IpFilterMode, s.DomainList, s.IpList, s.AllowedPorts, s.ApplyIPFilterForDomain)
	if err != nil {
		return ReferenceVideo{}, err
	}
	if err = protection.ValidateURL(rawURL); err != nil {
		return ReferenceVideo{}, fmt.Errorf("reference video URL is not allowed")
	}
	client, err := newProtectedDownloadClient(protection)
	if err != nil {
		return ReferenceVideo{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return ReferenceVideo{}, fmt.Errorf("invalid reference video URL")
	}
	resp, err := client.Do(req)
	if err != nil {
		return ReferenceVideo{}, fmt.Errorf("could not download reference video")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ReferenceVideo{}, fmt.Errorf("reference video download returned HTTP %d", resp.StatusCode)
	}
	const maxBytes = 50 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil || len(data) > maxBytes {
		return ReferenceVideo{}, fmt.Errorf("reference video must be a readable MP4 of at most 50 MiB")
	}
	return MeasureReferenceVideo(ctx, data)
}

// MeasureReferenceVideo validates already-loaded MP4 bytes using the same
// duration probe as public references; it does not fetch or relax URL policy.
func MeasureReferenceVideo(ctx context.Context, data []byte) (ReferenceVideo, error) {
	if len(data) == 0 || len(data) > 50<<20 {
		return ReferenceVideo{}, fmt.Errorf("reference MP4 must be at most 50 MiB")
	}
	duration, seconds, resolution, err := referenceMP4Metadata(ctx, data)
	if err != nil {
		return ReferenceVideo{}, err
	}
	return ReferenceVideo{Data: data, Seconds: seconds, DurationSeconds: duration, Resolution: resolution}, nil
}

func referenceMP4Seconds(ctx context.Context, data []byte) (int, error) {
	_, seconds, err := referenceMP4Duration(ctx, data)
	return seconds, err
}

func referenceMP4Duration(ctx context.Context, data []byte) (float64, int, error) {
	duration, seconds, _, err := referenceMP4Metadata(ctx, data)
	return duration, seconds, err
}

func referenceMP4Metadata(ctx context.Context, data []byte) (float64, int, string, error) {
	if err := ctx.Err(); err != nil {
		return 0, 0, "", err
	}
	meta, err := measureSeedanceVideoMetadata(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		if strings.Contains(err.Error(), "帧率") || strings.Contains(err.Error(), "轨道") || strings.Contains(err.Error(), "尺寸") || strings.Contains(err.Error(), "时长") {
			return 0, 0, "", fmt.Errorf("invalid reference MP4: %w", err)
		}
		return 0, 0, "", err
	}
	shortEdge := meta.Width
	if meta.Height < shortEdge {
		shortEdge = meta.Height
	}
	resolution := "720p"
	if shortEdge <= 480 {
		resolution = "480p"
	}
	return meta.DurationSeconds, int(math.Ceil(meta.DurationSeconds)), resolution, nil
}
