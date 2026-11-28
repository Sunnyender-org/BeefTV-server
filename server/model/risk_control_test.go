package model

import (
	"database/sql"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRiskControlTablesMigrateOnSQLite(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&RiskIdentityMapping{}, &RiskEvent{}, &RiskUserState{}, &RiskProviderState{}, &RiskNotificationClaim{}, &RiskReviewItem{}))

	require.True(t, db.Migrator().HasTable(&RiskIdentityMapping{}))
	require.True(t, db.Migrator().HasTable(&RiskEvent{}))
	require.True(t, db.Migrator().HasTable(&RiskUserState{}))
	require.True(t, db.Migrator().HasTable(&RiskProviderState{}))
	require.True(t, db.Migrator().HasTable(&RiskNotificationClaim{}))
	require.True(t, db.Migrator().HasTable(&RiskReviewItem{}))
}

func TestClaimRiskCyberWarningEventConcurrentCreatesOneClaim(t *testing.T) {
	dsn := "file:" + filepath.Join(t.TempDir(), "risk-cyber-warning-claim.db") + "?_busy_timeout=5000&_journal_mode=WAL"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(8)
	sqlDB.SetMaxIdleConns(8)
	require.NoError(t, db.AutoMigrate(&User{}, &RiskEvent{}, &RiskNotificationClaim{}))
	require.NoError(t, db.Create(&User{
		Id:       620,
		Username: "risk-cyber-warning-claim-user",
		Status:   common.UserStatusEnabled,
		AffCode:  "risk-cyber-warning-claim-620",
	}).Error)

	oldDB := DB
	DB = db
	t.Cleanup(func() {
		DB = oldDB
		_ = sqlDB.Close()
	})

	type claimResult struct {
		claimed bool
		err     error
	}
	runConcurrentClaims := func(now time.Time, requestID string) int {
		t.Helper()
		const n = 8
		results := make(chan claimResult, n)
		var wg sync.WaitGroup
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				event := &RiskEvent{
					UserId:    620,
					Provider:  RiskProviderOpenAI,
					CreatedAt: now,
				}
				warningEvent := &RiskEvent{
					RequestId: requestID,
					UserId:    620,
					Provider:  RiskProviderOpenAI,
					Source:    RiskSourceAuto,
					Signal:    RiskSignalAutoCyberWarning,
					Severity:  RiskSeverityInfo,
					Action:    RiskActionLog,
					CreatedAt: now,
				}
				claimed, claimErr := ClaimRiskCyberWarningEvent(event, warningEvent, now.Add(-24*time.Hour))
				results <- claimResult{claimed: claimed, err: claimErr}
			}()
		}
		wg.Wait()
		close(results)

		claimCount := 0
		for result := range results {
			require.NoError(t, result.err)
			if result.claimed {
				claimCount++
			}
		}
		return claimCount
	}

	now := time.Now()
	require.Equal(t, 1, runConcurrentClaims(now, "req-cyber-warning-claim"))

	var claim RiskNotificationClaim
	require.NoError(t, db.Where(
		"user_id = ? AND provider = ? AND kind = ?",
		620,
		RiskProviderOpenAI,
		RiskNotificationKindCyberFirstWarning,
	).First(&claim).Error)
	require.NoError(t, db.Model(&claim).Update("claimed_at", now.Add(-25*time.Hour)).Error)
	require.Equal(t, 1, runConcurrentClaims(now.Add(time.Minute), "req-cyber-warning-renewed-claim"))

	var warningCount int64
	require.NoError(t, db.Model(&RiskEvent{}).Where(
		"user_id = ? AND source = ? AND signal = ?",
		620,
		RiskSourceAuto,
		RiskSignalAutoCyberWarning,
	).Count(&warningCount).Error)
	require.Equal(t, int64(2), warningCount)
}

