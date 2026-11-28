package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/abema/go-mp4"
)

const (
	SeedanceReferenceVideoMaxBytes int64 = 200 << 20
	MediaToolVideoMaxBytes         int64 = 1 << 30
)

type ReferenceVideoMetadata struct {
	Width, Height   int
	DurationSeconds float64
	SizeBytes       int64
	FrameRate       float64
	VideoCodec      string
	Mime            string
}

// LoadSeedanceVideoMetadata reads the actual container, never client metadata.
// URLs share the audio probe's strict DNS-pinned transport and redirect policy.
func LoadSeedanceVideoMetadata(ctx context.Context, rawURL string) (ReferenceVideoMetadata, error) {
	return LoadVideoMetadataWithMaxBytes(ctx, rawURL, SeedanceReferenceVideoMaxBytes)
}

// LoadVideoMetadataWithMaxBytes reads the container header via bounded range
// requests up to maxBytes. Inline base64 and non-Range full-body fallbacks stay
// capped at SeedanceReferenceVideoMaxBytes so the API host never buffers 1 GiB.
func LoadVideoMetadataWithMaxBytes(ctx context.Context, rawURL string, maxBytes int64) (ReferenceVideoMetadata, error) {
	if maxBytes <= 0 {
		maxBytes = SeedanceReferenceVideoMaxBytes
	}
	inlineCap := min(maxBytes, SeedanceReferenceVideoMaxBytes)
	ctx, cancel := context.WithTimeout(ctx, ReferenceAudioProbeTimeout)
	defer cancel()
	if strings.HasPrefix(rawURL, "data:") {
		header, encoded, ok := strings.Cut(rawURL, ",")
		if !ok || !strings.HasPrefix(header, "data:video/") || !strings.HasSuffix(header, ";base64") {
			return ReferenceVideoMetadata{}, fmt.Errorf("参考视频需使用 MP4/MOV 文件")
		}
		if len(encoded) > base64.StdEncoding.EncodedLen(int(inlineCap)) {
			return ReferenceVideoMetadata{}, fmt.Errorf("参考视频文件不能超过 200MB")
		}
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return ReferenceVideoMetadata{}, fmt.Errorf("参考视频数据无法读取，请重新导入 MP4/MOV 文件")
		}
		return measureSeedanceVideoMetadata(bytes.NewReader(data), int64(len(data)))
	}
	s := system_setting.GetFetchSetting()
	protection, err := common.NewSSRFProtection(false, s.DomainFilterMode, s.IpFilterMode, s.DomainList, s.IpList, s.AllowedPorts, true)
	if err != nil {
		return ReferenceVideoMetadata{}, fmt.Errorf("参考视频下载校验暂不可用")
	}
	if err = validateReferenceVideoURL(rawURL, protection); err != nil {
		return ReferenceVideoMetadata{}, fmt.Errorf("参考视频需使用可公开访问的 HTTP/HTTPS 链接")
	}
	client, err := newProtectedDownloadClient(protection)
	if err != nil {
		return ReferenceVideoMetadata{}, &sourceProbeUnavailableError{msg: "参考视频下载暂不可用", cause: err}
	}
	if transport, ok := client.Transport.(*http.Transport); ok {
		// Reuse one DNS-pinned connection across sequential Range reads of the
		// same video, then close idle sockets before returning so no connection
		// outlives this call's SSRF policy snapshot.
		transport.DisableKeepAlives = false
		transport.MaxIdleConns = 2
		transport.MaxIdleConnsPerHost = 2
		defer transport.CloseIdleConnections()
	}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("too many redirects")
		}
		return validateReferenceVideoURL(req.URL.String(), protection)
	}
	return loadSeedanceVideoMetadataWithMaxBytes(ctx, rawURL, client, maxBytes)
}

func loadSeedanceVideoMetadata(ctx context.Context, rawURL string, client *http.Client) (ReferenceVideoMetadata, error) {
	return loadSeedanceVideoMetadataWithMaxBytes(ctx, rawURL, client, SeedanceReferenceVideoMaxBytes)
}

