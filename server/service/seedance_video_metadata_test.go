package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestSeedanceVideoMetadataInlineAndRanges(t *testing.T) {
	data, err := os.ReadFile("testdata/reference-4-seconds.mp4")
	require.NoError(t, err)
	want, err := measureSeedanceVideoMetadata(bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err)
	require.Positive(t, want.Width)
	require.Positive(t, want.Height)
	require.InDelta(t, 24, want.FrameRate, 1e-6)
	require.Equal(t, "avc1", want.VideoCodec)
	got, err := LoadSeedanceVideoMetadata(context.Background(), "data:video/mp4;base64,"+base64.StdEncoding.EncodeToString(data))
	require.NoError(t, err)
	require.Equal(t, want, got)
	for _, ranges := range []bool{false, true} {
		t.Run(map[bool]string{false: "full", true: "range"}[ranges], func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if ranges {
					http.ServeContent(w, r, "clip.mp4", time.Time{}, bytes.NewReader(data))
				} else {
					w.Write(data)
				}
			}))
			defer srv.Close()
			got, err := loadSeedanceVideoMetadata(context.Background(), srv.URL, srv.Client())
			require.NoError(t, err)
			require.Equal(t, want, got)
		})
	}
	_, err = LoadSeedanceVideoMetadata(context.Background(), "http://127.0.0.1/a.mp4")
	require.Error(t, err)
	_, err = LoadSeedanceVideoMetadata(context.Background(), "data:video/mp4;base64,YmFk")
	require.Error(t, err)
}

func TestSeedanceVideoMetadataTailRanges(t *testing.T) {
	data, err := os.ReadFile("testdata/reference-4-seconds.mp4")
	require.NoError(t, err)
	// A legal large free box forces the movie header beyond the first range.
	padding := make([]byte, 200000)
	binary.BigEndian.PutUint32(padding, uint32(len(padding)))
	copy(padding[4:], "free")
	data = append(padding, data...)
	want, err := measureSeedanceVideoMetadata(bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err)
	for _, change := range []bool{false, true} {
		t.Run(fmt.Sprint(change), func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if change && calls > 1 {
					w.Header().Set("Content-Range", "bytes 196608-204087/999999")
					w.WriteHeader(206)
					w.Write([]byte("changed"))
					return
				}
				http.ServeContent(w, r, "clip.mp4", time.Time{}, bytes.NewReader(data))
			}))
			defer srv.Close()
			got, err := loadSeedanceVideoMetadata(context.Background(), srv.URL, srv.Client())
			if change {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.Equal(t, want, got)
			}
			require.Greater(t, calls, 1)
		})
	}
}

func TestSeedanceVideoMetadataFragmentedAndUnfamiliarCodec(t *testing.T) {
	data, err := os.ReadFile("testdata/reference-fragmented-30fps.mp4")
	require.NoError(t, err)
	for _, codec := range []string{"avc1", "hvc1", "zzzz"} {
		// Header-only codec mutation verifies that the metadata parser does not
		// confuse an unknown sample-entry type with provider incompatibility.
		changed := bytes.ReplaceAll(data, []byte("avc1"), []byte(codec))
		meta, err := measureSeedanceVideoMetadata(bytes.NewReader(changed), int64(len(changed)))
		require.NoError(t, err)
		require.Equal(t, codec, meta.VideoCodec)
		require.InDelta(t, 30, meta.FrameRate, 1e-6)
	}
}

func TestSeedanceVideoMetadataMixedSamples(t *testing.T) {
	data, err := os.ReadFile("testdata/reference-4-seconds.mp4")
	require.NoError(t, err)
	base, err := measureSeedanceVideoMetadata(bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err)
	mdhd := admissionMP4Payload(t, data, "moov", "trak", "mdia", "mdhd")
	scale := binary.BigEndian.Uint32(mdhd[12:16])
	tkhd := admissionMP4Payload(t, data, "moov", "trak", "tkhd")
	id := binary.BigEndian.Uint32(tkhd[12:16])
	box := func(kind string, payload []byte) []byte {
		out := make([]byte, 8+len(payload))
		binary.BigEndian.PutUint32(out, uint32(len(out)))
		copy(out[4:], kind)
		copy(out[8:], payload)
		return out
	}
	tfhd := make([]byte, 12)
	tfhd[3] = 8
	binary.BigEndian.PutUint32(tfhd[4:8], id)
	binary.BigEndian.PutUint32(tfhd[8:12], scale/48)
	trun := make([]byte, 8)
	binary.BigEndian.PutUint32(trun[4:8], 48)
	data = append(data, box("moof", box("traf", append(box("tfhd", tfhd), box("trun", trun)...)))...)
	got, err := measureSeedanceVideoMetadata(bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err)
	require.InDelta(t, (base.FrameRate*base.DurationSeconds+48)/(base.DurationSeconds+1), got.FrameRate, 1e-6)
}

