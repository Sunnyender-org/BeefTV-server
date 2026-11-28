package fal

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// fal always generates audio, so its own route rejects a mute. A route that can
// honor the choice builds the same plan and keeps the explicit value.
func TestH3MutePlanFollowsRouteCapability(t *testing.T) {
	installCatalog(t)
	for _, tc := range []struct {
		name      string
		allowMute bool
		options   string
		wantError bool
		want      *bool
	}{
		{"fal rejects mute", false, `,"generate_audio":false`, true, nil},
		{"fal accepts sound", false, `,"generate_audio":true`, false, nil},
		{"mute-capable route keeps mute", true, `,"generate_audio":false`, false, boolValue(false)},
		{"mute-capable route keeps sound", true, `,"generate_audio":true`, false, boolValue(true)},
		{"mute-capable route default", true, ``, false, nil},
		{"mute-capable route audio alias", true, `,"audio":false`, false, boolValue(false)},
		{"conflicting audio options", true, `,"generate_audio":true,"audio":false`, true, nil},
		{"watermark still rejected", true, `,"watermark":true`, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := requestContext(`{"model":"` + Model + `","prompt":"test"` + tc.options + `}`)
			var plan *submitPlan
			var err error
			if tc.allowMute {
				plan, err = BuildH3PlanForMuteCapableRoute(c, info)
			} else {
				plan, err = BuildH3Plan(c, info)
			}
			if tc.wantError {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			if tc.want == nil {
				require.Nil(t, plan.GenerateAudio)
				return
			}
			require.NotNil(t, plan.GenerateAudio)
			require.Equal(t, *tc.want, *plan.GenerateAudio)
		})
	}
}

func boolValue(value bool) *bool { return &value }
