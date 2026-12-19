package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/laoli"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"image"
	"io"
	"net/http"
	"strings"
)

// VideoChannelAllowsRequest applies the provider-specific capability gate and
// effective concurrency spillover before priority selection. Unsupported Ark
// options stay available on Ark channels.
func VideoChannelAllowsRequest(c *gin.Context, group, name string, channel *model.Channel) bool {
	if !videoChannelSupportsRequest(c, group, name, channel) {
		return false
	}
	return videoChannelHasConcurrencyHeadroom(c, group, name, channel)
}

// videoChannelSupportsRequest evaluates all provider-specific capability,
// protocol, and mapping gates without checking inflight concurrency, so both
// selection and alternative-route spillover share one exact predicate.
func videoChannelSupportsRequest(c *gin.Context, group, name string, channel *model.Channel) bool {
	if channel == nil {
		return false
	}
	if spec, ok := ratio_setting.FalUpscaleForModel(name); ok && spec.SelfHosted {
		return channel.Type == constant.ChannelTypeFal && ratio_setting.ValidateSelfHostedFalBaseURL(channel.GetBaseURL()) == nil
	}
	if ratio_setting.IsSelfHostedVideoDepthModel(name) {
		return channel.Type == constant.ChannelTypeFal && ratio_setting.ValidateSelfHostedFalBaseURL(channel.GetBaseURL()) == nil
	}
	if ResolveSelfHostedChannelUtilityModel(name, channel) != "" {
		return channel.Type == constant.ChannelTypeOpenAI && ValidateSelfHostedOpenAIBaseURL(channel.GetBaseURL()) == nil
	}
	if channel.Type == constant.ChannelTypeDoubaoVideo && relaycommon.IsViduSeedanceBaseURL(channel.GetBaseURL()) && seedanceRouteFamily(name) != "" {
		route, _, compatible := SeedanceChannelRoute(channel, name)
		if !compatible || c == nil || c.GetString("token_site_scope") != model.WalletMarketEnterprise {
			return false
		}
		_, supported := seedanceRequestCost(c, group, name, route, true)
		return supported
	}
	if handled, allowed := wandVideoAllowsRequest(c, name, channel); handled {
		return allowed
	}
	if handled, allowed := tokenHubMagi2AllowsRequest(c, group, name, channel); handled {
		return allowed
	}
	if handled, allowed := tokenHubNativeAllowsRequest(c, name, channel); handled {
		return allowed
	}
	if handled, allowed := vodPixVerseAllowsRequest(c, group, name, channel); handled {
		return allowed
	}
	if handled, allowed := vodKlingAllowsRequest(c, group, name, channel); handled {
		return allowed
	}
	if handled, allowed := klingV4DirectAllowsRequest(c, group, name, channel); handled {
		return allowed
	}
	if !whatsTokenVideoAllowsRequest(c, group, name, channel) {
		return false
	}
	settings := channel.GetSetting().LaoliVideo
	if settings == nil {
		return ratio_setting.VideoCatalogAllowsChannel(group, name, channel.Type)
	}
	if channel.Type != constant.ChannelTypeSora || !laoli.IsPublicModel(name) {
		return false
	}
	enterprise := c != nil && c.GetString("token_site_scope") == model.WalletMarketEnterprise
	var base ratio_setting.VideoModelSpec
	var ok bool
	if enterprise {
		base, ok = ratio_setting.ResolveEnterpriseVideoModel(name)
	} else {
		base, ok = ratio_setting.ResolveVideoCapability(name, group)
	}
	if !ok {
		return false
	}
	spec, err := laoli.Spec(base, settings, enterprise)
	if err != nil {
		return false
	}
	if c == nil {
		return false
	}
	var raw map[string]any
	if relaycommon.UnmarshalVideoRequest(c, &raw) != nil {
		return false
	}
	// Measure before choosing the provider: a valid 150 MiB video is supported
	// by Ark but not Laoli. Cache facts for admission so retries do not fetch again.
	_, err = laoli.Prepare(c.Request.Context(), raw, spec, LaoliReferenceProbe(c))
	return err == nil
}

func ProbeLaoliReference(ctx context.Context, kind, source string) (laoli.MediaFacts, error) {
	switch kind {
	case "video":
		m, e := LoadSeedanceVideoMetadata(ctx, source)
		return laoli.MediaFacts{DurationSeconds: m.DurationSeconds, SizeBytes: m.SizeBytes}, e
	case "audio":
		m, e := LoadReferenceAudio(ctx, source)
		return laoli.MediaFacts{DurationSeconds: m.DurationSeconds, SizeBytes: m.SizeBytes}, e
	case "image":
		data, e := loadLaoliImage(ctx, source)
		if e != nil {
			return laoli.MediaFacts{}, e
		}
		if _, e = seedanceReferenceImageType(data); e != nil {
			return laoli.MediaFacts{}, e
		}
		cfg, _, e := image.DecodeConfig(bytes.NewReader(data))
		if e != nil || cfg.Width <= 0 || cfg.Height <= 0 {
			return laoli.MediaFacts{}, fmt.Errorf("invalid reference image")
		}
		return laoli.MediaFacts{SizeBytes: int64(len(data))}, nil
	}
	return laoli.MediaFacts{}, fmt.Errorf("unsupported reference media")
}
func loadLaoliImage(ctx context.Context, source string) ([]byte, error) {
	const limit = 30 << 20
	if strings.HasPrefix(source, "data:") {
		header, encoded, ok := strings.Cut(source, ",")
		if !ok || !strings.HasPrefix(header, "data:image/") || !strings.HasSuffix(header, ";base64") || len(encoded) > base64.StdEncoding.EncodedLen(limit) {
			return nil, fmt.Errorf("invalid reference image data URL")
		}
		return base64.StdEncoding.DecodeString(encoded)
	}
	ctx, cancel := context.WithTimeout(ctx, ReferenceAudioProbeTimeout)
	defer cancel()
	s := system_setting.GetFetchSetting()
	protection, err := common.NewSSRFProtection(false, s.DomainFilterMode, s.IpFilterMode, s.DomainList, s.IpList, s.AllowedPorts, true)
	if err != nil {
		return nil, fmt.Errorf("image download policy unavailable")
	}
	if err = validateReferenceAudioURL(source, protection); err != nil {
		return nil, err
	}
	client, err := newProtectedDownloadClient(protection)
	if err != nil {
		return nil, err
	}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return fmt.Errorf("too many image redirects")
		}
		return validateReferenceAudioURL(req.URL.String(), protection)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil, fmt.Errorf("invalid image URL")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not fetch reference image")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.ContentLength > limit {
		return nil, fmt.Errorf("reference image unavailable or exceeds 30 MiB")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit {
		return nil, fmt.Errorf("reference image exceeds 30 MiB or could not be read")
	}
	return data, nil
}

type laoliReferenceFact struct {
	facts laoli.MediaFacts
	err   error
}

// LaoliReferenceProbe shares immutable media facts within this request only.
func LaoliReferenceProbe(c *gin.Context) laoli.Probe {
	const key = "laoli_reference_facts"
	cached, ok := c.Get(key)
	if !ok {
		cached = map[string]laoliReferenceFact{}
		c.Set(key, cached)
	}
	facts := cached.(map[string]laoliReferenceFact)
	return func(ctx context.Context, kind, source string) (laoli.MediaFacts, error) {
		id := kind + "\n" + source
		if result, ok := facts[id]; ok {
			return result.facts, result.err
		}
		result, err := ProbeLaoliReference(ctx, kind, source)
		facts[id] = laoliReferenceFact{facts: result, err: err}
		return result, err
	}
}
