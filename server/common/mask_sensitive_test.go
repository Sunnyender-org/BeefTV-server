package common

import (
	"strings"
	"testing"
)

func TestMaskSensitiveInfoPreservesDelimitersAroundURLs(t *testing.T) {
	got := MaskSensitiveInfo(`Put "https://bucket-1250000000.cos.ap-guangzhou.myqcloud.com/mps-transient/v1/abc-in.mp4": context deadline exceeded`)
	want := `Put "https://***.com/***/***/***": context deadline exceeded`
	if got != want {
		t.Fatalf("unexpected masked string:\ngot:  %q\nwant: %q", got, want)
	}

	gotSingle := MaskSensitiveInfo(`Get 'https://api.example.org/v1/tasks': EOF`)
	wantSingle := `Get 'https://***.org/***/***': EOF`
	if gotSingle != wantSingle {
		t.Fatalf("unexpected single-quoted masked string:\ngot:  %q\nwant: %q", gotSingle, wantSingle)
	}

	gotParen := MaskSensitiveInfo(`upstream failed (https://api.example.org/v1/videos?token=secret123): status 502`)
	wantParen := `upstream failed (https://***.org/***/***?token=***): status 502`
	if gotParen != wantParen {
		t.Fatalf("unexpected parenthesized masked string:\ngot:  %q\nwant: %q", gotParen, wantParen)
	}

	gotApostrophe := MaskSensitiveInfo(`Put "https://cdn.example.com/Bob's.mp4?X-Amz-Signature=liveSecretToken123": context deadline exceeded`)
	if strings.Contains(gotApostrophe, "liveSecretToken123") || !strings.Contains(gotApostrophe, `X-Amz-Signature=***": context deadline exceeded`) {
		t.Fatalf("expected apostrophe inside URL not to leak signed query, got: %q", gotApostrophe)
	}
}
