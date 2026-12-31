package relay

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTencentImageOnlineExecutorReturnsUnknownIdentityAfterAcceptance(t *testing.T) {
	service.InitHttpClient()
	for _, failure := range []string{"identity_write", "query_error"} {
		t.Run(failure, func(t *testing.T) {
			db := setupOnlineImageRelayWorkerDB(t)
			const taskID = "task-tencent-unknown"
			require.NoError(t, db.Create(&model.Task{TaskID: taskID, UserId: 1, ChannelId: 750, Platform: constant.TaskPlatformOnlineImage, Status: model.TaskStatusInProgress}).Error)
			identityWriteFailures := 0
			if failure == "identity_write" {
				require.NoError(t, db.Callback().Update().Before("gorm:update").Register("fixture_identity_unavailable", func(tx *gorm.DB) {
					if values, ok := tx.Statement.Dest.(map[string]interface{}); ok && tx.Statement.Table == "tasks" {
						// Preserve the real pre-submit recovery checkpoint. Inject the
						// failure only after the provider has returned an accepted ID.
						if data, ok := values["private_data"].(model.TaskPrivateData); ok && data.UpstreamTaskID != "" {
							identityWriteFailures++
							tx.AddError(errors.New("fixture identity write failed"))
						}
					}
				}))
			}
			submits, polls := 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Header.Get("X-TC-Action") == "CreateAigcImageTask" {
					submits++
					io.WriteString(w, `{"Response":{"TaskId":"original-vod-task","RequestId":"submit-id"}}`)
				} else {
					polls++
					io.WriteString(w, `{"Response":{"RequestId":"poll-id","Error":{"Code":"InternalError","Message":"PRIVATE_PROVIDER_SENTINEL"}}}`)
				}
			}))
			defer server.Close()
			base, mapping := server.URL, `{"tencent-og-image2.5-flare":"vod/OG/image2.5_flare"}`
			input := service.OnlineExperienceImageExecutionInput{TaskID: taskID, UserID: 1, Model: "tencent-og-image2.5-flare", Operation: "generate", RoutingGroup: "member",
				Channel: &model.Channel{Id: 750, Type: constant.ChannelTypeTencent, Key: "vod|123|fixture-id|fixture-secret", BaseURL: &base, ModelMapping: &mapping, Status: common.ChannelStatusEnabled, Group: "member"},
				Request: dto.OnlineExperienceTaskSubmitRequest{Model: "tencent-og-image2.5-flare", Prompt: "test", Quality: common.GetPointer("medium"), Size: common.GetPointer("1K"), N: common.GetPointer(uint(1))},
				Pricing: &service.OnlineExperienceTaskPricingSnapshot{UsePrice: true, ModelPrice: .2, GroupRatio: 1, ImagePricing: &types.ImagePricing{Model: "tencent-og-image2.5-flare", Quality: "medium", Size: "1024x1024", Resolution: "1K", OutputCount: 1}},
			}
			// The first DescribeTaskDetail happens after three seconds. A transient
			// query error remains recoverable until the caller's wait ends; do not
			// wait for the production eight-minute budget in this regression.
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, apiErr := executeOnlineExperienceImage(ctx, input, func(context.Context, string) ([]byte, string, error) {
				t.Fatal("an unconfirmed task must not download an output")
				return nil, "", nil
			})
			require.NotNil(t, apiErr)
			var unknown *service.OnlineImageResultUnknownError
			require.ErrorAs(t, apiErr, &unknown)
			require.Equal(t, "original-vod-task", unknown.Identity.TaskID)
			require.Equal(t, types.ErrorCode(service.OnlineImageResultUnknownCode), apiErr.GetErrorCode())
			require.True(t, types.IsSkipRetryError(apiErr))
			require.Contains(t, apiErr.Error(), "请勿重复提交")
			require.NotContains(t, apiErr.Error(), "PRIVATE_PROVIDER_SENTINEL")
			require.Equal(t, 1, submits)
			if failure == "identity_write" {
				require.Positive(t, identityWriteFailures)
				require.Equal(t, 0, polls)
				require.Equal(t, "submit-id", unknown.Identity.RequestID)
			} else {
				require.Equal(t, 1, polls)
				require.Equal(t, "poll-id", unknown.Identity.RequestID)
			}
		})
	}
}

