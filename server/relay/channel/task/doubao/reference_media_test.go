package doubao

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestOfficialReferenceMediaHosting(t *testing.T) {
	mp4 := []byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'm', 'p', '4', '2', 0, 0, 0, 0, 'm', 'p', '4', '2', 'i', 's', 'o', 'm'}
	wav := make([]byte, 44+88200)
	copy(wav, "RIFF")
	binary.LittleEndian.PutUint32(wav[4:], uint32(len(wav)-8))
	copy(wav[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(wav[16:], 16)
	binary.LittleEndian.PutUint16(wav[20:], 1)
	binary.LittleEndian.PutUint16(wav[22:], 1)
	binary.LittleEndian.PutUint32(wav[24:], 44100)
	binary.LittleEndian.PutUint32(wav[28:], 88200)
	binary.LittleEndian.PutUint16(wav[32:], 2)
	binary.LittleEndian.PutUint16(wav[34:], 16)
	copy(wav[36:], "data")
	binary.LittleEndian.PutUint32(wav[40:], 88200)
	frame := make([]byte, 417)
	copy(frame, []byte{0xff, 0xfb, 0x90, 0x00})
	mp3 := bytes.Repeat(frame, 80)
	for _, tc := range []struct {
		kind, mime string
		data       []byte
	}{{"video", "video/mp4", mp4}, {"audio", "audio/wav", wav}, {"audio", "audio/mpeg", mp3}} {
		t.Run(tc.kind, func(t *testing.T) {
			for _, model := range []string{"seedance-2.5-official", "seedance-2.0-official2", "seedance-2.0-proxy", "seedance-2.0-self-developed", "seedance-2.0-fast", "seedance-2.0-mini", "unrelated-model"} {
				store := &referenceImageStore{}
				restore := service.SetManagedVideoObjectStoreForTest(store)
				value := "data:" + tc.mime + ";base64," + base64.StdEncoding.EncodeToString(tc.data)
				a := &TaskAdaptor{baseURL: "https://whatstoken.ai"}
				body := &requestPayload{Model: model}
				for i := 0; i < 2; i++ {
					item := ContentItem{Type: tc.kind + "_url", Role: "reference_" + tc.kind}
					if tc.kind == "video" {
						item.VideoURL = &MediaURL{URL: value}
					} else {
						item.AudioURL = &MediaURL{URL: value}
					}
					body.Content = append(body.Content, item)
				}
				err := a.hostOfficialReferenceImages(context.Background(), body)
				require.NoError(t, err)
				if model == "unrelated-model" {
					require.Zero(t, store.puts)
					for _, item := range body.Content {
						target := item.VideoURL
						if tc.kind == "audio" {
							target = item.AudioURL
						}
						require.Equal(t, value, target.URL)
						require.Equal(t, "reference_"+tc.kind, item.Role)
					}
				} else {
					require.Equal(t, 1, store.puts)
					require.Equal(t, tc.data, store.bytes)
					require.Equal(t, tc.mime, store.mime)
					require.Contains(t, store.key, "transient/video/")
					for _, item := range body.Content {
						target := item.VideoURL
						if tc.kind == "audio" {
							target = item.AudioURL
						}
						require.Equal(t, "https://media.example/o/signed-input", target.URL)
						require.Equal(t, "reference_"+tc.kind, item.Role)
					}
				}
				restore()
			}
		})
	}
}

func TestReferenceMediaRejectsInvalidBytesWithoutUpload(t *testing.T) {
	store := &referenceImageStore{}
	t.Cleanup(service.SetManagedVideoObjectStoreForTest(store))
	for _, tc := range []struct{ kind, value string }{{"video", "data:video/mp4;base64,PHNjcmlwdD4="}, {"audio", "data:audio/wav;base64,PHNjcmlwdD4="}, {"audio", "data:audio/wav;base64,invalid"}, {"video", "https://example.com/a.mp4"}, {"audio", "data:video/mp4;base64,AAAA"}} {
		_, err := service.HostVideoReferenceMedia(context.Background(), tc.value, tc.kind)
		require.Error(t, err)
	}
	require.Zero(t, store.puts)
}

type invalidReferenceSignatureStore struct {
	referenceImageStore
	ttl     time.Duration
	deletes int
}

func (s *invalidReferenceSignatureStore) SignedURL(_ context.Context, _ string, ttl time.Duration) (string, error) {
	s.ttl = ttl
	return "http://insecure.example/media", nil
}
func (s *invalidReferenceSignatureStore) Delete(context.Context, string) error {
	s.deletes++
	return nil
}

func TestReferenceMediaSigningFailureLeavesSharedObjectForLifecycle(t *testing.T) {
	store := &invalidReferenceSignatureStore{}
	t.Cleanup(service.SetManagedVideoObjectStoreForTest(store))
	mp4 := []byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'm', 'p', '4', '2', 0, 0, 0, 0, 'm', 'p', '4', '2', 'i', 's', 'o', 'm'}
	value := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(mp4)
	_, err := service.HostVideoReferenceMedia(context.Background(), value, "video")
	require.Error(t, err)
	require.Equal(t, 24*time.Hour, store.ttl)
	require.Zero(t, store.deletes, "a failed signer must not delete content another request can reuse")
}

func TestReferenceMediaCacheCannotBypassKind(t *testing.T) {
	store := &referenceImageStore{}
	t.Cleanup(service.SetManagedVideoObjectStoreForTest(store))
	mp4 := []byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'm', 'p', '4', '2', 0, 0, 0, 0, 'm', 'p', '4', '2', 'i', 's', 'o', 'm'}
	value := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(mp4)
	body := &requestPayload{Model: "seedance-2.5-official", Content: []ContentItem{{Type: "video_url", VideoURL: &MediaURL{URL: value}}, {Type: "audio_url", AudioURL: &MediaURL{URL: value}}}}
	err := (&TaskAdaptor{baseURL: "https://whatstoken.ai"}).hostOfficialReferenceImages(context.Background(), body)
	require.ErrorContains(t, err, "reference audio")
	require.Equal(t, value, body.Content[1].AudioURL.URL)
}
