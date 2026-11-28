package controller

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/console_setting"

	"github.com/stretchr/testify/require"
)

const statusCenterSecretFragment = "internal-channel-7.example.com/secret-path"

// setupStatusCenterTestDB seeds one enabled channel whose recent probe failed
// and whose error log line contains an internal-looking fragment, so the tests
// can assert that the public projection never carries either.
func setupStatusCenterTestDB(t *testing.T) *model.Channel {
	t.Helper()
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}))

	channel := &model.Channel{
		Name:   "status-center-channel",
		Key:    "sk-status-center-fixture",
		Status: common.ChannelStatusAutoDisabled,
		Models: "gpt-status-fixture",
		Group:  "default",
	}
	require.NoError(t, db.Create(channel).Error)

	now := time.Now().Unix()
	require.NoError(t, db.Create(&model.Log{
		UserId:    1,
		Type:      model.LogTypeError,
		ChannelId: channel.Id,
		ModelName: "gpt-status-fixture",
		Content:   "upstream error from https://" + statusCenterSecretFragment + " (HTTP 502)",
		CreatedAt: now,
	}).Error)
	require.NoError(t, db.Create(&model.Log{
		UserId:    1,
		Type:      model.LogTypeConsume,
		ChannelId: channel.Id,
		ModelName: "gpt-status-fixture",
		Content:   "",
		CreatedAt: now - 60,
	}).Error)

	return channel
}

// collectJSONKeys walks a decoded JSON document and returns every object key.
func collectJSONKeys(t *testing.T, value any, keys map[string]struct{}) {
	t.Helper()
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			keys[key] = struct{}{}
			collectJSONKeys(t, child, keys)
		}
	case []any:
		for _, child := range typed {
			collectJSONKeys(t, child, keys)
		}
	}
}

var internalOnlyStatusCenterFields = []string{
	"enabled_channels",
	"total_channels",
	"auto_disabled",
	"manual_disabled",
	"healthy_channels",
	"failed_channels",
	"stale_channels",
	"manual_disabled_channels",
	"recent_error_samples",
}

func TestPublicStatusCenterOmitsInternalChannelCountsAndRawErrors(t *testing.T) {
	setupStatusCenterTestDB(t)

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/status-center", nil, 0)
	GetStatusCenter(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)

	body := recorder.Body.String()
	require.NotContains(t, body, statusCenterSecretFragment,
		"raw error log content must not reach the public payload")
	for _, field := range internalOnlyStatusCenterFields {
		require.NotContains(t, body, field, "internal field %q leaked into the public payload", field)
	}

	var envelope struct {
		Success bool           `json:"success"`
		Data    map[string]any `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &envelope))
	require.True(t, envelope.Success)

	keys := map[string]struct{}{}
	collectJSONKeys(t, envelope.Data, keys)
	for _, field := range internalOnlyStatusCenterFields {
		_, present := keys[field]
		require.False(t, present, "internal field %q must be absent from the public DTO", field)
	}

	// The public status surface must still work: services with their health,
	// history and model list, plus the summary.
	services, ok := envelope.Data["services"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, services)
	service, ok := services[0].(map[string]any)
	require.True(t, ok)
	require.Contains(t, service, "status")
	require.Contains(t, service, "status_label")
	require.Contains(t, service, "history_bars")
	require.Contains(t, service, "models")
	require.Equal(t, "active_probe", service["status_source"])
	summary, ok := envelope.Data["summary"].(map[string]any)
	require.True(t, ok)
	require.Contains(t, summary, "overall_status")
	require.Contains(t, summary, "total_services")
}

func TestInternalStatusCenterKeepsTheOperatorView(t *testing.T) {
	setupStatusCenterTestDB(t)

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/status-center/internal", nil, 1)
	ctx.Set("role", common.RoleAdminUser)
	GetStatusCenterInternal(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)

	var envelope struct {
		Success bool           `json:"success"`
		Data    map[string]any `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &envelope))
	require.True(t, envelope.Success)

	services, ok := envelope.Data["services"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, services)
	service, ok := services[0].(map[string]any)
	require.True(t, ok)

	for _, field := range []string{
		"enabled_channels",
		"total_channels",
		"auto_disabled",
		"manual_disabled",
		"healthy_channels",
		"failed_channels",
		"stale_channels",
		"manual_disabled_channels",
		"recent_error_samples",
	} {
		_, present := service[field]
		require.True(t, present, "operator view must keep %q", field)
	}

	samples, ok := service["recent_error_samples"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, samples)
	require.Contains(t, samples[0], statusCenterSecretFragment,
		"the operator view is where the raw sample belongs")
}

func TestPublicStatusCenterRespectsSectionSwitches(t *testing.T) {
	setupStatusCenterTestDB(t)

	previousAnnouncements := console_setting.GetConsoleSetting().AnnouncementsEnabled
	console_setting.GetConsoleSetting().AnnouncementsEnabled = false
	t.Cleanup(func() {
		console_setting.GetConsoleSetting().AnnouncementsEnabled = previousAnnouncements
	})

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/status-center", nil, 0)
	GetStatusCenter(ctx)

	var envelope struct {
		Data struct {
			Announcements []any `json:"announcements"`
			Services      []any `json:"services"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &envelope))
	require.Empty(t, envelope.Data.Announcements,
		"a disabled announcement section stays empty; it is not reinterpreted")
	require.NotEmpty(t, envelope.Data.Services)
}

func TestPublicStatusCenterServiceProjectionIsExplicit(t *testing.T) {
	internal := statusCenterServiceItem{
		Key:                    "shared",
		Name:                   "Shared",
		Category:               "llm",
		Status:                 "outage",
		StatusLabel:            "Outage",
		StatusSource:           "active_probe",
		EnabledChannels:        7,
		TotalChannels:          9,
		AutoDisabled:           2,
		ManualDisabled:         1,
		HealthyChannels:        5,
		FailedChannels:         3,
		StaleChannels:          1,
		ManualDisabledChannels: 1,
		RecentSuccess:          10,
		RecentErrors:           4,
		RecentTotal:            14,
		SuccessRate:            0.71,
		Models:                 []string{"m1"},
		RecentErrorSamples:     []string{"internal only"},
		LastCheckedAt:          123,
		HistoryBars:            []string{"operational"},
	}

	public := internal.toPublic()
	require.Equal(t, internal.Key, public.Key)
	require.Equal(t, internal.Status, public.Status)
	require.Equal(t, internal.Models, public.Models)
	require.Equal(t, internal.HistoryBars, public.HistoryBars)
	require.Equal(t, internal.RecentTotal, public.RecentTotal)
	require.Equal(t, internal.SuccessRate, public.SuccessRate)

	payload, err := common.Marshal(public)
	require.NoError(t, err)
	encoded := string(payload)
	for _, field := range internalOnlyStatusCenterFields {
		require.False(t, strings.Contains(encoded, field), "public projection leaked %q", field)
	}
	require.NotContains(t, encoded, "internal only")
}
