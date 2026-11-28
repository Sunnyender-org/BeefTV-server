package service

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"testing"

	"github.com/abema/go-mp4"
	"github.com/stretchr/testify/require"
)

// Fixtures contain real AAC-LC packets generated offline with ffmpeg:
//
//	-f lavfi -i sine=frequency=440:sample_rate=48000:duration=DURATION
//	-c:a aac -b:a 24k -movflags +faststart output.m4a
//
// The two-track fixture maps separate 0.9 s / 3 s inputs at 440 / 880 Hz.
// The delayed fixture adds -af asetpts=PTS+2/TB, then normalizes its two
// version-0 elst entries to (96000, -1) and (43200, 1024), at timescale 48000.
// This preserves the encoded mdat while retaining the normal 1024-sample AAC
// priming trim: exactly 0.9 s audible audio, presented after 2 s of empty edit.
func admissionMP4Fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	require.NoError(t, err)
	return data
}

func admissionMP4Box(t *testing.T, data []byte, names ...string) *mp4.BoxInfo {
	t.Helper()
	path := make(mp4.BoxPath, len(names))
	for i, name := range names {
		path[i] = mp4.StrToBoxType(name)
	}
	boxes, err := mp4.ExtractBox(bytes.NewReader(data), nil, path)
	require.NoError(t, err)
	require.Len(t, boxes, 1, "the single-track fixture has exactly one requested box")
	return boxes[0]
}

func admissionMP4Payload(t *testing.T, data []byte, names ...string) []byte {
	t.Helper()
	box := admissionMP4Box(t, data, names...)
	return data[box.Offset+box.HeaderSize : box.Offset+box.Size]
}

func TestReferenceMP4AudioAdmissionEmptyEditDoesNotCreateAudio(t *testing.T) {
	data := admissionMP4Fixture(t, "reference-audio-0.9-empty-edit-2.m4a")
	actual, presented, err := referenceMP4AudioDuration(context.Background(), data)
	require.NoError(t, err)
	require.InDelta(t, 0.9, actual, 1e-6, "empty edits must not satisfy the 1.8 s minimum")
	require.InDelta(t, 2.9, presented, 1e-6, "empty edits still count toward upper/total duration limits")
	publicDuration, err := referenceAudioDuration(context.Background(), data, ".m4a")
	require.NoError(t, err)
	require.InDelta(t, actual, publicDuration, 1e-6, "the compatibility helper returns actual audio")
}

func TestReferenceMP4AudioAdmissionRejectsMultipleAudioTracks(t *testing.T) {
	data := admissionMP4Fixture(t, "reference-audio-0.9-and-3-two-tracks.m4a")
	probe, err := mp4.Probe(bytes.NewReader(data))
	require.NoError(t, err)
	require.Len(t, probe.Tracks, 2)
	for _, track := range probe.Tracks {
		require.Equal(t, mp4.CodecMP4A, track.Codec)
		require.False(t, track.Encrypted)
	}
	_, _, err = referenceMP4AudioDuration(context.Background(), data)
	require.ErrorContains(t, err, "single audio track", "the 3 s track must not hide the 0.9 s track")
}

func TestReferenceMP4AudioAdmissionKeepsExactAACPrimingTrim(t *testing.T) {
	for _, tc := range []struct {
		name    string
		seconds float64
	}{
		{"1.8", 1.8}, {"2", 2}, {"15", 15}, {"30", 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := admissionMP4Fixture(t, "reference-audio-exact-"+tc.name+".m4a")
			probe, err := mp4.Probe(bytes.NewReader(data))
			require.NoError(t, err)
			require.Len(t, probe.Tracks, 1)
			track := probe.Tracks[0]
			var rawSamples uint64
			for _, sample := range track.Samples {
				rawSamples += uint64(sample.TimeDelta)
			}
			require.Greater(t, float64(rawSamples)/float64(track.Timescale), tc.seconds, "fixture must include encoder priming")
			require.NotEmpty(t, track.EditList)
			require.Equal(t, int64(1024), track.EditList[0].MediaTime)
			actual, presented, err := referenceMP4AudioDuration(context.Background(), data)
			require.NoError(t, err)
			require.InDelta(t, tc.seconds, actual, 1e-6)
			require.InDelta(t, tc.seconds, presented, 1e-6)
		})
	}
}

