package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"
)

// Cloud writes are simulated by changing the fake object's map directly. Any
// SDK media read or write by the API is a failure, including spool fallbacks.
type upscaleTransferS3 struct {
	*fakeS3
	gets, puts atomic.Int32
}

func (s *upscaleTransferS3) GetObject(context.Context, *s3.GetObjectInput, ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	s.gets.Add(1)
	return nil, errors.New("API media GET forbidden")
}

func (s *upscaleTransferS3) PutObject(context.Context, *s3.PutObjectInput, ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	s.puts.Add(1)
	return nil, errors.New("API media PUT forbidden")
}

func seedUpscaleVideoTransfer(t *testing.T, backend, base string) (*model.Task, *model.VideoDelivery) {
	t.Helper()
	setupVideoContentDB(t)
	task := seedVideoContentTask(t, constant.ChannelTypeFal, base)
	task.Platform, task.Action = constant.TaskPlatformFalUpscale, "upscale_video"
	task.Properties.OriginModelName, task.Properties.UpstreamModelName = ratio_setting.TopazProteus, ratio_setting.TopazProteus
	task.PrivateData.ResultURL = "https://v3.fal.media/original-expired.mp4"
	task.PrivateData.BillingContext = &model.TaskBillingContext{BillingCurrency: "CNY", VideoSecondBilling: map[string]any{"billing_mode": "fal_invoice", "usd_cny": 7.0, "markup": 2.0}}
	require.NoError(t, task.Update())
	key := "transient/video/v1/" + strings.Repeat("a", 32)
	if backend == "COS" {
		key = common.COSPrimaryVideoPrefix + strings.Repeat("a", 32)
	}
	return task, &model.VideoDelivery{TaskID: task.ID, ObjectKey: key, SourceURL: task.PrivateData.ResultURL, Deadline: time.Now().Add(time.Minute).Unix(), LeaseID: "original-lease"}
}

func upscaleVideoCloudStore(t *testing.T, backend string, api *upscaleTransferS3) {
	t.Helper()
	if backend == "COS" {
		store := primaryCOSFixture(t)
		store.api = api
	} else {
		d := getImageDelivery()
		store := NewR2ObjectStoreWithAPI(api, ObjectStorageSettings{Bucket: "fake-video", DeliveryBaseURL: d.deliveryBaseURL, Keyring: d.keyring})
		t.Cleanup(SetManagedVideoObjectStoreForTest(store))
	}
}

func TestFalUpscaleVideoCloudRefreshRetriesOriginalKeyWithoutAPIMedia(t *testing.T) {
	for _, backend := range []string{"COS", "R2"} {
		for _, outcome := range []string{"first_copy_ready", "refreshed_copy_ready", "both_copies_fail", "refresh_fails", "wrong_task", "inline_result", "credential_result", "receipt_without_object"} {
			t.Run(backend+"/"+outcome, func(t *testing.T) {
				task, job := seedUpscaleVideoTransfer(t, backend, "https://queue.fal.run")
				originalTask, originalJob := *task, *job
				spool := t.TempDir()
				t.Setenv("TMPDIR", spool)
				api := &upscaleTransferS3{fakeS3: newFakeS3()}
				var copies atomic.Int32
				sources := make(chan string, 4)
				configureCOSControlTest(t, func(w http.ResponseWriter, r *http.Request) {
					copyNo := copies.Add(1)
					body, err := io.ReadAll(io.LimitReader(r.Body, 4097))
					require.NoError(t, err)
					require.Less(t, len(body), 4096)
					require.NotContains(t, string(body), "pinned-key")
					require.NotEmpty(t, r.Header.Get("X-Transfer-Signature"))
					var control struct {
						Key    string `json:"object_key"`
						Source string `json:"source_url"`
					}
					require.NoError(t, common.Unmarshal(body, &control))
					require.Equal(t, originalJob.ObjectKey, control.Key)
					sources <- control.Source
					ready := outcome == "first_copy_ready" || outcome == "refreshed_copy_ready" && copyNo == 2
					if ready {
						api.mu.Lock()
						api.objects[job.ObjectKey] = memoryStoredObject{Body: []byte("original-video"), ContentType: "video/mp4"}
						api.metadata[job.ObjectKey] = map[string]string{"expected-bytes": "14"}
						api.mu.Unlock()
					}
					if ready || outcome == "receipt_without_object" {
						_, _ = io.WriteString(w, `{"size":14}`)
						return
					}
					w.WriteHeader(http.StatusBadGateway)
					_, _ = io.WriteString(w, `{"error":"source_fetch_failed"}`)
				})
				upscaleVideoCloudStore(t, backend, api)
				queries := 0
				fresh := &relaycommon.TaskInfo{TaskID: "original-id", Status: model.TaskStatusSuccess, Url: "https://v3.fal.media/refreshed.mp4"}
				switch outcome {
				case "wrong_task":
					fresh.TaskID = "another-paid-task"
				case "inline_result":
					fresh.Url = "data:video/mp4;base64,dmlkZW8="
				case "credential_result":
					fresh.Url += "?key=pinned%2Dkey"
				}
				GetTaskAdaptorFunc = func(platform constant.TaskPlatform) TaskPollingAdaptor {
					require.Equal(t, constant.TaskPlatformFalUpscale, platform)
					return &videoContentAdaptor{result: fresh, fetch: func(_ context.Context, base, key string, query map[string]any, _ string) (*http.Response, error) {
						queries++
						require.Equal(t, "https://queue.fal.run", base)
						require.Equal(t, "pinned-key", key)
						require.Equal(t, "original-id", query["task_id"])
						require.Equal(t, "upscale_video", query["action"])
						require.Equal(t, task.PrivateData.BillingContext.VideoSecondBilling, query["fal_billing"])
						if outcome == "refresh_fails" {
							return nil, errors.New("original query unavailable")
						}
						return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
					}}
				}
				size, err := transferVideoJob(context.Background(), job)
				if outcome == "first_copy_ready" || outcome == "refreshed_copy_ready" {
					require.NoError(t, err)
					require.EqualValues(t, 14, size)
				} else {
					require.Error(t, err)
				}
				expectedCopies, expectedQueries := int32(2), 1
				if outcome == "first_copy_ready" {
					expectedCopies, expectedQueries = 1, 0
				} else if outcome == "refresh_fails" || outcome == "wrong_task" || outcome == "inline_result" || outcome == "credential_result" {
					expectedCopies = 1
				}
				require.Equal(t, expectedCopies, copies.Load())
				require.Equal(t, expectedQueries, queries)
				require.Equal(t, originalJob.SourceURL, <-sources)
				if expectedCopies == 2 {
					require.Equal(t, fresh.Url, <-sources)
				}
				require.Equal(t, originalJob, *job, "refresh must not alter the owned outbox identity or deadline")
				require.NoError(t, model.DB.First(task, task.ID).Error)
				require.Equal(t, originalTask.PrivateData, task.PrivateData)
				require.Equal(t, originalTask.Quota, task.Quota)
				require.True(t, task.FalUpscaleInvoicePending())
				require.Zero(t, api.gets.Load())
				require.Zero(t, api.puts.Load())
				files, err := os.ReadDir(spool)
				require.NoError(t, err)
				require.Empty(t, files)
			})
		}
	}
}

