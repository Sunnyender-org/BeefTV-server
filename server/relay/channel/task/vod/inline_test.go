package vod

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/png"
	"io"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

type inlineStore struct {
	service.ObjectStore
	data []byte
}

func (s *inlineStore) Put(_ context.Context, key string, reader io.Reader, mime string) (service.StoredObject, error) {
	data, err := io.ReadAll(reader)
	s.data = data
	return service.StoredObject{Key: key, SizeBytes: int64(len(data))}, err
}
func (s *inlineStore) SignedURL(context.Context, string, time.Duration) (string, error) {
	return "https://media.example/signed-reference", nil
}

func TestH3BeefTVInlineReferenceUsesExistingPrivateStore(t *testing.T) {
	vegaCatalog(t)
	var b bytes.Buffer
	require.NoError(t, png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 300, 300))))
	inline := "data:image/png;base64," + base64.StdEncoding.EncodeToString(b.Bytes())
	store := &inlineStore{}
	t.Cleanup(service.SetManagedVideoObjectStoreForTest(store))
	c, info, a := vegaContext(t, "minimax-h3", `"seconds":"5","resolution":"480p","first_frame_url":"`+inline+`","enable_safety_checker":true,"sync_mode":false,"prompt_expansion_mode":"balanced"`)
	require.NoError(t, helper.ModelMappedHelper(c, info, nil))
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	frozen, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	require.Empty(t, store.data, "building/funding must not upload")
	ready, err := a.prepareMaterials(c, info, frozen)
	require.NoError(t, err)
	var body map[string]any
	require.NoError(t, common.DecodeJson(ready, &body))
	file := body["FileInfos"].([]any)[0].(map[string]any)
	require.Equal(t, "https://media.example/signed-reference", file["Url"])
	require.Equal(t, "FirstFrame", file["Usage"])
	require.Equal(t, b.Bytes(), store.data)
}

func TestWanVODInlineReferenceUsesExistingPrivateStore(t *testing.T) {
	var b bytes.Buffer
	require.NoError(t, png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 300, 300))))
	inline := "data:image/png;base64," + base64.StdEncoding.EncodeToString(b.Bytes())
	store := &inlineStore{}
	t.Cleanup(service.SetManagedVideoObjectStoreForTest(store))
	c, info := wanContext(t, `{"model":"wan3.0-video","prompt":"cat","duration":5,"media":[{"type":"first_frame","url":"`+inline+`"}]}`)
	a := &TaskAdaptor{}
	a.Init(info)
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	frozen, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	require.Empty(t, store.data, "building/funding must not upload")
	ready, err := a.prepareMaterials(c, info, frozen)
	require.NoError(t, err)
	var body map[string]any
	require.NoError(t, common.DecodeJson(ready, &body))
	file := body["FileInfos"].([]any)[0].(map[string]any)
	require.Equal(t, "https://media.example/signed-reference", file["Url"])
	require.Equal(t, "FirstFrame", file["Usage"])
	require.Equal(t, "Image", file["Category"])
	require.Equal(t, b.Bytes(), store.data)
}