func TestClaimRiskCyberWarningEventRollsBackClaimWhenAuditInsertFails(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&User{}, &RiskNotificationClaim{}))
	require.NoError(t, db.Create(&User{
		Id:       621,
		Username: "risk-cyber-warning-rollback-user",
		Status:   common.UserStatusEnabled,
		AffCode:  "risk-cyber-warning-rollback-621",
	}).Error)

	oldDB := DB
	DB = db
	t.Cleanup(func() {
		DB = oldDB
		_ = sqlDB.Close()
	})

	now := time.Now()
	event := &RiskEvent{
		Id:        987,
		UserId:    621,
		Provider:  RiskProviderOpenAI,
		CreatedAt: now,
	}
	warningEvent := &RiskEvent{
		RequestId: "req-cyber-warning-rollback",
		UserId:    621,
		Provider:  RiskProviderOpenAI,
		Source:    RiskSourceAuto,
		Signal:    RiskSignalAutoCyberWarning,
		Severity:  RiskSeverityInfo,
		Action:    RiskActionLog,
		CreatedAt: now,
	}

	claimed, err := ClaimRiskCyberWarningEvent(event, warningEvent, now.Add(-24*time.Hour))
	require.Error(t, err)
	require.False(t, claimed)
	var claimCount int64
	require.NoError(t, db.Model(&RiskNotificationClaim{}).Count(&claimCount).Error)
	require.Zero(t, claimCount)

	require.NoError(t, db.AutoMigrate(&RiskEvent{}))
	claimed, err = ClaimRiskCyberWarningEvent(event, warningEvent, now.Add(-24*time.Hour))
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, db.Model(&RiskNotificationClaim{}).Count(&claimCount).Error)
	require.Equal(t, int64(1), claimCount)
}

func TestListRiskEventAuditFiltersAndEnrichesProviderAlerts(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&User{}, &Token{}, &Channel{}, &RiskEvent{}, &RiskReviewItem{}))

	oldDB := DB
	DB = db
	t.Cleanup(func() {
		DB = oldDB
	})

	require.NoError(t, db.Create(&User{
		Id:       1290,
		Username: "risk-audit-user",
		Status:   common.UserStatusEnabled,
		AffCode:  "risk-audit-1290",
	}).Error)
	require.NoError(t, db.Create(&Token{
		Id:     2290,
		UserId: 1290,
		Key:    "risk-audit-token",
		Name:   "audit token",
		Group:  "gpt-pro",
	}).Error)
	require.NoError(t, db.Create(&Channel{
		Id:     167,
		Type:   57,
		Key:    "risk-audit-channel-key",
		Name:   "provider-account@example.com",
		Models: "gpt-5.5",
		Group:  "gpt-pro",
	}).Error)

	cyberEvent := &RiskEvent{
		RequestId: "req-cyber-audit",
		UserId:    1290,
		TokenId:   2290,
		ChannelId: 167,
		ModelName: "gpt-5.5",
		Provider:  RiskProviderOpenAI,
		Source:    RiskSourceUpstreamPolicyError,
		Signal:    RiskSignalPolicyViolation,
		Severity:  RiskSeverityHigh,
		Action:    RiskActionReview,
		MetadataJson: `{
			"policy_family": "cyber_policy",
			"upstream_error_code": "cyber_policy",
			"upstream_error_type": "invalid_request"
		}`,
		CreatedAt: time.Now().Add(-time.Hour),
	}
	require.NoError(t, RecordRiskEvent(cyberEvent))
	require.NoError(t, UpsertRiskReviewItemFromEvent(cyberEvent, "cyber policy audit"))

	whitelistedEvent := &RiskEvent{
		RequestId:    "req-whitelisted-audit",
		UserId:       1290,
		TokenId:      2290,
		ChannelId:    167,
		ModelName:    "gpt-5.5",
		Provider:     RiskProviderOpenAI,
		Source:       RiskSourceOpenAIModeration,
		Signal:       RiskSignalModerationFlagged,
		Severity:     RiskSeverityMedium,
		Action:       RiskActionLog,
		MetadataJson: `{"risk_whitelisted":true,"top_category":"violence","top_score":0.35}`,
		CreatedAt:    time.Now(),
	}
	require.NoError(t, RecordRiskEvent(whitelistedEvent))

	items, total, summary, err := ListRiskEventAudit(RiskEventAuditFilter{
		PolicyFamily: "cyber_policy",
		ChannelId:    167,
	}, 0, 20)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Equal(t, int64(1), summary.Total)
	require.Equal(t, int64(1), summary.CyberPolicyEvents)
	require.Equal(t, int64(0), summary.WhitelistedEvents)
	require.Equal(t, int64(1), summary.DistinctUsers)
	require.Equal(t, int64(1), summary.DistinctChannels)
	require.Len(t, items, 1)
	require.Equal(t, "risk-audit-user", items[0].Username)
	require.Equal(t, common.UserStatusEnabled, items[0].CurrentUserStatus)
	require.Equal(t, "audit token", items[0].TokenName)
	require.Equal(t, "provider-account@example.com", items[0].ChannelName)
	require.Equal(t, "cyber_policy", items[0].PolicyFamily)
	require.Equal(t, "cyber_policy", items[0].UpstreamErrorCode)
	require.Equal(t, "invalid_request", items[0].UpstreamErrorType)
	require.True(t, items[0].ProviderAccountAlert)
	require.NotZero(t, items[0].ReviewItemId)
	require.Equal(t, RiskReviewStatusOpen, items[0].ReviewStatus)

	whitelisted := true
	items, total, summary, err = ListRiskEventAudit(RiskEventAuditFilter{
		RiskWhitelisted: &whitelisted,
		RequestId:       "req-whitelisted-audit",
	}, 0, 20)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Equal(t, int64(1), summary.WhitelistedEvents)
	require.Equal(t, int64(0), summary.CyberPolicyEvents)
	require.Len(t, items, 1)
	require.True(t, items[0].RiskWhitelisted)
	require.False(t, items[0].ProviderAccountAlert)

	since := time.Now().Add(-30 * time.Minute)
	items, total, _, err = ListRiskEventAudit(RiskEventAuditFilter{
		RequestId: "req-cyber-audit",
		Since:     &since,
	}, 0, 20)
	require.NoError(t, err)
	require.Zero(t, total)
	require.Empty(t, items)
}

