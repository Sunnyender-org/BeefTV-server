package service

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestSeedanceCostSelectionUsesInputTierAndVerifiedFaces(t *testing.T) {
	setupCompactChannelSelectTest(t, false)
	for _, tc := range []struct {
		id                int
		group, mapped     string
		faces             bool
		output, reference float64
	}{
		{701, "seedance", "doubao-seedance-2-5-260628", false, 70, 42},
		{702, "seedance", "seedance-2.5", true, 88, 54},
		{703, "seedance", "seedance-2.5-economy", false, 50, 60},
		{704, "other", "seedance-2.5", true, 1, 1},
		{705, "seedance", "seedance-2.0", true, 1, 1},
		{706, "seedance", "seedance-2-5-NSFW", true, 1, 1},
	} {
		seedCompactChannelSelectTestChannel(t, tc.id, tc.group, "seedance-2.5", 10, true)
		setting, err := common.Marshal(dto.ChannelSettings{SeedanceRoutes: map[string]dto.SeedanceRouteSettings{"seedance-2.5": {FacesVerified: tc.faces, PricesCNY: map[string]dto.SeedanceRoutePrice{"720p": {WithoutReferenceVideo: tc.output, WithReferenceVideo: tc.reference}}}}})
		require.NoError(t, err)
		mapping, err := common.Marshal(map[string]string{"seedance-2.5": tc.mapped})
		require.NoError(t, err)
		require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", tc.id).Updates(map[string]any{"type": constant.ChannelTypeDoubaoVideo, "setting": string(setting), "model_mapping": string(mapping)}).Error)
	}
	for _, tc := range []struct {
		body     string
		faces    bool
		excluded []int
		want     int
	}{
		{`{"resolution":"720p","content":[{"type":"image_url","image_url":{"url":"https://example.test/face.jpg"}}]}`, false, nil, 701},
		{`{"resolution":"720p","content":[{"type":"video_url","video_url":{"url":"https://example.test/ref.mp4"}}]}`, false, nil, 701},
		{`{"resolution":"720p"}`, true, nil, 702},
		{`{"resolution":"720p"}`, true, []int{702}, 0},
		{`{"resolution":"1080p"}`, false, nil, 0},
		{`{"resolution":"720p","callback_url":"https://customer.test/hook"}`, false, nil, 0},
		{`{"resolution":"720p","content":[{"type":"image_url","image_url":{"url":"asset://account-owned"}}]}`, true, nil, 0},
	} {
		c := newTestGinContext()
		c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(tc.body))
		c.Request.Header.Set("Content-Type", "application/json")
		ch, err := SelectSeedanceCostChannel(c, "seedance", "seedance-2.5", tc.excluded, tc.faces)
		require.NoError(t, err)
		if tc.want == 0 {
			require.Nil(t, ch, tc.body)
		} else {
			require.NotNil(t, ch)
			require.Equal(t, tc.want, ch.Id, tc.body)
		}
	}
	// The real selector changes priority only for a durable video submission.
	require.NoError(t, model.DB.Model(&model.Ability{}).Where("channel_id = ?", 702).Update("priority", 100).Error)
	c := newTestGinContext()
	c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"resolution":"720p"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	ch, err := getRandomSatisfiedChannelWithCompactFallback(c, "seedance", "seedance-2.5", 0, nil, "")
	require.NoError(t, err)
	require.Equal(t, 702, ch.Id, "legacy callers keep configured priority")
	c.Set(VideoSubmissionContextKey, &model.VideoSubmission{ID: "guarded"})
	ch, err = getRandomSatisfiedChannelWithCompactFallback(c, "seedance", "seedance-2.5", 0, nil, "")
	require.NoError(t, err)
	require.Equal(t, 701, ch.Id, "guarded callers use the compatible procurement price")
	// A disabled or cooling channel never wins from a stale enabled ability.
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 702).Update("status", 2).Error)
	c = newTestGinContext()
	c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"resolution":"720p"}`))
	ch, err = SelectSeedanceCostChannel(c, "seedance", "seedance-2.5", nil, true)
	require.NoError(t, err)
	require.Nil(t, ch)
}

func TestSeedanceFaceRestrictionRequiresExactStructuredCode(t *testing.T) {
	for _, code := range []string{
		"InputImageSensitiveContentDetected.PrivacyInformation",
		"InputVideoSensitiveContentDetected.PrivacyInformation",
		"InputSensitiveContentDetected.PrivacyInformation",
	} {
		require.True(t, IsSeedanceInputFaceRestriction(code))
		require.Equal(t, code, SeedanceFaceRestrictionCode([]byte(`{"error":{"code":"`+code+`","message":"generic supplier message"}}`)))
	}
	require.Equal(t, "InputSensitiveContentDetected.PrivacyInformation", SeedanceFaceRestrictionCode([]byte(`{"error":{"code":"InputSensitiveContentDetected.PrivacyInformation","message":"The request failed because the input may contain a real person. Request id: 021796367830185f6ba3ba09f8d739ff3017972d8947b2eab4f3a","param":"content[2]","type":"BadRequest"}}`)))
	for _, code := range []string{
		"InputImageSensitiveContentDetected",
		"InputImageSensitiveContentDetected.PolicyViolation",
		"InputSensitiveContentDetected",
		"InputSensitiveContentDetected.PolicyViolation",
		"InputSensitiveContentDetected.DeepFake",
		"OutputVideoSensitiveContentDetected.PrivacyInformation",
		"OutputSensitiveContentDetected.PrivacyInformation",
		"FaceMismatch",
		"Unauthorized",
		"timeout",
		"InputImageSensitiveContentDetected.PrivacyInformation.SevereViolation",
		"InputSensitiveContentDetected.PrivacyInformation.SevereViolation",
	} {
		require.False(t, IsSeedanceInputFaceRestriction(code), code)
	}
	require.Empty(t, SeedanceFaceRestrictionCode([]byte(`{"error":{"message":"InputImageSensitiveContentDetected.PrivacyInformation"}}`)))
	require.Empty(t, SeedanceFaceRestrictionCode([]byte(`{"error":{"message":"InputSensitiveContentDetected.PrivacyInformation"}}`)))
}

func TestBytePlusSameModelRouteMapping(t *testing.T) {
	for _, tc := range []struct{ public, upstream string }{
		{"seedance-2.0", "dreamina-seedance-2-0-260128"},
		{"seedance-2.0-fast", "dreamina-seedance-2-0-fast-260128"},
		{"seedance-2.0-mini", "dreamina-seedance-2-0-mini-260615"},
		{"seedance-2.5", "dreamina-seedance-2-5-260628"},
	} {
		settings, err := common.Marshal(dto.ChannelSettings{SeedanceRoutes: map[string]dto.SeedanceRouteSettings{tc.public: {PricesCNY: map[string]dto.SeedanceRoutePrice{"720p": {WithoutReferenceVideo: 70, WithReferenceVideo: 42}}}}})
		require.NoError(t, err)
		for _, upstream := range []string{tc.upstream, "dreamina-seedance-2-5-unverified", "seedance-unknown"} {
			mapping, err := common.Marshal(map[string]string{tc.public: upstream})
			require.NoError(t, err)
			setting, mapped := string(settings), string(mapping)
			ch := &model.Channel{Type: constant.ChannelTypeDoubaoVideo, Setting: &setting, ModelMapping: &mapped}
			_, got, ok := SeedanceChannelRoute(ch, tc.public)
			require.Equal(t, upstream == tc.upstream, ok)
			if ok {
				require.Equal(t, upstream, got)
			}
		}
	}
	// Never classify Fast or Mini as the standard model.
	require.NotEqual(t, seedanceRouteFamily("seedance-2.0"), seedanceRouteFamily("dreamina-seedance-2-0-fast-260128"))
	require.NotEqual(t, seedanceRouteFamily("seedance-2.0"), seedanceRouteFamily("dreamina-seedance-2-0-mini-260615"))
}

func TestOfficialRelayCostSelectionUsesPricedResolutions(t *testing.T) {
	setupCompactChannelSelectTest(t, false)
	for _, tc := range []struct {
		id             int
		upstream, host string
		cost           float64
		faces          bool
	}{
		{701, "seedance-2.5-official-relay", "https://www.whatstoken.ai", 66.7561016, true},
		{702, "doubao-seedance-2-5-260628", "https://ark.cn-beijing.volces.com", 70, false},
		{703, "seedance-2.5", "https://www.whatstoken.ai", 94.329274, true},
	} {
		seedCompactChannelSelectTestChannel(t, tc.id, "seedance", "seedance-2.5", 40, true)
		settings, err := common.Marshal(dto.ChannelSettings{SeedanceRoutes: map[string]dto.SeedanceRouteSettings{"seedance-2.5": {FacesVerified: tc.faces, PricesCNY: map[string]dto.SeedanceRoutePrice{"480p": {WithoutReferenceVideo: tc.cost, WithReferenceVideo: 42}, "720p": {WithoutReferenceVideo: tc.cost, WithReferenceVideo: 42}}}}})
		require.NoError(t, err)
		mapping, err := common.Marshal(map[string]string{"seedance-2.5": tc.upstream})
		require.NoError(t, err)
		require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", tc.id).Updates(map[string]any{"type": constant.ChannelTypeDoubaoVideo, "base_url": tc.host, "setting": string(settings), "model_mapping": string(mapping)}).Error)
	}
	const image = `"content":[{"type":"image_url","image_url":{"url":"https://example.test/adult.jpg"},"role":"reference_image"}]`
	for _, tc := range []struct {
		fields   string
		faces    bool
		excluded []int
		want     int
	}{
		{`"resolution":"480p","duration":5,"ratio":"16:9","generate_audio":false`, false, nil, 701},
		{`"resolution":"480p","duration":5,"ratio":"16:9","generate_audio":false`, true, nil, 701},
		{`"resolution":"720p","duration":5,"ratio":"16:9","generate_audio":false`, false, nil, 701},
		{`"resolution":"480p","duration":10,"ratio":"16:9","generate_audio":false`, false, nil, 701},
		{`"resolution":"480p","duration":5,"ratio":"16:9","generate_audio":true`, true, nil, 701},
		{`"resolution":"720p","duration":8,"ratio":"9:16","generate_audio":false,"videos":["https://example.test/reference.mp4"]`, false, nil, 701},
		{`"resolution":"480p","duration":5,"ratio":"16:9","generate_audio":false`, false, []int{701}, 702},
		{`"resolution":"720p","duration":8,"ratio":"9:16","generate_audio":false`, true, []int{701}, 703},
	} {
		c := newTestGinContext()
		c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{`+tc.fields+`,`+image+`}`))
		c.Request.Header.Set("Content-Type", "application/json")
		ch, err := SelectSeedanceCostChannel(c, "seedance", "seedance-2.5", tc.excluded, tc.faces)
		require.NoError(t, err)
		require.NotNil(t, ch)
		require.Equal(t, tc.want, ch.Id, tc.fields)
	}
	c := newTestGinContext()
	c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"resolution":"480p","duration":6,"ratio":"adaptive","generate_audio":true,"watermark":false,"content":[{"type":"image_url","image_url":{"url":"https://example.test/adult.jpg"},"role":"first_frame"}]}`))
	c.Request.Header.Set("Content-Type", "application/json")
	ch, err := SelectSeedanceCostChannel(c, "seedance", "seedance-2.5", nil, false)
	require.NoError(t, err)
	require.NotNil(t, ch)
	require.Equal(t, 701, ch.Id)
}
