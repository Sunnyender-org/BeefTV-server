package service

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"math"
)

const (
	referenceOGGMaxPackets = 10000
	referenceOGGMaxPacket  = 256 << 10
	referenceOGGMaxSeconds = 120 // Resource budget; model admission applies its own smaller limits.
)

type referenceOGGPage struct {
	packets [][]byte
	granule uint64
	eos     bool
}

// referenceOGGAudioDuration accepts one complete, zero-origin Ogg audio stream.
// Only Opus mapping family 0 is supported. Vorbis requires a decoder with
// bounded setup allocation; the existing decoder does not provide that bound.
func referenceOGGAudioDuration(ctx context.Context, data []byte) (float64, error) {
	pages, err := referenceOGGPages(ctx, data)
	if err != nil {
		return 0, err
	}
	if len(pages[0].packets) != 1 {
		return 0, fmt.Errorf("invalid OGG identification page")
	}
	first := pages[0].packets[0]
	switch {
	case bytes.HasPrefix(first, []byte("OpusHead")):
		return referenceOpusDuration(ctx, pages)
	case len(first) == 30 && first[0] == 1 && string(first[1:7]) == "vorbis":
		return 0, fmt.Errorf("Vorbis reference audio duration cannot be safely measured; use WAV, MP3 or Opus")
	default:
		return 0, fmt.Errorf("unsupported OGG audio codec")
	}
}

func referenceOGGPages(ctx context.Context, data []byte) ([]referenceOGGPage, error) {
	if len(data) == 0 || int64(len(data)) > MaxUserAudioUploadBytes {
		return nil, fmt.Errorf("OGG audio exceeds the byte budget")
	}
	var pages []referenceOGGPage
	var serial, sequence uint32
	var pending []byte
	packetCount := 0
	for len(data) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(pages) >= 4096 || len(data) < 27 || string(data[:4]) != "OggS" || data[4] != 0 || data[5]&^byte(7) != 0 {
			return nil, fmt.Errorf("invalid or overly complex OGG page")
		}
		flags, segments := data[5], int(data[26])
		if segments == 0 || len(data) < 27+segments || (flags&1 != 0) != (len(pending) > 0) {
			return nil, fmt.Errorf("invalid OGG packet continuation")
		}
		if len(pages) == 0 {
			serial = binary.LittleEndian.Uint32(data[14:])
			if flags != 2 {
				return nil, fmt.Errorf("OGG audio must begin with one identification stream")
			}
		} else if flags&2 != 0 {
			return nil, fmt.Errorf("chained OGG streams are not supported")
		}
		if binary.LittleEndian.Uint32(data[14:]) != serial || binary.LittleEndian.Uint32(data[18:]) != sequence {
			return nil, fmt.Errorf("OGG audio has inconsistent stream or page sequence")
		}
		sequence++
		end := 27 + segments
		for _, n := range data[27:end] {
			end += int(n)
		}
		if end > len(data) || referenceOGGChecksum(data[:end]) != binary.LittleEndian.Uint32(data[22:]) {
			return nil, fmt.Errorf("truncated OGG page or invalid checksum")
		}
		page := referenceOGGPage{granule: binary.LittleEndian.Uint64(data[6:]), eos: flags&4 != 0}
		offset := 27 + segments
		for _, n := range data[27 : 27+segments] {
			if len(pending)+int(n) > referenceOGGMaxPacket {
				return nil, fmt.Errorf("OGG packet exceeds the parsing budget")
			}
			pending = append(pending, data[offset:offset+int(n)]...)
			offset += int(n)
			if n < 255 {
				packetCount++
				if len(pending) == 0 || packetCount > referenceOGGMaxPackets {
					return nil, fmt.Errorf("empty OGG packet or packet budget exceeded")
				}
				page.packets = append(page.packets, pending)
				pending = nil
			}
		}
		if len(page.packets) == 0 && page.granule != math.MaxUint64 || len(page.packets) > 0 && page.granule > math.MaxInt64 {
			return nil, fmt.Errorf("invalid OGG page granule")
		}
		if page.eos && (len(pending) != 0 || len(page.packets) == 0 || end != len(data)) {
			return nil, fmt.Errorf("invalid OGG end of stream")
		}
		pages = append(pages, page)
		data = data[end:]
	}
	if len(pages) < 2 || !pages[len(pages)-1].eos || len(pending) > 0 {
		return nil, fmt.Errorf("OGG audio is missing its completed end of stream")
	}
	return pages, nil
}

