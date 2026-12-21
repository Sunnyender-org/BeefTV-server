package vod

import (
	"fmt"
	"math"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
)

func parseVegaResult(t *videoTask, upstream string) (*rc.TaskInfo, error) {
	return parseVegaResultWithBilling(t, upstream, nil)
}

func parseVegaResultWithBilling(t *videoTask, upstream string, billing *rc.WandVideoBilling) (*rc.TaskInfo, error) {
	expectedModel, version, ok := rc.ParseVODVegaUpstream(upstream)
	if !ok || t.Input.ModelName != expectedModel || t.Input.ModelVersion != version {
		return nil, fmt.Errorf("video result does not match the submitted model")
	}
	result := &rc.TaskInfo{TaskID: t.TaskID, Status: model.TaskStatusSuccess, Progress: "100%", BillingResolution: t.Input.OutputConfig.Resolution}
	outputIndex := -1
	for i, file := range t.Output.Files {
		if file.UsageType == "" && strings.TrimSpace(file.URL) != "" {
			if result.Url != "" {
				return nil, fmt.Errorf("video result contains multiple output videos")
			}
			result.Url = strings.TrimSpace(file.URL)
			outputIndex = i
		}
	}
	if result.Url == "" {
		return nil, rc.NewTerminalSuccessMissingOutputError("finished video task is missing its video")
	}
	parsedURL, urlErr := url.Parse(result.Url)
	if urlErr != nil || parsedURL.Scheme != "https" || parsedURL.Host == "" || parsedURL.User != nil {
		return nil, rc.NewTerminalSuccessMissingOutputError("finished video task has no valid HTTPS video URL")
	}
	switch version {
	case "1.0-pro", "1.5-pro", "1.5-flash", "2.5-flash":
		tokens, outSec, inSec, err := vegaBillingTokensWithSeconds(t, outputIndex, version, billing)
		if err != nil {
			return nil, err
		}
		result.CompletionTokens, result.TotalTokens = tokens, tokens
		result.BillableSeconds = outSec + inSec
		result.BillableOutputSeconds = &outSec
		if inSec > 0 {
			result.BillableInputSeconds = &inSec
		}
	case "1.5-lite":
		outSec, inSec, err := vegaLiteBillingSeconds(t, outputIndex, billing)
		if err != nil {
			return nil, err
		}
		result.BillableSeconds = outSec + inSec
		result.BillableOutputSeconds = &outSec
		if inSec > 0 {
			result.BillableInputSeconds = &inSec
		}
	case "1.0-lite":
	default:
		return nil, fmt.Errorf("unsupported video result version")
	}
	return result, nil
}

