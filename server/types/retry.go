package types

// MarkSkipRetryError prevents the distributor from replaying a request whose
// upstream outcome is not safe to repeat.
func MarkSkipRetryError(err *NewAPIError) {
	if err != nil {
		err.skipRetry = true
	}
}
