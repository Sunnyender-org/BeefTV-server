package vod

import (
	"fmt"
	"math"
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
			result.Url = file.URL
			outputIndex = i
		}
	}
	if result.Url == "" {
		return nil, fmt.Errorf("finished video task is missing its video")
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
	case "1.0-lite":
	default:
		return nil, fmt.Errorf("unsupported video result version")
	}
	return result, nil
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
	fail := func() (int, float64, float64, error) {
		return 0, 0, 0, fmt.Errorf("finished video task is missing compatible output billing facts")
	}
	videoCount := 0
	for _, file := range t.Input.Files {
		if strings.EqualFold(file.Category, "Video") {
			videoCount++
		}
	}
	inputSeconds := 0.0
	if videoCount > 0 {
		if billing == nil || billing.Version != version || billing.InputVideoCount != videoCount ||
			math.IsNaN(billing.InputVideoSeconds) || math.IsInf(billing.InputVideoSeconds, 0) || billing.InputVideoSeconds < 2 || billing.InputVideoSeconds > 30 {
			return fail()
		}
		inputSeconds = billing.InputVideoSeconds
	} else if billing != nil && (billing.Version != version || billing.InputVideoCount != 0 || billing.InputVideoSeconds != 0) {
		return fail()
	}
	u := t.Output.Usage
	// VOD reports integer procurement seconds; a reference measured as 3.584s
	// can be reported as 3s. Validate that usage independently, while retail
	// tokens below continue to use the frozen measured inputSeconds.
	if u.InputSeconds == nil || u.OutputSeconds == nil || math.IsNaN(*u.InputSeconds) || math.IsInf(*u.InputSeconds, 0) ||
		videoCount == 0 && *u.InputSeconds != 0 || videoCount > 0 && (*u.InputSeconds <= 0 || *u.InputSeconds > 60) {
		return fail()
	}
	seconds := *u.OutputSeconds
	maxSeconds := 15.0
	if rc.IsWandSeedance25Version(version) {
		maxSeconds = 30
	}
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < 4 || seconds > maxSeconds ||
		math.IsNaN(u.TotalSeconds) || math.IsInf(u.TotalSeconds, 0) || math.Abs(u.TotalSeconds-seconds-*u.InputSeconds) > .001 {
		return fail()
	}
	m := t.Output.Files[outputIndex].MetaData
	if m == nil || m.Width <= 0 || m.Height <= 0 || m.Width > 8192 || m.Height > 8192 || len(m.VideoStreams) != 1 {
		return fail()
	}
	stream := m.VideoStreams[0]
	// VOD reports integer procurement OutputSeconds; adaptive outputs (Duration=-1)
	// can have a fractional stream duration such as 21.708s reported as 21s.
	if stream.Width != m.Width || stream.Height != m.Height || stream.FPS != 24 ||
		math.IsNaN(m.VideoDuration) || math.IsInf(m.VideoDuration, 0) ||
		m.VideoDuration < seconds-2.0/24 || m.VideoDuration >= seconds+1+2.0/24 {
		return fail()
	}
	return model.WandVegaBillableTokens(m.Width, m.Height, seconds, inputSeconds), seconds, inputSeconds, nil
}
