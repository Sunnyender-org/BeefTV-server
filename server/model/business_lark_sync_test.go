package model

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestBusinessLarkTenantAccessToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/open-apis/auth/v3/tenant_access_token/internal", r.URL.Path)
		var body map[string]string
		require.NoError(t, common.DecodeJson(r.Body, &body))
		require.Equal(t, "app-id", body["app_id"])
		require.Equal(t, "app-secret", body["app_secret"])
		writeBusinessLarkTestJSON(t, w, map[string]interface{}{
			"code":                0,
			"msg":                 "success",
			"tenant_access_token": "tenant-token",
		})
	}))
	defer server.Close()

	token, err := businessLarkTenantAccessToken(t.Context(), businessLarkConfig{
		AppID:      "app-id",
		AppSecret:  "app-secret",
		APIBaseURL: server.URL,
	})

	require.NoError(t, err)
	require.Equal(t, "tenant-token", token)
}

func TestBusinessLarkRecordListOpenAPI(t *testing.T) {
	fields := []string{"日期", "金额"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, "/open-apis/bitable/v1/apps/app-token/tables/tblTest/records", r.URL.Path)
		require.Equal(t, "Bearer tenant-token", r.Header.Get("Authorization"))
		require.Equal(t, "200", r.URL.Query().Get("page_size"))
		require.Empty(t, r.URL.Query().Get("field_names"))
		writeBusinessLarkTestJSON(t, w, map[string]interface{}{
			"code": 0,
			"msg":  "success",
			"data": map[string]interface{}{
				"has_more":   true,
				"page_token": "next-page",
				"items": []interface{}{
					map[string]interface{}{
						"record_id": "rec1",
						"fields": map[string]interface{}{
							"日期": "2026-06-28",
							"金额": 123.45,
						},
					},
				},
			},
		})
	}))
	defer server.Close()

	page, err := businessLarkRecordListOpenAPI(t.Context(), businessLarkConfig{
		BaseToken:         "app-token",
		APIBaseURL:        server.URL,
		TenantAccessToken: "tenant-token",
	}, "tblTest", fields, "")

	require.NoError(t, err)
	require.True(t, page.Ok)
	require.True(t, page.Data.HasMore)
	require.Equal(t, "next-page", page.Data.PageToken)
	require.Equal(t, []string{"rec1"}, page.Data.RecordIDs)
	require.Equal(t, fields, page.Data.Fields)
	require.Equal(t, "2026-06-28", page.Data.Rows[0][0])
	require.Equal(t, 123.45, page.Data.Rows[0][1])
}

func TestSyncBusinessLarkRecordsRemovesEntriesMissingFromCompletedScan(t *testing.T) {
	truncateTables(t)
	for _, recordID := range []string{"rec-keep", "rec-deleted"} {
		require.NoError(t, CreateBusinessCostEntry(&BusinessCostEntry{
			Date:           "2026-07-14",
			Category:       "模型渠道",
			Source:         recordID,
			AmountCNY:      1015,
			Direction:      BusinessCostDirectionExpense,
			Status:         BusinessCostStatusConfirmed,
			ExternalID:     recordID,
			ExternalSource: businessLarkSourceCostCenter,
		}))
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodGet, r.Method)
		writeBusinessLarkTestJSON(t, w, map[string]interface{}{
			"code": 0,
			"msg":  "success",
			"data": map[string]interface{}{
				"has_more": false,
				"items": []interface{}{
					map[string]interface{}{
						"record_id": "rec-keep",
						"fields": map[string]interface{}{
							"日期": "2026-07-14",
						},
					},
				},
			},
		})
	}))
	defer server.Close()

	result, err := syncBusinessLarkRecords(
		t.Context(),
		businessLarkConfig{
			BaseToken:         "app-token",
			APIBaseURL:        server.URL,
			TenantAccessToken: "tenant-token",
		},
		"tblCost",
		[]string{"日期"},
		businessLarkSourceCostCenter,
		func(_ map[string]interface{}, recordID string) (*BusinessCostEntry, bool, string) {
			return &BusinessCostEntry{
				Date:           "2026-07-14",
				Category:       "模型渠道",
				Source:         recordID,
				AmountCNY:      1015,
				Direction:      BusinessCostDirectionExpense,
				Status:         BusinessCostStatusConfirmed,
				ExternalID:     recordID,
				ExternalSource: businessLarkSourceCostCenter,
			}, true, ""
		},
	)
	require.NoError(t, err)
	require.Equal(t, 1, result.Deleted)

	var externalIDs []string
	require.NoError(t, DB.Model(&BusinessCostEntry{}).
		Where("external_source = ?", businessLarkSourceCostCenter).
		Order("external_id ASC").
		Pluck("external_id", &externalIDs).Error)
	require.Equal(t, []string{"rec-keep"}, externalIDs)

	amountByDate, total, err := businessAmountByDate("2026-07-14", "2026-07-14", BusinessCostDirectionExpense)
	require.NoError(t, err)
	require.InDelta(t, 1015, total, 0.000001)
	require.InDelta(t, 1015, amountByDate["2026-07-14"], 0.000001)
}

func TestSyncBusinessLarkRecordsDoesNotDeleteAfterIncompletePagination(t *testing.T) {
	truncateTables(t)
	require.NoError(t, CreateBusinessCostEntry(&BusinessCostEntry{
		Date:           "2026-07-14",
		Category:       "模型渠道",
		Source:         "stale-until-complete",
		AmountCNY:      1015,
		Direction:      BusinessCostDirectionExpense,
		Status:         BusinessCostStatusConfirmed,
		ExternalID:     "rec-unseen-page",
		ExternalSource: businessLarkSourceCostCenter,
	}))

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeBusinessLarkTestJSON(t, w, map[string]interface{}{
			"code": 0,
			"msg":  "success",
			"data": map[string]interface{}{
				"has_more":   true,
				"page_token": "",
				"items":      []interface{}{},
			},
		})
	}))
	defer server.Close()

	_, err := syncBusinessLarkRecords(
		t.Context(),
		businessLarkConfig{
			BaseToken:         "app-token",
			APIBaseURL:        server.URL,
			TenantAccessToken: "tenant-token",
		},
		"tblCost",
		[]string{"日期"},
		businessLarkSourceCostCenter,
		func(_ map[string]interface{}, _ string) (*BusinessCostEntry, bool, string) {
			return nil, false, ""
		},
	)
	require.EqualError(t, err, "飞书分页未完成：缺少 page_token")

	var count int64
	require.NoError(t, DB.Model(&BusinessCostEntry{}).
		Where("external_source = ?", businessLarkSourceCostCenter).
		Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestLarkDateParsesOpenAPIMilliseconds(t *testing.T) {
	expected := time.Date(2026, 6, 28, 0, 0, 0, 0, time.Local)
	require.Equal(t, "2026-06-28", larkDate(float64(expected.UnixMilli())))
	require.Equal(t, "2026-06-28", larkDate(strconvFormatInt(expected.UnixMilli())))
}

func writeBusinessLarkTestJSON(t *testing.T, w http.ResponseWriter, payload interface{}) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	data, err := common.Marshal(payload)
	require.NoError(t, err)
	_, err = w.Write(data)
	require.NoError(t, err)
}

func strconvFormatInt(value int64) string {
	return strconv.FormatInt(value, 10)
}
