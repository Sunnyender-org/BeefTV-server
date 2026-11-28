package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

// Generated locally with ffmpeg/libopus: 1.8 s, 440 Hz, 48 kHz mono at 16 kb/s.
// Embedded to keep this parser and its offline tests confined to two files.
const referenceOpusFixture = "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"

func referenceOpusFixtureBytes(t *testing.T) []byte {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(referenceOpusFixture)
	require.NoError(t, err)
	return data
}

func referenceOggTestPage(flags byte, sequence uint32, granule uint64, laces, body []byte) []byte {
	b := make([]byte, 27+len(laces)+len(body))
	copy(b, "OggS")
	b[5], b[26] = flags, byte(len(laces))
	binary.LittleEndian.PutUint64(b[6:], granule)
	binary.LittleEndian.PutUint32(b[14:], 73)
	binary.LittleEndian.PutUint32(b[18:], sequence)
	copy(b[27:], laces)
	copy(b[27+len(laces):], body)
	binary.LittleEndian.PutUint32(b[22:], referenceOGGChecksum(b))
	return b
}

func referenceOggPacketPage(flags byte, sequence uint32, granule uint64, packets ...[]byte) []byte {
	var laces, body []byte
	for _, packet := range packets {
		n := len(packet)
		for n >= 255 {
			laces = append(laces, 255)
			n -= 255
		}
		laces = append(laces, byte(n))
		body = append(body, packet...)
	}
	return referenceOggTestPage(flags, sequence, granule, laces, body)
}

func referenceOggTestPackets(t *testing.T) (head, tags, audio []byte) {
	t.Helper()
	pages, err := referenceOGGPages(context.Background(), referenceOpusFixtureBytes(t))
	require.NoError(t, err)
	return pages[0].packets[0], pages[1].packets[0], pages[2].packets[0]
}

func referenceOggTestStream(t *testing.T, seconds float64) []byte {
	t.Helper()
	head, tags, frame := referenceOggTestPackets(t)
	skip := int(binary.LittleEndian.Uint16(head[10:]))
	total := int(seconds*48000) + skip
	n, err := referenceOpusPacketSamples(frame)
	require.NoError(t, err)
	data := append(referenceOggPacketPage(2, 0, 0, head), referenceOggPacketPage(0, 1, 0, tags)...)
	frames := (total + n - 1) / n
	for first, seq := 0, uint32(2); first < frames; seq++ {
		count := min(frames-first, 50)
		packets := make([][]byte, count)
		for i := range packets {
			packets[i] = frame
		}
		first += count
		flags, granule := byte(0), uint64(first*n)
		if first == frames {
			flags, granule = 4, uint64(total)
		}
		data = append(data, referenceOggPacketPage(flags, seq, granule, packets...)...)
	}
	return data
}

func TestReferenceOGGOpusActualPacketsAndTrim(t *testing.T) {
	duration, err := referenceOGGAudioDuration(context.Background(), referenceOpusFixtureBytes(t))
	require.NoError(t, err)
	require.InDelta(t, 1.8, duration, 1e-9)
	for _, seconds := range []float64{1.2, 1.8, 2, 15, 30, 30.2} {
		got, err := referenceOGGAudioDuration(context.Background(), referenceOggTestStream(t, seconds))
		require.NoError(t, err)
		require.InDelta(t, seconds, got, 1e-9)
	}
}

func TestReferenceOGGOpusContinuation(t *testing.T) {
	head, tags, frame := referenceOggTestPackets(t)
	packet := append([]byte{frame[0]&^3 | 3, 6}, bytes.Repeat(frame[1:], 6)...)
	require.Greater(t, len(packet), 255)
	data := append(referenceOggPacketPage(2, 0, 0, head), referenceOggPacketPage(0, 1, 0, tags)...)
	data = append(data, referenceOggTestPage(0, 2, math.MaxUint64, []byte{255}, packet[:255])...)
	data = append(data, referenceOggTestPage(5, 3, 5760, []byte{byte(len(packet) - 255)}, packet[255:])...)
	got, err := referenceOGGAudioDuration(context.Background(), data)
	require.NoError(t, err)
	require.InDelta(t, float64(5760-312)/48000, got, 1e-9)
	for _, flags := range []byte{4, 7} {
		broken := append([]byte{}, data...)
		offsets := referenceOggPageOffsets(broken)
		last := offsets[len(offsets)-1]
		broken[last+5] = flags
		referenceOggRepairCRC(broken[last:])
		_, err := referenceOGGAudioDuration(context.Background(), broken)
		require.Error(t, err)
	}
}

func referenceOggPageOffsets(data []byte) []int {
	var offsets []int
	for i := 0; i < len(data); {
		offsets = append(offsets, i)
		n := int(data[i+26])
		size := 27 + n
		for _, lace := range data[i+27 : i+27+n] {
			size += int(lace)
		}
		i += size
	}
	return offsets
}

func referenceOggRepairCRC(page []byte) {
	n := int(page[26])
	size := 27 + n
	for _, lace := range page[27 : 27+n] {
		size += int(lace)
	}
	binary.LittleEndian.PutUint32(page[22:], referenceOGGChecksum(page[:size]))
}