func TestListRiskEventAuditLinksMiddleReviewEventsButNotRawWhitelist(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&User{}, &Token{}, &Channel{}, &RiskEvent{}, &RiskReviewItem{}))

	oldDB := DB
	DB = db
	t.Cleanup(func() {
		DB = oldDB
	})

	base := time.Now().Add(-time.Hour).Truncate(time.Second)
	queuedEvents := []*RiskEvent{
		{
			RequestId:    "req-review-first",
			UserId:       1440,
			Provider:     RiskProviderOpenAI,
			Source:       RiskSourceUpstreamPolicyError,
			Signal:       RiskSignalPolicyViolation,
			Severity:     RiskSeverityHigh,
			Action:       RiskActionReview,
			MetadataJson: `{"policy_family":"cyber_policy"}`,
			CreatedAt:    base,
		},
		{
			RequestId:    "req-review-middle",
			UserId:       1440,
			Provider:     RiskProviderOpenAI,
			Source:       RiskSourceUpstreamPolicyError,
			Signal:       RiskSignalPolicyViolation,
			Severity:     RiskSeverityHigh,
			Action:       RiskActionReview,
			MetadataJson: `{"policy_family": "cyber_policy"}`,
			CreatedAt:    base.Add(time.Minute),
		},
		{
			RequestId:    "req-review-last",
			UserId:       1440,
			Provider:     RiskProviderOpenAI,
			Source:       RiskSourceUpstreamPolicyError,
			Signal:       RiskSignalPolicyViolation,
			Severity:     RiskSeverityHigh,
			Action:       RiskActionReview,
			MetadataJson: `{"policy_family":"cyber_policy"}`,
			CreatedAt:    base.Add(2 * time.Minute),
		},
	}
	for _, event := range queuedEvents {
		require.NoError(t, RecordRiskEvent(event))
		require.NoError(t, UpsertRiskReviewItemFromEvent(event, "repeated cyber policy"))
	}

	rawWhitelistedEvent := &RiskEvent{
		RequestId:    "req-review-raw-whitelist",
		UserId:       1440,
		Provider:     RiskProviderOpenAI,
		Source:       RiskSourceUpstreamPolicyError,
		Signal:       RiskSignalPolicyViolation,
		Severity:     RiskSeverityMedium,
		Action:       RiskActionLog,
		MetadataJson: `{"policy_family":"cyber_policy","risk_whitelisted":true}`,
		CreatedAt:    base.Add(90 * time.Second),
	}
	require.NoError(t, RecordRiskEvent(rawWhitelistedEvent))
	require.NoError(t, RecordRiskEvent(&RiskEvent{
		RequestId:    "req-other-provider",
		UserId:       1440,
		Provider:     "other",
		Source:       RiskSourceManual,
		Signal:       RiskSignalPolicyViolation,
		Severity:     RiskSeverityInfo,
		Action:       RiskActionLog,
		MetadataJson: `{"policy_family":"cyber_policy"}`,
		CreatedAt:    base.Add(3 * time.Minute),
	}))

	items, total, summary, err := ListRiskEventAudit(RiskEventAuditFilter{
		Provider: RiskProviderOpenAI,
		Source:   RiskSourceUpstreamPolicyError,
	}, 0, 20)
	require.NoError(t, err)
	require.Equal(t, int64(4), total)
	require.Equal(t, int64(4), summary.CyberPolicyEvents)
	require.Equal(t, int64(1), summary.WhitelistedEvents)

	byRequestID := make(map[string]RiskEventAuditItem, len(items))
	for _, item := range items {
		byRequestID[item.RequestId] = item
	}
	require.Len(t, byRequestID, 4)
	require.NotZero(t, byRequestID["req-review-first"].ReviewItemId)
	require.NotZero(t, byRequestID["req-review-middle"].ReviewItemId)
	require.NotZero(t, byRequestID["req-review-last"].ReviewItemId)
	require.Equal(
		t,
		byRequestID["req-review-first"].ReviewItemId,
		byRequestID["req-review-middle"].ReviewItemId,
	)
	require.Zero(t, byRequestID["req-review-raw-whitelist"].ReviewItemId)
	require.Empty(t, byRequestID["req-review-raw-whitelist"].ReviewStatus)
	require.True(t, byRequestID["req-review-raw-whitelist"].RiskWhitelisted)
}

