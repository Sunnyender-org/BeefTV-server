package common

import (
	"fmt"
	"strconv"
	"strings"
)

// MaxRequestedVideoCount is the first-version product cap for one video create
// request. The batch contract opens at two videos and raises this cap only
// after the model and channel have been verified.
const MaxRequestedVideoCount = 4

// RequestedVideoCount reads the optional top-level `n` of a video create
// request. Absent means one video.
//
// Only a whole number inside [1, MaxRequestedVideoCount] is accepted: null,
// booleans, decimals, text that is not a decimal integer, repeated form values,
// zero, negatives and out-of-range values are rejected before any charge or
// upstream call. A multipart form carries the same number as decimal text,
// which is why strings are parsed rather than refused outright.
//
// `n` is a BeefAPI extension for the batch contract, so it is read only at the
// top level; the same key under `metadata` is a misplaced client field, not a
// second count.
func RequestedVideoCount(raw map[string]any) (int, error) {
	if raw == nil {
		return 1, nil
	}
	if meta, ok := raw["metadata"].(map[string]any); ok {
		if _, misplaced := meta["n"]; misplaced {
			return 0, fmt.Errorf("n must be declared at the top level")
		}
	}
	value, present := raw["n"]
	if !present {
		return 1, nil
	}
	count, err := videoCountInteger(value)
	if err != nil {
		return 0, err
	}
	if count < 1 || count > MaxRequestedVideoCount {
		return 0, videoCountRangeError()
	}
	return count, nil
}

func videoCountRangeError() error {
	return fmt.Errorf("n must be an integer between 1 and %d", MaxRequestedVideoCount)
}

func videoCountInteger(value any) (int, error) {
	switch v := value.(type) {
	case nil, bool:
		return 0, videoCountRangeError()
	case int:
		return v, nil
	case int64:
		return int(v), nil
	case float64:
		if v != float64(int(v)) {
			return 0, videoCountRangeError()
		}
		return int(v), nil
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return 0, videoCountRangeError()
		}
		return parsed, nil
	default:
		// Repeated form fields and arrays are conflicting counts, not a number.
		return 0, videoCountRangeError()
	}
}
