package service

import (
	"context"
	"encoding/base64"
	"io"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"
)

func primaryCOSFixture(t *testing.T) *COSVideoStore {
	t.Helper()
	client := s3.NewFromConfig(aws.Config{Region: "ap-guangzhou", Credentials: credentials.NewStaticCredentialsProvider("test-id", "test-key", "")}, func(o *s3.Options) { o.BaseEndpoint = aws.String("https://cos.ap-guangzhou.myqcloud.com") })
	store := NewCOSVideoStoreWithClients(newFakeS3(), s3.NewPresignClient(client), "beeftv-video-1234567890")
	t.Cleanup(SetCOSVideoStoreForTest(store))
	return store
}

func TestCOSPrimaryTransferWithoutR2AndReadAfterDisable(t *testing.T) {
	setupVideoContentDB(t)
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "true")
	t.Setenv("COS_VIDEO_PRIMARY_ENABLED", "true")
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
	t.Setenv("SEEDANCE_DIRECT_DELIVERY_ENABLED", "true")
	t.Cleanup(SetManagedVideoObjectStoreForTest(nil))
	store := primaryCOSFixture(t)
	task := seedVideoContentTask(t, constant.ChannelTypeVertexAi, "https://vertex.example")
	task.Platform = model.DoubaoVideoTaskPlatform()
	require.NoError(t, model.DB.Model(task).Update("platform", task.Platform).Error)
	payload := "original-paid-video"
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &videoContentAdaptor{result: &relaycommon.TaskInfo{Status: model.TaskStatusSuccess, Url: "data:video/mp4;base64," + base64.StdEncoding.EncodeToString([]byte(payload))}}
	}
	require.NoError(t, model.EnsureVideoDelivery(model.DB, task))
	job, err := model.ClaimVideoDelivery(model.DB, time.Now().Unix())
	require.NoError(t, err)
	require.NotNil(t, job)
	require.True(t, common.IsCOSPrimaryVideoKey(job.ObjectKey))
	size, err := transferVideoJob(context.Background(), job)
	require.NoError(t, err)
	require.EqualValues(t, len(payload), size)
	require.NoError(t, model.CompleteVideoDelivery(model.DB, job, size))
	require.NoError(t, model.DB.First(task, task.ID).Error)
	require.NoError(t, model.DB.First(job, job.ID).Error)
	require.Empty(t, job.COSState, "primary object must not enqueue an R2 copy")
	require.Equal(t, "ready", job.State)
	require.Empty(t, DirectVideoDeliveryURL(context.Background(), task))
	// The stored location must survive configuration rollback.
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "false")
	response, err := OpenVideoTaskContent(context.Background(), task)
	require.NoError(t, err)
	got, err := io.ReadAll(response.Body)
	require.NoError(t, response.Body.Close())
	require.NoError(t, err)
	require.Equal(t, payload, string(got))
	archived, _, err := loadOnlineExperienceVideoBytes(context.Background(), task)
	require.NoError(t, err)
	require.Equal(t, got, archived)
	signed, err := COSVideoDeliveryURL(context.Background(), task)
	require.NoError(t, err)
	require.Contains(t, signed, ".cos.ap-guangzhou.myqcloud.com/")
	proxy, _, err := OpenManagedVideoProxy(context.Background(), job.ObjectKey)
	require.NoError(t, err)
	require.NoError(t, proxy.Close())
	require.NoError(t, DeleteManagedVideoObject(context.Background(), job.ObjectKey))
	_, err = store.Head(context.Background(), job.ObjectKey)
	require.Error(t, err)
}

func TestCOSPrimaryUploadTargetAndLegacyStorageRouting(t *testing.T) {
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "true")
	t.Setenv("COS_VIDEO_PRIMARY_ENABLED", "true")
	store := primaryCOSFixture(t)
	old := NewR2ObjectStoreWithAPI(newFakeS3(), ObjectStorageSettings{Bucket: "old-r2"})
	t.Cleanup(SetManagedVideoObjectStoreForTest(old))
	key, signed, err := PrepareManagedVideoUpload(context.Background())
	require.NoError(t, err)
	require.True(t, common.IsCOSPrimaryVideoKey(key))
	u, err := url.Parse(signed)
	require.NoError(t, err)
	require.Equal(t, "/"+key, u.Path)
	require.Contains(t, u.Host, ".cos.ap-guangzhou.myqcloud.com")
	legacyKey := "transient/video/v1/1234567890abcdef1234567890abcdef"
	_, err = old.Put(context.Background(), legacyKey, strings.NewReader("old-video"), "video/mp4")
	require.NoError(t, err)
	_, err = ValidateManagedVideoObject(context.Background(), legacyKey)
	require.NoError(t, err)
	selected, err := managedVideoDataStore(key)
	require.NoError(t, err)
	require.Same(t, store, selected)
	selected, err = managedVideoDataStore(legacyKey)
	require.NoError(t, err)
	require.Same(t, old, selected)
	require.NoError(t, DeleteManagedVideoObject(context.Background(), legacyKey))
}

func TestCOSPrimaryFinalizeAcceptsGenericVideoMetadata(t *testing.T) {
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "true")
	t.Setenv("COS_VIDEO_PRIMARY_ENABLED", "true")
	t.Cleanup(SetManagedVideoObjectStoreForTest(nil))
	store := primaryCOSFixture(t)
	for _, mime := range []string{"", "application/octet-stream", "video/mp4", "text/html"} {
		t.Run(mime, func(t *testing.T) {
			key, _, err := PrepareManagedVideoUpload(context.Background())
			require.NoError(t, err)
			_, err = store.Put(context.Background(), key, strings.NewReader("original-mp4"), mime)
			require.NoError(t, err)
			task := &model.Task{TaskID: "original", Status: model.TaskStatusSuccess, PrivateData: model.TaskPrivateData{ResultObjectKey: key}}
			result := &relaycommon.TaskInfo{Status: string(model.TaskStatusSuccess)}
			err = FinalizeManagedVideoTask(context.Background(), task, result)
			if mime == "text/html" {
				require.Error(t, err)
				_, err = COSVideoDeliveryURL(context.Background(), task)
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			signed, err := COSVideoDeliveryURL(context.Background(), task)
			require.NoError(t, err)
			u, err := url.Parse(signed)
			require.NoError(t, err)
			require.Equal(t, "video/mp4", u.Query().Get("response-content-type"))
		})
	}
}
