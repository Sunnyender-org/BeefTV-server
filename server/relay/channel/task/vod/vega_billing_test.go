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

func TestVegaReferenceProcurementUsageStillRequiresValidFacts(t *testing.T) {
	for _, version := range []string{"1.0-pro", "1.5-pro"} {
		a := &TaskAdaptor{upstream: rc.WandVideoPrefix + version,
			wandBilling: &rc.WandVideoBilling{Version: version, InputVideoCount: 1, InputVideoSeconds: 3.584}}
		for _, usage := range []string{
			`{"OutputSeconds":4,"TotalSeconds":7}`,
			`{"InputSeconds":0,"OutputSeconds":4,"TotalSeconds":4}`,
			`{"InputSeconds":-1,"OutputSeconds":4,"TotalSeconds":3}`,
			`{"InputSeconds":61,"OutputSeconds":4,"TotalSeconds":65}`,
			`{"InputSeconds":3,"OutputSeconds":4,"TotalSeconds":8}`,
		} {
			data := strings.Replace(string(vegaResult(version, usage)), `"OutputConfig":`, `"FileInfos":[{"Category":"Video"}],"OutputConfig":`, 1)
			result, err := a.ParseTaskResult([]byte(data))
			require.Error(t, err, version+": "+usage)
			require.Nil(t, result)
		}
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

func TestVegaMissingOrIncompatibleOutputFactsStayUnsettled(t *testing.T) {
	a := &TaskAdaptor{upstream: rc.WandVideoPrefix + "1.5-pro"}
	valid := string(vegaResult("1.5-pro", `{"InputSeconds":0,"OutputSeconds":4,"TotalSeconds":4,"CompletionTokens":475200}`))
	for _, body := range []string{
		strings.Replace(valid, `"OutputSeconds":4`, `"OutputSeconds":0`, 1),
		strings.Replace(valid, `"InputSeconds":0`, `"InputSeconds":4`, 1),
		strings.Replace(valid, `"TotalSeconds":4`, `"TotalSeconds":8`, 1),
		strings.Replace(valid, `"TotalSeconds":4`, `"TotalSeconds":0`, 1),
		strings.Replace(valid, `"TotalSeconds":4,`, ``, 1),
		strings.Replace(valid, `"OutputSeconds":4,`, ``, 1),
		strings.Replace(valid, `"InputSeconds":0,`, ``, 1),
		strings.Replace(valid, `"Width":1280`, `"Width":0`, 1),
		strings.Replace(valid, `"Fps":24`, `"Fps":30`, 1),
		strings.Replace(valid, `"VideoDuration":4.042`, `"VideoDuration":15`, 1),
		strings.Replace(valid, `"ModelVersion":"1.5-pro"`, `"ModelVersion":"1.0-pro"`, 1),
		strings.Replace(valid, `"OutputConfig":`, `"FileInfos":[{"Category":"Video"}],"OutputConfig":`, 1),
	} {
		r, err := a.ParseTaskResult([]byte(body))
		require.Error(t, err, body)
		require.Nil(t, r)
	}
}

func TestWandOnlyMapsApprovedThreeModels(t *testing.T) {
	for _, name := range []string{"seedance-2.0-fast", "seedance-2.0-mini", "wan3.0-video", "minimax-h3-max", "minimax-h3-max-turbo"} {
		require.Empty(t, rc.WandVideoMapping(name))
	}
}
