package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestLegacyHistoryUnownedRejected(t *testing.T) {
	setupOnlineDraftControllerTestDB(t)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/online/migrations/legacy-history", map[string]any{
		"items": []map[string]any{
			{
				"source_id": "anon-local",
				"title":     "Old",
				"messages":  []map[string]any{{"role": "user", "content": "hi"}},
			},
			{
				"source_id":       "other-user",
				"claimed_user_id": 99,
				"title":           "Other",
				"messages":        []map[string]any{{"role": "user", "content": "nope"}},
			},
		},
	}, 1)
	ImportOnlineLegacyHistory(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	resp := decodeOnlineDraftAPIResponse(t, recorder.Body.Bytes())
	require.True(t, resp.Success)
	items, ok := resp.Data["items"].([]interface{})
	require.True(t, ok)
	require.Len(t, items, 2)
	first, _ := items[0].(map[string]interface{})
	second, _ := items[1].(map[string]interface{})
	require.Equal(t, "rejected", first["status"])
	require.Equal(t, "OWNERSHIP_UNCONFIRMED", first["code"])
	require.Equal(t, "rejected", second["status"])
	require.Equal(t, "OWNERSHIP_UNCONFIRMED", second["code"])

	count, err := model.CountChatSessionsByUser(1)
	require.NoError(t, err)
	require.EqualValues(t, 0, count)
}

func TestLegacyHistoryRetryDoesNotDuplicate(t *testing.T) {
	setupOnlineDraftControllerTestDB(t)
	body := map[string]any{
		"items": []map[string]any{
			{
				"source_id":       "browser-1",
				"claimed_user_id": 1,
				"title":           "Imported",
				"model":           "gpt-5.5",
				"messages": []map[string]any{
					{"role": "user", "content": "one"},
					{"role": "assistant", "content": "two"},
				},
			},
		},
	}
	firstCtx, firstRecorder := newAuthenticatedContext(t, http.MethodPost, "/api/online/migrations/legacy-history", body, 1)
	ImportOnlineLegacyHistory(firstCtx)
	require.Equal(t, http.StatusOK, firstRecorder.Code)
	first := decodeOnlineDraftAPIResponse(t, firstRecorder.Body.Bytes())
	items, ok := first.Data["items"].([]interface{})
	require.True(t, ok)
	row, _ := items[0].(map[string]interface{})
	require.Equal(t, "imported", row["status"])
	sessionID, _ := row["session_id"].(string)
	require.True(t, len(sessionID) > 0)

	retryCtx, retryRecorder := newAuthenticatedContext(t, http.MethodPost, "/api/online/migrations/legacy-history", body, 1)
	ImportOnlineLegacyHistory(retryCtx)
	retry := decodeOnlineDraftAPIResponse(t, retryRecorder.Body.Bytes())
	retryItems, ok := retry.Data["items"].([]interface{})
	require.True(t, ok)
	retryRow, _ := retryItems[0].(map[string]interface{})
	require.Equal(t, sessionID, retryRow["session_id"])
	require.Equal(t, "imported", retryRow["status"])

	sessions, err := model.CountChatSessionsByUser(1)
	require.NoError(t, err)
	require.EqualValues(t, 1, sessions)
	messages, err := model.CountChatMessagesByUserAndSession(1, sessionID)
	require.NoError(t, err)
	require.EqualValues(t, 2, messages)
}

func TestLegacyHistoryOwnershipIsolation(t *testing.T) {
	setupOnlineDraftControllerTestDB(t)
	ownerCtx, ownerRecorder := newAuthenticatedContext(t, http.MethodPost, "/api/online/migrations/legacy-history", map[string]any{
		"items": []map[string]any{
			{
				"source_id":       "iso-1",
				"claimed_user_id": "1",
				"title":           "Owner",
				"messages":        []map[string]any{{"role": "user", "content": "secret"}},
			},
		},
	}, 1)
	ImportOnlineLegacyHistory(ownerCtx)
	owner := decodeOnlineDraftAPIResponse(t, ownerRecorder.Body.Bytes())
	items, ok := owner.Data["items"].([]interface{})
	require.True(t, ok)
	row, _ := items[0].(map[string]interface{})
	sessionID, _ := row["session_id"].(string)
	require.Equal(t, "imported", row["status"])

	_, err := model.GetChatSessionByPublicID(2, sessionID)
	require.Error(t, err)

	strangerCtx, strangerRecorder := newAuthenticatedContext(t, http.MethodPost, "/api/online/migrations/legacy-history", map[string]any{
		"items": []map[string]any{
			{
				"source_id":       "iso-1",
				"claimed_user_id": 1,
				"title":           "Owner",
				"messages":        []map[string]any{{"role": "user", "content": "secret"}},
			},
		},
	}, 2)
	ImportOnlineLegacyHistory(strangerCtx)
	stranger := decodeOnlineDraftAPIResponse(t, strangerRecorder.Body.Bytes())
	strangerItems, ok := stranger.Data["items"].([]interface{})
	require.True(t, ok)
	strangerRow, _ := strangerItems[0].(map[string]interface{})
	require.Equal(t, "OWNERSHIP_UNCONFIRMED", strangerRow["code"])
	require.Nil(t, strangerRow["session_id"])
}
