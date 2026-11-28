package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/abema/go-mp4"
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
	probe, err := mp4.Probe(bytes.NewReader(data))
	if err != nil || probe.Timescale == 0 || len(probe.Tracks) == 0 {
		return 0, 0, "", fmt.Errorf("invalid reference MP4")
	}
	duration := 0.0
	// Use the longest presented track, including edit lists (e.g. AAC
	// priming), like the upstream format-duration probe. The movie header
	// alone can be stale or forged and must not determine the bill.
	for _, track := range probe.Tracks {
		if track.Timescale == 0 {
			return 0, 0, "", fmt.Errorf("invalid MP4 track timescale")
		}
		trackDuration := float64(track.Duration) / float64(track.Timescale)
		if len(track.EditList) > 0 {
			trackDuration = 0
			for _, edit := range track.EditList {
				seconds := float64(edit.SegmentDuration) / float64(probe.Timescale)
				if edit.MediaTime >= 0 {
					seconds = math.Min(seconds, float64(track.Duration)/float64(track.Timescale))
				}
				trackDuration += seconds
			}
		}
		duration = math.Max(duration, trackDuration)
	}
	if math.IsNaN(duration) || math.IsInf(duration, 0) || duration <= 0 || duration > 15 {
		return 0, 0, "", fmt.Errorf("reference video must be a valid MP4 of at most 15 seconds")
	}
	boxes, err := mp4.ExtractBoxWithPayload(bytes.NewReader(data), nil, mp4.BoxPath{mp4.BoxTypeMoov(), mp4.BoxTypeTrak(), mp4.BoxTypeTkhd()})
	if err != nil {
		return 0, 0, "", fmt.Errorf("invalid reference MP4 dimensions")
	}
	var width, height uint16
	for _, box := range boxes {
		tkhd, ok := box.Payload.(*mp4.Tkhd)
		if !ok {
			continue
		}
		w, h := tkhd.GetWidthInt(), tkhd.GetHeightInt()
		if uint32(w)*uint32(h) > uint32(width)*uint32(height) {
			width, height = w, h
		}
	}
	if width == 0 || height == 0 {
		return 0, 0, "", fmt.Errorf("reference video must contain a readable video track")
	}
	shortEdge := width
	if height < shortEdge {
		shortEdge = height
	}
	resolution := "720p"
	if shortEdge <= 480 {
		resolution = "480p"
	}
	return duration, int(math.Ceil(duration)), resolution, nil
}