func TestRiskProviderStateUpsertAndActiveExpiry(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&RiskProviderState{}))

	oldDB := DB
	DB = db
	t.Cleanup(func() {
		DB = oldDB
	})

	require.NoError(t, UpsertRiskProviderState(&RiskProviderState{
		UserId:        123,
		Provider:      RiskProviderOpenAI,
		State:         RiskStateRestricted,
		ReasonCode:    RiskSignalIdentifierBlocked,
		ReasonSummary: "restricted after review",
		UpdatedBy:     "admin:1",
	}))

	state, err := GetRiskProviderState(123, RiskProviderOpenAI, RiskProviderScopeProvider, RiskProviderOpenAI)
	require.NoError(t, err)
	require.NotNil(t, state)
	require.Equal(t, RiskProviderScopeProvider, state.Scope)
	require.Equal(t, RiskProviderOpenAI, state.ScopeValue)
	require.True(t, IsRiskProviderStateActive(state))

	expiredAt := time.Now().Add(-time.Minute)
	require.NoError(t, UpsertRiskProviderState(&RiskProviderState{
		UserId:    123,
		Provider:  RiskProviderOpenAI,
		State:     RiskStateRestricted,
		ExpiresAt: &expiredAt,
		UpdatedBy: "admin:1",
	}))
	state, err = GetRiskProviderState(123, RiskProviderOpenAI, RiskProviderScopeProvider, RiskProviderOpenAI)
	require.NoError(t, err)
	require.False(t, IsRiskProviderStateActive(state))
}

