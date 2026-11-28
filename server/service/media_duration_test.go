package service

import (
	"context"
	"errors"
	"io"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// fakeRangedStore serves the same bytes a real object would, and records how much
// of the object the probe actually pulled. It embeds the in-memory store for the
// ObjectStore methods the measurement path never calls.
type fakeRangedStore struct {
	InMemoryObjectStore
	data    []byte
	fetched int64
	calls   int
	// failAfter makes every read at or beyond a byte offset fail, standing in for
	// an object whose headers cannot be read.
	failAfter int64
}

func (s *fakeRangedStore) GetRange(_ context.Context, _ string, offset, length int64) ([]byte, ObjectMeta, error) {
	s.calls++
	meta := ObjectMeta{SizeBytes: int64(len(s.data))}
	if s.failAfter > 0 && offset >= s.failAfter {
		return nil, meta, errors.New("range unavailable")
	}
	if offset >= int64(len(s.data)) {
		return nil, meta, io.EOF
	}
	end := offset + length
	if end > int64(len(s.data)) {
		end = int64(len(s.data))
	}
	chunk := s.data[offset:end]
	s.fetched += int64(len(chunk))
	return chunk, meta, nil
}

func withFakeArtifactStore(t *testing.T, data []byte) *fakeRangedStore {
	t.Helper()
	store := &fakeRangedStore{data: data}
	restore := SetArtifactObjectStoreForTest(store)
	t.Cleanup(restore)
	return store
}

const mediaFixtureKey = "artifact/source/v1/0123456789abcdef0123456789abcdef"

func TestMeasureArtifactMediaDurationMatchesTheInMemoryProbe(t *testing.T) {
	data, err := os.ReadFile("testdata/reference-4-seconds.mp4")
	require.NoError(t, err)
	want, _, _, err := referenceMP4Metadata(context.Background(), data)
	require.NoError(t, err)

	store := withFakeArtifactStore(t, data)
	got, err := MeasureArtifactMediaDuration(context.Background(), mediaFixtureKey, "video/mp4")
	require.NoError(t, err)
	require.InDelta(t, want, got, 0.02)
	require.LessOrEqual(t, store.fetched, int64(len(data))+1, "measurement must not pull more than the object")
	require.LessOrEqual(t, store.fetched, MediaDurationBudgetBytes)
}

// A non-faststart MP4 keeps its moov atom at the end, which is the layout that
// forces a tail read instead of a header read.
func TestMeasureArtifactMediaDurationReadsAMoovAtTheEnd(t *testing.T) {
	data, err := os.ReadFile("testdata/reference-4-seconds.mp4")
	require.NoError(t, err)
	moved := moveMoovToEnd(t, data)
	store := withFakeArtifactStore(t, moved)
	got, err := MeasureArtifactMediaDuration(context.Background(), mediaFixtureKey, "video/mp4")
	require.NoError(t, err)
	require.InDelta(t, 4.04, got, 0.02)
	require.Greater(t, store.fetched, int64(0))
	require.LessOrEqual(t, store.fetched, MediaDurationBudgetBytes)
}

func TestMeasureArtifactMediaDurationRefusesUnreadableContainers(t *testing.T) {
	withFakeArtifactStore(t, []byte("this is not a media container at all"))
	_, err := MeasureArtifactMediaDuration(context.Background(), mediaFixtureKey, "video/mp4")
	require.ErrorIs(t, err, ErrMediaDurationUnknown)

	withFakeArtifactStore(t, []byte("RIFF....WAVEfmt "))
	_, err = MeasureArtifactMediaDuration(context.Background(), mediaFixtureKey, "audio/wav")
	require.ErrorIs(t, err, ErrMediaDurationUnknown)
}

func TestMeasureArtifactMediaDurationRejectsUnsupportedTypes(t *testing.T) {
	withFakeArtifactStore(t, []byte("hello"))
	_, err := MeasureArtifactMediaDuration(context.Background(), mediaFixtureKey, "text/plain")
	require.ErrorIs(t, err, ErrMediaDurationUnknown)
}

func TestMeasureArtifactMediaDurationRequiresAReadableObject(t *testing.T) {
	withFakeArtifactStore(t, []byte("x"))
	_, err := MeasureArtifactMediaDuration(context.Background(), mediaFixtureKey, "video/mp4")
	require.Error(t, err)

	_, err = MeasureArtifactMediaDuration(context.Background(), "not-a-valid-key", "video/mp4")
	require.Error(t, err)
}

// An object that never parses must fail closed, and must not be streamed to the
// VPS in the attempt.
func TestMeasureArtifactMediaDurationRefusesABlobWithoutStoppingToDownloadIt(t *testing.T) {
	blob := make([]byte, 8<<20)
	store := withFakeArtifactStore(t, blob)
	_, err := MeasureArtifactMediaDuration(context.Background(), mediaFixtureKey, "video/mp4")
	require.ErrorIs(t, err, ErrMediaDurationUnknown)
	require.LessOrEqual(t, store.fetched, MediaDurationBudgetBytes)
}

// The budget itself is the safety property: a fetch that would exceed it fails
// closed instead of reading on.
func TestByteRangeReaderFailsClosedWhenTheBudgetIsExhausted(t *testing.T) {
	payload := make([]byte, 8<<20)
	store := &fakeRangedStore{data: payload}
	reader := newByteRangeReader(context.Background(), func(ctx context.Context, offset, length, size int64) ([]byte, error) {
		data, _, err := store.GetRange(ctx, "k", offset, length)
		return data, err
	}, int64(len(payload)), rangeChunkBytes-1)

	_, err := reader.Read(make([]byte, 16))
	require.ErrorIs(t, err, ErrRangeBudgetExceeded)
	require.Zero(t, store.calls, "a refused fetch must not have transferred anything")
}

func TestByteRangeReaderServesSequentialReadsFromOneChunk(t *testing.T) {
	payload := make([]byte, 3*rangeChunkBytes)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	store := &fakeRangedStore{data: payload}
	reader := newByteRangeReader(context.Background(), func(ctx context.Context, offset, length, size int64) ([]byte, error) {
		data, _, err := store.GetRange(ctx, "k", offset, length)
		return data, err
	}, int64(len(payload)), MediaDurationBudgetBytes)

	buf := make([]byte, 4096)
	n, err := io.ReadFull(reader, buf)
	require.NoError(t, err)
	require.Equal(t, 4096, n)
	require.Equal(t, byte(0), buf[0])
	require.Equal(t, 1, store.calls, "a sequential read inside one chunk must not refetch")
}

// moveMoovToEnd rewrites a faststart MP4 into the non-faststart layout by moving
// the moov box after mdat, keeping every box payload intact.
func moveMoovToEnd(t *testing.T, data []byte) []byte {
	t.Helper()
	boxes := splitTopLevelBoxes(t, data)
	var moov, rest []byte
	for _, box := range boxes {
		if len(box) >= 8 && string(box[4:8]) == "moov" {
			moov = box
			continue
		}
		rest = append(rest, box...)
	}
	require.NotEmpty(t, moov, "fixture must contain a moov box")
	out := append(append([]byte{}, rest...), moov...)
	require.Equal(t, len(data), len(out))
	return out
}

func splitTopLevelBoxes(t *testing.T, data []byte) [][]byte {
	t.Helper()
	var boxes [][]byte
	for offset := 0; offset+8 <= len(data); {
		size := int(uint32(data[offset])<<24 | uint32(data[offset+1])<<16 | uint32(data[offset+2])<<8 | uint32(data[offset+3]))
		if size < 8 || offset+size > len(data) {
			break
		}
		boxes = append(boxes, data[offset:offset+size])
		offset += size
	}
	require.NotEmpty(t, boxes, "fixture must have parseable top-level boxes")
	return boxes
}

// Fragmented MP4s keep no duration in the movie header, so this is the layout that
// used to fail closed. The fragment scan must answer it.
func TestMeasureArtifactMediaDurationReadsAFragmentedMP4(t *testing.T) {
	data, err := os.ReadFile("testdata/reference-fragmented-6-seconds.mp4")
	require.NoError(t, err)
	store := withFakeArtifactStore(t, data)
	got, err := MeasureArtifactMediaDuration(context.Background(), mediaFixtureKey, "video/mp4")
	require.NoError(t, err)
	require.InDelta(t, 6.0, got, 0.05)
	require.LessOrEqual(t, store.fetched, int64(len(data))+1)
}
