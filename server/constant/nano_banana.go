package constant

import "strings"

const NanoBanana3Model = "nano-banana-3"

// MaxGeneratedImagePixels bounds full image decode for managed 8K outputs
// (e.g. 8192x8192 = 67,108,864 px) under the validator's concurrency cap.
const MaxGeneratedImagePixels int64 = 72 * 1024 * 1024

func IsNanoBanana3Model(model string) bool {
	return strings.EqualFold(strings.TrimSpace(model), NanoBanana3Model)
}
