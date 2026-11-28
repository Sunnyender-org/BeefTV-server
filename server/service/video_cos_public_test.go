package service

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestCOSPublicResultBypassesR2AndProviderQuery(t *testing.T) {
	setupVideoContentDB(t)
	t.Cleanup(SetManagedVideoObjectStoreForTest(nil))
	store := primaryCOSFixture(t)
	key := common.COSPrimaryVideoPrefix + strings.Repeat("1", 32)
	configureCOSControlTest(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.Contains(t, string(body), "https://source.example/original.mp4")
		fake := store.api.(*fakeS3)
		fake.mu.Lock()
		fake.objects[key] = memoryStoredObject{Body: []byte("public-original-video"), ContentType: "video/mp4"}
		fake.metadata[key] = map[string]string{"expected-bytes": "21"}
		fake.mu.Unlock()
		_, _ = io.WriteString(w, `{"size":21}`)
	})
	task := seedVideoContentTask(t, constant.ChannelTypeVertexAi, "https://provider.example")
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		t.Fatal("public download must not query provider")
		return nil
	}
	job := &model.VideoDelivery{TaskID: task.ID, SourceURL: "https://source.example/original.mp4", ObjectKey: key, Deadline: time.Now().Unix() + 60}
	size, err := transferVideoJob(context.Background(), job)
	require.NoError(t, err)
	require.EqualValues(t, len("public-original-video"), size)
	reader, _, err := store.Get(context.Background(), job.ObjectKey)
	require.NoError(t, err)
	got, err := io.ReadAll(reader)
	require.NoError(t, reader.Close())
	require.NoError(t, err)
	require.Equal(t, "public-original-video", string(got))
}
