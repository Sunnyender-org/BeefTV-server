package common

import (
	crand "crypto/rand"
	"errors"
	"testing"
)

type failingRandomReader struct{}

func (failingRandomReader) Read(_ []byte) (int, error) {
	return 0, errors.New("random reader failed")
}

func TestIsAllowedBrowserURL(t *testing.T) {
	tests := []struct {
		name string
		url  string
		want bool
	}{
		{name: "https URL", url: "https://example.com/callback", want: true},
		{name: "http URL", url: " http://example.com/callback ", want: true},
		{name: "javascript scheme", url: "javascript:alert(1)", want: false},
		{name: "file scheme", url: "file:///etc/passwd", want: false},
		{name: "missing host", url: "https:///callback", want: false},
		{name: "newline injection", url: "https://example.com/\n--flag", want: false},
		{name: "empty", url: "", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isAllowedBrowserURL(tt.url); got != tt.want {
				t.Fatalf("isAllowedBrowserURL(%q) = %v, want %v", tt.url, got, tt.want)
			}
		})
	}
}

func TestGetRandomIntRange(t *testing.T) {
	const max = 8
	for i := 0; i < 100; i++ {
		got := GetRandomInt(max)
		if got < 0 || got >= max {
			t.Fatalf("GetRandomInt(%d) = %d, want in [0,%d)", max, got, max)
		}
	}
}

func TestGetRandomIntInvalidMaxPanics(t *testing.T) {
	assertPanics(t, func() {
		_ = GetRandomInt(0)
	})
}

func TestGetRandomIntCryptoFailurePanics(t *testing.T) {
	previousReader := crand.Reader
	crand.Reader = failingRandomReader{}
	defer func() {
		crand.Reader = previousReader
	}()

	assertPanics(t, func() {
		_ = GetRandomInt(8)
	})
}

func assertPanics(t *testing.T, fn func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic")
		}
	}()
	fn()
}