func vegaLiteBillingSeconds(t *videoTask, outputIndex int, billing *rc.WandVideoBilling) (float64, float64, error) {
	limits, ok := rc.WandSeedanceLimitsForVersion("1.5-lite")
	if !ok {
		return 0, 0, fmt.Errorf("missing WAND-Vega 1.5 Lite limits")
	}
	minOut := float64(limits.MinSeconds)
	maxOut := float64(limits.MaxSeconds)
	maxIn := float64(limits.MaxInputVideoSeconds)

	videoCount := 0
	for _, file := range t.Input.Files {
		if strings.EqualFold(file.Category, "Video") {
			videoCount++
		}
	}
	inSec := 0.0
	if videoCount > 0 {
		if billing == nil || billing.Version != "1.5-lite" || billing.InputVideoCount != videoCount ||
			math.IsNaN(billing.InputVideoSeconds) || math.IsInf(billing.InputVideoSeconds, 0) ||
			billing.InputVideoSeconds < minOut || billing.InputVideoSeconds > maxIn+1e-6 {
			return 0, 0, fmt.Errorf("finished WAND-Vega 1.5 Lite task is missing valid frozen reference video billing facts")
		}
		inSec = math.Ceil(billing.InputVideoSeconds - 1e-6)
		if inSec > maxIn {
			inSec = maxIn
		}
	} else if billing != nil && (billing.Version != "1.5-lite" || billing.InputVideoCount != 0 || billing.InputVideoSeconds != 0) {
		return 0, 0, fmt.Errorf("finished WAND-Vega 1.5 Lite task frozen billing context does not match submitted inputs")
	}

	u := t.Output.Usage
	metaDuration := 0.0
	if outputIndex >= 0 && outputIndex < len(t.Output.Files) && t.Output.Files[outputIndex].MetaData != nil {
		metaDuration = t.Output.Files[outputIndex].MetaData.VideoDuration
	}
	requestedFixed := t.Input.OutputConfig.Duration
	hasFixedDuration := !math.IsNaN(requestedFixed) && !math.IsInf(requestedFixed, 0) && requestedFixed >= minOut && requestedFixed <= maxOut
	outCap := maxOut
	if hasFixedDuration {
		outCap = requestedFixed
	}

	outSec := 0.0
	if u.OutputSeconds != nil && !math.IsNaN(*u.OutputSeconds) && !math.IsInf(*u.OutputSeconds, 0) && *u.OutputSeconds > 0 {
		outSec = *u.OutputSeconds
	} else if !math.IsNaN(metaDuration) && !math.IsInf(metaDuration, 0) && metaDuration > 0 {
		// Mirror procurement-second derivation from vegaBillingTokensWithSeconds:
		// avoid ceiling sub-second container padding (e.g. 4.042s -> 4s).
		derived := math.Floor(metaDuration + 0.1)
		if derived < minOut {
			derived = minOut
		}
		if derived > outCap {
			derived = outCap
		}
		outSec = derived
	} else if hasFixedDuration {
		outSec = outCap
	}
	if outSec <= 0 || outSec > maxOut+0.05 {
		return 0, 0, fmt.Errorf("finished WAND-Vega 1.5 Lite task output duration %.2fs out of range", outSec)
	}
	if outSec > maxOut {
		outSec = maxOut
	}
	if inSec > 0 && outSec+inSec > maxOut+0.05 {
		return 0, 0, fmt.Errorf("finished WAND-Vega 1.5 Lite task combined duration %.2fs exceeds %.0fs", outSec+inSec, maxOut)
	}
	return outSec, inSec, nil
}

// ReturnVegaUsage contains supplier settlement units. They must never be
// multiplied by a public Seedance token price. Convert authoritative video
// dimensions and billed output seconds to the existing 24fps pixel-token unit
// (pixels * seconds * 24 / 1024). Container padding and reservation headroom
// are not billed. The raw supplier usage remains in the private task response.
func vegaOutputBillingTokens(t *videoTask, outputIndex int, version string) (int, error) {
	return vegaBillingTokens(t, outputIndex, version, nil)
}

func vegaBillingTokens(t *videoTask, outputIndex int, version string, billing *rc.WandVideoBilling) (int, error) {
	tokens, _, _, err := vegaBillingTokensWithSeconds(t, outputIndex, version, billing)
	return tokens, err
}