func TestReferenceMP4AudioAdmissionIgnoresForgedLongMediaHeader(t *testing.T) {
	for _, name := range []string{"mdhd only", "mdhd and long edit", "mdhd without edit"} {
		t.Run(name, func(t *testing.T) {
			data := admissionMP4Fixture(t, "reference-audio-0.9.m4a")
			mdhd := admissionMP4Payload(t, data, "moov", "trak", "mdia", "mdhd")
			require.Zero(t, mdhd[0])
			rate := binary.BigEndian.Uint32(mdhd[12:])
			binary.BigEndian.PutUint32(mdhd[16:], 5*rate)
			if name == "mdhd and long edit" {
				mvhd := admissionMP4Payload(t, data, "moov", "mvhd")
				elst := admissionMP4Payload(t, data, "moov", "trak", "edts", "elst")
				require.Zero(t, elst[0])
				binary.BigEndian.PutUint32(elst[8:], 5*binary.BigEndian.Uint32(mvhd[12:]))
			} else if name == "mdhd without edit" {
				elst := admissionMP4Box(t, data, "moov", "trak", "edts", "elst")
				copy(data[elst.Offset+4:], "free")
			}
			actual, _, err := referenceMP4AudioDuration(context.Background(), data)
			if err == nil {
				require.Positive(t, actual)
				require.Less(t, actual, 1.8, "header declarations must not manufacture actual samples")
			}
		})
	}
}

func TestReferenceMP4AudioAdmissionRejectsMissingSampleBytes(t *testing.T) {
	cases := map[string]func(*testing.T, []byte) []byte{
		"truncated mdat with coherent box size": func(t *testing.T, data []byte) []byte {
			mdat := admissionMP4Box(t, data, "mdat")
			require.Equal(t, uint64(len(data)), mdat.Offset+mdat.Size)
			end := mdat.Offset + mdat.HeaderSize + (mdat.Size-mdat.HeaderSize)/2
			data = data[:end]
			binary.BigEndian.PutUint32(data[mdat.Offset:], uint32(end-mdat.Offset))
			return data
		},
		"chunk beyond file": func(t *testing.T, data []byte) []byte {
			stco := admissionMP4Payload(t, data, "moov", "trak", "mdia", "minf", "stbl", "stco")
			binary.BigEndian.PutUint32(stco[8:], uint32(len(data)+128))
			return data
		},
		"chunk within file but outside mdat": func(t *testing.T, data []byte) []byte {
			stco := admissionMP4Payload(t, data, "moov", "trak", "mdia", "minf", "stbl", "stco")
			mvhd := admissionMP4Box(t, data, "moov", "mvhd")
			binary.BigEndian.PutUint32(stco[8:], uint32(mvhd.Offset+mvhd.HeaderSize))
			return data
		},
		"sample size beyond media": func(t *testing.T, data []byte) []byte {
			stsz := admissionMP4Payload(t, data, "moov", "trak", "mdia", "minf", "stbl", "stsz")
			require.Zero(t, binary.BigEndian.Uint32(stsz[4:]), "fixture uses individual sample sizes")
			binary.BigEndian.PutUint32(stsz[12:], uint32(len(data)+128))
			return data
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			data := mutate(t, admissionMP4Fixture(t, "reference-audio-0.9.m4a"))
			_, _, err := referenceMP4AudioDuration(context.Background(), data)
			require.Error(t, err, "declared samples without media bytes must fail before charging")
		})
	}
}
