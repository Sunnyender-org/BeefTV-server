package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/abema/go-mp4"
)

// MediaDurationBudgetBytes bounds how much of one object a measurement may read.
// A faststart MP4 answers from the first chunk; a non-faststart MP4 needs the
// tail where its moov atom sits. Anything past the budget fails closed instead of
// streaming a whole upload to the VPS.
const MediaDurationBudgetBytes int64 = 16 << 20

// ErrMediaDurationUnknown means the object was readable but its duration could
// not be established. Callers must refuse the asset rather than assume zero.
var ErrMediaDurationUnknown = errors.New("media duration could not be determined")

// rangedObjectStore is the minimal capability measurement needs. Both the R2 and
// the local store implement it, so the same probe works on the VPS and in tests.
type rangedObjectStore interface {
	GetRange(ctx context.Context, key string, offset, length int64) ([]byte, ObjectMeta, error)
}

// MeasureArtifactMediaDuration reads only the container headers of an object and
// returns its duration in seconds. Video uses the same go-mp4 probe that already
// bills TokenBox reference videos, so there is one owner of that arithmetic;
// audio reuses common.GetAudioDuration. Bytes transferred are bounded by
// MediaDurationBudgetBytes.
func MeasureArtifactMediaDuration(ctx context.Context, key, contentType string) (float64, error) {
	store := GetArtifactObjectStore()
	if store == nil {
		return 0, errors.New("object store is not configured")
	}
	ranged, ok := store.(rangedObjectStore)
	if !ok {
		return 0, errors.New("object store cannot read byte ranges")
	}
	// Key validation belongs to the store that owns the key: R2 keys are opaque
	// object keys, while a local deployment can still hold legacy artifact paths.
	// One header read establishes both readability and the object size, so a
	// missing object never looks like an unmeasurable one.
	_, meta, err := ranged.GetRange(ctx, key, 0, 1)
	if err != nil {
		return 0, fmt.Errorf("could not read the object: %w", err)
	}
	if meta.SizeBytes <= 0 {
		return 0, fmt.Errorf("%w: object size is unknown", ErrMediaDurationUnknown)
	}
	size := meta.SizeBytes
	ext := normalizeMediaExtension(key, firstNonBlank(contentType, meta.ContentType))
	reader := newByteRangeReader(ctx, func(ctx context.Context, offset, length, size int64) ([]byte, error) {
		data, _, err := ranged.GetRange(ctx, key, offset, length)
		return data, err
	}, size, MediaDurationBudgetBytes)

	switch {
	case isVideoContainerExtension(ext):
		return measureMP4Duration(reader)
	case isAudioContainerExtension(ext):
		duration, err := common.GetAudioDuration(ctx, reader, ext)
		if err != nil {
			return 0, fmt.Errorf("%w: %v", ErrMediaDurationUnknown, err)
		}
		return validateMeasuredDuration(duration)
	default:
		return 0, fmt.Errorf("%w: unsupported media type %q", ErrMediaDurationUnknown, ext)
	}
}

func measureMP4Duration(reader io.ReadSeeker) (float64, error) {
	probe, err := mp4.Probe(reader)
	if err != nil || probe == nil || probe.Timescale == 0 || len(probe.Tracks) == 0 {
		return 0, fmt.Errorf("%w: not a readable MP4 container", ErrMediaDurationUnknown)
	}
	duration := 0.0
	// Use the longest presented track, including edit lists (AAC priming), exactly
	// like the reference-video probe. The movie header can be stale and must not
	// decide an admission check that a user can edit.
	for _, track := range probe.Tracks {
		if track.Timescale == 0 {
			return 0, fmt.Errorf("%w: MP4 track has no timescale", ErrMediaDurationUnknown)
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
	// A fragmented MP4 (streaming writers, some phone exports) carries no duration
	// in the movie header; its length lives in the moof/trun fragments. go-mp4
	// reports those as segments in the media timescale, so they are normalized by
	// the track that produced them rather than by the movie header.
	if fragmented := fragmentedTrackSeconds(probe); fragmented > duration {
		duration = fragmented
	}
	return validateMeasuredDuration(duration)
}

// fragmentedTrackSeconds converts per-segment sample durations into seconds and
// returns the longest track. A segment whose track is unknown is skipped instead of
// being counted at a timescale it does not use.
func fragmentedTrackSeconds(probe *mp4.ProbeInfo) float64 {
	if probe == nil || len(probe.Segments) == 0 {
		return 0
	}
	timescales := make(map[uint32]uint32, len(probe.Tracks))
	for _, track := range probe.Tracks {
		if track.Timescale != 0 {
			timescales[track.TrackID] = track.Timescale
		}
	}
	totals := map[uint32]uint64{}
	for _, segment := range probe.Segments {
		if segment == nil || segment.Duration == 0 {
			continue
		}
		totals[segment.TrackID] += uint64(segment.Duration)
	}
	longest := 0.0
	for trackID, samples := range totals {
		timescale := timescales[trackID]
		if timescale == 0 {
			continue
		}
		if seconds := float64(samples) / float64(timescale); seconds > longest {
			longest = seconds
		}
	}
	return longest
}

// validateMeasuredDuration rejects a container whose scan produced no positive
// length, so a truncated or unsupported file can never look like a short clip.
func validateMeasuredDuration(duration float64) (float64, error) {
	if math.IsNaN(duration) || math.IsInf(duration, 0) || duration <= 0 {
		return 0, fmt.Errorf("%w: container reports no positive duration", ErrMediaDurationUnknown)
	}
	return duration, nil
}

func isVideoContainerExtension(ext string) bool {
	switch strings.ToLower(ext) {
	case "mp4", "m4v", "mov", "quicktime":
		return true
	default:
		return false
	}
}

func isAudioContainerExtension(ext string) bool {
	switch strings.ToLower(ext) {
	case "mp3", "wav", "m4a", "aac", "flac", "ogg", "opus", "aiff", "webm":
		return true
	default:
		return false
	}
}

func firstNonBlank(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

var _ io.ReadSeeker = (*byteRangeReader)(nil)
