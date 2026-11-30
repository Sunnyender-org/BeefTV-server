package common

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

func TestGetAudioDurationUnsupportedFormat(t *testing.T) {
	_, err := GetAudioDuration(context.Background(), bytes.NewReader([]byte{0x01, 0x02}), ".pcm")
	if err == nil {
		t.Fatal("expected error for .pcm")
	}
	if !errors.Is(err, ErrUnsupportedAudioFormat) {
		t.Fatalf("expected ErrUnsupportedAudioFormat, got %v", err)
	}
}

func TestGetAudioDurationNormalizesUppercaseExtension(t *testing.T) {
	// Invalid WAV bytes with uppercase extension should enter the WAV parser
	// instead of returning ErrUnsupportedAudioFormat.
	_, err := GetAudioDuration(context.Background(), bytes.NewReader([]byte("not-a-wav")), ".WAV")
	if err == nil {
		t.Fatal("expected WAV decode error for invalid payload")
	}
	if errors.Is(err, ErrUnsupportedAudioFormat) {
		t.Fatalf("uppercase .WAV should not be rejected as unsupported format: %v", err)
	}
}
