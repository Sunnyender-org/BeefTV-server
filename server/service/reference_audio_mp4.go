package service

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"sort"

	"github.com/abema/go-mp4"
)

// DurationSeconds is audible media, not empty edits or another track. Presented
// duration is returned separately so padding can only tighten the upper limit.
func referenceMP4AudioDuration(ctx context.Context, data []byte) (float64, float64, error) {
	if err := validateReferenceAudioMP4Budget(ctx, data); err != nil {
		return 0, 0, err
	}
	reader := &referenceAudioReader{Reader: bytes.NewReader(data), ctx: ctx}
	probe, err := mp4.Probe(reader)
	if err != nil || probe == nil || probe.Timescale == 0 {
		return 0, 0, fmt.Errorf("invalid MP4 audio container")
	}
	var audio *mp4.Track
	audioIndex := 0
	for index, track := range probe.Tracks {
		if track.Codec != mp4.CodecMP4A {
			continue
		}
		if audio != nil || track.Encrypted {
			return 0, 0, fmt.Errorf("export a single audio track as ordinary M4A, MP3 or WAV")
		}
		audio, audioIndex = track, index
	}
	if audio == nil || audio.Timescale == 0 || audio.MP4A == nil || audio.MP4A.OTI != 0x40 || len(audio.Samples) == 0 {
		return 0, 0, fmt.Errorf("the media contains no measurable AAC audio samples; export ordinary M4A, MP3 or WAV")
	}
	// Probe does not copy the constant-size stsz case into Sample.Size. Validate
	// its declared count and handle that standard table form without guessing.
	sizes, err := mp4.ExtractBoxWithPayload(reader, nil, mp4.BoxPath{mp4.BoxTypeMoov(), mp4.BoxTypeTrak(), mp4.BoxTypeMdia(), mp4.BoxTypeMinf(), mp4.BoxTypeStbl(), mp4.BoxTypeStsz()})
	if err != nil || len(sizes) != len(probe.Tracks) {
		return 0, 0, fmt.Errorf("invalid MP4 audio sample size table")
	}
	sizeTable := sizes[audioIndex].Payload.(*mp4.Stsz)
	if uint64(sizeTable.SampleCount) != uint64(len(audio.Samples)) {
		return 0, 0, fmt.Errorf("inconsistent MP4 audio sample count")
	}
	var mediaRanges [][2]uint64
	for offset := uint64(0); offset < uint64(len(data)); {
		size, header := uint64(binary.BigEndian.Uint32(data[offset:])), uint64(8)
		if size == 1 {
			size, header = binary.BigEndian.Uint64(data[offset+8:]), 16
		} else if size == 0 {
			size = uint64(len(data)) - offset
		}
		if string(data[offset+4:offset+8]) == "mdat" {
			mediaRanges = append(mediaRanges, [2]uint64{offset + header, offset + size})
		}
		offset += size // Structure/length was checked by the budget pass above.
	}
	var ticks uint64
	sampleIndex := 0
	for _, chunk := range audio.Chunks {
		if err := ctx.Err(); err != nil {
			return 0, 0, err
		}
		if chunk.SamplesPerChunk == 0 || uint64(chunk.SamplesPerChunk) > uint64(len(audio.Samples)-sampleIndex) {
			return 0, 0, fmt.Errorf("invalid MP4 audio chunk sample count")
		}
		offset := chunk.DataOffset
		for i := uint32(0); i < chunk.SamplesPerChunk; i++ {
			if err := ctx.Err(); err != nil {
				return 0, 0, err
			}
			sample := audio.Samples[sampleIndex]
			sampleIndex++
			size := uint64(sample.Size)
			if sizeTable.SampleSize > 0 {
				size = uint64(sizeTable.SampleSize)
			}
			regionIndex := sort.Search(len(mediaRanges), func(i int) bool { return mediaRanges[i][1] > offset })
			readable := regionIndex < len(mediaRanges) && offset >= mediaRanges[regionIndex][0] && size > 0 && size <= mediaRanges[regionIndex][1]-offset
			if !readable || sample.TimeDelta == 0 {
				return 0, 0, fmt.Errorf("MP4 audio sample is truncated or outside media data")
			}
			ticks += uint64(sample.TimeDelta)
			offset += size
		}
	}
	if sampleIndex != len(audio.Samples) {
		return 0, 0, fmt.Errorf("MP4 audio samples are missing their chunks")
	}
	actual := float64(ticks) / float64(audio.Timescale)
	presented := actual
	if len(audio.EditList) > 0 {
		actual, presented = 0, 0
		audibleEdits := 0
		for _, edit := range audio.EditList {
			seconds := float64(edit.SegmentDuration) / float64(probe.Timescale)
			presented += seconds
			if edit.MediaTime < 0 {
				continue
			}
			audibleEdits++
			if audibleEdits > 1 || uint64(edit.MediaTime) >= ticks {
				return 0, 0, fmt.Errorf("unsupported MP4 audio edits; export a single audio track as ordinary M4A, MP3 or WAV")
			}
			actual = math.Min(seconds, float64(ticks-uint64(edit.MediaTime))/float64(audio.Timescale))
		}
	}
	if _, err := validateMeasuredDuration(actual); err != nil {
		return 0, 0, err
	}
	return actual, math.Max(actual, presented), nil
}

