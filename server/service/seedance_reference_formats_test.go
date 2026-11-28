package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"image"
	"image/gif"
	"image/png"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
)

func TestSeedanceReferenceImageOfficialPixelCap(t *testing.T) {
	for _, width := range []int{5750, 6000, 6001} {
		var buf bytes.Buffer
		require.NoError(t, png.Encode(&buf, image.NewGray(image.Rect(0, 0, width, 6000))))
		mime, err := seedanceReferenceImageType(buf.Bytes())
		if width <= 6000 {
			require.NoError(t, err)
			require.Equal(t, "image/png", mime)
		} else {
			require.Error(t, err)
		}
		fixture := &referenceImageStreamFixture{data: buf.Bytes()}
		ticket := videoReferenceTicket{Kind: "image", Bytes: int64(buf.Len()), Mime: "image/png", SHA256: sha256.Sum256(buf.Bytes())}
		streamedMime, streamedErr := validateCandidateVideoReference(context.Background(), fixture, "immutable", ticket)
		if width <= 6000 {
			require.NoError(t, streamedErr)
			require.Equal(t, "image/png", streamedMime)
		} else {
			require.ErrorIs(t, streamedErr, errVideoReferenceUploadFormat)
			require.Len(t, fixture.streams, 1, "pixel guard must run before full decode")
		}
	}
}

func TestSeedanceReferenceImageFormats(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 300, 300))
	for _, format := range []string{"gif", "bmp", "tiff"} {
		var buf bytes.Buffer
		var err error
		switch format {
		case "gif":
			err = gif.Encode(&buf, img, nil)
		case "bmp":
			err = bmp.Encode(&buf, img)
		case "tiff":
			err = tiff.Encode(&buf, img, nil)
		}
		require.NoError(t, err)
		mime, err := seedanceReferenceImageType(buf.Bytes())
		require.NoError(t, err)
		require.Equal(t, "image/"+format, mime)
		_, err = seedanceReferenceImageType(buf.Bytes()[:20])
		require.Error(t, err)
	}
	_, err := seedanceReferenceImageType([]byte("<script>not an image</script>"))
	require.Error(t, err)
}

func TestSeedanceReferenceImageStreamingPreservesAllFormats(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 300, 300))
	for _, format := range []string{"gif", "bmp", "tiff"} {
		t.Run(format, func(t *testing.T) {
			var encoded bytes.Buffer
			switch format {
			case "gif":
				require.NoError(t, gif.Encode(&encoded, img, nil))
			case "bmp":
				require.NoError(t, bmp.Encode(&encoded, img))
			case "tiff":
				require.NoError(t, tiff.Encode(&encoded, img, nil))
			}
			fixture := &referenceImageStreamFixture{data: encoded.Bytes()}
			ticket := videoReferenceTicket{Kind: "image", Bytes: int64(encoded.Len()), Mime: "image/" + format, SHA256: sha256.Sum256(encoded.Bytes())}
			mime, err := validateCandidateVideoReference(context.Background(), fixture, "immutable", ticket)
			require.NoError(t, err)
			require.Equal(t, "image/"+format, mime)
			require.Len(t, fixture.streams, 2)
			require.EqualValues(t, encoded.Len(), fixture.streams[1].readBytes)
			require.LessOrEqual(t, fixture.maxRange, int64(64<<10))
		})
	}
}

func TestSeedanceTIFFDistantDirectoryDoesNotBufferEncodedPrefix(t *testing.T) {
	var encoded bytes.Buffer
	require.NoError(t, tiff.Encode(&encoded, image.NewGray(image.Rect(0, 0, 1, 1)), nil))
	original := encoded.Bytes()
	oldDirectory := int(binary.LittleEndian.Uint32(original[4:8]))
	padding := 32 << 20
	data := make([]byte, len(original)+padding)
	copy(data[:oldDirectory], original[:oldDirectory])
	copy(data[oldDirectory+padding:], original[oldDirectory:])
	directory := oldDirectory + padding
	binary.LittleEndian.PutUint32(data[4:8], uint32(directory))
	entries := int(binary.LittleEndian.Uint16(data[directory : directory+2]))
	for i := 0; i < entries; i++ {
		entry := data[directory+2+i*12 : directory+2+(i+1)*12]
		typ := binary.LittleEndian.Uint16(entry[2:4])
		count := binary.LittleEndian.Uint32(entry[4:8])
		sizes := map[uint16]uint32{1: 1, 2: 1, 3: 2, 4: 4, 5: 8}
		if count*sizes[typ] > 4 {
			binary.LittleEndian.PutUint32(entry[8:12], binary.LittleEndian.Uint32(entry[8:12])+uint32(padding))
		}
	}
	fixture := &referenceImageStreamFixture{data: data}
	ticket := videoReferenceTicket{Kind: "image", Bytes: int64(len(data)), Mime: "image/tiff", SHA256: sha256.Sum256(data)}
	mime, err := validateCandidateVideoReference(context.Background(), fixture, "immutable", ticket)
	require.NoError(t, err)
	require.Equal(t, "image/tiff", mime)
	require.Len(t, fixture.streams, 2)
	require.Less(t, fixture.streams[0].readBytes, int64(128<<10), "TIFF DecodeConfig must use ranges, not buffer the distant directory prefix")
	require.EqualValues(t, len(data), fixture.streams[1].readBytes)
	require.Greater(t, fixture.rangeCalls, 0)
	require.LessOrEqual(t, fixture.maxRange, int64(64<<10))
}
