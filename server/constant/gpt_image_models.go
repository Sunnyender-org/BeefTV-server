package constant

import "strings"

// IsGptImageToolModel is shared by the type-59 adaptor and online capability
// selection. Channel model declarations and model mappings still own routing;
// this only checks the family the image_generation tool can forward.
func IsGptImageToolModel(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	for _, prefix := range []string{"gpt-image-", "chatgpt-image-"} {
		if strings.HasPrefix(model, prefix) && len(model) > len(prefix) {
			return true
		}
	}
	return false
}