// go-mp4 expands timing entries into individual samples without consulting its
// reader. Bound those counts before Probe so a tiny hostile file cannot exhaust
// memory or outlive the request deadline while expanding a table.
func validateReferenceAudioMP4Budget(ctx context.Context, data []byte) error {
	const maxEntries = 100000
	boxes, samples, entries, descriptors := 0, uint64(0), uint64(0), 0
	var scan func([]byte, int) error
	scan = func(data []byte, depth int) error {
		if depth > 12 {
			return fmt.Errorf("MP4 audio exceeds the container parsing budget")
		}
		for len(data) > 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			boxes++
			if boxes > 4096 || len(data) < 8 {
				return fmt.Errorf("invalid or overly complex MP4 audio")
			}
			size, header := uint64(binary.BigEndian.Uint32(data)), uint64(8)
			if size == 1 {
				if len(data) < 16 {
					return fmt.Errorf("truncated MP4 audio box")
				}
				size, header = binary.BigEndian.Uint64(data[8:]), 16
			} else if size == 0 {
				size = uint64(len(data))
			}
			if size < header || size > uint64(len(data)) {
				return fmt.Errorf("truncated MP4 audio box")
			}
			kind, payload := string(data[4:8]), data[header:size]
			switch kind {
			case "moof", "mvex":
				return fmt.Errorf("fragmented MP4 audio duration is unsupported; export ordinary M4A, MP3 or WAV")
			case "moov", "trak", "edts", "mdia", "minf", "stbl", "traf", "wave":
				if err := scan(payload, depth+1); err != nil {
					return err
				}
			case "mp4a", "enca", "avc1", "encv":
				offset := 78 // VisualSampleEntry.
				if kind == "mp4a" || kind == "enca" {
					offset = 28
					if len(payload) < offset || binary.BigEndian.Uint16(payload[8:]) != 0 {
						return fmt.Errorf("unsupported MP4 audio sample entry")
					}
				}
				if len(payload) < offset {
					return fmt.Errorf("truncated MP4 sample entry")
				}
				if err := scan(payload[offset:], depth+1); err != nil {
					return err
				}
			case "esds":
				if len(payload) < 4 || len(payload) > 4096 {
					return fmt.Errorf("MP4 audio exceeds the descriptor parsing budget")
				}
				if err := validateReferenceAudioDescriptors(payload[4:], &descriptors); err != nil {
					return err
				}
			case "keys":
				// ReadBoxStructure decodes this unsolicited metadata before its
				// callback. It is not needed to establish audio duration.
				return fmt.Errorf("unsupported MP4 metadata in audio timing structure")
			case "ftyp":
				if len(payload) > 4096 {
					return fmt.Errorf("MP4 audio exceeds the brand parsing budget")
				}
			case "stts", "ctts", "stsc", "stco", "co64", "elst", "stsd", "trun", "stsz":
				countOffset := 4
				if kind == "stsz" {
					countOffset = 8
				}
				if len(payload) < countOffset+4 {
					return fmt.Errorf("truncated MP4 audio sample table")
				}
				count := binary.BigEndian.Uint32(payload[countOffset:])
				entries += uint64(count)
				if entries > maxEntries {
					return fmt.Errorf("MP4 audio exceeds the sample parsing budget")
				}
				if kind == "stsd" {
					if err := scan(payload[8:], depth+1); err != nil {
						return err
					}
				}
				if kind == "stts" {
					if uint64(count)*8 > uint64(len(payload))-8 {
						return fmt.Errorf("truncated MP4 audio timing table")
					}
					for offset := 8; offset < 8+int(count)*8; offset += 8 {
						samples += uint64(binary.BigEndian.Uint32(payload[offset:]))
						if samples > maxEntries {
							return fmt.Errorf("MP4 audio exceeds the sample parsing budget")
						}
					}
				} else if kind == "stsc" {
					if uint64(count)*12 > uint64(len(payload))-8 {
						return fmt.Errorf("truncated MP4 audio chunk table")
					}
					var previous uint32
					for offset := 8; offset < 8+int(count)*12; offset += 12 {
						first := binary.BigEndian.Uint32(payload[offset:])
						if first <= previous {
							return fmt.Errorf("invalid MP4 audio chunk order")
						}
						previous = first
					}
				}
			}
			data = data[size:]
		}
		return nil
	}
	return scan(data, 0)
}

// Mirror only descriptor boundaries, never allocating from an untrusted length.
// go-mp4 flattens the ES/decoder descriptor headers and then reads their children.
func validateReferenceAudioDescriptors(data []byte, count *int) error {
	for len(data) > 0 {
		*count++
		if *count > 128 || len(data) < 2 {
			return fmt.Errorf("MP4 audio exceeds the descriptor parsing budget")
		}
		tag, size, pos := data[0], uint32(0), 1
		for {
			if pos > 4 || pos >= len(data) {
				return fmt.Errorf("invalid MP4 audio descriptor length")
			}
			value := data[pos]
			pos++
			size = size<<7 | uint32(value&0x7f)
			if value&0x80 == 0 {
				break
			}
		}
		data = data[pos:]
		if uint64(size) > uint64(len(data)) {
			return fmt.Errorf("truncated MP4 audio descriptor")
		}
		skip := int(size)
		switch tag {
		case 3: // ES descriptor: optional dependency, URL and OCR fields.
			if size < 3 {
				return fmt.Errorf("invalid MP4 audio ES descriptor")
			}
			skip = 3
			if data[2]&0x80 != 0 {
				skip += 2
			}
			if data[2]&0x40 != 0 {
				if skip >= int(size) {
					return fmt.Errorf("invalid MP4 audio descriptor URL")
				}
				skip += 1 + int(data[skip])
			}
			if data[2]&0x20 != 0 {
				skip += 2
			}
		case 4: // Decoder configuration header; children follow.
			skip = 13
		}
		if skip > int(size) {
			return fmt.Errorf("truncated MP4 audio descriptor header")
		}
		data = data[skip:]
	}
	return nil
}
