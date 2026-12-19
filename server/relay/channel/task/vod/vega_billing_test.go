package vod

import (
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
)

func TestVegaFractionalReferencesKeepMeasuredRetailSeconds(t *testing.T) {
	for _, version := range []string{"1.0-pro", "1.5-pro"} {
		for _, tc := range []struct {
			name                           string
			measuredSeconds                float64
			supplierSeconds, outputSeconds int
			wantTokens                     int
		}{
			{"reference_5_921_seconds", 5.921, 5, 5, 235894},
			{"reference_3_584_seconds", 3.584, 3, 4, 163815},
		} {
			t.Run(version+"/"+tc.name, func(t *testing.T) {
				usage := fmt.Sprintf(`{"InputSeconds":%d,"OutputSeconds":%d,"TotalSeconds":%d,"CompletionTokens":9000000}`,
					tc.supplierSeconds, tc.outputSeconds, tc.supplierSeconds+tc.outputSeconds)
				data := string(vegaResult(version, usage))
				data = strings.Replace(data, `"OutputConfig":`, `"FileInfos":[{"Category":"Video"}],"OutputConfig":`, 1)
				data = strings.ReplaceAll(data, `"Width":1280,"Height":720`, `"Width":720,"Height":1280`)
				data = strings.Replace(data, `"VideoDuration":4.042`, fmt.Sprintf(`"VideoDuration":%.3f`, float64(tc.outputSeconds)+.042), 1)
				billing := &rc.WandVideoBilling{Version: version, InputVideoCount: 1, InputVideoSeconds: tc.measuredSeconds}
				a := &TaskAdaptor{upstream: rc.WandVideoPrefix + version, wandBilling: billing}
				result, err := a.ParseTaskResult([]byte(data))
				require.NoError(t, err)
				require.Equal(t, model.TaskStatusSuccess, result.Status)
				require.Equal(t, tc.wantTokens, result.TotalTokens)
				require.Equal(t, tc.measuredSeconds, billing.InputVideoSeconds)
				publicModel := map[string]string{"1.0-pro": "seedance-2.0", "1.5-pro": "seedance-2.5"}[version]
				task := &model.Task{TaskID: "task_fractional_reference", Status: model.TaskStatusSuccess,
					Properties:  model.Properties{OriginModelName: publicModel, UpstreamModelName: a.upstream},
					PrivateData: model.TaskPrivateData{BillingContext: &model.TaskBillingContext{WandVideoBilling: billing}}, Data: []byte(data)}
				public, err := (&TaskAdaptor{}).ConvertToOpenAIVideo(task)
				require.NoError(t, err)
				require.Contains(t, string(public), fmt.Sprintf(`"total_tokens":%d`, tc.wantTokens))
				require.Contains(t, string(public), `"model":"`+publicModel+`"`)
				require.NotContains(t, string(public), "wand-vega-video")
			})
		}
	}
}

