package controller

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type cosControllerAPI struct {
	signs            int
	headErr, signErr error
}

func (*cosControllerAPI) PutObject(context.Context, *s3.PutObjectInput, ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	return &s3.PutObjectOutput{}, nil
}
func (s *cosControllerAPI) HeadObject(context.Context, *s3.HeadObjectInput, ...func(*s3.Options)) (*s3.HeadObjectOutput, error) {
	if s.headErr != nil {
		return nil, s.headErr
	}
	return &s3.HeadObjectOutput{ContentLength: aws.Int64(12), ContentType: aws.String("video/mp4")}, nil
}
func (*cosControllerAPI) DeleteObject(context.Context, *s3.DeleteObjectInput, ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	return &s3.DeleteObjectOutput{}, nil
}
func (s *cosControllerAPI) PresignGetObject(context.Context, *s3.GetObjectInput, ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error) {
	s.signs++
	if s.signErr != nil {
		return nil, s.signErr
	}
	return &v4.PresignedHTTPRequest{URL: "https://beeftv-video-1234567890.cos.ap-guangzhou.myqcloud.com/video?signature=test"}, nil
}

func TestVideoProxyCOSPendingReadyAndOwnerIsolation(t *testing.T) {
	setupArtifactControllerTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoDelivery{}))
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "true")
	store := &cosControllerAPI{}
	t.Cleanup(service.SetCOSVideoStoreForTest(service.NewCOSVideoStoreWithClients(store, store, "beeftv-video-1234567890")))
	task := model.Task{TaskID: "cos-original", SiteMarket: "enterprise", UserId: 1, Quota: 123,
		Platform: model.DoubaoVideoTaskPlatform(), Status: model.TaskStatusSuccess,
		PrivateData: model.TaskPrivateData{TokenId: 7, WalletMarket: "enterprise", BillingState: model.TaskBillingSettled, ResultObjectKey: "transient/video/v1/1234567890abcdef1234567890abcdef", VideoDeliveryState: "ready"}}
	require.NoError(t, model.DB.Create(&task).Error)
	base := &managedVideoProxyStore{InMemoryObjectStore: service.NewInMemoryObjectStore()}
	_, err := base.Put(context.Background(), task.PrivateData.ResultObjectKey, strings.NewReader("original-mp4"), "video/mp4")
	require.NoError(t, err)
	t.Cleanup(service.SetManagedVideoObjectStoreForTest(base))
	job := model.VideoDelivery{TaskID: task.ID, ObjectKey: task.PrivateData.ResultObjectKey, State: "ready", Bytes: 12}
	require.NoError(t, model.DB.Create(&job).Error)
	request := func(userID int) (int, http.Header) {
		c, rec := newAuthenticatedContext(t, http.MethodGet, "/v1/videos/cos-original/content", nil, userID)
		c.Request.Host = "enterprise.beefapi.com"
		c.Set("token_id", 7)
		c.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
		VideoProxy(c)
		return rec.Code, rec.Header()
	}
	status, _ := request(2)
	require.Equal(t, http.StatusNotFound, status)
	require.Zero(t, store.signs)
	require.NoError(t, model.DB.First(&job, job.ID).Error)
	require.Empty(t, job.COSState, "unauthorized request must not enqueue a copy")
	status, header := request(1)
	require.Equal(t, http.StatusFound, status)
	require.Contains(t, header.Get("Location"), "images.example.invalid")
	require.Empty(t, header.Get("Retry-After"))
	require.NoError(t, model.DB.Model(&job).Updates(map[string]any{"cos_state": "ready"}).Error)
	status, header = request(1)
	require.Equal(t, http.StatusFound, status)
	require.Contains(t, header.Get("Location"), ".cos.ap-guangzhou.myqcloud.com/")
	require.Equal(t, "no-store", header.Get("Cache-Control"))
	require.Equal(t, 1, store.signs)
	var original model.Task
	require.NoError(t, model.DB.First(&original, task.ID).Error)
	require.Equal(t, task.PrivateData, original.PrivateData)
	require.Equal(t, 123, original.Quota)
	for _, tc := range []struct {
		name             string
		headErr, signErr error
		state            string
	}{
		{name: "missing", headErr: &types.NoSuchKey{}, state: "pending"},
		{name: "head failure", headErr: errors.New("temporary connection failure"), state: "ready"},
		{name: "sign failure", signErr: errors.New("signing unavailable"), state: "ready"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, model.DB.Model(&job).Updates(map[string]any{"cos_state": "ready"}).Error)
			store.headErr, store.signErr = tc.headErr, tc.signErr
			status, header := request(1)
			require.Equal(t, http.StatusFound, status)
			require.Contains(t, header.Get("Location"), "images.example.invalid")
			require.NoError(t, model.DB.First(&job, job.ID).Error)
			require.Equal(t, tc.state, job.COSState)
		})
	}
	store.headErr, store.signErr = nil, nil
	require.NoError(t, model.DB.Model(&job).Updates(map[string]any{"cos_state": "pending", "deadline": time.Now().Unix() - 1}).Error)
	status, header = request(1)
	require.Equal(t, http.StatusFound, status)
	require.Contains(t, header.Get("Location"), "images.example.invalid")
	require.NoError(t, model.DB.First(&job, job.ID).Error)
	require.Equal(t, "failed", job.COSState)
	require.NoError(t, model.DB.Delete(&job).Error)
	status, header = request(1)
	require.Equal(t, http.StatusFound, status, "managed results without this outbox remain readable")
	require.Contains(t, header.Get("Location"), "images.example.invalid")
}

type genericCOSVideoAPI struct{ cosControllerAPI }

func (*genericCOSVideoAPI) HeadObject(context.Context, *s3.HeadObjectInput, ...func(*s3.Options)) (*s3.HeadObjectOutput, error) {
	return &s3.HeadObjectOutput{ContentLength: aws.Int64(12), ContentType: aws.String("application/octet-stream")}, nil
}
func TestVideoProxyCOSPrimaryGenericMetadataRedirectsWithoutR2(t *testing.T) {
	setupArtifactControllerTestDB(t)
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "true")
	t.Setenv("COS_VIDEO_PRIMARY_ENABLED", "true")
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "false")
	t.Cleanup(service.SetManagedVideoObjectStoreForTest(nil))
	store := &genericCOSVideoAPI{}
	t.Cleanup(service.SetCOSVideoStoreForTest(service.NewCOSVideoStoreWithClients(store, store, "beeftv-video-1234567890")))
	task := model.Task{TaskID: "cos-primary-generic", SiteMarket: "enterprise", UserId: 1, Platform: model.DoubaoVideoTaskPlatform(), Status: model.TaskStatusSuccess, PrivateData: model.TaskPrivateData{TokenId: 7, WalletMarket: "enterprise", ResultObjectKey: "transient/video/v1/cos/1234567890abcdef1234567890abcdef", VideoDeliveryState: "ready"}}
	require.NoError(t, model.DB.Create(&task).Error)
	c, rec := newAuthenticatedContext(t, http.MethodGet, "/v1/videos/"+task.TaskID+"/content", nil, 1)
	c.Request.Host = "enterprise.beefapi.com"
	c.Set("token_id", 7)
	c.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
	VideoProxy(c)
	require.Equal(t, http.StatusFound, rec.Code)
	require.Contains(t, rec.Header().Get("Location"), ".cos.ap-guangzhou.myqcloud.com/")
}
