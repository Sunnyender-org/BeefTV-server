package tokenhub

import "strings"

const (
	ChannelName = "tokenhub-kling"

	// TokenHub publishes Kling as two submit endpoints and one task query.
	TextToVideoPath  = "/v1/wand/kling/text-to-video"
	ImageToVideoPath = "/v1/wand/kling/image-to-video"
	TaskPathPrefix   = "/v1/wand/kling/tasks/"

	DefaultModel = "kling-video-v3"
	// ModelPrefix keeps the rest of the TokenHub Kling family routable without
	// another release; an unrelated model must never reach the paid endpoint.
	ModelPrefix = "kling-"

	DefaultDuration    = 5
	MinDurationSeconds = 3
	MaxDurationSeconds = 15

	DefaultAspectRatio = "16:9"

	AudioNative = "native"
	AudioOff    = "off"

	outputTypeVideo   = "video"
	contentPrompt     = "prompt"
	contentFirstFrame = "first_frame"

	submitModeText  = "text"
	submitModeImage = "image"
)

// ModelList is the model the released TokenHub tier documents.
var ModelList = []string{DefaultModel}

// The upstream task envelope statuses. "submitted" is what the submit answer
// itself reports, so an early poll can legitimately observe it.
const (
	statusSubmitted  = "submitted"
	statusProcessing = "processing"
	statusSucceeded  = "succeeded"
	statusFailed     = "failed"
)

// SupportedResolutions are the resolutions the TokenHub Kling protocol accepts.
// The catalog decides which of them are priced, so a channel may launch 720p and
// add 1080p/4k later without a code change.
var SupportedResolutions = []string{"720p", "1080p", "4k"}

// IsSupportedModel gates the upstream call to the Kling video family.
func IsSupportedModel(model string) bool {
	model = strings.TrimSpace(model)
	return model == DefaultModel || strings.HasPrefix(model, ModelPrefix)
}