func TestVegaReferenceBillingToleratesSupplierUsageBackfillGaps(t *testing.T) {
	// Production regression for tasks 375286 (1.5-flash) and 375383 (1.5-pro):
	// Tencent VOD finished both edit tasks with valid MP4 + MetaData, but backfilled
	// Usage with InputSeconds=0 and TotalSeconds=OutputSeconds (Specification="unknown").
	// Retail billing already uses the frozen measured InputVideoSeconds and must deliver.
	for _, tc := range []struct {
		name            string
		version         string
		width, height   int
		measuredSeconds float64
		outputSeconds   int
		wantTokens      int
	}{
		{"prod_375286_seedance25_flash_edit_backfill", "1.5-flash", 854, 480, 15.083333333333334, 15, 289026},
		{"prod_375383_seedance25_pro_edit_backfill", "1.5-pro", 844, 484, 15.104, 15, 288220},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usage := fmt.Sprintf(`{"InputSeconds":0,"OutputSeconds":%d,"TotalSeconds":%d,"CompletionTokens":405000,"SpecificationUsages":[{"Specification":"unknown","Category":""}]}`,
				tc.outputSeconds, tc.outputSeconds)
			data := string(vegaResult(tc.version, usage))
			data = strings.Replace(data, `"OutputConfig":`, `"FileInfos":[{"Category":"Video"}],"OutputConfig":`, 1)
			data = strings.ReplaceAll(data, `"Width":1280,"Height":720`, fmt.Sprintf(`"Width":%d,"Height":%d`, tc.width, tc.height))
			data = strings.Replace(data, `"VideoDuration":4.042`, fmt.Sprintf(`"VideoDuration":%.3f`, float64(tc.outputSeconds)+.042), 1)
			billing := &rc.WandVideoBilling{Version: tc.version, InputVideoCount: 1, InputVideoSeconds: tc.measuredSeconds}
			a := &TaskAdaptor{upstream: rc.WandVideoPrefix + tc.version, wandBilling: billing}
			result, err := a.ParseTaskResult([]byte(data))
			require.NoError(t, err)
			require.Equal(t, model.TaskStatusSuccess, result.Status)
			require.Equal(t, tc.wantTokens, result.TotalTokens)
			require.NotNil(t, result.BillableOutputSeconds)
			require.Equal(t, float64(tc.outputSeconds), *result.BillableOutputSeconds)
			require.NotNil(t, result.BillableInputSeconds)
			require.Equal(t, tc.measuredSeconds, *result.BillableInputSeconds)
		})
	}
}

func TestVegaFallsBackToVideoMetadataWhenSupplierUsageOmittedOrZeroed(t *testing.T) {
	// Production regression for task 377085 (and 6 other channel 486 tasks):
	// Tencent VOD finished the video with valid FileUrl + MetaData (480x854, 30.042s)
	// while Usage.OutputSeconds was omitted/0 during VOD's usage-pipeline delay.
	for _, usage := range []string{
		`{"InputSeconds":0,"OutputSeconds":0,"TotalSeconds":0}`,
		`{}`,
	} {
		data := string(vegaResult("1.5-pro", usage))
		data = strings.ReplaceAll(data, `"Width":1280,"Height":720`, `"Width":480,"Height":854`)
		data = strings.Replace(data, `"VideoDuration":4.042`, `"VideoDuration":30.042`, 1)
		a := &TaskAdaptor{upstream: rc.WandVideoPrefix + "1.5-pro"}
		result, err := a.ParseTaskResult([]byte(data))
		require.NoError(t, err, usage)
		require.Equal(t, model.TaskStatusSuccess, result.Status)
		require.Equal(t, 288225, result.TotalTokens)
		require.NotNil(t, result.BillableOutputSeconds)
		require.Equal(t, 30.0, *result.BillableOutputSeconds)
	}

	// Non-24fps container metadata, extra stream entries, and minor container
	// duration padding must not strand a finished video.
	valid := string(vegaResult("1.5-pro", `{"InputSeconds":0,"OutputSeconds":4,"TotalSeconds":4,"CompletionTokens":475200}`))
	for _, variant := range []string{
		strings.Replace(valid, `"Fps":24`, `"Fps":30`, 1),
		strings.Replace(valid, `"VideoDuration":4.042`, `"VideoDuration":4.25`, 1),
		strings.Replace(valid, `"VideoStreamSet":[{"Width":1280,"Height":720,"Fps":24}]`, `"VideoStreamSet":[{"Width":1280,"Height":720,"Fps":24},{"Width":320,"Height":180,"Fps":1}]`, 1),
		strings.Replace(valid, `"Width":1280,"Height":720,"VideoDuration"`, `"Width":0,"Height":0,"VideoDuration"`, 1),
	} {
		a := &TaskAdaptor{upstream: rc.WandVideoPrefix + "1.5-pro"}
		result, err := a.ParseTaskResult([]byte(variant))
		require.NoError(t, err, variant)
		require.Equal(t, model.TaskStatusSuccess, result.Status)
		require.Equal(t, 86400, result.TotalTokens)
	}
}