func TestTemporaryRiskUserDisableStateQueriesAndClears(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&RiskUserState{}, &RiskReviewItem{}))

	oldDB := DB
	DB = db
	t.Cleanup(func() {
		DB = oldDB
	})

	now := time.Now()
	past := now.Add(-time.Minute)
	future := now.Add(time.Hour)
	require.NoError(t, UpsertRiskUserState(&RiskUserState{
		UserId:        1,
		State:         RiskStateFrozen,
		FrozenUntil:   &past,
		ReasonCode:    RiskSignalManualTempDisableUser,
		ReasonSummary: "temporary disable",
		UpdatedBy:     "admin:1",
	}))
	require.NoError(t, UpsertRiskUserState(&RiskUserState{
		UserId:        2,
		State:         RiskStateFrozen,
		FrozenUntil:   &future,
		ReasonCode:    RiskSignalManualTempDisableUser,
		ReasonSummary: "temporary disable",
		UpdatedBy:     "admin:1",
	}))
	require.NoError(t, db.Create(&RiskReviewItem{
		OpenKey:      "closed:1:open:1:openai:moderation_flagged",
		UserId:       1,
		Provider:     RiskProviderOpenAI,
		Signal:       RiskSignalModerationFlagged,
		Status:       RiskReviewStatusTempDisabled,
		EventCount:   1,
		FirstEventAt: past,
		LastEventAt:  past,
	}).Error)

	due, err := ListDueTemporaryDisabledRiskUserStates(now, 10)
	require.NoError(t, err)
	require.Len(t, due, 1)
	require.Equal(t, 1, due[0].UserId)

	require.NoError(t, ClearTemporaryRiskUserDisableStateWithDB(db, 1, "restored", "risk-control:auto"))
	state, err := GetRiskUserState(1)
	require.NoError(t, err)
	require.NotNil(t, state)
	require.Equal(t, RiskStateClear, state.State)
	require.Equal(t, RiskSignalManualTempRestoreUser, state.ReasonCode)
	require.Nil(t, state.FrozenUntil)

	require.NoError(t, ResolveTemporaryDisabledReviewItemsWithDB(db, 1))
	var item RiskReviewItem
	require.NoError(t, db.Where("user_id = ?", 1).First(&item).Error)
	require.Equal(t, RiskReviewStatusResolved, item.Status)
}

func TestRiskReviewItemUpsertMergesByOpenKeyAndIsEventIdempotent(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&RiskEvent{}, &RiskReviewItem{}))

	oldDB := DB
	DB = db
	t.Cleanup(func() {
		DB = oldDB
	})

	event1 := &RiskEvent{
		UserId:    123,
		Provider:  RiskProviderOpenAI,
		Source:    RiskSourceOpenAISafetyIdentifier,
		Signal:    RiskSignalIdentifierBlocked,
		Severity:  RiskSeverityCritical,
		Action:    RiskActionReview,
		CreatedAt: time.Now(),
	}
	require.NoError(t, RecordRiskEvent(event1))
	createdItem, created, err := UpsertRiskReviewItemFromEventWithResult(event1, "first block")
	require.NoError(t, err)
	require.True(t, created)
	require.NotNil(t, createdItem)
	require.NotNil(t, createdItem.EmailSentAt)
	replayedItem, created, err := UpsertRiskReviewItemFromEventWithResult(event1, "first block replay")
	require.NoError(t, err)
	require.False(t, created)
	require.NotNil(t, replayedItem)

	var item RiskReviewItem
	require.NoError(t, db.Where("open_key = ?", RiskReviewOpenKey(123, RiskProviderOpenAI, RiskSignalIdentifierBlocked)).First(&item).Error)
	require.Equal(t, RiskReviewStatusOpen, item.Status)
	require.Equal(t, 1, item.EventCount)
	require.Equal(t, event1.Id, item.FirstEventId)
	require.Equal(t, event1.Id, item.LastEventId)
	require.NotNil(t, item.EmailSentAt)
	firstEmailSentAt := *item.EmailSentAt

	event2 := &RiskEvent{
		UserId:    123,
		Provider:  RiskProviderOpenAI,
		Source:    RiskSourceOpenAISafetyIdentifier,
		Signal:    RiskSignalIdentifierBlocked,
		Severity:  RiskSeverityCritical,
		Action:    RiskActionReview,
		CreatedAt: time.Now().Add(time.Minute),
	}
	require.NoError(t, RecordRiskEvent(event2))
	mergedItem, created, err := UpsertRiskReviewItemFromEventWithResult(event2, "second block")
	require.NoError(t, err)
	require.False(t, created)
	require.NotNil(t, mergedItem)

	require.NoError(t, db.Where("id = ?", item.Id).First(&item).Error)
	require.Equal(t, 2, item.EventCount)
	require.Equal(t, event1.Id, item.FirstEventId)
	require.Equal(t, event2.Id, item.LastEventId)
	require.NotNil(t, item.EmailSentAt)
	require.True(t, item.EmailSentAt.Equal(firstEmailSentAt))

	otherSignal := &RiskEvent{
		UserId:    123,
		Provider:  RiskProviderOpenAI,
		Source:    RiskSourceUpstreamPolicyError,
		Signal:    RiskSignalPolicyViolation,
		Severity:  RiskSeverityHigh,
		Action:    RiskActionReview,
		CreatedAt: time.Now(),
	}
	require.NoError(t, RecordRiskEvent(otherSignal))
	require.NoError(t, UpsertRiskReviewItemFromEvent(otherSignal, "policy threshold"))

	var count int64
	require.NoError(t, db.Model(&RiskReviewItem{}).Count(&count).Error)
	require.Equal(t, int64(2), count)
}

