package relay

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strings"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

var seedanceAudioAssetID = regexp.MustCompile(`^asset://[A-Za-z0-9_-]+$`)

func validateSeedanceReferenceAudio(c *gin.Context, info *relaycommon.RelayInfo) error {
	spec, ok := relaycommon.RequestVideoCapability(c, info)
	if !ok || spec.Payload != "seedance" || spec.Audios.Max == 0 {
		return nil
	}
	maxSeconds := seedanceReferenceAudioMax(info.OriginModelName, info.UpstreamModelName, spec.ID)
	if maxSeconds == 0 {
		return nil // No measured-duration contract has been approved for this model.
	}
	var raw map[string]any
	if err := relaycommon.UnmarshalVideoRequest(c, &raw); err != nil {
		return err
	}
	eff, err := relaycommon.ParseSeedanceEffective(raw)
	if err != nil {
		return err
	}
	loader := service.LoadReferenceAudio
	if c.GetString(service.MediaTaskTypeContextKey) == "video" {
		loader = service.LoadManagedReferenceAudio
	}
	return validateMeasuredSeedanceAudio(c, spec, eff.Items, maxSeconds, loader)
}

func seedanceReferenceAudioMax(models ...string) float64 {
	for _, model := range models {
		switch model {
		case "seedance-2.0-proxy", "seedance-2.0-official2", "seedance-2.0", "seedance-2.0-self-developed", "seedance-2.0-mini", "seedance-2.0-fast", "doubao-seedance-2-0-260128", "doubao-seedance-2-0-fast-260128", "doubao-seedance-2-0-mini-260615", "dreamina-seedance-2-0-260128", "dreamina-seedance-2-0-fast-260128", "dreamina-seedance-2-0-mini-260615":
			return 15
		case "seedance-2.5-official", "doubao-seedance-2-5-260528", "seedance-2.5", "seedance-2.5-flash", "doubao-seedance-2-5-flash-261115", "seedance-2.5-self-developed", "doubao-seedance-2-5-260628", "dreamina-seedance-2-5-260628":
			return 30
		}
	}
	return 0
}

func validateMeasuredSeedanceAudio(c *gin.Context, spec ratio_setting.VideoModelSpec, items []map[string]any, maxSeconds float64, load func(context.Context, string) (service.ReferenceAudio, error)) error {
	ctx, cancel := context.WithTimeout(c.Request.Context(), service.ReferenceAudioProbeTimeout)
	defer cancel()
	cache, _ := c.Get("measured_reference_audio")
	measured, _ := cache.(map[string]service.ReferenceAudio)
	if measured == nil {
		measured = map[string]service.ReferenceAudio{}
		c.Set("measured_reference_audio", measured)
	}
	total, count := 0.0, 0
	for _, item := range items {
		if item["type"] != "audio_url" {
			continue
		}
		count++
		media, _ := item["audio_url"].(map[string]any)
		rawURL, _ := media["url"].(string)
		rawURL = strings.TrimSpace(rawURL)
		// Provider-owned assets cannot be downloaded by the gateway. Keep their
		// native identifiers intact and let the provider validate their media;
		// no URL is fetched and no caller duration is trusted here.
		if seedanceAudioAssetID.MatchString(rawURL) {
			continue
		}
		if rawURL == "" {
			return fmt.Errorf("reference audio %d requires a public HTTPS URL", count)
		}
		audio, found := measured[rawURL]
		if !found {
			var err error
			audio, err = load(ctx, rawURL)
			if err != nil {
				return fmt.Errorf("reference audio %d: %w", count, err)
			}
			measured[rawURL] = audio
		}
		duration := audio.DurationSeconds
		presented := audio.PresentedDurationSeconds
		if presented == 0 {
			presented = duration
		}
		// The provider accepts encoder/container rounding down to 1.8 seconds;
		// allow that tolerance while recommending source clips >= 2 s.
		if math.IsNaN(duration) || math.IsInf(duration, 0) || duration+1e-6 < 1.8 {
			return fmt.Errorf("reference audio %d is %.3f seconds; use audio between 2 and %.0f seconds", count, duration, maxSeconds)
		}
		presented = math.Max(duration, presented)
		if math.IsNaN(presented) || math.IsInf(presented, 0) || presented > maxSeconds+1e-6 {
			return fmt.Errorf("reference audio %d is %.3f seconds; use audio between 2 and %.0f seconds", count, presented, maxSeconds)
		}
		if spec.Audios.MaxBytes > 0 && audio.SizeBytes > int64(spec.Audios.MaxBytes) {
			return fmt.Errorf("reference audio %d exceeds the model's %d byte limit", count, spec.Audios.MaxBytes)
		}
		total += presented
	}
	maxTotal := maxSeconds
	if spec.Audios.MaxTotalSeconds > 0 {
		maxTotal = math.Min(maxTotal, spec.Audios.MaxTotalSeconds)
	}
	if total > maxTotal+1e-6 {
		return fmt.Errorf("reference audio is %.3f seconds in total; this model accepts at most %.0f seconds of reference audio", total, maxTotal)
	}
	return nil
}