func TestVegaSupplierSettlementUnitsCannotChangeFrozenRetailCharge(t *testing.T) {
	for _, tc := range []struct {
		version                   string
		supplierUnits             int
		retailPerMillion, wantCNY float64
	}{
		{"1.0-pro", 318000, 46, 3.9744},
		{"1.5-pro", 475200, 70, 6.048},
	} {
		a := &TaskAdaptor{upstream: rc.WandVideoPrefix + tc.version}
		for _, units := range []int{tc.supplierUnits, 1, 9000000} {
			u, err := common.Marshal(map[string]any{"CompletionTokens": units, "InputSeconds": 0, "OutputSeconds": 4, "TotalSeconds": 4})
			require.NoError(t, err)
			r, err := a.ParseTaskResult(vegaResult(tc.version, string(u)))
			require.NoError(t, err)
			require.Equal(t, 86400, r.TotalTokens)
			require.Equal(t, 86400, r.CompletionTokens)
			require.InDelta(t, tc.wantCNY, float64(r.TotalTokens)*tc.retailPerMillion/1e6, .000001)
		}
	}
}

func TestVegaRealBillingAndSafetyInvariantsStillFailClosed(t *testing.T) {
	a := &TaskAdaptor{upstream: rc.WandVideoPrefix + "1.5-pro"}
	valid := string(vegaResult("1.5-pro", `{"InputSeconds":0,"OutputSeconds":4,"TotalSeconds":4,"CompletionTokens":475200}`))
	for _, body := range []string{
		// Missing dimensions on both container and stream.
		strings.ReplaceAll(valid, `"Width":1280`, `"Width":0`),
		// Explicit negative OutputSeconds.
		strings.Replace(valid, `"OutputSeconds":4`, `"OutputSeconds":-1`, 1),
		// Extreme conflict between Usage OutputSeconds and MetaData VideoDuration.
		strings.Replace(valid, `"VideoDuration":4.042`, `"VideoDuration":15`, 1),
		// Out-of-range non-zero (including negative) MetaData VideoDuration when OutputSeconds is omitted
		// must fail closed instead of silently falling back to OutputConfig.Duration.
		strings.Replace(strings.Replace(strings.Replace(valid, `"OutputSeconds":4`, `"OutputSeconds":0`, 1), `"VideoDuration":4.042`, `"VideoDuration":-0.5`, 1), `"OutputConfig":{`, `"OutputConfig":{"Duration":5,`, 1),
		strings.Replace(strings.Replace(strings.Replace(valid, `"OutputSeconds":4`, `"OutputSeconds":0`, 1), `"VideoDuration":4.042`, `"VideoDuration":0.5`, 1), `"OutputConfig":{`, `"OutputConfig":{"Duration":5,`, 1),
		strings.Replace(strings.Replace(strings.Replace(valid, `"OutputSeconds":4`, `"OutputSeconds":0`, 1), `"VideoDuration":4.042`, `"VideoDuration":60`, 1), `"OutputConfig":{`, `"OutputConfig":{"Duration":5,`, 1),
		// Missing both Usage OutputSeconds and MetaData VideoDuration (and no fixed OutputConfig.Duration).
		strings.Replace(strings.Replace(valid, `"OutputSeconds":4`, `"OutputSeconds":0`, 1), `"VideoDuration":4.042`, `"VideoDuration":0`, 1),
		// Model version mismatch.
		strings.Replace(valid, `"ModelVersion":"1.5-pro"`, `"ModelVersion":"1.0-pro"`, 1),
		// Reference video present without frozen WandVideoBilling snapshot.
		strings.Replace(valid, `"OutputConfig":`, `"FileInfos":[{"Category":"Video"}],"OutputConfig":`, 1),
	} {
		r, err := a.ParseTaskResult([]byte(body))
		require.Error(t, err, body)
		require.Nil(t, r)
	}

	// Missing or non-HTTPS output URL must be classified as terminal-success missing output.
	for _, missingURL := range []string{
		strings.Replace(valid, `https://example.com/output.mp4`, ``, 1),
		strings.Replace(valid, `https://example.com/output.mp4`, `http://example.com/output.mp4`, 1),
	} {
		r, err := a.ParseTaskResult([]byte(missingURL))
		require.ErrorIs(t, err, rc.ErrTerminalSuccessMissingOutput, missingURL)
		require.Nil(t, r)
	}
}

