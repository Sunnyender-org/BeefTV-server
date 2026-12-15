package service

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

type mediaMockSyncStore struct {
	*mockCloudSyncBlobStore
	subMu    sync.Mutex
	contents map[string][]byte
}

func newMediaMockSyncStore() *mediaMockSyncStore {
	return &mediaMockSyncStore{
		mockCloudSyncBlobStore: newMockCloudSyncBlobStore(),
		contents:               make(map[string][]byte),
	}
}

func (m *mediaMockSyncStore) SetSubtitle(objectKey, text string) {
	clean := strings.TrimPrefix(strings.TrimSpace(objectKey), "/")
	data := []byte(text)
	m.SetObject(clean, int64(len(data)))
	m.subMu.Lock()
	m.contents[clean] = data
	m.subMu.Unlock()
}

func (m *mediaMockSyncStore) ReadObject(_ context.Context, objectKey string) ([]byte, error) {
	clean := strings.TrimPrefix(strings.TrimSpace(objectKey), "/")
	m.subMu.Lock()
	data, ok := m.contents[clean]
	m.subMu.Unlock()
	if !ok {
		return nil, fmt.Errorf("subtitle object not found: %s", clean)
	}
	copied := make([]byte, len(data))
	copy(copied, data)
	return copied, nil
}

func seedBeefTVMediaMPSChannelForTest(t *testing.T, channelID int, endpoint string) {
	t.Helper()
	ep := strings.TrimSpace(endpoint)
	ch := &model.Channel{
		Id:      channelID,
		Type:    constant.ChannelTypeTencent,
		Status:  common.ChannelStatusEnabled,
		Name:    fmt.Sprintf("tencent-mps-test-%d", channelID),
		BaseURL: &ep,
		Key:     "mps|ap-guangzhou|sync-bucket-1250000000|AKIDTEST123456|SKTEST123456",
		Group:   EnterpriseUserGroup,
		Models:  "tencent-mps-media",
	}
	require.NoError(t, model.DB.Create(ch).Error)
}