func TestReferenceOGGOpusRejectsContainerAndGranuleForgery(t *testing.T) {
	cases := map[string]func([]byte, []int) []byte{
		"checksum":            func(b []byte, p []int) []byte { b[len(b)-1] ^= 1; return b },
		"truncated":           func(b []byte, p []int) []byte { return b[:len(b)-1] },
		"trailing data":       func(b []byte, p []int) []byte { return append(b, 0) },
		"missing EOS":         func(b []byte, p []int) []byte { b[p[len(p)-1]+5] = 0; referenceOggRepairCRC(b[p[len(p)-1]:]); return b },
		"missing BOS":         func(b []byte, p []int) []byte { b[5] = 0; referenceOggRepairCRC(b); return b },
		"second serial":       func(b []byte, p []int) []byte { b[p[2]+14] ^= 1; referenceOggRepairCRC(b[p[2]:]); return b },
		"sequence gap":        func(b []byte, p []int) []byte { b[p[2]+18] = 9; referenceOggRepairCRC(b[p[2]:]); return b },
		"bad version":         func(b []byte, p []int) []byte { b[4] = 1; referenceOggRepairCRC(b); return b },
		"false continuation":  func(b []byte, p []int) []byte { b[p[2]+5] |= 1; referenceOggRepairCRC(b[p[2]:]); return b },
		"multistream mapping": func(b []byte, p []int) []byte { b[28+18] = 1; referenceOggRepairCRC(b); return b },
		"fake final timestamp": func(b []byte, p []int) []byte {
			binary.LittleEndian.PutUint64(b[p[len(p)-1]+6:], 30*48000)
			referenceOggRepairCRC(b[p[len(p)-1]:])
			return b
		},
		"backward final timestamp": func(b []byte, p []int) []byte {
			binary.LittleEndian.PutUint64(b[p[len(p)-1]+6:], 48001)
			referenceOggRepairCRC(b[p[len(p)-1]:])
			return b
		},
		"false intermediate timestamp": func(b []byte, p []int) []byte {
			binary.LittleEndian.PutUint64(b[p[2]+6:], 47999)
			referenceOggRepairCRC(b[p[2]:])
			return b
		},
		"comment count budget": func(b []byte, p []int) []byte {
			base := p[1] + 28 + 8
			vendor := int(binary.LittleEndian.Uint32(b[base:]))
			binary.LittleEndian.PutUint32(b[base+4+vendor:], math.MaxUint32)
			referenceOggRepairCRC(b[p[1]:])
			return b
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			data := referenceOpusFixtureBytes(t)
			data = mutate(data, referenceOggPageOffsets(data))
			_, err := referenceOGGAudioDuration(context.Background(), data)
			require.Error(t, err)
		})
	}
	head, tags, _ := referenceOggTestPackets(t)
	headers := append(referenceOggPacketPage(2, 0, 0, head), referenceOggPacketPage(4, 1, 96000, tags)...)
	_, err := referenceOGGAudioDuration(context.Background(), headers)
	require.Error(t, err, "headers and a fabricated end timestamp are not audio")
	empty := referenceOggTestPage(6, 0, 96000, nil, nil)
	_, err = referenceOGGAudioDuration(context.Background(), empty)
	require.Error(t, err)
	chained := append(referenceOpusFixtureBytes(t), referenceOpusFixtureBytes(t)...)
	_, err = referenceOGGAudioDuration(context.Background(), chained)
	require.Error(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = referenceOGGAudioDuration(ctx, referenceOpusFixtureBytes(t))
	require.ErrorIs(t, err, context.Canceled)
	_, err = referenceOGGAudioDuration(context.Background(), referenceOggTestStream(t, 121))
	require.ErrorContains(t, err, "budget")
}

func TestReferenceOGGOpusPacketFraming(t *testing.T) {
	for _, tc := range []struct {
		packet  []byte
		samples int
	}{
		{[]byte{0x80, 1}, 120}, {[]byte{0x81, 1, 2}, 240}, {[]byte{0x82, 1, 1, 2}, 240},
		{[]byte{0x83, 0x83, 1, 1, 1, 2, 3}, 360}, {[]byte{0x83, 0x41, 1, 1, 0}, 120},
	} {
		samples, err := referenceOpusPacketSamples(tc.packet)
		require.NoError(t, err)
		require.Equal(t, tc.samples, samples)
	}
	for _, packet := range [][]byte{
		nil, {0x80}, {0x81, 1, 2, 3}, {0x82, 2, 1}, {0x82, 0, 1},
		{0x83, 0, 1}, {0x83, 49, 1}, {0x9b, 7, 1, 2, 3, 4, 5, 6, 7},
		{0x83, 0x41, 255}, {0x83, 0x41, 20, 1}, {0x82, 255},
		append([]byte{0x80}, make([]byte, 1276)...),
	} {
		_, err := referenceOpusPacketSamples(packet)
		require.Error(t, err)
	}
}

func TestReferenceOGGVorbisFailsClosed(t *testing.T) {
	head := append([]byte{1}, []byte("vorbis")...)
	head = append(head, make([]byte, 23)...)
	data := append(referenceOggPacketPage(2, 0, 0, head), referenceOggPacketPage(4, 1, 96000, []byte{0})...)
	_, err := referenceOGGAudioDuration(context.Background(), data)
	require.ErrorContains(t, err, "Vorbis")
}