func TestRiskReviewItemDetailIncludesRecentEventsAndSafeResourceNames(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&User{}, &Token{}, &Channel{}, &RiskEvent{}, &RiskUserState{}, &RiskReviewItem{}))

	oldDB := DB
	DB = db
	t.Cleanup(func() {
		DB = oldDB
	})

	require.NoError(t, db.Create(&Token{
		Id:     77,
		UserId: 123,
		Key:    "secret-token-key",
		Name:   "image token",
		Group:  "gpt-pro",
	}).Error)
	require.NoError(t, db.Create(&Channel{
		Id:     88,
		Type:   1,
		Key:    "secret-channel-key",
		Name:   "image channel",
		Models: "gpt-image-2",
		Group:  "gpt-pro",
	}).Error)

	event1 := &RiskEvent{
		RequestId:    "req-policy-1",
		UserId:       123,
		TokenId:      77,
		ChannelId:    88,
		ModelName:    "gpt-image-2",
		Provider:     RiskProviderOpenAI,
		Source:       RiskSourceUpstreamPolicyError,
		Signal:       RiskSignalPolicyViolation,
		Severity:     RiskSeverityHigh,
		Action:       RiskActionReview,
		MetadataJson: `{"status_code":400,"error_code":"content_policy_violation"}`,
		CreatedAt:    time.Now().Add(-2 * time.Minute),
	}
	require.NoError(t, RecordRiskEvent(event1))

	event2 := &RiskEvent{
		RequestId:    "req-policy-2",
		UserId:       123,
		TokenId:      77,
		ChannelId:    88,
		ModelName:    "gpt-image-2",
		Provider:     RiskProviderOpenAI,
		Source:       RiskSourceUpstreamPolicyError,
		Signal:       RiskSignalPolicyViolation,
		Severity:     RiskSeverityHigh,
		Action:       RiskActionReview,
		MetadataJson: `{"status_code":400,"error_code":"content_policy_violation"}`,
		CreatedAt:    time.Now(),
	}
	require.NoError(t, RecordRiskEvent(event2))
	require.NoError(t, UpsertRiskReviewItemFromEvent(event2, "policy threshold"))
	restoreAt := time.Now().Add(6 * time.Hour).UTC()
	autoTempEvent := &RiskEvent{
		RequestId: "req-policy-2",
		UserId:    123,
		TokenId:   77,
		ChannelId: 88,
		ModelName: "gpt-image-2",
		Provider:  RiskProviderOpenAI,
		Source:    RiskSourceAuto,
		Signal:    RiskSignalAutoTempDisableUser,
		Severity:  RiskSeverityHigh,
		Action:    RiskActionDisableUser,
		MetadataJson: common.MapToJsonStr(map[string]any{
			"trigger_event_id":        event2.Id,
			"temporary_disable_until": restoreAt.Format(time.RFC3339),
		}),
		CreatedAt: time.Now().Add(time.Minute),
	}
	require.NoError(t, RecordRiskEvent(autoTempEvent))

	var item RiskReviewItem
	require.NoError(t, db.Where("open_key = ?", RiskReviewOpenKey(123, RiskProviderOpenAI, RiskSignalPolicyViolation)).First(&item).Error)
	detail, err := GetRiskReviewItemDetailById(item.Id, 20)
	require.NoError(t, err)
	require.NotNil(t, detail)
	require.Len(t, detail.Events, 2)
	require.Equal(t, "req-policy-2", detail.Events[0].RequestId)
	require.Equal(t, "image token", detail.Events[0].TokenName)
	require.Equal(t, "image channel", detail.Events[0].ChannelName)
	require.Equal(t, "gpt-pro", detail.Events[0].TokenGroup)
	require.Equal(t, "gpt-pro", detail.Events[0].ChannelGroup)
	require.NotContains(t, detail.Events[0].TokenName, "secret")
	require.NotContains(t, detail.Events[0].ChannelName, "secret")
	require.Len(t, detail.Timeline, 3)
	require.Equal(t, RiskSignalAutoTempDisableUser, detail.Timeline[0].Signal)
	require.Equal(t, "image token", detail.Timeline[0].TokenName)
	require.Contains(t, detail.Timeline[0].MetadataJson, "temporary_disable_until")
}