func vegaBillingTokensWithSeconds(t *videoTask, outputIndex int, version string, billing *rc.WandVideoBilling) (int, float64, float64, error) {
	videoCount := 0
	for _, file := range t.Input.Files {
		if strings.EqualFold(file.Category, "Video") {
			videoCount++
		}
	}
	inputSeconds := 0.0
	if videoCount > 0 {
		if billing == nil || billing.Version != version || billing.InputVideoCount != videoCount ||
			math.IsNaN(billing.InputVideoSeconds) || math.IsInf(billing.InputVideoSeconds, 0) || billing.InputVideoSeconds < 2 || billing.InputVideoSeconds > 30+1e-6 {
			return 0, 0, 0, fmt.Errorf("finished video task is missing frozen reference video billing facts")
		}
		inputSeconds = min(billing.InputVideoSeconds, 30)
	} else if billing != nil && (billing.Version != version || billing.InputVideoCount != 0 || billing.InputVideoSeconds != 0) {
		return 0, 0, 0, fmt.Errorf("finished video task frozen billing context does not match submitted inputs")
	}

	maxSeconds := 15.0
	if rc.IsWandSeedance25Version(version) {
		maxSeconds = 30
	}

	m := t.Output.Files[outputIndex].MetaData
	width, height := 0, 0
	if m != nil {
		width, height = m.Width, m.Height
		if (width <= 0 || height <= 0) && len(m.VideoStreams) > 0 {
			width, height = m.VideoStreams[0].Width, m.VideoStreams[0].Height
		}
	}
	if width <= 0 || height <= 0 || width > 8192 || height > 8192 {
		return 0, 0, 0, fmt.Errorf("finished video task is missing valid output video dimensions")
	}

	// Retail billing uses frozen measured inputSeconds and converts pixel area *
	// seconds to the standard 24fps pixel-token unit. Do not block delivery on
	// unused procurement fields (InputSeconds, TotalSeconds, container FPS, or
	// sub-second container padding). When VOD temporarily omits or zeroes
	// OutputSeconds, derive billed output seconds from MetaData.VideoDuration or
	// explicit fixed OutputConfig.Duration.
	u := t.Output.Usage
	seconds := 0.0
	if u.OutputSeconds != nil {
		if math.IsNaN(*u.OutputSeconds) || math.IsInf(*u.OutputSeconds, 0) || *u.OutputSeconds < 0 {
			return 0, 0, 0, fmt.Errorf("finished video task has invalid output seconds")
		}
		if *u.OutputSeconds > 0 {
			if *u.OutputSeconds > maxSeconds+0.05 {
				return 0, 0, 0, fmt.Errorf("finished video task output seconds %.2f out of range [4, %.0f]", *u.OutputSeconds, maxSeconds)
			}
			switch {
			case *u.OutputSeconds >= 4:
				seconds = min(*u.OutputSeconds, maxSeconds)
			case *u.OutputSeconds >= 3:
				// VOD reports integer procurement seconds and truncates fractional
				// output duration: a valid 3.5-4.0s auto-duration edit (e.g. 4.066s
				// reference video -> 3.708s output) reports OutputSeconds=3. Accept
				// it with metadata proof and keep the same 4s minimum billed output
				// duration as the metadata fallback below.
				if m == nil || math.IsNaN(m.VideoDuration) || math.IsInf(m.VideoDuration, 0) || m.VideoDuration < 3.5 || m.VideoDuration > maxSeconds+1.5 {
					return 0, 0, 0, fmt.Errorf("finished video task output seconds %.2f requires matching video metadata", *u.OutputSeconds)
				}
				seconds = 4
			default:
				return 0, 0, 0, fmt.Errorf("finished video task output seconds %.2f out of range [4, %.0f]", *u.OutputSeconds, maxSeconds)
			}
		}
	}
	if seconds == 0 {
		if m != nil && (math.IsNaN(m.VideoDuration) || math.IsInf(m.VideoDuration, 0) || m.VideoDuration != 0) {
			if math.IsNaN(m.VideoDuration) || math.IsInf(m.VideoDuration, 0) || m.VideoDuration < 3.5 || m.VideoDuration > maxSeconds+1.5 {
				return 0, 0, 0, fmt.Errorf("finished video task metadata duration %.2fs out of range", m.VideoDuration)
			}
			derived := math.Floor(m.VideoDuration + 0.1)
			if derived < 4 {
				derived = 4
			}
			if derived > maxSeconds {
				derived = maxSeconds
			}
			seconds = derived
		} else if d := t.Input.OutputConfig.Duration; !math.IsNaN(d) && !math.IsInf(d, 0) && d >= 4 && d <= maxSeconds {
			seconds = d
		} else {
			return 0, 0, 0, fmt.Errorf("finished video task is missing valid output duration")
		}
	}
	if u.OutputSeconds != nil && *u.OutputSeconds > 0 && m != nil && !math.IsNaN(m.VideoDuration) && !math.IsInf(m.VideoDuration, 0) && m.VideoDuration > 0 {
		reported := min(*u.OutputSeconds, maxSeconds)
		if math.Abs(m.VideoDuration-reported) > 2.0 {
			return 0, 0, 0, fmt.Errorf("finished video task output duration %.2fs conflicts with video metadata %.2fs", reported, m.VideoDuration)
		}
	}

	tokens := model.WandVegaBillableTokens(width, height, seconds, inputSeconds)
	if tokens <= 0 {
		return 0, 0, 0, fmt.Errorf("finished video task produced non-positive billable tokens")
	}
	return tokens, seconds, inputSeconds, nil
}
