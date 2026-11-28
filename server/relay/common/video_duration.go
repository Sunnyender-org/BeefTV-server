package common

import (
	"fmt"
	"strconv"
	"strings"
)

// EffectiveVideoDuration returns the canonical Seedance duration.
func EffectiveVideoDuration(raw map[string]any) (int, bool, error) {
	eff, err := ParseSeedanceEffective(raw)
	if err != nil {
		return 0, true, err
	}
	if eff.Duration == nil {
		return 0, false, nil
	}
	return *eff.Duration, true, nil
}

func EffectiveVideoResolution(raw map[string]any) string {
	eff, err := ParseSeedanceEffective(raw)
	if err != nil || eff.Resolution == nil {
		return ""
	}
	return *eff.Resolution
}

func ParseVideoInt(v any) (int, error) {
	switch n := v.(type) {
	case int:
		return n, nil
	case int64:
		return int(n), nil
	case float64:
		if n != float64(int(n)) {
			return 0, fmt.Errorf("duration must be an integer")
		}
		return int(n), nil
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(n))
		if err != nil {
			return 0, fmt.Errorf("duration must be an integer")
		}
		return parsed, nil
	default:
		parsed, err := strconv.Atoi(strings.TrimSpace(fmt.Sprint(v)))
		if err != nil {
			return 0, fmt.Errorf("duration must be an integer")
		}
		return parsed, nil
	}
}
