package constant

import "strings"

const (
	KlingV4VideoModel         = "kling-4.0"
	KlingV4FlashVideoModel    = "kling-4.0-flash"
	KlingV45PreviewVideoModel = "kling-4.5-preview"
	KlingImage40Model         = "kling-image-4.0"
	KlingLongImage40Model     = "kling-long-image-4.0"
)

func IsKlingStandardImageModel(model string) bool {
	return strings.EqualFold(strings.TrimSpace(model), KlingImage40Model)
}

func IsKlingLongImageModel(model string) bool {
	return strings.EqualFold(strings.TrimSpace(model), KlingLongImage40Model)
}

func IsKlingV4ImageModel(model string) bool {
	return IsKlingStandardImageModel(model) || IsKlingLongImageModel(model)
}

func IsKlingV4VideoModel(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	return m == KlingV4VideoModel || m == KlingV4FlashVideoModel || m == KlingV45PreviewVideoModel
}

func IsKlingV4FlashModel(model string) bool {
	return strings.EqualFold(strings.TrimSpace(model), KlingV4FlashVideoModel)
}

func IsKlingV45PreviewModel(model string) bool {
	return strings.EqualFold(strings.TrimSpace(model), KlingV45PreviewVideoModel)
}

// IsKlingRetryableFailoverCode reports Kling official HTTP 429 business codes
// indicating pre-creation capacity/account/rate rejection safe for sibling
// key/channel failover (error-codes doc: 1100, 1101, 1102, 1302, 1303, 1304).
func IsKlingRetryableFailoverCode(code int) bool {
	switch code {
	case 1100, 1101, 1102, 1302, 1303, 1304:
		return true
	default:
		return false
	}
}

// IsKlingAmbiguousServerCode reports Kling official 5xx business codes
// (5000 internal error, 5001 unavailable/maintenance, 5002 timeout) whose
// submission outcome is unknown and must never trigger automatic refund or retry.
func IsKlingAmbiguousServerCode(code int) bool {
	switch code {
	case 5000, 5001, 5002:
		return true
	default:
		return false
	}
}
