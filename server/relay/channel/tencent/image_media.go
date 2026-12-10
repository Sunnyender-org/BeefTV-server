package tencent

import (
	"errors"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"strings"
)

func (a *DispatchAdaptor) SupportsDirectImageMedia(info *relaycommon.RelayInfo) bool {
	upstream := tokenHubEffectiveModel(info)
	switch a.Adaptor.(type) {
	case *VODImageAdaptor:
		return strings.HasPrefix(upstream, "vod/OG/") || strings.HasPrefix(upstream, "vod/MJ/") || strings.HasPrefix(upstream, "vod/GG/")
	case *TokenHubAdaptor:
		return isTokenHubImageModel(upstream) || isTokenHubOGModel(upstream)
	default:
		return false
	}
}

func (a *DispatchAdaptor) ValidateDirectImageMedia(info *relaycommon.RelayInfo, r *dto.ImageRequest) error {
	if _, ok := a.Adaptor.(*TokenHubAdaptor); ok && isTokenHubImageModel(tokenHubEffectiveModel(info)) {
		if len(r.Mask) > 0 || len(r.Background) > 0 || len(r.OutputFormat) > 0 || (r.Stream != nil && *r.Stream) || (r.Quality != "" && r.Quality != "auto" && r.Quality != "standard") {
			return errors.New("Hy image route does not support mask, background, output_format, quality or streaming")
		}
	}
	return nil
}
