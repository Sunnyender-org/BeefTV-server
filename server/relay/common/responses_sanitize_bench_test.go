package common

import (
	"strings"
	"testing"

	pkgcommon "github.com/QuantumNous/new-api/common"
)

func BenchmarkSanitizeOpenAIResponsesPayloadValidLarge(b *testing.B) {
	messages := make([]any, 0, 400)
	for i := 0; i < 400; i++ {
		messages = append(messages, map[string]any{
			"type":    "message",
			"role":    "user",
			"content": strings.Repeat("context ", 80),
		})
	}
	payload, err := pkgcommon.Marshal(map[string]any{
		"model": "gpt-5.6-sol",
		"input": messages,
	})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := SanitizeOpenAIResponsesPayload(payload)
		if err != nil {
			b.Fatal(err)
		}
		if !sameByteSlice(payload, out) {
			b.Fatal("valid large payload was re-marshaled")
		}
	}
}