func TestSeedanceVideoMetadataMultiChunkMoovCachesRangesWithoutRefetching(t *testing.T) {
	data, err := os.ReadFile("testdata/reference-4-seconds.mp4")
	require.NoError(t, err)
	boxes := splitTopLevelBoxes(t, data)
	var out []byte
	for _, box := range boxes {
		if len(box) >= 8 && string(box[4:8]) == "moov" {
			// Place two 64 KiB free boxes inside moov (before and after original moov children)
			// so every pass over moov traverses chunks 0, 1, and 2.
			free := make([]byte, rangeChunkBytes)
			binary.BigEndian.PutUint32(free, uint32(len(free)))
			copy(free[4:], "free")
			expanded := make([]byte, 8+2*len(free)+len(box)-8)
			binary.BigEndian.PutUint32(expanded, uint32(len(expanded)))
			copy(expanded[4:8], "moov")
			copy(expanded[8:], free)
			copy(expanded[8+len(free):], box[8:])
			copy(expanded[8+len(free)+len(box)-8:], free)
			out = append(out, expanded...)
			continue
		}
		out = append(out, box...)
	}
	// Append a large mdat so total size > rangeWholeFileLimit.
	mdat := make([]byte, 512*1024)
	binary.BigEndian.PutUint32(mdat, uint32(len(mdat)))
	copy(mdat[4:8], "mdat")
	out = append(out, mdat...)

	want, err := measureSeedanceVideoMetadata(bytes.NewReader(out), int64(len(out)))
	require.NoError(t, err)

	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.ServeContent(w, r, "clip.mp4", time.Time{}, bytes.NewReader(out))
	}))
	defer srv.Close()
	got, err := loadSeedanceVideoMetadata(context.Background(), srv.URL, srv.Client())
	require.NoError(t, err)
	require.Equal(t, want, got)
	// A 3-chunk moov (~145 KiB) across 5 go-mp4 passes must fetch each 64 KiB chunk at most once (3 requests total, never 10).
	require.Equal(t, 3, calls)
}

func TestSeedanceVideoMetadataMarksTimeoutAnd5xxAsUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	_, err := loadSeedanceVideoMetadata(context.Background(), srv.URL, srv.Client())
	require.Error(t, err)
	require.True(t, IsUpscaleSourceUnavailable(err))
	require.Equal(t, "参考视频暂时无法读取，请稍后重试", err.Error())

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = loadSeedanceVideoMetadata(canceledCtx, srv.URL, srv.Client())
	require.Error(t, err)
	require.True(t, IsUpscaleSourceUnavailable(err))
}

func TestSeedanceVideoMetadataPreservesLaterRangeFailures(t *testing.T) {
	data, err := os.ReadFile("testdata/reference-4-seconds.mp4")
	require.NoError(t, err)
	free := make([]byte, 2*rangeChunkBytes)
	binary.BigEndian.PutUint32(free, uint32(len(free)))
	copy(free[4:8], "free")
	clip := append(free, data...)
	_, err = measureSeedanceVideoMetadata(bytes.NewReader(clip), int64(len(clip)))
	require.NoError(t, err)
	for _, failure := range []string{"503", "deadline", "404"} {
		t.Run(failure, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: validatorRoundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					return &http.Response{StatusCode: http.StatusPartialContent, Header: http.Header{"Content-Range": {fmt.Sprintf("bytes 0-%d/%d", rangeChunkBytes-1, len(clip))}}, Body: io.NopCloser(bytes.NewReader(clip[:rangeChunkBytes]))}, nil
				}
				if failure == "deadline" {
					return nil, context.DeadlineExceeded
				}
				status := http.StatusServiceUnavailable
				if failure == "404" {
					status = http.StatusNotFound
				}
				return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(nil))}, nil
			})}
			_, err := loadSeedanceVideoMetadata(context.Background(), "https://media.example/clip.mp4", client)
			require.Error(t, err)
			require.Equal(t, failure != "404", IsUpscaleSourceUnavailable(err))
			require.Equal(t, 2, calls)
		})
	}
}