func TestVegaAcceptsTruncatedAutoEditOutputSeconds(t *testing.T) {
	// Production regression for task 382422 (1.5-flash edit):
	// measured reference video 4.066s -> Tencent VOD finished a 3.708s 854x480
	// output and reported integer Usage.OutputSeconds=3. Accept the 3.5-4.0s
	// auto-duration output with metadata proof and keep the 4s minimum billed
	// output duration, matching the metadata fallback path.
	raw := string(vegaResult("1.5-flash", `{"InputSeconds":5,"OutputSeconds":3,"TotalSeconds":8,"CompletionTokens":81000}`))
	raw = strings.Replace(raw, `"OutputConfig":{"Resolution":"720P"}`, `"FileInfos":[{"Category":"Video"}],"OutputConfig":{"Duration":-1,"Resolution":"480P"}`, 1)
	raw = strings.ReplaceAll(raw, `"Width":1280,"Height":720`, `"Width":854,"Height":480`)
	raw = strings.Replace(raw, `"VideoDuration":4.042`, `"VideoDuration":3.708`, 1)
	billing := &rc.WandVideoBilling{Version: "1.5-flash", InputVideoCount: 1, InputVideoSeconds: 4.066333333333334}
	a := &TaskAdaptor{upstream: rc.WandVideoPrefix + "1.5-flash", wandBilling: billing}
	result, err := a.ParseTaskResult([]byte(raw))
	require.NoError(t, err)
	require.Equal(t, model.TaskStatusSuccess, result.Status)
	require.Equal(t, 77498, result.TotalTokens)
	require.NotNil(t, result.BillableOutputSeconds)
	require.Equal(t, 4.0, *result.BillableOutputSeconds)
	require.NotNil(t, result.BillableInputSeconds)
	require.Equal(t, 4.066333333333334, *result.BillableInputSeconds)
	require.InDelta(t, 8.066333333333334, result.BillableSeconds, 1e-9)

	// The zero/omitted OutputSeconds fallback must bill the same short auto-edit
	// output at the same 4s minimum.
	fallback := strings.Replace(raw, `"OutputSeconds":3`, `"OutputSeconds":0`, 1)
	fallbackResult, err := a.ParseTaskResult([]byte(fallback))
	require.NoError(t, err)
	require.Equal(t, 77498, fallbackResult.TotalTokens)
	require.NotNil(t, fallbackResult.BillableOutputSeconds)
	require.Equal(t, 4.0, *fallbackResult.BillableOutputSeconds)

	// Fail closed when metadata does not prove a valid >=3.5s output, or when
	// output seconds fall below 3.
	for _, bad := range []string{
		strings.Replace(raw, `"VideoDuration":3.708`, `"VideoDuration":2.4`, 1),
		strings.Replace(raw, `"VideoDuration":3.708`, `"VideoDuration":0`, 1),
		strings.Replace(raw, `"OutputSeconds":3`, `"OutputSeconds":2`, 1),
	} {
		res, err := a.ParseTaskResult([]byte(bad))
		require.Error(t, err, bad)
		require.Nil(t, res)
	}
}

func TestWandOnlyMapsApprovedThreeModels(t *testing.T) {
	for _, name := range []string{"seedance-2.0-fast", "seedance-2.0-mini", "wan3.0-video", "minimax-h3-max", "minimax-h3-max-turbo"} {
		require.Empty(t, rc.WandVideoMapping(name))
	}
}
