package fal

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

// Discovery advertises the validator's values; this pins both together so the
// client never needs a Topaz name table.
func TestManagedUpscaleCapabilityMatchesAdapterValidation(t *testing.T) {
	for _, spec := range ratio_setting.AllFalUpscaleModels() {
		t.Run(spec.ID, func(t *testing.T) {
			capability := service.ManagedUpscaleCapability(spec)
			require.Equal(t, []string{spec.MediaType}, capability.ReferenceKinds)
			require.Contains(t, []string{"precision", "generative"}, capability.Mode)
			for key := range capability.Controls {
				require.Contains(t, capability.Options, key)
			}
			field := spec.MediaType + "_url"
			try := func(option string, value any) error {
				body, err := common.Marshal(map[string]any{"model": spec.ID, field: "https://media.example/input", option: value})
				require.NoError(t, err)
				c, _ := requestContext(string(body))
				_, err = buildUpscaleRequest(c, spec.ID)
				return err
			}
			for _, option := range capability.Options {
				control, ok := capability.Controls[option]
				require.True(t, ok, option)
				for _, value := range control.Enum {
					require.NoError(t, try(option, value), "%s=%v", option, value)
				}
				if control.Type == "boolean" && len(control.Enum) == 0 {
					require.NoError(t, try(option, true))
					require.NoError(t, try(option, false))
				}
				if control.Min != nil {
					require.NoError(t, try(option, *control.Min))
					require.NoError(t, try(option, *control.Max))
					require.Error(t, try(option, *control.Max+0.5))
					require.Error(t, try(option, *control.Min-0.5))
				}
				if control.Type == "string" && len(control.Enum) > 0 {
					require.Error(t, try(option, "unadvertised"))
				}
			}
			if spec.MediaType == "video" {
				require.Error(t, try("H264_output", false))
			}
			if spec.MediaType == "image" && spec.SelfHosted {
				require.Error(t, try("face_enhancement", true))
			}
			for _, other := range []string{"output_format", "face_enhancement", "enhancement_strength", "H264_output"} {
				if !common.StringsContains(capability.Options, other) {
					value := any(true)
					if other == "output_format" || other == "enhancement_strength" {
						value = "low"
					}
					require.Error(t, try(other, value), fmt.Sprintf("%s must be rejected", other))
				}
			}
		})
	}
}
