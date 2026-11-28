package vod

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

type wandMediaStore struct{ content map[string][]byte }

func (s *wandMediaStore) Put(_ context.Context, key string, reader io.Reader, _ string) (service.StoredObject, error) {
	data, err := io.ReadAll(reader)
	s.content[key] = data
	return service.StoredObject{Key: key, SizeBytes: int64(len(data))}, err
}
func (s *wandMediaStore) Get(context.Context, string) (io.ReadCloser, service.ObjectMeta, error) {
	return nil, service.ObjectMeta{}, fmt.Errorf("unused")
}
func (s *wandMediaStore) Delete(context.Context, string) error { return nil }
func (s *wandMediaStore) SignedURL(_ context.Context, key string, _ time.Duration) (string, error) {
	return "https://storage.example/" + key, nil
}

func TestMaterialsHostEveryInlineCategoryBeforeSinglePaidCreate(t *testing.T) {
	service.InitHttpClient()
	video, audio := wandInlineReferences(t)
	for _, name := range []string{"seedance-2.0", "minimax-h3"} {
		t.Run(name, func(t *testing.T) {
			store := &wandMediaStore{content: map[string][]byte{}}
			t.Cleanup(service.SetManagedVideoObjectStoreForTest(store))
			creates, registrations := 0, []string{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				require.NoError(t, common.DecodeJson(r.Body, &body))
				switch r.Header.Get("X-TC-Action") {
				case "CreateAigcMaterial":
					category := body["AssetType"].(string)
					registrations = append(registrations, category)
					require.Equal(t, "Video", category)
					require.True(t, strings.HasPrefix(body["FileInfo"].(map[string]any)["Url"].(string), "https://storage.example/"))
					_, _ = io.WriteString(w, `{"Response":{"TaskId":"material-video"}}`)
				case "DescribeTaskDetail":
					_, _ = io.WriteString(w, `{"Response":{"CreateAigcMaterialTask":{"TaskId":"material-video","Status":"FINISH","Output":{"AssetId":"asset-video"}}}}`)
				case "CreateAigcVideoTask":
					creates++
					files := body["FileInfos"].([]any)
					require.Len(t, files, 2)
					for i, category := range []string{"Video", "Audio"} {
						file := files[i].(map[string]any)
						require.Equal(t, category, file["Category"])
						require.Equal(t, "Reference", file["Usage"])
						u := file["Url"].(string)
						require.NotContains(t, u, "data:")
						if name == "seedance-2.0" && category == "Video" {
							require.Equal(t, "asset://asset-video", u)
						} else {
							require.True(t, strings.HasPrefix(u, "https://storage.example/"))
						}
					}
					_, _ = io.WriteString(w, `{"Response":{"TaskId":"paid-original"}}`)
				default:
					t.Fatal("unexpected action")
				}
			}))
			defer server.Close()
			c, info, a := vegaContext(t, name, `"duration":5`)
			info.UpstreamModelName = rc.WandVideoMapping(name)
			a.baseURL = server.URL
			wire, err := common.Marshal(map[string]any{"FileInfos": []map[string]string{{"Type": "Url", "Category": "Video", "Usage": "Reference", "Url": video}, {"Type": "Url", "Category": "Audio", "Usage": "Reference", "Url": audio}}})
			require.NoError(t, err)
			response, err := a.DoRequest(c, info, bytes.NewReader(wire))
			require.NoError(t, err)
			response.Body.Close()
			require.Equal(t, 1, creates)
			require.Len(t, store.content, 2)
			for _, source := range []string{video, audio} {
				_, encoded, _ := strings.Cut(source, ",")
				want, err := base64.StdEncoding.DecodeString(encoded)
				require.NoError(t, err)
				found := false
				for _, data := range store.content {
					found = found || bytes.Equal(want, data)
				}
				require.True(t, found, "hosted input bytes must remain identical")
			}
			if name == "seedance-2.0" {
				require.Equal(t, []string{"Video"}, registrations)
			} else {
				require.Empty(t, registrations)
			}
		})
	}
}
