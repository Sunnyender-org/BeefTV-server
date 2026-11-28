package common

import "math"

func SafeInt64ToUint64(value int64) (uint64, bool) {
	if value < 0 {
		return 0, false
	}
	return uint64(value), true // #nosec G115 -- value is checked non-negative.
}

func SafeUint64ToInt64(value uint64) (int64, bool) {
	if value > math.MaxInt64 {
		return 0, false
	}
	return int64(value), true // #nosec G115 -- value is checked against int64 max.
}

func SafeUint64ToInt(value uint64) (int, bool) {
	if value > uint64(math.MaxInt) {
		return 0, false
	}
	return int(value), true // #nosec G115 -- value is checked against int max.
}
