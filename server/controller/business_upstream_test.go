package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGetBusinessUpstreamMarginValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/api/business/upstream-margin", GetBusinessUpstreamMargin)

	cases := []struct {
		name  string
		query string
		want  string
	}{
		{"invalid_tz", "?tz=Mars/Phobos", "无效时区"},
		{"unsupported_provider", "?provider=aws", "仅支持 all、tencent 或 byteplus"},
		{"invalid_month_format", "?month=2026-13", "YYYY-MM"},
		{"future_month", "?month=2099-01", "不能查询未来月份"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/business/upstream-margin"+tc.query, nil)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			require.Equal(t, http.StatusBadRequest, rec.Code)
			var body struct {
				Success bool   `json:"success"`
				Message string `json:"message"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			require.False(t, body.Success)
			require.Contains(t, body.Message, tc.want)
		})
	}
}
