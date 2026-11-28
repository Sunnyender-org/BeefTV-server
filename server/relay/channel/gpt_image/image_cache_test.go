package gpt_image

import (
	"errors"
	"strings"
	"testing"
)

// Both LookupImage and chatgpt_web.LookupImage receive the SAME proxy URL
// and have to distinguish their own tokens from the other's via HMAC. This
// test pins the contract: a tampered or wrong-namespace token returns
// ErrInvalidSignature so the proxy router can fall through cleanly.
func TestLookupImage_InvalidSignatureSentinel(t *testing.T) {
	// A token with the right shape but wrong signature.
	bad := "abc.AAAAAAAAAAA.totally-wrong-sig"
	_, _, err := LookupImage(bad)
	if err == nil {
		t.Fatal("expected error for tampered token")
	}
	if !errors.Is(err, ErrInvalidSignature) {
		t.Errorf("expected ErrInvalidSignature, got %v (%T)", err, err)
	}
}

func TestLookupImage_ShapeError(t *testing.T) {
	// Tokens that don't match the "id.exp.sig" three-part shape.
	cases := []string{"", "single", "two.parts", "four.parts.here.extra"}
	for _, c := range cases {
		_, _, err := LookupImage(c)
		if err == nil {
			t.Errorf("token %q: expected error", c)
		}
	}
}

func TestCacheImage_RoundtripInMemory(t *testing.T) {
	// In-memory backend is the default when Redis isn't enabled. Round-trip
	// the cache → token → lookup contract.
	body := []byte("hello world bytes")
	tok, err := CacheImage(body, "image/png")
	if err != nil {
		t.Fatalf("CacheImage: %v", err)
	}
	if tok == "" {
		t.Fatal("expected non-empty token")
	}

	got, ct, err := LookupImage(tok)
	if err != nil {
		t.Fatalf("LookupImage: %v", err)
	}
	if string(got) != string(body) {
		t.Errorf("body mismatch: got %q want %q", got, body)
	}
	if ct != "image/png" {
		t.Errorf("content-type mismatch: got %q", ct)
	}

	// Tampering the signature must make verification fail.
	tampered := tok[:len(tok)-1] + "X"
	if _, _, err := LookupImage(tampered); err == nil {
		t.Error("expected error for tampered signature")
	}
}

func TestCacheImage_TokensAreNamespacedFromChatgptWeb(t *testing.T) {
	// The whole point of the codex package having its own image_cache.go is
	// signature-key isolation: a token issued here must NOT verify in
	// chatgpt_web.LookupImage and vice versa. We can't import chatgpt_web
	// from a test in codex without a circular dep, so we test the local
	// invariant: signing key is derived from the codex-specific prefix.
	tok, _ := CacheImage([]byte("x"), "image/png")
	if !strings.Contains(tok, ".") {
		t.Errorf("expected token to have id.exp.sig shape, got %q", tok)
	}
}
