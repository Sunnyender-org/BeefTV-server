package service

import (
	"context"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

const DirectVideoDeliveryHeader = "X-Beeftv-Video-Delivery"

// DirectVideoDeliveryURL exposes a public media URL from the original task.
// The archive and billing remain independent; failed downloads use owned backup.
func DirectVideoDeliveryURL(ctx context.Context, task *model.Task) string {
	if common.COSPrimaryVideoEnabled() || !common.GetEnvOrDefaultBool("SEEDANCE_DIRECT_DELIVERY_ENABLED", false) || task == nil ||
		!model.IsVideoTaskPlatform(task.Platform) ||
		task.Status != model.TaskStatusSuccess || (task.PrivateData.BillingState != "" && task.PrivateData.BillingState != model.TaskBillingSettled) ||
		task.ResultHidden() || task.PrivateData.ExternalVideoOutput {
		return ""
	}
	now := time.Now()
	raw := task.DirectVideoSource()
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" ||
		(u.Port() != "" && u.Port() != "443") ||
		u.Fragment != "" || u.Path == "" || u.Path == "/" ||
		strings.Contains(u.Hostname(), "..") {
		return ""
	}
	// Recognize TOS's explicit signature deadline when supplied. We cannot renew
	// its signature; an expired or malformed one must use the owned backup.
	query := make(url.Values)
	for key, values := range u.Query() {
		key = strings.ToLower(key)
		query[key] = append(query[key], values...)
	}
	_, hasDate := query["x-tos-date"]
	_, hasExpires := query["x-tos-expires"]
	if hasDate || hasExpires {
		stamp, expires := query.Get("x-tos-date"), query.Get("x-tos-expires")
		created, err := time.Parse("20060102T150405Z", stamp)
		seconds, parseErr := strconv.ParseInt(expires, 10, 64)
		if len(query["x-tos-date"]) != 1 || len(query["x-tos-expires"]) != 1 ||
			err != nil || parseErr != nil || seconds <= 0 || seconds > 7*24*60*60 ||
			!now.Before(created.Add(time.Duration(seconds)*time.Second)) {
			return ""
		}
	}
	// The source comes from the persisted provider response, not the caller.
	// Check public addresses without a vendor/domain list or fetching media on
	// the API server. Clients still validate and pin DNS again when connecting.
	lookupCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	addresses, err := net.DefaultResolver.LookupIPAddr(lookupCtx, u.Hostname())
	if err != nil || len(addresses) == 0 || lookupCtx.Err() != nil {
		return ""
	}
	publicOnly := common.SSRFProtection{}
	for _, address := range addresses {
		v4 := address.IP.To4()
		// The shared policy covers private/link-local ranges. Shared-address
		// (CGNAT) and "this network" IPv4 ranges are not public media targets.
		if !address.IP.IsGlobalUnicast() || !publicOnly.IsIPAccessAllowed(address.IP) ||
			(v4 != nil && (v4[0] == 0 || (v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127))) {
			return ""
		}
	}
	return raw
}

// ApplyDirectVideoDeliveryResponse is called only for clients that opted into
// automatic backup retrieval. Other clients keep the archive-ready response.
func ApplyDirectVideoDeliveryResponse(ctx context.Context, body []byte, task *model.Task) ([]byte, error) {
	directURL := DirectVideoDeliveryURL(ctx, task)
	if directURL == "" {
		return body, nil
	}
	return setVideoDeliveryResult(body, task, directURL, dto.VideoStatusCompleted)
}