func TestRiskReviewItemMetadataCapturesModerationCategorySummary(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&RiskEvent{}, &RiskReviewItem{}))

	oldDB := DB
	DB = db
	t.Cleanup(func() {
		DB = oldDB
	})

	event := &RiskEvent{
		UserId:         123,
		Provider:       RiskProviderOpenAI,
		Source:         RiskSourceOpenAIModeration,
		Signal:         RiskSignalModerationFlagged,
		Severity:       RiskSeverityHigh,
		Action:         RiskActionReview,
		CategoriesJson: `{"harassment":true}`,
		MetadataJson:   `{"top_category":"harassment","top_score":0.5255589885,"input_count":16,"flagged_count":1}`,
		CreatedAt:      time.Now(),
	}
	require.NoError(t, RecordRiskEvent(event))
	require.NoError(t, UpsertRiskReviewItemFromEvent(event, "moderation threshold"))

	var item RiskReviewItem
	require.NoError(t, db.Where("open_key = ?", RiskReviewOpenKey(123, RiskProviderOpenAI, RiskSignalModerationFlagged)).First(&item).Error)
	require.Contains(t, item.MetadataJson, "harassment")
	require.Contains(t, item.MetadataJson, "top_score")
	require.Contains(t, item.MetadataJson, "categories")
}

func TestRiskReviewItemListBackfillsEmptyMetadataFromLastEvent(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&User{}, &RiskEvent{}, &RiskUserState{}, &RiskReviewItem{}))

	oldDB := DB
	DB = db
	t.Cleanup(func() {
		DB = oldDB
	})

	event := &RiskEvent{
		UserId:         123,
		Provider:       RiskProviderOpenAI,
		Source:         RiskSourceOpenAIModeration,
		Signal:         RiskSignalModerationFlagged,
		Severity:       RiskSeverityHigh,
		Action:         RiskActionReview,
		CategoriesJson: `{"harassment":true}`,
		MetadataJson:   `{"top_category":"harassment","top_score":0.5255589885}`,
		CreatedAt:      time.Now(),
	}
	require.NoError(t, RecordRiskEvent(event))
	require.NoError(t, db.Create(&RiskReviewItem{
		OpenKey:      RiskReviewOpenKey(123, RiskProviderOpenAI, RiskSignalModerationFlagged),
		UserId:       123,
		Provider:     RiskProviderOpenAI,
		Signal:       RiskSignalModerationFlagged,
		Status:       RiskReviewStatusOpen,
		EventCount:   1,
		LastEventId:  event.Id,
		MetadataJson: "{}",
		UpdatedAt:    time.Now(),
	}).Error)

	items, total, err := ListRiskReviewItems(RiskReviewItemFilter{UserId: 123}, 0, 10)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, items, 1)
	require.Contains(t, items[0].MetadataJson, "harassment")
	require.Contains(t, items[0].MetadataJson, "top_score")
}

