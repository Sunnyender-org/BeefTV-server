package controller

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTokenHub3DCapabilitiesResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("ENTERPRISE_ENABLED", "true")

	// Enterprise host gets 200 with neutral credit_cny billing identifier.
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/3d/capabilities", nil)
	TokenHub3DCapabilities(c)

	require.Equal(t, http.StatusOK, rec.Code)
	var body struct {
		CreditPriceCNY  float64                       `json:"credit_price_cny"`
		SupportedModels []ratio_setting.Hy3DModelSpec `json:"supported_models"`
		Billing         string                        `json:"billing"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.InDelta(t, 0.12, body.CreditPriceCNY, 1e-9)
	require.Equal(t, "credit_cny", body.Billing)
	require.Len(t, body.SupportedModels, 2)

	// Non-enterprise host returns 404.
	recDomestic := httptest.NewRecorder()
	cDomestic, _ := gin.CreateTestContext(recDomestic)
	cDomestic.Request = httptest.NewRequest(http.MethodGet, "https://api.example.invalid/v1/3d/capabilities", nil)
	TokenHub3DCapabilities(cDomestic)
	require.Equal(t, http.StatusNotFound, recDomestic.Code)
}

func TestTokenHub3DAndPrevisModelCapabilitiesAndPricingProjection(t *testing.T) {
	// Hy3D models must project display name, credit_cny pricing, neutral "3d" endpoints, and display_kind="3d".
	hyEntry := dto.OpenAIModels{Id: ratio_setting.Hy3DModel}
	applyEnterpriseVideoModelCapabilities(&hyEntry)
	require.Equal(t, "混元 3D 3.6", hyEntry.DisplayName)
	require.NotNil(t, hyEntry.VideoCapabilities)
	require.Equal(t, "/v1/3d/tasks", hyEntry.VideoCapabilities["endpoint"])
	require.Equal(t, []string{"2k", "4k", "8k"}, hyEntry.VideoCapabilities["texRes"])
	require.Equal(t, float64(9.0), hyEntry.VideoPricing["reserve_cny"])
	endpoints, ok := enterpriseModelEndpointTypes(ratio_setting.Hy3DModel)
	require.True(t, ok)
	require.Equal(t, []constant.EndpointType{"3d"}, endpoints)
	require.Equal(t, "3d", enterpriseDisplayKind(ratio_setting.Hy3DModel, enterpriseModelPrice{Mode: "per_request", Unit: "credit"}))
	require.Equal(t, "每积分", officialPerRequestRatioLabel(&enterpriseModelPrice{ModelName: ratio_setting.Hy3DModel, Unit: "credit"}))

	// WAND Previs Pro defaults to 16:9, supports 30 images, duration range, multi-turn previousTaskId, outputsBlender=true, and display_kind="3d".
	proEntry := dto.OpenAIModels{Id: ratio_setting.WandVegaPrevisProModel}
	applyEnterpriseVideoModelCapabilities(&proEntry)
	require.Equal(t, "16:9", proEntry.VideoCapabilities["defaultRatio"])
	durationMeta, ok := proEntry.VideoCapabilities["duration"].(map[string]any)
	require.True(t, ok, "Previs video_capabilities must include duration for Go/TS normalizers")
	require.Equal(t, "range", durationMeta["selection"])
	require.Equal(t, 4, durationMeta["min"])
	require.Equal(t, 15, durationMeta["max"])
	require.Equal(t, 1, durationMeta["step"])
	require.Equal(t, 8, durationMeta["default"])
	refs := proEntry.VideoCapabilities["references"].(map[string]any)
	require.Equal(t, 30, refs["maxImages"])
	previsMeta := proEntry.VideoCapabilities["previs"].(map[string]any)
	require.Equal(t, true, previsMeta["outputsBlender"])
	require.Equal(t, true, previsMeta["previousTaskId"])
	require.Equal(t, float64(15.0), proEntry.VideoPricing["reserve_cny"])
	require.Equal(t, "3d", enterpriseDisplayKind(ratio_setting.WandVegaPrevisProModel, enterpriseModelPrice{Mode: "tokens"}))
	require.Equal(t, "3d", resolveDeclaredModelType(&proEntry))

	flashEntry := dto.OpenAIModels{Id: ratio_setting.WandVegaPrevisFlashModel}
	applyEnterpriseVideoModelCapabilities(&flashEntry)
	require.Equal(t, float64(5.0), flashEntry.VideoPricing["reserve_cny"])
	require.Equal(t, "3d", resolveDeclaredModelType(&flashEntry))

	// WAND Previs Lite reports outputsBlender=false.
	liteEntry := dto.OpenAIModels{Id: ratio_setting.WandVegaPrevisLiteModel}
	applyEnterpriseVideoModelCapabilities(&liteEntry)
	liteMeta := liteEntry.VideoCapabilities["previs"].(map[string]any)
	require.Equal(t, false, liteMeta["outputsBlender"])
	require.Equal(t, float64(1.0), liteEntry.VideoPricing["reserve_cny"])
	require.Equal(t, "3d", resolveDeclaredModelType(&liteEntry))

	// enterprisePriceRows wires ReserveCNY 15/5/1 for Previs (and omits it for non-Previs) without setting InvoiceBilling.
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"wand-vega-previs-1.0-pro":{"input_cny":70,"output_cny":350,"cache_read_cny":7,"cache_write_cny":87.5},
		"wand-vega-previs-1.0-flash":{"input_cny":14,"output_cny":70,"cache_read_cny":0.7,"cache_write_cny":28},
		"wand-vega-previs-1.0-lite":{"input_cny":0.7,"output_cny":3.5,"cache_read_cny":0.07,"cache_write_cny":1.4},
		"hy-image-v3":{"fixed_cny":0.20}
	}`))
	t.Cleanup(func() {
		_ = ratio_setting.UpdateEnterpriseCNYPricebook(`{}`)
	})
	rows := enterprisePriceRows([]model.Pricing{
		{ModelName: ratio_setting.WandVegaPrevisProModel},
		{ModelName: ratio_setting.WandVegaPrevisFlashModel},
		{ModelName: ratio_setting.WandVegaPrevisLiteModel},
		{ModelName: "hy-image-v3"},
	})
	byName := make(map[string]enterpriseModelPrice, len(rows))
	for _, r := range rows {
		byName[r.ModelName] = r
	}
	expectedReserves := map[string]float64{
		ratio_setting.WandVegaPrevisProModel:   15.0,
		ratio_setting.WandVegaPrevisFlashModel: 5.0,
		ratio_setting.WandVegaPrevisLiteModel:  1.0,
	}
	for id, wantReserve := range expectedReserves {
		row, exists := byName[id]
		require.True(t, exists, "missing enterprisePriceRows entry for %s", id)
		require.Equal(t, "3d", row.DisplayKind, id)
		require.Nil(t, row.InvoiceBilling, id)
		require.NotNil(t, row.ReserveCNY, id)
		require.InDelta(t, wantReserve, *row.ReserveCNY, 1e-9, id)
		rawJSON, err := json.Marshal(row)
		require.NoError(t, err)
		require.Contains(t, string(rawJSON), `"reserve_cny"`, id)
	}
	nonPrevisRow, exists := byName["hy-image-v3"]
	require.True(t, exists)
	require.Nil(t, nonPrevisRow.ReserveCNY)
	nonPrevisJSON, err := json.Marshal(nonPrevisRow)
	require.NoError(t, err)
	require.NotContains(t, string(nonPrevisJSON), `"reserve_cny"`)

	flashRow := byName[ratio_setting.WandVegaPrevisFlashModel]
	flashTable, ok := pricingTableFromEnterpriseRow(flashRow)
	require.True(t, ok)
	est := quotePricingTarget(flashTable, PricingEstimateTarget{
		Model:      ratio_setting.WandVegaPrevisFlashModel,
		Kind:       "video",
		Resolution: "720p",
		Seconds:    8,
	})
	require.NotNil(t, est.Reserve)
	require.InDelta(t, 5.0, *est.Reserve, 1e-9)
	require.Equal(t, "先扣 ¥5，账单核对后按实际结算", est.Text)

	// Non-enterprise domestic group (workbuddy) must NOT expose enterprise-only Hy3D or Previs models.
	require.False(t, modelHasConfiguredPriceForGroup(ratio_setting.Hy3DModel, ratio_setting.WorkBuddyCNYPricebookGroup, false))
	require.False(t, modelHasConfiguredPriceForGroup(ratio_setting.WandVegaPrevisProModel, ratio_setting.WorkBuddyCNYPricebookGroup, false))
	require.True(t, modelHasConfiguredPriceForGroup(ratio_setting.Hy3DModel, ratio_setting.EnterpriseBillingGroup, false))
	require.True(t, modelHasConfiguredPriceForGroup(ratio_setting.WandVegaPrevisProModel, ratio_setting.EnterpriseBillingGroup, false))
}

