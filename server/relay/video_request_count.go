package relay

import (
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// errVideoBatchNotEnabled marks a multi-video request while the batch path is
// switched off: this binary refuses the extra videos instead of answering with
// fewer than the caller asked for.
var errVideoBatchNotEnabled = errors.New("this deployment cannot generate more than one video per request yet")

// errVideoBatchNeedsIdempotency marks a batch request that cannot be replayed
// safely. A batch creates several paid generations, so it is only accepted when
// the submission guard claimed the request and can replay one receipt.
var errVideoBatchNeedsIdempotency = errors.New("generating several videos requires the video submission guard (Idempotency-Key)")

// errVideoBatchEntrySingleOnly marks a multi-video request on an entry that still
// promises one video per request. Edits and remix keep the single-video contract
// until their own end-to-end acceptance runs.
var errVideoBatchEntrySingleOnly = errors.New("this endpoint creates one video per request")

// errVideoBatchMultipartUnsupported marks a multi-video request whose body is a
// multipart upload. The batch sends one frozen body per position, and a
// multipart body carries its own boundary and form fields (including `n`), so it
// cannot be replayed safely yet.
var errVideoBatchMultipartUnsupported = errors.New("one request cannot create several videos from a multipart upload yet")

// VideoBatchEnabled reports whether one request may ask for several videos. The
// batch path is a separate, opt-in contract: it stays off until an operator
// enables it for the deployed binary.
func VideoBatchEnabled() bool {
	return common.GetEnvOrDefaultBool("VIDEO_BATCH_ENABLED", false)
}

// validateRequestedVideoCount applies the video request-count contract to the
// OpenAI-compatible video create entries the router marked with
// middleware.VideoBatchEntry. Kling/Jimeng/Suno dedicated protocols and the
// single-video read routes are not marked and keep their current behavior.
//
// It runs before pricing and pre-charge, so a rejected count never touches
// money or the upstream. A body this layer cannot read stays with the existing
// per-model validation instead of failing earlier with a different error.
func validateRequestedVideoCount(c *gin.Context) (int, error) {
	if !common.GetContextKeyBool(c, constant.ContextKeyVideoBatchEntry) {
		return 1, nil
	}
	var raw map[string]any
	if err := relaycommon.UnmarshalVideoRequest(c, &raw); err != nil || raw == nil {
		return 1, nil
	}
	return relaycommon.RequestedVideoCount(raw)
}

// videoBatchAdmission decides whether a multi-video request may proceed at all.
// Two conditions are deliberate: the batch path must be enabled for this
// deployment, and the request must have been claimed by the submission guard, so
// a batch of paid generations always has one durable receipt to replay.
func videoBatchAdmission(c *gin.Context, count int) error {
	if count <= 1 {
		return nil
	}
	if !videoBatchEntryAllowsMultiple(c) {
		return errVideoBatchEntrySingleOnly
	}
	if c != nil && c.Request != nil && strings.Contains(strings.ToLower(c.Request.Header.Get("Content-Type")), "multipart/form-data") {
		return errVideoBatchMultipartUnsupported
	}
	if !VideoBatchEnabled() {
		return fmt.Errorf("%w; submit n=1 or one request per video", errVideoBatchNotEnabled)
	}
	if service.VideoSubmissionFromContext(c) == nil {
		return errVideoBatchNeedsIdempotency
	}
	return nil
}

// videoBatchEntryAllowsMultiple reports whether this create entry may accept more
// than one video in a request. A rename of these paths must fail the route guard
// test rather than silently widen the contract.
func videoBatchEntryAllowsMultiple(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return false
	}
	path := c.Request.URL.Path
	return !strings.HasSuffix(path, "/edits") && !strings.HasSuffix(path, "/remix")
}

// requestedVideoCountErrorCode maps the count rejection onto the code callers
// see, keeping "not available yet" distinct from "your request is malformed".
func requestedVideoCountErrorCode(err error) string {
	switch {
	case errors.Is(err, errVideoBatchNotEnabled),
		errors.Is(err, errVideoBatchNeedsIdempotency),
		errors.Is(err, errVideoBatchEntrySingleOnly),
		errors.Is(err, errVideoBatchMultipartUnsupported):
		return "video_batch_unavailable"
	}
	return "invalid_video_parameters"
}