// Ogg uses an MSB-first CRC with polynomial 0x04c11db7 and a zeroed checksum field.
func referenceOGGChecksum(page []byte) uint32 {
	var crc uint32
	for i, b := range page {
		if i >= 22 && i < 26 {
			b = 0
		}
		crc ^= uint32(b) << 24
		for j := 0; j < 8; j++ {
			if crc&0x80000000 != 0 {
				crc = crc<<1 ^ 0x04c11db7
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}

func referenceOpusDuration(ctx context.Context, pages []referenceOGGPage) (float64, error) {
	head := pages[0].packets[0]
	if len(head) != 19 || head[8] != 1 || head[9] < 1 || head[9] > 2 || head[18] != 0 || pages[0].granule != 0 {
		return 0, fmt.Errorf("unsupported Opus identification header")
	}
	skip := uint64(binary.LittleEndian.Uint16(head[10:]))
	var samples, previous uint64
	packetIndex, audioPackets := 0, 0
	for _, page := range pages {
		var last uint64
		for _, packet := range page.packets {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			packetIndex++
			if packetIndex == 1 {
				continue
			}
			if packetIndex == 2 {
				if !bytes.HasPrefix(packet, []byte("OpusTags")) || !referenceOpusComments(packet[8:]) {
					return 0, fmt.Errorf("invalid Opus comment header")
				}
				continue
			}
			n, err := referenceOpusPacketSamples(packet)
			if err != nil {
				return 0, err
			}
			if n <= 0 || n > 5760 {
				return 0, fmt.Errorf("invalid Opus packet sample count")
			}
			last = uint64(n)
			samples += last
			audioPackets++
			if samples > 48000*referenceOGGMaxSeconds {
				return 0, fmt.Errorf("Opus audio exceeds the sample budget")
			}
		}
		if len(page.packets) == 0 {
			continue
		}
		if audioPackets == 0 {
			if page.granule != 0 || page.eos {
				return 0, fmt.Errorf("Opus stream has no audio packets")
			}
			continue
		}
		if last == 0 || page.granule < previous || page.granule > samples || (!page.eos && page.granule != samples) || (page.eos && page.granule <= samples-last) {
			return 0, fmt.Errorf("Opus granule does not match audio packets")
		}
		previous = page.granule
	}
	if audioPackets == 0 || previous <= skip {
		return 0, fmt.Errorf("Opus stream has no presented audio")
	}
	return float64(previous-skip) / 48000, nil
}

// Packet duration is derived from every encoded frame's TOC, never from a
// caller duration or a lone page timestamp. Zero-byte loss/DTX frames and
// multistream mappings are deliberately unsupported by this admission probe.
func referenceOpusPacketSamples(packet []byte) (int, error) {
	invalid := fmt.Errorf("invalid or unsupported Opus audio packet")
	if len(packet) < 2 {
		return 0, invalid
	}
	config, code := int(packet[0]>>3), packet[0]&3
	frameSamples := 0
	switch {
	case config >= 16:
		frameSamples = 120 << (config & 3)
	case config >= 12:
		frameSamples = 480 << (config & 1)
	case config&3 == 3:
		frameSamples = 2880
	default:
		frameSamples = 480 << (config & 3)
	}
	frames, offset, end, vbr := 1, 1, len(packet), false
	switch code {
	case 1:
		frames = 2
	case 2:
		frames, vbr = 2, true
	case 3:
		frames, vbr, offset = int(packet[1]&63), packet[1]&128 != 0, 2
		if packet[1]&64 != 0 {
			padding := 0
			for {
				if offset >= end {
					return 0, invalid
				}
				b := int(packet[offset])
				offset++
				padding += b
				if b != 255 {
					break
				}
				padding--
			}
			end -= padding
		}
	}
	if frames < 1 || frames > 48 || frames*frameSamples > 5760 || offset >= end {
		return 0, invalid
	}
	remaining := end - offset
	if vbr {
		total := 0
		for i := 0; i < frames-1; i++ {
			if offset >= end {
				return 0, invalid
			}
			n := int(packet[offset])
			offset++
			if n >= 252 {
				if offset >= end {
					return 0, invalid
				}
				n += 4 * int(packet[offset])
				offset++
			}
			if n == 0 || n > 1275 {
				return 0, invalid
			}
			total += n
		}
		remaining = end - offset - total
		if remaining < 1 || remaining > 1275 {
			return 0, invalid
		}
	} else if remaining%frames != 0 || remaining/frames < 1 || remaining/frames > 1275 {
		return 0, invalid
	}
	return frames * frameSamples, nil
}

func referenceOpusComments(data []byte) bool {
	if len(data) < 8 || len(data) > 64<<10 {
		return false
	}
	vendor := uint64(binary.LittleEndian.Uint32(data))
	if vendor+8 > uint64(len(data)) {
		return false
	}
	data = data[4+vendor:]
	count := binary.LittleEndian.Uint32(data)
	data = data[4:]
	if count > 256 {
		return false
	}
	for i := uint32(0); i < count; i++ {
		if len(data) < 4 {
			return false
		}
		n := uint64(binary.LittleEndian.Uint32(data))
		if n+4 > uint64(len(data)) {
			return false
		}
		data = data[4+n:]
	}
	return true // OpusTags permits trailing binary metadata or padding.
}