func TestWriteTokenHub3DContentGuardsAndChunkedLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// 1) Non-success task returns 409 Conflict.
	recPending := httptest.NewRecorder()
	cPending, _ := gin.CreateTestContext(recPending)
	cPending.Request = httptest.NewRequest(http.MethodGet, "/v1/3d/tasks/t1/content", nil)
	writeTokenHub3DContent(cPending, &model.Task{
		TaskID:   "t1",
		Platform: constant.TaskPlatformTokenHub3D,
		Status:   model.TaskStatusInProgress,
	})
	require.Equal(t, http.StatusConflict, recPending.Code)

	// 2) Initial loopback URL is blocked with 502 (even when global fetch setting would otherwise allow private IPs).
	recLoopback := httptest.NewRecorder()
	cLoopback, _ := gin.CreateTestContext(recLoopback)
	cLoopback.Request = httptest.NewRequest(http.MethodGet, "/v1/3d/tasks/t2/content?format=glb", nil)
	writeTokenHub3DContent(cLoopback, &model.Task{
		TaskID:   "t2",
		Platform: constant.TaskPlatformTokenHub3D,
		Status:   model.TaskStatusSuccess,
		Data:     []byte(`{"data":[{"type":"glb","url":"https://127.0.0.1:9999/model.glb"}]}`),
	})
	require.Equal(t, http.StatusBadGateway, recLoopback.Code)

	// 3) Redirect validator directly rejects HTTP downgrade, loopback/private IPs, >5 hops, and strips Authorization.
	protection, err := common.NewSSRFProtection(false, false, false, nil, nil, nil, true)
	require.NoError(t, err)
	ssrfCheck := func(next *http.Request, _ []*http.Request) error {
		return protection.ValidateURL(next.URL.String())
	}
	reqHTTP, _ := http.NewRequest(http.MethodGet, "http://files.example.com/a.glb", nil)
	require.Error(t, service.ValidateTokenHub3DRedirect(ssrfCheck, reqHTTP, []*http.Request{{}}))
	reqLoopback, _ := http.NewRequest(http.MethodGet, "https://127.0.0.1/secret.glb", nil)
	require.Error(t, service.ValidateTokenHub3DRedirect(ssrfCheck, reqLoopback, []*http.Request{{}}))
	reqPrivate, _ := http.NewRequest(http.MethodGet, "https://10.0.0.1/secret.glb", nil)
	require.Error(t, service.ValidateTokenHub3DRedirect(ssrfCheck, reqPrivate, []*http.Request{{}}))
	reqTooMany := &http.Request{URL: &url.URL{Scheme: "https", Host: "93.184.216.34", Path: "/a.glb"}, Header: http.Header{}}
	require.Error(t, service.ValidateTokenHub3DRedirect(ssrfCheck, reqTooMany, make([]*http.Request, 5)))
	reqSafe := &http.Request{URL: &url.URL{Scheme: "https", Host: "93.184.216.34", Path: "/a.glb"}, Header: http.Header{"Authorization": []string{"Bearer secret"}}}
	require.NoError(t, service.ValidateTokenHub3DRedirect(ssrfCheck, reqSafe, []*http.Request{{}}))
	require.Empty(t, reqSafe.Header.Get("Authorization"))

	// 4) Chunked (ContentLength = -1) oversize response returns 413 instead of truncated 200.
	recOversize := httptest.NewRecorder()
	cOversize, _ := gin.CreateTestContext(recOversize)
	cOversize.Request = httptest.NewRequest(http.MethodGet, "/v1/3d/tasks/t3/content?format=glb", nil)
	oversizeResp := &http.Response{
		StatusCode:    http.StatusOK,
		ContentLength: -1,
		Header:        http.Header{"Content-Type": []string{"application/octet-stream"}},
		Body:          io.NopCloser(bytes.NewReader(bytes.Repeat([]byte("a"), 2048))),
	}
	writeTokenHub3DContentFromResponse(cOversize, &model.Task{TaskID: "t3"}, "glb", "https://files.example.com/t3.glb", oversizeResp, 1024)
	require.Equal(t, http.StatusRequestEntityTooLarge, recOversize.Code)

	// 5) Chunked response within limit succeeds with 200 and exact Content-Length.
	recOK := httptest.NewRecorder()
	cOK, _ := gin.CreateTestContext(recOK)
	cOK.Request = httptest.NewRequest(http.MethodGet, "/v1/3d/tasks/t4/content?format=glb", nil)
	okPayload := []byte("glTF-mesh-payload")
	okResp := &http.Response{
		StatusCode:    http.StatusOK,
		ContentLength: -1,
		Header:        http.Header{"Content-Type": []string{"application/octet-stream"}},
		Body:          io.NopCloser(bytes.NewReader(okPayload)),
	}
	writeTokenHub3DContentFromResponse(cOK, &model.Task{TaskID: "t4"}, "glb", "https://files.example.com/t4.glb", okResp, 1024)
	require.Equal(t, http.StatusOK, recOK.Code)
	require.Equal(t, "model/gltf-binary", recOK.Header().Get("Content-Type"))
	require.Equal(t, "17", recOK.Header().Get("Content-Length"))
	require.Equal(t, okPayload, recOK.Body.Bytes())

	// 6) hy-3d-3.6 format=obj returning a .zip archive uses application/zip and .zip filename.
	recObjZip := httptest.NewRecorder()
	cObjZip, _ := gin.CreateTestContext(recObjZip)
	cObjZip.Request = httptest.NewRequest(http.MethodGet, "/v1/3d/tasks/t5/content?format=obj", nil)
	zipPayload := []byte("PK\x03\x04dummy-obj-zip")
	zipResp := &http.Response{
		StatusCode:    http.StatusOK,
		ContentLength: int64(len(zipPayload)),
		Header:        http.Header{"Content-Type": []string{"application/octet-stream"}},
		Body:          io.NopCloser(bytes.NewReader(zipPayload)),
	}
	writeTokenHub3DContentFromResponse(cObjZip, &model.Task{TaskID: "t5"}, "obj", "https://files.example.com/3d/output/abc_0.zip?sig=1", zipResp, 1024)
	require.Equal(t, http.StatusOK, recObjZip.Code)
	require.Equal(t, "application/zip", recObjZip.Header().Get("Content-Type"))
	require.Equal(t, `attachment; filename="t5-obj.zip"`, recObjZip.Header().Get("Content-Disposition"))

	// 7) Ark Seed3D 3.0 transparently unpacks model.glb from upstream .zip when format=glb,
	//    and streams the raw .zip archive when format=zip.
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	fw, zwErr := zw.Create("nested/model.glb")
	require.NoError(t, zwErr)
	glbBytes := []byte("glTF\x02\x00\x00\x00seed3d-mesh-data")
	_, zwErr = fw.Write(glbBytes)
	require.NoError(t, zwErr)
	require.NoError(t, zw.Close())

	seedTask := &model.Task{TaskID: "t6", Platform: constant.TaskPlatformArkSeed3D}
	recSeedGLB := httptest.NewRecorder()
	cSeedGLB, _ := gin.CreateTestContext(recSeedGLB)
	cSeedGLB.Request = httptest.NewRequest(http.MethodGet, "/v1/3d/tasks/t6/content?format=glb", nil)
	seedZipResp := &http.Response{
		StatusCode:    http.StatusOK,
		ContentLength: int64(zipBuf.Len()),
		Header:        http.Header{"Content-Type": []string{"application/zip"}},
		Body:          io.NopCloser(bytes.NewReader(zipBuf.Bytes())),
	}
	writeTokenHub3DContentFromResponse(cSeedGLB, seedTask, "glb", "https://tos.example.com/seed3d.zip", seedZipResp, 4096)
	require.Equal(t, http.StatusOK, recSeedGLB.Code)
	require.Equal(t, "model/gltf-binary", recSeedGLB.Header().Get("Content-Type"))
	require.Equal(t, `attachment; filename="t6.glb"`, recSeedGLB.Header().Get("Content-Disposition"))
	require.Equal(t, glbBytes, recSeedGLB.Body.Bytes())

	recSeedZip := httptest.NewRecorder()
	cSeedZip, _ := gin.CreateTestContext(recSeedZip)
	cSeedZip.Request = httptest.NewRequest(http.MethodGet, "/v1/3d/tasks/t6/content?format=zip", nil)
	seedZipResp2 := &http.Response{
		StatusCode:    http.StatusOK,
		ContentLength: int64(zipBuf.Len()),
		Header:        http.Header{"Content-Type": []string{"application/zip"}},
		Body:          io.NopCloser(bytes.NewReader(zipBuf.Bytes())),
	}
	writeTokenHub3DContentFromResponse(cSeedZip, seedTask, "zip", "https://tos.example.com/seed3d.zip", seedZipResp2, 4096)
	require.Equal(t, http.StatusOK, recSeedZip.Code)
	require.Equal(t, "application/zip", recSeedZip.Header().Get("Content-Type"))
	require.Equal(t, `attachment; filename="t6.zip"`, recSeedZip.Header().Get("Content-Disposition"))
	require.Equal(t, zipBuf.Bytes(), recSeedZip.Body.Bytes())

	// 8) Ark Seed3D 3.0 preserves full .zip for multi-file formats like obj (so .mtl/textures are not dropped).
	var objZipBuf bytes.Buffer
	ozw := zip.NewWriter(&objZipBuf)
	ofw, oErr := ozw.Create("model.obj")
	require.NoError(t, oErr)
	_, _ = ofw.Write([]byte("v 0 0 0\n"))
	mfw, mErr := ozw.Create("model.mtl")
	require.NoError(t, mErr)
	_, _ = mfw.Write([]byte("newmtl mat0\n"))
	require.NoError(t, ozw.Close())

	recSeedObj := httptest.NewRecorder()
	cSeedObj, _ := gin.CreateTestContext(recSeedObj)
	cSeedObj.Request = httptest.NewRequest(http.MethodGet, "/v1/3d/tasks/t7/content?format=obj", nil)
	writeTokenHub3DContentFromResponse(cSeedObj, &model.Task{TaskID: "t7", Platform: constant.TaskPlatformArkSeed3D}, "obj", "https://tos.example.com/model_obj.zip", &http.Response{
		StatusCode:    http.StatusOK,
		ContentLength: int64(objZipBuf.Len()),
		Header:        http.Header{"Content-Type": []string{"application/zip"}},
		Body:          io.NopCloser(bytes.NewReader(objZipBuf.Bytes())),
	}, 4096)
	require.Equal(t, http.StatusOK, recSeedObj.Code)
	require.Equal(t, "application/zip", recSeedObj.Header().Get("Content-Type"))
	require.Equal(t, `attachment; filename="t7-obj.zip"`, recSeedObj.Header().Get("Content-Disposition"))
	require.Equal(t, objZipBuf.Bytes(), recSeedObj.Body.Bytes())

	// 9) Ark Seed3D 3.0 rejects zip-bomb (small compressed size expanding past maxBytes) with 413 before 200 OK.
	var bombZipBuf bytes.Buffer
	bzw := zip.NewWriter(&bombZipBuf)
	bfw, bErr := bzw.Create("model.glb")
	require.NoError(t, bErr)
	_, _ = bfw.Write(bytes.Repeat([]byte{0x00}, 8192))
	require.NoError(t, bzw.Close())
	require.Less(t, bombZipBuf.Len(), 1024)

	recBomb := httptest.NewRecorder()
	cBomb, _ := gin.CreateTestContext(recBomb)
	cBomb.Request = httptest.NewRequest(http.MethodGet, "/v1/3d/tasks/t8/content?format=glb", nil)
	writeTokenHub3DContentFromResponse(cBomb, &model.Task{TaskID: "t8", Platform: constant.TaskPlatformArkSeed3D}, "glb", "https://tos.example.com/bomb.zip", &http.Response{
		StatusCode:    http.StatusOK,
		ContentLength: int64(bombZipBuf.Len()),
		Header:        http.Header{"Content-Type": []string{"application/zip"}},
		Body:          io.NopCloser(bytes.NewReader(bombZipBuf.Bytes())),
	}, 1024)
	require.Equal(t, http.StatusRequestEntityTooLarge, recBomb.Code)

	// 10) Ark Seed3D 3.0 rejects corrupted CRC entry inside zip with 502 before 200 OK.
	corruptZip := append([]byte(nil), zipBuf.Bytes()...)
	// Flip a byte inside the stored/compressed payload of nested/model.glb to break CRC32.
	if idx := bytes.Index(corruptZip, []byte("seed3d-mesh")); idx >= 0 {
		corruptZip[idx] ^= 0xff
	} else {
		corruptZip[len(corruptZip)/3] ^= 0xff
	}
	recCorrupt := httptest.NewRecorder()
	cCorrupt, _ := gin.CreateTestContext(recCorrupt)
	cCorrupt.Request = httptest.NewRequest(http.MethodGet, "/v1/3d/tasks/t9/content?format=glb", nil)
	writeTokenHub3DContentFromResponse(cCorrupt, &model.Task{TaskID: "t9", Platform: constant.TaskPlatformArkSeed3D}, "glb", "https://tos.example.com/corrupt.zip", &http.Response{
		StatusCode:    http.StatusOK,
		ContentLength: int64(len(corruptZip)),
		Header:        http.Header{"Content-Type": []string{"application/zip"}},
		Body:          io.NopCloser(bytes.NewReader(corruptZip)),
	}, 4096)
	require.Equal(t, http.StatusBadGateway, recCorrupt.Code)
}
