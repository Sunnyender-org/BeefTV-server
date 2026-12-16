package tokenhub

import (
	"context"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/vod"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

// DispatchAdaptor keeps type 23 compatible with TokenHub while explicit VOD
// credentials select TC3 video tasks. Historical task projections use their
// persisted model, never today's channel configuration.
type DispatchAdaptor struct{ channel.TaskAdaptor }

func NewDispatchAdaptor() *DispatchAdaptor { return &DispatchAdaptor{TaskAdaptor: &TaskAdaptor{}} }

func (a *DispatchAdaptor) Init(info *relaycommon.RelayInfo) {
	if info == nil {
		return
	}
	if strings.HasPrefix(info.ApiKey, "vod|") {
		a.TaskAdaptor = &vod.TaskAdaptor{}
	} else if ratio_setting.IsTokenHubMagiRoute(constant.ChannelTypeTencent, info.ApiKey, info.UsingGroup, info.OriginModelName, info.UpstreamModelName) {
		a.TaskAdaptor = &MagiTaskAdaptor{}
	} else if ratio_setting.IsTokenHubPrevisRoute(constant.ChannelTypeTencent, info.ApiKey, info.UsingGroup, info.OriginModelName, info.UpstreamModelName) {
		a.TaskAdaptor = &PrevisTaskAdaptor{}
	} else {
		a.TaskAdaptor = &TaskAdaptor{}
	}
	a.TaskAdaptor.Init(info)
}

func (a *DispatchAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	if _, isVOD := a.TaskAdaptor.(*vod.TaskAdaptor); !isVOD {
		if info != nil && ratio_setting.IsTokenHubMagiRoute(constant.ChannelTypeTencent, info.ApiKey, info.UsingGroup, info.OriginModelName, info.UpstreamModelName) {
			if _, isMagi := a.TaskAdaptor.(*MagiTaskAdaptor); !isMagi {
				m := &MagiTaskAdaptor{}
				m.Init(info)
				a.TaskAdaptor = m
			}
		} else if info != nil && ratio_setting.IsTokenHubPrevisRoute(constant.ChannelTypeTencent, info.ApiKey, info.UsingGroup, info.OriginModelName, info.UpstreamModelName) {
			if _, isPrevis := a.TaskAdaptor.(*PrevisTaskAdaptor); !isPrevis {
				p := &PrevisTaskAdaptor{}
				p.Init(info)
				a.TaskAdaptor = p
			}
		}
	}
	return a.TaskAdaptor.ValidateRequestAndSetAction(c, info)
}

func bodyString(body map[string]any, key string) string {
	if body == nil {
		return ""
	}
	s, _ := body[key].(string)
	return s
}

func (a *DispatchAdaptor) FetchTaskWithContext(ctx context.Context, base, key string, body map[string]any, proxy string) (*http.Response, error) {
	if strings.HasPrefix(key, "vod|") {
		v := &vod.TaskAdaptor{}
		a.TaskAdaptor = v
		return v.FetchTaskWithContext(ctx, base, key, body, proxy)
	}
	if IsMagiModel(bodyString(body, "model"), bodyString(body, "origin_model")) {
		v := &MagiTaskAdaptor{}
		a.TaskAdaptor = v
		return v.FetchTaskWithContext(ctx, base, key, body, proxy)
	}
	if IsPrevisModel(bodyString(body, "model"), bodyString(body, "origin_model")) {
		v := &PrevisTaskAdaptor{}
		a.TaskAdaptor = v
		return v.FetchTaskWithContext(ctx, base, key, body, proxy)
	}
	v := &TaskAdaptor{}
	a.TaskAdaptor = v
	return v.FetchTaskWithContext(ctx, base, key, body, proxy)
}

func (a *DispatchAdaptor) FetchTask(base, key string, body map[string]any, proxy string) (*http.Response, error) {
	return a.FetchTaskWithContext(context.Background(), base, key, body, proxy)
}

func (a *DispatchAdaptor) ConvertToOpenAIVideo(task *model.Task) ([]byte, error) {
	upstreamLower := strings.ToLower(strings.TrimSpace(task.Properties.UpstreamModelName))
	if strings.HasPrefix(upstreamLower, "vod/") ||
		task.Properties.OriginModelName == ratio_setting.Wan3VideoModel ||
		constant.IsKlingV4VideoModel(task.Properties.OriginModelName) ||
		relaycommon.IsVODVegaUpstream(task.Properties.UpstreamModelName) {
		return (&vod.TaskAdaptor{}).ConvertToOpenAIVideo(task)
	}
	if IsMagiModel(task.Properties.OriginModelName, task.Properties.UpstreamModelName) {
		return (&MagiTaskAdaptor{}).ConvertToOpenAIVideo(task)
	}
	if IsPrevisModel(task.Properties.OriginModelName, task.Properties.UpstreamModelName) {
		return (&PrevisTaskAdaptor{}).ConvertToOpenAIVideo(task)
	}
	return (&TaskAdaptor{}).ConvertToOpenAIVideo(task)
}

func (a *DispatchAdaptor) EstimatePreConsumedQuota(c *gin.Context, info *relaycommon.RelayInfo) (int, error) {
	if estimator, ok := a.TaskAdaptor.(interface {
		EstimatePreConsumedQuota(*gin.Context, *relaycommon.RelayInfo) (int, error)
	}); ok {
		return estimator.EstimatePreConsumedQuota(c, info)
	}
	return info.PriceData.Quota, nil
}

func (a *DispatchAdaptor) AfterTaskSettled(task *model.Task) {
	if cleaner, ok := a.TaskAdaptor.(interface{ AfterTaskSettled(*model.Task) }); ok {
		cleaner.AfterTaskSettled(task)
	}
}