func TestRiskReviewItemListAndDetailIncludeCurrentUserContext(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&User{}, &RiskUserState{}, &RiskEvent{}, &RiskReviewItem{}))

	oldDB := DB
	DB = db
	t.Cleanup(func() {
		DB = oldDB
	})

	restoreAt := time.Now().Add(time.Hour).UTC()
	require.NoError(t, db.Create(&User{
		Id:       123,
		Username: "risk-current-context-user",
		Status:   common.UserStatusDisabled,
		Role:     common.RoleCommonUser,
		AffCode:  "risk-current-context-123",
	}).Error)
	require.NoError(t, UpsertRiskUserState(&RiskUserState{
		UserId:        123,
		State:         RiskStateFrozen,
		FrozenUntil:   &restoreAt,
		ReasonCode:    RiskSignalAutoTempDisableUser,
		ReasonSummary: "temporary auto disable",
		UpdatedBy:     "risk-control:auto",
	}))
	event := &RiskEvent{
		UserId:         123,
		Provider:       RiskProviderOpenAI,
		Source:         RiskSourceOpenAIModeration,
		Signal:         RiskSignalModerationFlagged,
		Severity:       RiskSeverityHigh,
		Action:         RiskActionReview,
		CategoriesJson: `{"harassment":true}`,
		MetadataJson:   `{"top_category":"harassment","top_score":0.625}`,
		CreatedAt:      time.Now(),
	}
	require.NoError(t, RecordRiskEvent(event))
	require.NoError(t, UpsertRiskReviewItemFromEvent(event, "moderation threshold"))

	items, total, err := ListRiskReviewItems(RiskReviewItemFilter{UserId: 123}, 0, 10)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, items, 1)
	require.Equal(t, RiskReviewStatusOpen, items[0].Status)
	require.Equal(t, common.UserStatusDisabled, items[0].CurrentUserStatus)
	require.NotNil(t, items[0].CurrentUserState)
	require.Equal(t, RiskSignalAutoTempDisableUser, items[0].CurrentUserState.ReasonCode)
	require.NotNil(t, items[0].CurrentUserState.FrozenUntil)

	detail, err := GetRiskReviewItemDetailById(items[0].Id, 20)
	require.NoError(t, err)
	require.NotNil(t, detail)
	require.Equal(t, common.UserStatusDisabled, detail.CurrentUserStatus)
	require.NotNil(t, detail.CurrentUserState)
	require.Equal(t, RiskSignalAutoTempDisableUser, detail.CurrentUserState.ReasonCode)
	require.NotEmpty(t, detail.Timeline)
}

func TestRiskReviewItemConcurrentOpenKeyUpsertCreatesOneItem(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared&_busy_timeout=5000"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&RiskEvent{}, &RiskReviewItem{}))

	oldDB := DB
	DB = db
	t.Cleanup(func() {
		DB = oldDB
	})

	const n = 8
	events := make([]RiskEvent, 0, n)
	for i := 0; i < n; i++ {
		event := RiskEvent{
			UserId:    123,
			Provider:  RiskProviderOpenAI,
			Source:    RiskSourceOpenAISafetyIdentifier,
			Signal:    RiskSignalIdentifierBlocked,
			Severity:  RiskSeverityCritical,
			Action:    RiskActionReview,
			CreatedAt: time.Now().Add(time.Duration(i) * time.Second),
		}
		require.NoError(t, db.Create(&event).Error)
		events = append(events, event)
	}

	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := range events {
		wg.Add(1)
		go func(event RiskEvent) {
			defer wg.Done()
			errs <- UpsertRiskReviewItemFromEvent(&event, "concurrent block")
		}(events[i])
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	var count int64
	require.NoError(t, db.Model(&RiskReviewItem{}).Count(&count).Error)
	require.Equal(t, int64(1), count)

	var eventCount sql.NullInt64
	require.NoError(t, db.Model(&RiskReviewItem{}).Select("event_count").Where("open_key = ?", RiskReviewOpenKey(123, RiskProviderOpenAI, RiskSignalIdentifierBlocked)).Scan(&eventCount).Error)
	require.True(t, eventCount.Valid)
	require.Equal(t, int64(n), eventCount.Int64)
}