func TestFalUpscaleVideoNeverDownloadsAuthenticatedProviderMedia(t *testing.T) {
	for _, backend := range []string{"COS", "R2"} {
		t.Run(backend, func(t *testing.T) {
			var downloads atomic.Int32
			provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				downloads.Add(1)
				w.Header().Set("Content-Type", "video/mp4")
				_, _ = io.WriteString(w, "forbidden-api-video")
			}))
			t.Cleanup(provider.Close)
			allowVideoContentServers(t, provider)
			httpClient.Transport.(*http.Transport).TLSClientConfig = provider.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
			task, job := seedUpscaleVideoTransfer(t, backend, provider.URL)
			api := &upscaleTransferS3{fakeS3: newFakeS3()}
			configureCOSControlTest(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = io.WriteString(w, `{"error":"source_fetch_failed"}`)
			})
			upscaleVideoCloudStore(t, backend, api)
			queries := 0
			GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
				return &videoContentAdaptor{result: &relaycommon.TaskInfo{TaskID: "original-id", Status: model.TaskStatusSuccess, Url: provider.URL + "/result.mp4?key=pinned-key"}, fetch: func(context.Context, string, string, map[string]any, string) (*http.Response, error) {
					queries++
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
				}}
			}
			_, err := transferVideoJob(context.Background(), job)
			require.Error(t, err)
			require.Equal(t, 1, queries)
			require.Zero(t, downloads.Load(), "even an authenticated provider URL must not fall back to the API")
			require.Zero(t, api.gets.Load())
			require.Zero(t, api.puts.Load())
			require.Equal(t, "", task.PrivateData.BillingState)
		})
	}
}

func TestFalUpscaleVideoCloudFailureCancellationDoesNotRefresh(t *testing.T) {
	for _, backend := range []string{"COS", "R2"} {
		t.Run(backend, func(t *testing.T) {
			_, job := seedUpscaleVideoTransfer(t, backend, "https://queue.fal.run")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			configureCOSControlTest(t, func(w http.ResponseWriter, _ *http.Request) {
				cancel()
				w.WriteHeader(http.StatusBadGateway)
			})
			upscaleVideoCloudStore(t, backend, &upscaleTransferS3{fakeS3: newFakeS3()})
			GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
				t.Fatal("cancelled cloud attempt must not refresh the supplier")
				return nil
			}
			_, err := transferVideoJob(ctx, job)
			require.ErrorIs(t, err, context.Canceled)
		})
	}
}

func TestFalUpscaleVideoUnavailableTaskNeverTransfersOrRefreshes(t *testing.T) {
	for _, backend := range []string{"COS", "R2"} {
		for _, state := range []string{"hidden", "unfinished", "external_output", "expired", "changed_object", "image_action"} {
			t.Run(backend+"/"+state, func(t *testing.T) {
				task, job := seedUpscaleVideoTransfer(t, backend, "https://queue.fal.run")
				switch state {
				case "hidden":
					task.Properties.Deleted = true
				case "unfinished":
					task.Status = model.TaskStatusInProgress
				case "external_output":
					task.PrivateData.ExternalVideoOutput = true
				case "expired":
					job.Deadline = time.Now().Add(-time.Second).Unix()
				case "changed_object":
					task.PrivateData.ResultObjectKey = job.ObjectKey + "-other"
				case "image_action":
					task.Action = "upscale_image"
				}
				require.NoError(t, task.Update())
				var copies atomic.Int32
				configureCOSControlTest(t, func(w http.ResponseWriter, _ *http.Request) {
					copies.Add(1)
					w.WriteHeader(http.StatusBadGateway)
				})
				api := &upscaleTransferS3{fakeS3: newFakeS3()}
				upscaleVideoCloudStore(t, backend, api)
				GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
					t.Fatal("unavailable task must not refresh the supplier")
					return nil
				}
				_, err := transferVideoJob(context.Background(), job)
				require.Error(t, err)
				require.Zero(t, copies.Load())
				require.Zero(t, api.gets.Load())
				require.Zero(t, api.puts.Load())
			})
		}
	}
}
