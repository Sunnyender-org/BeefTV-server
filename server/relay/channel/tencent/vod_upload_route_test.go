package tencent

import (
	"context"
	"encoding/base64"
	"errors"
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/require"
)

func TestVODBase64ReferenceAndMaskUseStandardAPIWithinCloudLimits(t *testing.T) {
	info := vodTestInfo(vodImageBaseURL)
	image, err := common.Marshal("data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", 2_000_000))))
	require.NoError(t, err)
	mask, err := common.Marshal("data:image/png;base64,bWFzaw==")
	require.NoError(t, err)
	converted, err := (&VODImageAdaptor{}).ConvertImageRequest(nil, info, dto.ImageRequest{Prompt: "edit", Image: image, Mask: mask})
	require.NoError(t, err)
	require.Equal(t, vodImageBaseURL, info.ChannelBaseUrl)
	files := converted.(map[string]any)["FileInfos"].([]map[string]any)
	require.Len(t, files, 2)
	require.Equal(t, "Base64", files[0]["Type"])
	require.Equal(t, "mask", files[1]["ReferenceType"])
}

func TestVODBase64RouteRespectsFileAndEncodedBodyLimits(t *testing.T) {
	for _, tt := range []struct {
		base        string
		input, body int
		want        bool
		invalid     bool
	}{
		{vodImageBaseURL, 6_999_999, 9_999_999, false, false},
		{vodImageBaseURL, 7_000_000, 9_500_000, true, false},
		{vodImageBaseURL, 6_000_000, 10_000_000, true, false},
		{vodImageBaseURL, 7_000_001, 9_500_000, true, false},
		{vodImageBaseURL, 6_000_000, 10_000_001, true, false},
		{vodImageBaseURL, 50_000_000, 70_000_001, false, true},
		{"https://custom.example", 8_000_000, 11_000_000, false, false},
	} {
		got, err := vodImageRequiresCOS(tt.base, tt.input, tt.body)
		if tt.invalid {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		}
	}
}

func TestVODLargeReferenceAndMaskUploadBeforeFrozenContract(t *testing.T) {
	for _, fail := range []bool{false, true} {
		info := vodTestInfo(vodImageBaseURL)
		image, err := common.Marshal("data:image/png;base64," + base64.StdEncoding.EncodeToString(make([]byte, 7_000_000)))
		require.NoError(t, err)
		mask, _ := common.Marshal("data:image/png;base64,bWFzaw==")
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/images/edits", nil)
		uploads := 0
		a := &VODImageAdaptor{uploadReference: func(ctx context.Context, data []byte) (string, error) {
			uploads++
			if fail {
				return "", errors.New("upload unavailable")
			}
			return "https://private.cos.example/ref?signature=test", nil
		}}
		converted, err := a.ConvertImageRequest(c, info, dto.ImageRequest{Prompt: "edit", Image: image, Mask: mask})
		if fail {
			require.ErrorContains(t, err, "upload unavailable")
			require.Nil(t, converted)
			require.Equal(t, 1, uploads)
			continue
		}
		require.NoError(t, err)
		require.Equal(t, 2, uploads)
		require.Equal(t, vodImageBaseURL, info.ChannelBaseUrl)
		files := converted.(map[string]any)["FileInfos"].([]map[string]any)
		require.Len(t, files, 2)
		require.Equal(t, "mask", files[1]["ReferenceType"])
		for _, file := range files {
			require.Equal(t, "Url", file["Type"])
			require.NotContains(t, file, "Base64")
		}
		encoded, _ := common.Marshal(converted)
		require.Less(t, len(encoded), 1000)
		hash, err := imageContractHash(encoded, true)
		require.NoError(t, err)
		require.Equal(t, a.pricedContract, hash)
		files[0]["Url"] = "https://attacker.example/replacement"
		mutated, _ := common.Marshal(converted)
		hash, err = imageContractHash(mutated, true)
		require.NoError(t, err)
		require.NotEqual(t, a.pricedContract, hash)
	}
}

func TestVODURLReferencesNeverUploadOrChangeOrigin(t *testing.T) {
	info := vodTestInfo(vodImageBaseURL)
	ref, _ := common.Marshal("https://private.cos.example/large.png?signature=test")
	a := &VODImageAdaptor{uploadReference: func(context.Context, []byte) (string, error) {
		t.Fatal("URL must not be downloaded or uploaded")
		return "", nil
	}}
	result, err := a.ConvertImageRequest(nil, info, dto.ImageRequest{Prompt: "edit", Image: ref})
	require.NoError(t, err)
	require.Equal(t, vodImageBaseURL, info.ChannelBaseUrl)
	require.Equal(t, "Url", result.(map[string]any)["FileInfos"].([]map[string]any)[0]["Type"])
}
