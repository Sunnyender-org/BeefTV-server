package service

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"
)

func TestCOSVideoCopyAndSignedDefaultDomain(t *testing.T) {
	ctx := context.Background()
	key, err := BuildOpaqueObjectKey(ObjectKindTransientVideo, []byte("1234567890abcdef"))
	require.NoError(t, err)
	ring, err := NewDeliveryKeyringForTest([]byte(strings.Repeat("K", 32)), nil)
	require.NoError(t, err)
	source := NewR2ObjectStoreWithAPI(newFakeS3(), ObjectStorageSettings{Bucket: "original", Keyring: ring, DeliveryBaseURL: "https://images.example"})
	t.Cleanup(SetManagedVideoObjectStoreForTest(source))
	_, err = source.Put(ctx, key, strings.NewReader("original-video-bytes"), "video/mp4")
	require.NoError(t, err)
	destination := newFakeS3()
	client := s3.NewFromConfig(aws.Config{Region: "ap-guangzhou", Credentials: credentials.NewStaticCredentialsProvider("test-id", "test-key", "")}, func(o *s3.Options) {
		o.BaseEndpoint = aws.String("https://cos.ap-guangzhou.myqcloud.com")
	})
	store := NewCOSVideoStoreWithClients(destination, s3.NewPresignClient(client), "beeftv-video-1234567890")
	configureCOSControlTest(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var input struct {
			SourceURL string `json:"source_url"`
		}
		require.NoError(t, common.Unmarshal(body, &input))
		require.True(t, strings.HasPrefix(input.SourceURL, "https://images.example/o/"))
		destination.mu.Lock()
		destination.objects[key] = memoryStoredObject{Body: []byte("original-video-bytes"), ContentType: "video/mp4"}
		destination.metadata[key] = map[string]string{"expected-bytes": "20"}
		destination.mu.Unlock()
		_, _ = io.WriteString(w, `{"size":20}`)
	})
	require.NoError(t, store.CopyFromManagedR2(ctx, key))
	reader, meta, err := NewR2ObjectStoreWithAPI(destination, ObjectStorageSettings{Bucket: "beeftv-video-1234567890"}).Get(ctx, key)
	require.NoError(t, err)
	require.EqualValues(t, len("original-video-bytes"), meta.SizeBytes)
	require.NoError(t, reader.Close())
	value, err := store.SignedURL(ctx, key, managedVideoReadTTL)
	require.NoError(t, err)
	u, err := url.Parse(value)
	require.NoError(t, err)
	require.Equal(t, "https", u.Scheme)
	require.Equal(t, "beeftv-video-1234567890.cos.ap-guangzhou.myqcloud.com", u.Host)
	require.Equal(t, "900", u.Query().Get("X-Amz-Expires"))
	require.Equal(t, "attachment", u.Query().Get("response-content-disposition"))
	require.Contains(t, u.Query().Get("X-Amz-SignedHeaders"), "host")
	require.NoError(t, store.Delete(ctx, key))
	_, err = store.Head(ctx, key)
	require.Error(t, err)
}

func TestCOSVideoConfigurationUsesRestrictedFilesAndSupportsRollback(t *testing.T) {
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "true")
	t.Setenv("COS_VIDEO_BUCKET", "beeftv-video-1234567890")
	t.Setenv("COS_VIDEO_REGION", "ap-guangzhou")
	t.Cleanup(SetManagedVideoObjectStoreForTest(NewR2ObjectStoreWithAPI(newFakeS3(), ObjectStorageSettings{Bucket: "source"})))
	t.Cleanup(SetCOSVideoStoreForTest(nil))
	for _, name := range []string{"COS_SECRET_ID", "COS_SECRET_KEY", "COS_SECRET_ID_FILE", "COS_SECRET_KEY_FILE"} {
		t.Setenv(name, "")
	}
	require.Error(t, initCOSVideoStore(context.Background()))
	dir := t.TempDir()
	for name, value := range map[string]string{"COS_SECRET_ID": strings.Repeat("i", 36), "COS_SECRET_KEY": strings.Repeat("k", 32)} {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte(value), 0600))
		t.Setenv(name+"_FILE", path)
	}
	require.NoError(t, initCOSVideoStore(context.Background()))
	require.NotNil(t, cosVideoStore)
	require.NotNil(t, cosVideoStore.acceleratePutPresigner)
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "false")
	require.NoError(t, initCOSVideoStore(context.Background()))
	require.NotNil(t, cosVideoStore, "rollback retains cleanup access")
	t.Setenv("COS_SECRET_KEY", "plaintext-secret")
	err := initCOSVideoStore(context.Background())
	require.Error(t, err)
	require.NotContains(t, err.Error(), "plaintext-secret")
}

func TestCOSVideoDeliveryPendingAndRollbackKeepOriginalURL(t *testing.T) {
	db := setupOnlineExperienceVideoSubmitDB(t)
	previous := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = previous })
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "true")
	t.Cleanup(SetCOSVideoStoreForTest(NewCOSVideoStoreWithClients(newFakeS3(), nil, "bucket")))
	task := model.Task{SiteMarket: "enterprise", Status: model.TaskStatusSuccess, PrivateData: model.TaskPrivateData{WalletMarket: "enterprise", ResultObjectKey: "original-key"}}
	require.NoError(t, db.Create(&task).Error)
	require.NoError(t, db.AutoMigrate(&model.VideoDelivery{}))
	require.NoError(t, db.Create(&model.VideoDelivery{TaskID: task.ID, State: "ready", ObjectKey: "original-key"}).Error)
	value, err := COSVideoDeliveryURL(context.Background(), &task)
	require.NoError(t, err)
	require.Empty(t, value)
	t.Setenv("COS_VIDEO_DELIVERY_ENABLED", "false")
	value, err = COSVideoDeliveryURL(context.Background(), &task)
	require.NoError(t, err)
	require.Empty(t, value)
	var got model.Task
	require.NoError(t, db.First(&got, task.ID).Error)
	require.Equal(t, "original-key", got.PrivateData.ResultObjectKey)
}
