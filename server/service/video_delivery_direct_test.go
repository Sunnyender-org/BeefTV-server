package service

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func directDeliveryTask(t *testing.T, source string) *model.Task {
	t.Helper()
	data, err := common.Marshal(map[string]any{"content": map[string]any{"video_url": source}})
	require.NoError(t, err)
	return &model.Task{TaskID: "original-paid-task", SiteMarket: "enterprise", Status: model.TaskStatusSuccess,
		Platform: model.DoubaoVideoTaskPlatform(), FinishTime: time.Now().Unix(), Data: data,
		Properties:  model.Properties{OriginModelName: "seedance-2.0-mini"},
		PrivateData: model.TaskPrivateData{VideoDeliveryState: "pending", BillingState: model.TaskBillingSettled}}
}

func TestDirectVideoDeliveryDoesNotWaitForArchiveOrMutatePaidTask(t *testing.T) {
	t.Setenv("SEEDANCE_DIRECT_DELIVERY_ENABLED", "true")
	downloadTestDNS(t, func(int32) [4]byte { return [4]byte{203, 0, 113, 8} })
	source := "https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/result/video.mp4"
	task := directDeliveryTask(t, source)
	for _, state := range []string{"pending", "ready", "failed"} {
		task.PrivateData.VideoDeliveryState = state
		before := *task
		require.Equal(t, source, DirectVideoDeliveryURL(context.Background(), task))
		require.Equal(t, before, *task)
	}
	t.Setenv("SEEDANCE_DIRECT_DELIVERY_ENABLED", "false")
	require.Empty(t, DirectVideoDeliveryURL(context.Background(), task), "rollback must preserve the original archive route")
}

func TestDirectVideoDeliveryAcceptsPublicHostsWithoutVendorAllowlist(t *testing.T) {
	t.Setenv("SEEDANCE_DIRECT_DELIVERY_ENABLED", "true")
	downloadTestDNS(t, func(int32) [4]byte { return [4]byte{203, 0, 113, 8} })
	for _, source := range []string{
		"https://bucket.tos-cn-beijing.volces.com/video.mp4",
		"https://cdn.provider.example/result/video.mp4?signature=opaque",
		"https://bucket.cos.ap-guangzhou.myqcloud.com/video.mp4",
		"https://cdn.provider.example:443/video.mp4",
		"https://203.0.113.8/video.mp4",
		"https://[2001:db8::8]/video.mp4",
	} {
		require.Equal(t, source, DirectVideoDeliveryURL(context.Background(), directDeliveryTask(t, source)))
	}
}

func TestDirectVideoDeliveryRejectsPrivateOrExpiredSources(t *testing.T) {
	t.Setenv("SEEDANCE_DIRECT_DELIVERY_ENABLED", "true")
	downloadTestDNS(t, func(int32) [4]byte { return [4]byte{203, 0, 113, 8} })
	base := "https://bucket.tos-cn-beijing.volces.com/video.mp4"
	for _, source := range []string{
		"http://bucket.tos-cn-beijing.volces.com/video.mp4", "https://127.0.0.1/video.mp4",
		"https://10.0.0.1/video.mp4", "https://172.16.0.1/video.mp4", "https://192.168.0.1/video.mp4",
		"https://169.254.169.254/video.mp4", "https://0.0.0.0/video.mp4",
		"https://0.1.2.3/video.mp4", "https://100.64.0.1/video.mp4", "https://100.127.255.254/video.mp4",
		"https://[::1]/video.mp4", "https://[fd00::1]/video.mp4", "https://[fe80::1]/video.mp4",
		"https://[::]/video.mp4", "https://[::ffff:127.0.0.1]/video.mp4",
		"https://user:secret@bucket.tos-cn-beijing.volces.com/video.mp4",
		"https://cdn.provider.example:8443/video.mp4", base + "#fragment",
		"https:///video.mp4", "https://cdn.provider.example/",
		"https://bucket..tos-cn-beijing.volces.com/video.mp4",
		base + "?X-Tos-Date=20200101T000000Z&X-Tos-Expires=60",
		base + "?X-Tos-Date=invalid&X-Tos-Expires=60",
		base + "?X-Tos-Expires=60",
		base + "?X-Tos-Date=&X-Tos-Expires=",
		base + "?X-Tos-Date=" + time.Now().UTC().Format("20060102T150405Z") + "&X-Tos-Expires=60&x-tos-expires=600",
	} {
		require.Empty(t, DirectVideoDeliveryURL(context.Background(), directDeliveryTask(t, source)), source)
	}
	signed := base + "?X-Tos-Date=" + time.Now().UTC().Format("20060102T150405Z") + "&X-Tos-Expires=60&X-Tos-Signature=test"
	require.Equal(t, signed, DirectVideoDeliveryURL(context.Background(), directDeliveryTask(t, signed)))
}

