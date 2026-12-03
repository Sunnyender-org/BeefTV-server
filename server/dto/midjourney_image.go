package dto

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
)

const (
	mjDashClass  = `[-\x{2010}-\x{2015}\x{2212}\x{ff0d}]`
	mjPrefix     = `(?:` + mjDashClass + `{2}|\x{2014})`
	mjSpaceClass = `[\s\x{000B}\p{Zs}\x{0085}\x{2028}\x{2029}]`
	mjNonSpace   = `[^\s\x{000B}\p{Zs}\x{0085}\x{2028}\x{2029}]`
	mjHorizSpace = `[ \t\x{000B}\p{Zs}]`
)

// Flags that switch model version, multiply output count, or request unpriced
// speed modes remain rejected. --hd is priced as 2K; --q/--quality/--draft and
// creative flags (--s, --c, --raw, --iw, --sref, --sw, --no, --seed, --tile,
// --weird, --exp, --p) stay allowed on Tencent VOD MJ v8.2.
var (
	mjBlockedFlags = regexp.MustCompile(`(?i)` + mjPrefix + `(?:turbo|fast|relax|repeat|r|v|version|niji)(?:` + mjSpaceClass + `|=|` + mjPrefix + `|$)`)
	mjHDAssignFlag = regexp.MustCompile(`(?i)` + mjPrefix + `hd=`)
	mjHDFlag       = regexp.MustCompile(`(?i)` + mjPrefix + `hd(?:` + mjSpaceClass + `|` + mjPrefix + `|$)`)
	mjHDSpan       = regexp.MustCompile(`(?i)` + mjHorizSpace + `*` + mjPrefix + `hd(` + mjSpaceClass + `|` + mjPrefix + `|$)`)
	mjAspectFlag   = regexp.MustCompile(`(?i)` + mjPrefix + `(?:ar|aspect)(?:(?:` + mjSpaceClass + `+|=)(` + mjNonSpace + `+)|` + mjSpaceClass + `*$)`)
	mjAspectSpan   = regexp.MustCompile(`(?i)` + mjHorizSpace + `*` + mjPrefix + `(?:ar|aspect)(?:(?:` + mjSpaceClass + `+|=)` + mjNonSpace + `+|` + mjSpaceClass + `*$)`)
	mjValidRatio   = regexp.MustCompile(`^[1-9]\d*:[1-9]\d*$`)
)

// MidjourneyV82Selection holds the normalized billing tier and upstream prompt
// shared by pricing and the Tencent VOD MJ adapter.
type MidjourneyV82Selection struct {
	Tier   string // "1K" or "2K"
	Ratio  string // effective aspect ratio (empty when omitted / 1:1 default)
	HD     bool   // true when 2K native HD (--hd) is active
	Prompt string // normalized upstream prompt with canonical ASCII --ar / --hd
}

func mjStripHD(prompt string) string {
	for {
		next := mjHDSpan.ReplaceAllStringFunc(prompt, func(match string) string {
			subs := mjHDSpan.FindStringSubmatch(match)
			if len(subs) < 2 || subs[1] == "" {
				return ""
			}
			tail := subs[1]
			// Preserve whitespace separation when stripping --hd adjacent to another flag (e.g. "--hd--raw").
			if strings.TrimSpace(tail) != "" {
				return " " + tail
			}
			return tail
		})
		if next == prompt {
			return next
		}
		prompt = next
	}
}

func mjParseAspectRatio(ratio string) (uint64, uint64, bool) {
	if !mjValidRatio.MatchString(ratio) {
		return 0, 0, false
	}
	left, right, ok := strings.Cut(ratio, ":")
	if !ok {
		return 0, 0, false
	}
	w, errW := strconv.ParseUint(left, 10, 64)
	h, errH := strconv.ParseUint(right, 10, 64)
	if errW != nil || errH != nil || w == 0 || h == 0 {
		return 0, 0, false
	}
	return w, h, true
}

func mjRatioExceedsLimit(w, h, maxRatio uint64) bool {
	if w < h {
		w, h = h, w
	}
	return w/h > maxRatio || (w/h == maxRatio && w%h != 0)
}

func mjParseSize(size string) (tier string, ratio string, err error) {
	trimmed := strings.TrimSpace(size)
	if trimmed == "" || strings.EqualFold(trimmed, "auto") {
		return "", "", nil
	}
	switch strings.ToLower(trimmed) {
	case "1k":
		return "1K", "", nil
	case "2k":
		return "2K", "", nil
	}
	if preset, ok := MidjourneyV82PresetForSize(trimmed); ok {
		if strings.EqualFold(preset.Tier, "2k") {
			return "2K", preset.Ratio, nil
		}
		return "1K", preset.Ratio, nil
	}
	if _, _, ok := mjParseAspectRatio(trimmed); ok {
		return "", trimmed, nil
	}
	return "", "", errors.New("Midjourney supports 1K/2K presets, W:H aspect ratios (e.g. 4:5, 9:21, 16:10), or --ar in the prompt")
}