func TestTencentImageOnlineExecutorUsesFrozenTiersAndPersistsOriginalTask(t *testing.T) {
	service.InitHttpClient()
	for _, provider := range []string{"vod", "tokenhub"} {
		for _, edit := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/edit=%t", provider, edit), func(t *testing.T) {
				db := setupOnlineImageRelayWorkerDB(t)
				const taskID = "task-tencent-online"
				require.NoError(t, db.Create(&model.Task{TaskID: taskID, UserId: 1, ChannelId: 750, Platform: constant.TaskPlatformOnlineImage, Status: model.TaskStatusInProgress, PrivateData: model.TaskPrivateData{WalletMarket: model.WalletMarketDomestic, FundingRequestID: "preserved-funding"}}).Error)
				image := onlineImageExecutorPNG(t)
				submits, polls := 0, 0
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					var body map[string]any
					require.NoError(t, common.DecodeJson(r.Body, &body))
					if provider == "vod" {
						if r.Header.Get("X-TC-Action") == "CreateAigcImageTask" {
							submits++
							// 2K max (both t2i and 2-ref i2i) routes to wand-vega-image 2.0-pro-fast-max.
							require.Equal(t, "wand-vega-image", body["ModelName"])
							require.Equal(t, "2.0-pro-fast-max", body["ModelVersion"])
							require.Equal(t, "2K", body["OutputConfig"].(map[string]any)["Resolution"])
							if edit {
								require.Len(t, body["FileInfos"], 2)
							}
							io.WriteString(w, `{"Response":{"TaskId":"original-vod-task","RequestId":"submit-id"}}`)
						} else {
							polls++
							var task model.Task
							require.NoError(t, db.Where("task_id = ?", taskID).First(&task).Error)
							require.Equal(t, "original-vod-task", task.PrivateData.UpstreamTaskID, "must persist before polling")
							io.WriteString(w, `{"Response":{"RequestId":"poll-id","AigcImageTask":{"Status":"FINISH","ErrCode":0,"Output":{"FileInfos":[{"FileUrl":"https://media.example/result.png"}]}}}}`)
						}
					} else {
						submits++
						path := "/v1/wand/og-image/generation"
						if edit {
							path = "/v1/wand/og-image/edits"
							require.Len(t, body["images"], 2)
						}
						require.Equal(t, path, r.URL.Path)
						require.Equal(t, "max", body["quality"])
						require.Equal(t, "2048x2048", body["size"])
						fmt.Fprintf(w, `{"request_id":"tokenhub-id","data":[{"b64_json":%q}],"tokenhub_usage":{"total_tokens":4200}}`, base64.StdEncoding.EncodeToString(image))
					}
				}))
				defer server.Close()
				base := server.URL
				mapping, key := `{"tencent-og-image2.5-flare":"custom-model-og-v2.5-f"}`, "sk-fixture-only"
				if provider == "vod" {
					mapping = `{"tencent-og-image2.5-flare":"vod/OG/image2.5_flare"}`
					key = "vod|123|fixture-id|fixture-secret"
				}
				refs := 0
				operation := "generate"
				var sources []service.OnlineExperienceImageSource
				if edit {
					refs = 2
					operation = "edit"
					sources = []service.OnlineExperienceImageSource{{Bytes: image, MimeType: "image/png"}, {Bytes: image, MimeType: "image/png"}}
				}
				input := service.OnlineExperienceImageExecutionInput{TaskID: taskID, UserID: 1, Model: "tencent-og-image2.5-flare", Operation: operation, RoutingGroup: "member", Sources: sources,
					Channel: &model.Channel{Id: 750, Type: constant.ChannelTypeTencent, Key: key, BaseURL: &base, ModelMapping: &mapping, Status: common.ChannelStatusEnabled, Group: "member"},
					Request: dto.OnlineExperienceTaskSubmitRequest{Model: "tencent-og-image2.5-flare", Prompt: "test", Quality: common.GetPointer("max"), Size: common.GetPointer("2K"), N: common.GetPointer(uint(1))},
					Pricing: &service.OnlineExperienceTaskPricingSnapshot{UsePrice: true, ModelPrice: 4.4, GroupRatio: 1, ImagePricing: &types.ImagePricing{Model: "tencent-og-image2.5-flare", Quality: "max", Size: "2048x2048", Resolution: "2K", ReferenceCount: refs, ReferencePrice: .2, OutputCount: 1}},
				}
				result, apiErr := executeOnlineExperienceImage(context.Background(), input, func(_ context.Context, url string) ([]byte, string, error) {
					require.Equal(t, "https://media.example/result.png", url)
					return image, "image/png", nil
				})
				require.Nil(t, apiErr)
				require.Equal(t, image, result.Bytes)
				require.Equal(t, 1, submits)
				if provider == "vod" {
					require.Equal(t, 1, polls)
				} else {
					require.Equal(t, 4200, result.Usage.TotalTokens)
				}
				var task model.Task
				require.NoError(t, db.Where("task_id = ?", taskID).First(&task).Error)
				require.Equal(t, "preserved-funding", task.PrivateData.FundingRequestID)
				if provider == "vod" {
					require.Equal(t, "original-vod-task", task.PrivateData.UpstreamTaskID)
					require.Equal(t, "poll-id", task.PrivateData.UpstreamRequestID)
				} else {
					require.Equal(t, "tokenhub-id", task.PrivateData.UpstreamRequestID)
				}
			})
		}
	}
}
