package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type subscriptionAPIResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

func newSubscriptionPlanValidationContext(t *testing.T, method string, target string, body any) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	payload, err := common.Marshal(body)
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(method, target, bytes.NewReader(payload))
	ctx.Request.Header.Set("Content-Type", "application/json")
	return ctx, recorder
}

func decodeSubscriptionAPIResponse(t *testing.T, recorder *httptest.ResponseRecorder) subscriptionAPIResponse {
	t.Helper()
	var response subscriptionAPIResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	return response
}

func TestAdminCreateSubscriptionPlanRejectsNegativeDailyRefreshValues(t *testing.T) {
	cases := []struct {
		name       string
		limit      int
		validDays  int
		validFrom  int64
		validUntil int64
		amount     int64
		wantErrMsg string
	}{
		{
			name:       "negative limit",
			limit:      -1,
			amount:     100,
			wantErrMsg: "刷新次数不能为负数",
		},
		{
			name:       "negative validity days",
			limit:      1,
			validDays:  -1,
			amount:     100,
			wantErrMsg: "刷新有效天数不能为负数",
		},
		{
			name:       "negative validity time",
			limit:      1,
			validFrom:  -1,
			amount:     100,
			wantErrMsg: "刷新有效期时间不能为负数",
		},
		{
			name:       "negative amount",
			limit:      1,
			amount:     -100,
			wantErrMsg: "刷新额度不能为负数",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			req := AdminUpsertSubscriptionPlanRequest{
				Plan: model.SubscriptionPlan{
					Title:                  "invalid daily refresh",
					PriceAmount:            10,
					Currency:               "USD",
					DurationUnit:           model.SubscriptionDurationMonth,
					DurationValue:          1,
					TotalAmount:            1000,
					QuotaResetPeriod:       model.SubscriptionResetDaily,
					DailyRefreshEnabled:    true,
					DailyRefreshLimit:      tt.limit,
					DailyRefreshValidDays:  tt.validDays,
					DailyRefreshValidFrom:  tt.validFrom,
					DailyRefreshValidUntil: tt.validUntil,
					DailyRefreshAmount:     tt.amount,
				},
			}
			ctx, recorder := newSubscriptionPlanValidationContext(t, http.MethodPost, "/api/subscription/admin/plans", req)

			AdminCreateSubscriptionPlan(ctx)

			response := decodeSubscriptionAPIResponse(t, recorder)
			assert.False(t, response.Success)
			assert.Contains(t, response.Message, tt.wantErrMsg)
		})
	}
}

func TestAdminUpdateSubscriptionPlanRejectsNegativeDailyRefreshValidDays(t *testing.T) {
	req := AdminUpsertSubscriptionPlanRequest{
		Plan: model.SubscriptionPlan{
			Title:                 "invalid refresh validity",
			PriceAmount:           10,
			Currency:              "USD",
			DurationUnit:          model.SubscriptionDurationMonth,
			DurationValue:         1,
			TotalAmount:           1000,
			QuotaResetPeriod:      model.SubscriptionResetDaily,
			DailyRefreshEnabled:   true,
			DailyRefreshLimit:     1,
			DailyRefreshValidDays: -1,
		},
	}
	ctx, recorder := newSubscriptionPlanValidationContext(t, http.MethodPut, "/api/subscription/admin/plans/1", req)
	ctx.Params = gin.Params{{Key: "id", Value: "1"}}

	AdminUpdateSubscriptionPlan(ctx)

	response := decodeSubscriptionAPIResponse(t, recorder)
	assert.False(t, response.Success)
	assert.Contains(t, response.Message, "刷新有效天数不能为负数")
}

func TestAdminCreateSubscriptionPlanRejectsInvalidDailyRefreshTimeWindow(t *testing.T) {
	req := AdminUpsertSubscriptionPlanRequest{
		Plan: model.SubscriptionPlan{
			Title:                  "invalid refresh window",
			PriceAmount:            10,
			Currency:               "USD",
			DurationUnit:           model.SubscriptionDurationMonth,
			DurationValue:          1,
			TotalAmount:            1000,
			QuotaResetPeriod:       model.SubscriptionResetDaily,
			DailyRefreshEnabled:    true,
			DailyRefreshLimit:      1,
			DailyRefreshValidFrom:  200,
			DailyRefreshValidUntil: 100,
		},
	}
	ctx, recorder := newSubscriptionPlanValidationContext(t, http.MethodPost, "/api/subscription/admin/plans", req)

	AdminCreateSubscriptionPlan(ctx)

	response := decodeSubscriptionAPIResponse(t, recorder)
	assert.False(t, response.Success)
	assert.Contains(t, response.Message, "刷新结束时间必须晚于开始时间")
}

func TestAdminUpdateSubscriptionPlanRejectsInvalidDailyRefreshTimeWindow(t *testing.T) {
	req := AdminUpsertSubscriptionPlanRequest{
		Plan: model.SubscriptionPlan{
			Title:                  "invalid refresh window",
			PriceAmount:            10,
			Currency:               "USD",
			DurationUnit:           model.SubscriptionDurationMonth,
			DurationValue:          1,
			TotalAmount:            1000,
			QuotaResetPeriod:       model.SubscriptionResetDaily,
			DailyRefreshEnabled:    true,
			DailyRefreshLimit:      1,
			DailyRefreshValidFrom:  200,
			DailyRefreshValidUntil: 100,
		},
	}
	ctx, recorder := newSubscriptionPlanValidationContext(t, http.MethodPut, "/api/subscription/admin/plans/1", req)
	ctx.Params = gin.Params{{Key: "id", Value: "1"}}

	AdminUpdateSubscriptionPlan(ctx)

	response := decodeSubscriptionAPIResponse(t, recorder)
	assert.False(t, response.Success)
	assert.Contains(t, response.Message, "刷新结束时间必须晚于开始时间")
}