func mjParseQuality(quality string) (hd bool, err error) {
	switch strings.ToLower(strings.TrimSpace(quality)) {
	case "", "auto", "standard", "1k":
		return false, nil
	case "hd", "2k":
		return true, nil
	default:
		return false, errors.New("Midjourney quality supports standard (1K) or hd (2K)")
	}
}

// NormalizeMidjourneyV82 resolves the billable resolution tier (1K/2K) and
// canonical upstream prompt before pricing and dispatch. Explicit --ar and --hd
// flags in the prompt take precedence over UI defaults so users can keep default
// canvas settings while writing native Midjourney prompt suffixes.
func NormalizeMidjourneyV82(prompt, size, quality string) (MidjourneyV82Selection, error) {
	if mjBlockedFlags.MatchString(prompt) {
		return MidjourneyV82Selection{}, errors.New("Midjourney version, speed and repeat flags require separately priced models")
	}
	if mjHDAssignFlag.MatchString(prompt) {
		return MidjourneyV82Selection{}, errors.New("Midjourney --hd does not accept a value; pass --hd alone")
	}
	sizeTier, sizeRatio, err := mjParseSize(size)
	if err != nil {
		return MidjourneyV82Selection{}, err
	}
	qualityHD, err := mjParseQuality(quality)
	if err != nil {
		return MidjourneyV82Selection{}, err
	}

	promptRatio := ""
	arMatches := mjAspectFlag.FindAllStringSubmatch(prompt, -1)
	needsARCanonicalize := len(arMatches) > 1
	for _, match := range arMatches {
		ratio := match[1]
		if _, _, ok := mjParseAspectRatio(ratio); !ok {
			return MidjourneyV82Selection{}, errors.New("Midjourney --ar must specify a positive width:height ratio")
		}
		if match[0] != "--ar "+ratio {
			needsARCanonicalize = true
		}
		if promptRatio != "" && ratio != promptRatio {
			return MidjourneyV82Selection{}, errors.New("Midjourney prompt contains conflicting --ar flags")
		}
		promptRatio = ratio
	}

	promptHDMatches := mjHDFlag.FindAllString(prompt, -1)
	promptHD := len(promptHDMatches) > 0
	needsHDCanonicalize := len(promptHDMatches) > 1
	for _, m := range promptHDMatches {
		if m != "--hd" && m != "--hd " {
			needsHDCanonicalize = true
			break
		}
	}

	hd := promptHD || sizeTier == "2K" || qualityHD
	tier := "1K"
	if hd {
		tier = "2K"
	}

	subjectOnly := strings.TrimSpace(mjStripHD(mjAspectSpan.ReplaceAllString(prompt, "")))
	if subjectOnly == "" {
		return MidjourneyV82Selection{}, errors.New("Midjourney prompt is required")
	}

	effectiveRatio := promptRatio
	if effectiveRatio == "" {
		effectiveRatio = sizeRatio
	}
	if hd && effectiveRatio != "" {
		w, h, ok := mjParseAspectRatio(effectiveRatio)
		if !ok || mjRatioExceedsLimit(w, h, 4) {
			return MidjourneyV82Selection{}, errors.New("Midjourney 2K (--hd) supports aspect ratios up to 4:1; use 1K for wider ratios")
		}
	}

	// Preserve the user's exact prompt formatting (and --no flag ordering) when
	// existing --ar / --hd tokens are already canonical ASCII.
	normalizedPrompt := prompt
	if needsARCanonicalize || needsHDCanonicalize {
		normalizedPrompt = subjectOnly
		if effectiveRatio != "" && effectiveRatio != "1:1" {
			normalizedPrompt += " --ar " + effectiveRatio
		}
		if hd {
			normalizedPrompt += " --hd"
		}
	} else {
		if promptRatio == "" && effectiveRatio != "" && effectiveRatio != "1:1" {
			normalizedPrompt = strings.TrimSpace(normalizedPrompt) + " --ar " + effectiveRatio
		}
		if hd && !promptHD {
			normalizedPrompt = strings.TrimSpace(normalizedPrompt) + " --hd"
		}
	}

	return MidjourneyV82Selection{
		Tier:   tier,
		Ratio:  effectiveRatio,
		HD:     hd,
		Prompt: normalizedPrompt,
	}, nil
}