func loadSeedanceVideoMetadataWithMaxBytes(ctx context.Context, rawURL string, client *http.Client, maxBytes int64) (ReferenceVideoMetadata, error) {
	if maxBytes <= 0 {
		maxBytes = SeedanceReferenceVideoMaxBytes
	}
	fullBodyCap := min(maxBytes, SeedanceReferenceVideoMaxBytes)
	fetch := func(offset, length int64) ([]byte, int64, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("Range", byteRangeHeader(offset, length))
		resp, err := client.Do(req)
		if err != nil {
			if isTransientMediaProbeError(err) {
				return nil, 0, &sourceProbeUnavailableError{msg: "参考视频暂时无法读取，请稍后重试", cause: err}
			}
			return nil, 0, fmt.Errorf("参考视频下载失败，请检查素材链接或重新上传")
		}
		defer resp.Body.Close()
		limit := length
		size := resp.ContentLength
		if resp.StatusCode == http.StatusPartialContent {
			var start, end, total int64
			if _, err = fmt.Sscanf(resp.Header.Get("Content-Range"), "bytes %d-%d/%d", &start, &end, &total); err != nil || start != offset || end < start || end-start+1 > length {
				return nil, 0, fmt.Errorf("参考视频分段读取失败，请重新上传")
			}
			size = total
		} else if resp.StatusCode == http.StatusOK && offset == 0 {
			limit = fullBodyCap
		} else if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= http.StatusInternalServerError {
			return nil, 0, &sourceProbeUnavailableError{msg: "参考视频暂时无法读取，请稍后重试", cause: ErrUpscaleSourceUnavailable}
		} else {
			return nil, 0, fmt.Errorf("参考视频无法读取，请重新上传 MP4/MOV 文件")
		}
		if size > maxBytes {
			return nil, 0, fmt.Errorf("参考视频文件不能超过 %dMB", maxBytes/(1<<20))
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil {
			return nil, 0, &sourceProbeUnavailableError{msg: "参考视频暂时无法完整读取，请稍后重试", cause: err}
		}
		if int64(len(data)) > limit {
			return nil, 0, fmt.Errorf("参考视频无法完整读取或超过 %dMB，请重新上传", limit/(1<<20))
		}
		if resp.StatusCode == http.StatusOK {
			size = int64(len(data))
		}
		if size <= 0 {
			return nil, 0, fmt.Errorf("参考视频文件为空")
		}
		return data, size, nil
	}
	first, size, err := fetch(0, rangeChunkBytes)
	if err != nil {
		return ReferenceVideoMetadata{}, err
	}
	if int64(len(first)) == size {
		return measureSeedanceVideoMetadata(bytes.NewReader(first), size)
	}
	var sourceReadErr error
	reader := newByteRangeReader(ctx, func(_ context.Context, offset, length, _ int64) ([]byte, error) {
		if offset >= 0 && offset+length <= int64(len(first)) {
			return first[offset : offset+length], nil
		}
		data, total, err := fetch(offset, length)
		if err == nil && total != size {
			err = fmt.Errorf("参考视频在读取期间发生变化，请重新上传")
		}
		if err != nil && sourceReadErr == nil {
			sourceReadErr = err
		}
		return data, err
	}, size, MediaDurationBudgetBytes)
	meta, err := measureSeedanceVideoMetadata(reader, size)
	// Container parsers replace read errors with format errors; preserve the
	// actual source failure before the caller decides whether the media is invalid.
	if sourceReadErr != nil {
		return ReferenceVideoMetadata{}, sourceReadErr
	}
	if ctx.Err() != nil {
		return ReferenceVideoMetadata{}, &sourceProbeUnavailableError{msg: "参考视频下载暂不可用", cause: ctx.Err()}
	}
	return meta, err
}

func measureSeedanceVideoMetadata(reader io.ReadSeeker, size int64) (ReferenceVideoMetadata, error) {
	duration, err := measureMP4Duration(reader)
	if err != nil {
		return ReferenceVideoMetadata{}, fmt.Errorf("参考视频时长无法读取，请重新导出 MP4/MOV 后上传")
	}
	if _, err = reader.Seek(0, io.SeekStart); err != nil {
		return ReferenceVideoMetadata{}, err
	}
	detectedMime := "video/mp4"
	var ftypHeader [12]byte
	if _, ftypErr := io.ReadFull(reader, ftypHeader[:]); ftypErr == nil && string(ftypHeader[4:8]) == "ftyp" {
		if string(ftypHeader[8:12]) == "qt  " {
			detectedMime = "video/quicktime"
		}
	}
	if _, err = reader.Seek(0, io.SeekStart); err != nil {
		return ReferenceVideoMetadata{}, err
	}
	tracks, err := mp4.ExtractBox(reader, nil, mp4.BoxPath{mp4.BoxTypeMoov(), mp4.BoxTypeTrak()})
	if err != nil {
		return ReferenceVideoMetadata{}, fmt.Errorf("参考视频尺寸无法读取，请重新导出 MP4/MOV 后上传")
	}
	result := ReferenceVideoMetadata{DurationSeconds: duration, SizeBytes: size, Mime: detectedMime}
	for _, track := range tracks {
		boxes, e := mp4.ExtractBoxesWithPayload(reader, track, []mp4.BoxPath{
			{mp4.BoxTypeMdia(), mp4.BoxTypeHdlr()}, {mp4.BoxTypeTkhd()},
			{mp4.BoxTypeMdia(), mp4.BoxTypeMdhd()},
			{mp4.BoxTypeMdia(), mp4.BoxTypeMinf(), mp4.BoxTypeStbl(), mp4.BoxTypeStts()},
		})
		if e != nil {
			return ReferenceVideoMetadata{}, fmt.Errorf("参考视频轨道无法读取，请重新导出 MP4/MOV 后上传")
		}
		var video bool
		var width, height int
		var timescale uint32
		var trackID uint32
		var samples, ticks float64
		for _, box := range boxes {
			switch b := box.Payload.(type) {
			case *mp4.Hdlr:
				video = string(b.HandlerType[:]) == "vide"
			case *mp4.Tkhd:
				width, height = int(b.GetWidthInt()), int(b.GetHeightInt())
				trackID = b.TrackID
			case *mp4.Mdhd:
				timescale = b.Timescale
			case *mp4.Stts:
				for _, entry := range b.Entries {
					if entry.SampleCount > 0 && entry.SampleDelta == 0 {
						return ReferenceVideoMetadata{}, fmt.Errorf("参考视频帧率无法读取，请重新导出 MP4/MOV 后上传")
					}
					samples += float64(entry.SampleCount)
					ticks += float64(entry.SampleCount) * float64(entry.SampleDelta)
				}
			}
		}
		if !video || width <= 0 || height <= 0 {
			continue
		}
		result.Width, result.Height = width, height
		{
			fragmentSamples, fragmentTicks, fragmentErr := referenceFragmentTiming(reader, trackID)
			e = fragmentErr
			if e != nil {
				return ReferenceVideoMetadata{}, fmt.Errorf("参考视频帧率无法读取，请重新导出 MP4/MOV 后上传")
			}
			samples += fragmentSamples
			ticks += fragmentTicks
		}
		if ticks > 0 && timescale > 0 {
			result.FrameRate = samples * float64(timescale) / ticks
		}
		// Read the sample-entry FourCC without an AVC-only codec enum. A codec
		// unknown to this parser is not evidence that the provider rejects it.
		stsd, e := mp4.ExtractBox(reader, track, mp4.BoxPath{mp4.BoxTypeMdia(), mp4.BoxTypeMinf(), mp4.BoxTypeStbl(), mp4.BoxTypeStsd()})
		if e == nil && len(stsd) == 1 && stsd[0].Size >= stsd[0].HeaderSize+16 {
			if _, e = stsd[0].SeekToPayload(reader); e == nil {
				var header [16]byte
				if _, e = io.ReadFull(reader, header[:]); e == nil && binary.BigEndian.Uint32(header[4:8]) > 0 {
					result.VideoCodec = string(header[12:16])
				}
			}
		}
		break
	}
	if result.Width <= 0 || result.Height <= 0 {
		return ReferenceVideoMetadata{}, fmt.Errorf("参考视频尺寸无法读取，请重新导出 MP4/MOV 后上传")
	}
	return result, nil
}

func referenceFragmentTiming(reader io.ReadSeeker, trackID uint32) (samples, ticks float64, err error) {
	defaults, err := mp4.ExtractBoxWithPayload(reader, nil, mp4.BoxPath{mp4.BoxTypeMoov(), mp4.BoxTypeMvex(), mp4.BoxTypeTrex()})
	if err != nil {
		return 0, 0, err
	}
	var defaultDelta uint32
	for _, box := range defaults {
		if b, ok := box.Payload.(*mp4.Trex); ok && b.TrackID == trackID {
			defaultDelta = b.DefaultSampleDuration
		}
	}
	fragments, err := mp4.ExtractBox(reader, nil, mp4.BoxPath{mp4.BoxTypeMoof(), mp4.BoxTypeTraf()})
	if err != nil {
		return 0, 0, err
	}
	for _, fragment := range fragments {
		headers, e := mp4.ExtractBoxWithPayload(reader, fragment, mp4.BoxPath{mp4.BoxTypeTfhd()})
		if e != nil {
			return 0, 0, e
		}
		if len(headers) != 1 {
			continue
		}
		header := headers[0].Payload.(*mp4.Tfhd)
		if header.TrackID != trackID {
			continue
		}
		delta := defaultDelta
		if header.CheckFlag(0x000008) {
			delta = header.DefaultSampleDuration
		}
		runs, e := mp4.ExtractBoxWithPayload(reader, fragment, mp4.BoxPath{mp4.BoxTypeTrun()})
		if e != nil {
			return 0, 0, e
		}
		for _, box := range runs {
			run := box.Payload.(*mp4.Trun)
			if run.CheckFlag(0x000100) {
				for _, entry := range run.Entries {
					if entry.SampleDuration == 0 {
						return 0, 0, fmt.Errorf("zero sample duration")
					}
					ticks += float64(entry.SampleDuration)
				}
			} else {
				if delta == 0 && run.SampleCount > 0 {
					return 0, 0, fmt.Errorf("missing sample duration")
				}
				ticks += float64(run.SampleCount) * float64(delta)
			}
			samples += float64(run.SampleCount)
		}
	}
	return samples, ticks, nil
}

func validateReferenceVideoURL(rawURL string, protection *common.SSRFProtection) error {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
		return fmt.Errorf("invalid public video URL")
	}
	policy := *protection
	policy.ApplyIPFilterForDomain = false
	return policy.ValidateURL(rawURL)
}
