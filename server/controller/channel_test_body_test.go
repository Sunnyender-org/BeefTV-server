package controller

import (
	"bytes"
	"testing"
)

func TestBuildConvertedTestRequestBodyPreservesRawBuffer(t *testing.T) {
	raw := []byte(`{"model":"gpt-5.5","tools":[{"model":"gpt-image-2"}]}`)

	got, err := buildConvertedTestRequestBody(bytes.NewBuffer(raw), nil)
	if err != nil {
		t.Fatalf("buildConvertedTestRequestBody: %v", err)
	}

	if string(got) != string(raw) {
		t.Fatalf("expected raw body %s, got %s", raw, got)
	}
	if bytes.Equal(got, []byte(`{}`)) {
		t.Fatal("raw buffer was marshaled to an empty JSON object")
	}
}

