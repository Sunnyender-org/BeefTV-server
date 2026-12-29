package common

import (
	"crypto/sha256"
	"fmt"
	core "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

type requestVideoCatalog struct {
	Spec         ratio_setting.VideoModelSpec
	Found        bool
	Model, Group string
	Upstream     string
}

// RequestVideoCatalogIdentity exposes the origin/upstream/group triple that the
// catalog resolution uses. Callers that already cached a lookup keep using it; this
// is for paths that only need the identifiers, such as quoting a provider error.
func RequestVideoCatalogIdentity(info *RelayInfo) (origin, upstream, group string) {
	return requestVideoCatalogLookup(info)
}

func requestVideoCatalogLookup(info *RelayInfo) (origin, upstream, group string) {
	if info == nil {
		return "", "", ""
	}
	origin = info.OriginModelName
	group = info.UsingGroup
	if info.ChannelMeta != nil {
		upstream = info.ChannelMeta.UpstreamModelName
	}
	return origin, upstream, group
}

func resolveStoredVideoModel(origin, upstream, group string) (ratio_setting.VideoModelSpec, bool) {
	if origin != "" {
		if spec, configured := ratio_setting.ConfiguredVideoModel(origin); configured {
			return spec, ratio_setting.VideoCatalogApplies(group, spec)
		}
	}
	if ratio_setting.SeedancePortraitBase(origin) != "" {
		return ratio_setting.VideoModelSpec{}, false
	}
	if upstream != "" && upstream != origin {
		return ratio_setting.ResolveVideoModel(upstream, group)
	}
	return ratio_setting.VideoModelSpec{}, false
}

// One immutable price/capability snapshot for validation, reservation and submit.
// The existing task BillingContext carries the resulting rates into polling.
// This looks up the stored catalog only. Synthesized Mini must not enter the
// price path (that would replace the seedance group 0.8 sale with catalog CNY).
func RequestVideoModel(c *gin.Context, info *RelayInfo) (ratio_setting.VideoModelSpec, bool) {
	origin, upstream, group := requestVideoCatalogLookup(info)
	if value, ok := c.Get("request_video_catalog"); ok {
		cached := value.(requestVideoCatalog)
		if cached.Model == origin && cached.Group == group && cached.Upstream == upstream {
			return cached.Spec, cached.Found
		}
	}
	spec, ok := resolveStoredVideoModel(origin, upstream, group)
	if info != nil && info.WalletMarket == "enterprise" && ratio_setting.EnterpriseCNYPricebookEnabled() {
		spec, ok = ratio_setting.ResolveEnterpriseVideoModel(origin)
	} else if info != nil && info.WalletMarket == "global" {
		spec, ok = ratio_setting.ResolveGlobalUSDVideoModel(origin)
	}
	c.Set("request_video_catalog", requestVideoCatalog{Spec: spec, Found: ok, Model: origin, Group: group, Upstream: upstream})
	return spec, ok
}

// RequestVideoCapability is limits/defaults for validation and outgoing mapping.
// Stored catalog wins. Unstored synthesized token Mini can supply limits with
// prices stripped so billing still uses the legacy pricebook.
func RequestVideoCapability(c *gin.Context, info *RelayInfo) (ratio_setting.VideoModelSpec, bool) {
	if spec, ok := RequestVideoModel(c, info); ok {
		return spec, true
	}
	origin, upstream, group := requestVideoCatalogLookup(info)
	if value, ok := c.Get("request_video_capability"); ok {
		cached := value.(requestVideoCatalog)
		if cached.Model == origin && cached.Group == group && cached.Upstream == upstream {
			return cached.Spec, cached.Found
		}
	}
	effective := ratio_setting.EffectiveVideoCatalog()
	var spec ratio_setting.VideoModelSpec
	ok := false
	for _, id := range []string{origin, upstream} {
		if id == "" {
			continue
		}
		row, found := effective[id]
		if !found || row.Pricing.Mode != "tokens" {
			continue
		}
		if _, stored := ratio_setting.ConfiguredVideoModel(row.ID); stored {
			continue
		}
		if !ratio_setting.VideoCatalogApplies(group, row) {
			continue
		}
		row.Pricing = ratio_setting.VideoPricing{}
		spec, ok = row, true
		break
	}
	c.Set("request_video_capability", requestVideoCatalog{Spec: spec, Found: ok, Model: origin, Group: group, Upstream: upstream})
	return spec, ok
}
func VideoSpecVersion(s ratio_setting.VideoModelSpec) string {
	raw, _ := core.Marshal(s)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}