func TestDirectVideoDeliveryRejectsDNSPrivateAnswersAndCancelledLookups(t *testing.T) {
	t.Setenv("SEEDANCE_DIRECT_DELIVERY_ENABLED", "true")
	for _, ip := range [][4]byte{{127, 0, 0, 1}, {10, 0, 0, 1}, {169, 254, 169, 254}} {
		t.Run(net.IP(ip[:]).String(), func(t *testing.T) {
			downloadTestDNS(t, func(int32) [4]byte { return ip })
			require.Empty(t, DirectVideoDeliveryURL(context.Background(), directDeliveryTask(t, "https://cdn.provider.example/video.mp4")))
		})
	}
	t.Run("mixed public and private answers", func(t *testing.T) {
		downloadTestDNS(t, func(int32) [4]byte { return [4]byte{203, 0, 113, 8} }, [4]byte{169, 254, 169, 254})
		require.Empty(t, DirectVideoDeliveryURL(context.Background(), directDeliveryTask(t, "https://cdn.provider.example/video.mp4")))
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.Empty(t, DirectVideoDeliveryURL(ctx, directDeliveryTask(t, "https://203.0.113.8/video.mp4")))
}

func TestDirectVideoDeliveryBoundsSlowDNSWithoutBlockingArchiveRoute(t *testing.T) {
	// Keep resolver fixtures sequential, like downloadTestDNS. Cleanup restores
	// the resolver before Go resumes this package's parallel top-level tests.
	t.Setenv("SEEDANCE_DIRECT_DELIVERY_ENABLED", "true")
	oldResolver := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	t.Cleanup(func() { net.DefaultResolver = oldResolver })
	start := time.Now()
	legacy := []byte(`{"status":"in_progress","metadata":{"delivery_status":"pending"}}`)
	body, err := ApplyDirectVideoDeliveryResponse(context.Background(), legacy, directDeliveryTask(t, "https://slow.provider.example/video.mp4"))
	require.NoError(t, err)
	require.Equal(t, legacy, body)
	require.Less(t, time.Since(start), 3*time.Second)
}

func TestDirectVideoDeliveryIsIndependentOfModelMarketAndAge(t *testing.T) {
	t.Setenv("SEEDANCE_DIRECT_DELIVERY_ENABLED", "true")
	downloadTestDNS(t, func(int32) [4]byte { return [4]byte{203, 0, 113, 8} })
	source := "https://cdn.provider.example/original.mp4"
	for _, platform := range []string{"1", "54", "24", "45", "48", "50", "53", "55", "56", "58", "72", "future-video-provider"} {
		task := directDeliveryTask(t, source)
		task.Platform = constant.TaskPlatform(platform)
		task.SiteMarket = "global"
		task.Properties.OriginModelName = "arbitrary-video-model"
		task.FinishTime = 1
		task.PrivateData.ResultURL = source
		require.Equal(t, source, DirectVideoDeliveryURL(context.Background(), task))
	}
}

func TestDirectVideoDeliveryRejectsUnavailableResults(t *testing.T) {
	t.Setenv("SEEDANCE_DIRECT_DELIVERY_ENABLED", "true")
	source := "https://cdn.provider.example/original.mp4"
	for _, change := range []func(*model.Task){
		func(task *model.Task) { task.Status = model.TaskStatusInProgress },
		func(task *model.Task) { task.Properties.Deleted = true },
		func(task *model.Task) { task.PrivateData.ExternalVideoOutput = true },
		func(task *model.Task) { task.PrivateData.BillingState = model.TaskBillingRefunded },
		func(task *model.Task) { task.Platform = constant.TaskPlatformSuno },
		func(task *model.Task) { task.Data = nil },
		func(task *model.Task) {
			task.PrivateData.Key = "server-secret"
			task.PrivateData.ResultURL = source + "?key=server-secret"
		},
	} {
		task := directDeliveryTask(t, source)
		change(task)
		require.Empty(t, DirectVideoDeliveryURL(context.Background(), task))
	}
	require.Empty(t, DirectVideoDeliveryURL(context.Background(), nil))
}
