package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/require"
)

func TestChannelMPSUpscaleValidateSettings(t *testing.T) {
	for _, tc := range []struct {
		name      string
		chType    int
		setting   string
		wantValid bool
	}{
		{
			name:      "non-tencent channel rejected",
			chType:    constant.ChannelTypeOpenAI,
			setting:   `{"mps_upscale":{"markup":1.5}}`,
			wantValid: false,
		},
		{
			name:      "tencent markup below 1.0 rejected",
			chType:    constant.ChannelTypeTencent,
			setting:   `{"mps_upscale":{"markup":0.5}}`,
			wantValid: false,
		},
		{
			name:      "tencent markup above 10.0 rejected",
			chType:    constant.ChannelTypeTencent,
			setting:   `{"mps_upscale":{"markup":12}}`,
			wantValid: false,
		},
		{
			name:      "tencent model_markups whitespace key rejected",
			chType:    constant.ChannelTypeTencent,
			setting:   `{"mps_upscale":{"markup":1.5,"model_markups":{" video-subtitle-erase ":1.8}}}`,
			wantValid: false,
		},
		{
			name:      "tencent model_markups value below 1.0 rejected",
			chType:    constant.ChannelTypeTencent,
			setting:   `{"mps_upscale":{"markup":1.5,"model_markups":{"video-subtitle-erase":0.8}}}`,
			wantValid: false,
		},
		{
			name:      "tencent valid markup and model_markups accepted",
			chType:    constant.ChannelTypeTencent,
			setting:   `{"mps_upscale":{"markup":1.5,"model_markups":{"tencent-video-enhance-anime":2.0}}}`,
			wantValid: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ch := &Channel{
				Type:    tc.chType,
				Setting: common.GetPointer(tc.setting),
			}
			err := ch.ValidateSettings()
			if tc.wantValid {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}
