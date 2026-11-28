package types

// ImageSubmissionRejection carries evidence from a provider adapter that an
// image request was rejected before image generation activity was observed.
// Never construct it from a generic timeout, polling error, or lost response.
type ImageSubmissionRejection struct {
	Cause  error
	Reason string
}

func (e *ImageSubmissionRejection) Error() string { return e.Cause.Error() }
func (e *ImageSubmissionRejection) Unwrap() error { return e.Cause }

const (
	ImageRejectionCapacity         = "capacity"
	ImageRejectionModelUnavailable = "model_unavailable"
)
