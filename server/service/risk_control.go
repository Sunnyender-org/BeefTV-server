package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	openAISafetyIdentifierField = "safety_identifier"
	openAISafetyIdentifierPref  = "bf_"

	riskPolicyReviewWindow        = 24 * time.Hour
	riskPolicyRestrictWindow      = 7 * 24 * time.Hour
	riskPolicyReviewThreshold     = int64(2)
	riskPolicyRestrictThreshold   = int64(3)
	riskModerationReviewWindow    = 24 * time.Hour
	riskModerationReviewThreshold = int64(2)

	// Image generation upstreams reject far more often than text models and
	// mostly on borderline prompts. Image rejections only surface for manual
	// review after a much higher daily count and never disable an account or
	// restrict the whole provider automatically.
	riskImagePolicyReviewThreshold = int64(10)

	// Automatic provider restrictions expire on their own; permanent
	// restrictions remain an explicit admin decision.
	riskAutoProviderRestrictDuration = 7 * 24 * time.Hour
)

const (
	RiskReviewAdminActionDismiss                   = "dismiss"
	RiskReviewAdminActionWarn                      = "warn"
	RiskReviewAdminActionRestrictProvider          = "restrict_provider"
	RiskReviewAdminActionFreezeUser                = "freeze_user"
	RiskReviewAdminActionDisableUserNotify         = "disable_user_notify"
	RiskReviewAdminActionDisableUserSixHoursNotify = "disable_user_6h_notify"
	RiskReviewAdminActionUnrestrict                = "unrestrict"
	RiskReviewAdminActionUnfreeze                  = "unfreeze"
)

const riskTemporaryUserDisableDuration = 6 * time.Hour

const CyberPolicyUserMessage = "请求触发上游厂商网络安全策略（cyber policy），类别：网络安全策略。请调整请求内容后重试；如认为误判，请联系管理员并提供 request id。"
const UpstreamPolicyUserMessage = "你的请求触发了上游内容安全策略，类别：内容安全。本次请求已被上游拒绝，请调整请求内容后重试；如认为误判，请联系管理员并提供 request id。"

var dispatchRiskCyberWarningNoticeForUser = SendRiskCyberWarningNoticeForUser

type RiskReviewActionParams struct {
	ReviewItemID  int64
	Action        string
	Actor         string
	ReasonSummary string
	ExpiresAt     *time.Time
}

func riskSecret() string {
	secret := strings.TrimSpace(setting.RiskControlSecret)
	if secret != "" {
		return secret
	}
	// CryptoSecret is process-local by default but stable when configured in production.
	// This keeps local/test mode functional without introducing a new required secret.
	return common.CryptoSecret
}

func GenerateOpenAISafetyIdentifier(userID int) (identifier string, secretVersion string, err error) {
	secretVersion = strings.TrimSpace(setting.RiskControlSecretVersion)
	if secretVersion == "" {
		secretVersion = "v1"
	}
	secret := riskSecret()
	if strings.TrimSpace(secret) == "" {
		return "", secretVersion, fmt.Errorf("risk control secret is empty")
	}
	mac := hmac.New(sha256.New, []byte(secretVersion+":"+secret))
	_, _ = mac.Write([]byte(strconv.Itoa(userID)))
	sum := mac.Sum(nil)
	return openAISafetyIdentifierPref + base64.RawURLEncoding.EncodeToString(sum), secretVersion, nil
}

func isOpenAINativeSafetyIdentifierTarget(info *relaycommon.RelayInfo) bool {
	if info == nil {
		return false
	}
	switch info.ChannelType {
	case constant.ChannelTypeOpenAI:
		return true
	default:
		return false
	}
}

func RiskProviderForChannelType(channelType int) (string, bool) {
	switch channelType {
	case constant.ChannelTypeOpenAI, constant.ChannelTypeCodex:
		return model.RiskProviderOpenAI, true
	default:
		return "", false
	}
}

func ApplyOpenAISafetyIdentifier(c *gin.Context, info *relaycommon.RelayInfo, jsonData []byte) ([]byte, error) {
	mode := setting.EffectiveOpenAISafetyIdentifierMode()
	if !setting.IsRiskModeEnabled(mode) {
		return jsonData, nil
	}
	if !isOpenAINativeSafetyIdentifierTarget(info) {
		return stripClientSafetyIdentifier(jsonData)
	}
	if info.UserId <= 0 {
		return stripClientSafetyIdentifier(jsonData)
	}

	var payload map[string]any
	if err := common.Unmarshal(jsonData, &payload); err != nil {
		return jsonData, err
	}
	delete(payload, openAISafetyIdentifierField)

	identifier, secretVersion, err := GenerateOpenAISafetyIdentifier(info.UserId)
	if err != nil {
		return jsonData, err
	}
	payload[openAISafetyIdentifierField] = identifier

	if err := model.UpsertRiskIdentityMapping(&model.RiskIdentityMapping{
		UserId:          info.UserId,
		Provider:        model.RiskProviderOpenAI,
		IdentifierType:  model.RiskIdentifierTypeSafetyIdentifier,
		IdentifierValue: identifier,
		SecretVersion:   secretVersion,
	}); err != nil {
		logger.LogError(c, fmt.Sprintf("risk identity mapping write failed: %s", err.Error()))
		if !setting.RiskControlFailOpen {
			return jsonData, err
		}
	}

	return common.Marshal(payload)
}

func CheckRiskProviderRestriction(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	if c == nil || info == nil || !setting.RiskControlEnabled {
		return nil
	}
	if setting.NormalizeRiskControlMode(setting.RiskControlMode) != setting.RiskControlModeEnforce {
		return nil
	}

	userID := info.UserId
	if userID <= 0 {
		userID = c.GetInt("id")
	}
	if userID <= 0 {
		return nil
	}

	channelType := common.GetContextKeyInt(c, constant.ContextKeyChannelType)
	if channelType == 0 && info.ChannelMeta != nil {
		channelType = info.ChannelMeta.ChannelType
	}
	provider, ok := RiskProviderForChannelType(channelType)
	if !ok {
		return nil
	}
	channelID := common.GetContextKeyInt(c, constant.ContextKeyChannelId)
	if channelID == 0 && info.ChannelMeta != nil {
		channelID = info.ChannelMeta.ChannelId
	}

	state, err := model.GetRiskProviderState(userID, provider, model.RiskProviderScopeProvider, provider)
	if err != nil {
		logger.LogError(c, fmt.Sprintf("risk provider state lookup failed: %s", err.Error()))
		if setting.RiskControlFailOpen {
			return nil
		}
		return types.NewErrorWithStatusCode(
			errors.New("risk provider restriction check failed"),
			types.ErrorCodeAccessDenied,
			http.StatusInternalServerError,
			types.ErrOptionWithSkipRetry(),
		)
	}
	if !model.IsRiskProviderStateActive(state) {
		return nil
	}

	metadata := map[string]any{
		"provider_state_id": state.Id,
		"scope":             state.Scope,
		"scope_value":       state.ScopeValue,
		"reason_code":       state.ReasonCode,
	}
	addRiskRequestAudience(c, metadata)
	if err := model.RecordRiskEvent(&model.RiskEvent{
		RequestId:    info.RequestId,
		UserId:       userID,
		TokenId:      info.TokenId,
		ChannelId:    channelID,
		ModelName:    info.OriginModelName,
		Provider:     provider,
		Source:       model.RiskSourceManual,
		Signal:       model.RiskSignalKnownBadBlocked,
		Severity:     model.RiskSeverityHigh,
		Mode:         setting.RiskControlModeEnforce,
		Action:       model.RiskActionBlockRequest,
		MetadataJson: common.MapToJsonStr(metadata),
	}); err != nil {
		logger.LogError(c, fmt.Sprintf("risk provider restriction event write failed: %s", err.Error()))
	}

	return types.NewErrorWithStatusCode(
		errors.New(providerRestrictedUserMessage(c, state)),
		types.ErrorCodeAccessDenied,
		http.StatusForbidden,
		types.ErrOptionWithSkipRetry(),
		types.ErrOptionWithNoRecordErrorLog(),
	)
}

func providerRestrictedUserMessage(c *gin.Context, state *model.RiskProviderState) string {
	lang := i18n.GetLangFromContext(c)
	restoreText := ""
	if state != nil && state.ExpiresAt != nil {
		restoreText = i18n.Translate(lang, i18n.MsgRelayProviderRestrictedRestoreAt, map[string]any{
			"Time": state.ExpiresAt.UTC().Format("2006-01-02 15:04 UTC"),
		})
	}
	return i18n.TForSite(c, i18n.MsgRelayProviderRestricted, map[string]any{
		"Restore": restoreText,
	})
}

func isImageRelayInfo(info *relaycommon.RelayInfo) bool {
	if info == nil {
		return false
	}
	switch info.RelayMode {
	case relayconstant.RelayModeImagesGenerations, relayconstant.RelayModeImagesEdits:
		return true
	default:
		return false
	}
}

func isImagePolicyClassification(classification RiskSignalClassification) bool {
	if classification.Signal != model.RiskSignalPolicyViolation {
		return false
	}
	family, _ := classification.Metadata["policy_family"].(string)
	return family == model.RiskPolicyFamilyImage
}

func stripClientSafetyIdentifier(jsonData []byte) ([]byte, error) {
	var payload map[string]any
	if err := common.Unmarshal(jsonData, &payload); err != nil {
		return jsonData, err
	}
	if _, ok := payload[openAISafetyIdentifierField]; !ok {
		return jsonData, nil
	}
	delete(payload, openAISafetyIdentifierField)
	return common.Marshal(payload)
}

type RiskSignalClassification struct {
	Source   string
	Signal   string
	Severity string
	Action   string
	Metadata map[string]any
}

func ClassifyRiskSignal(err *types.NewAPIError) (RiskSignalClassification, bool) {
	if err == nil {
		return RiskSignalClassification{}, false
	}
	raw := strings.ToLower(err.RawError() + " " + err.Error())
	code := strings.ToLower(string(err.GetErrorCode()))
	oai := err.ToOpenAIError()
	oaiCode := strings.ToLower(fmt.Sprintf("%v", oai.Code))
	oaiType := strings.ToLower(oai.Type)
	joined := raw + " " + code + " " + oaiCode + " " + oaiType

	if strings.Contains(joined, "identifier") && strings.Contains(joined, "block") {
		return RiskSignalClassification{
			Source:   model.RiskSourceOpenAISafetyIdentifier,
			Signal:   model.RiskSignalIdentifierBlocked,
			Severity: model.RiskSeverityCritical,
			Action:   model.RiskActionReview,
			Metadata: map[string]any{"fee_enabled": false},
		}, true
	}
	if strings.Contains(joined, "safety_identifier") && strings.Contains(joined, "blocked") {
		return RiskSignalClassification{
			Source:   model.RiskSourceOpenAISafetyIdentifier,
			Signal:   model.RiskSignalIdentifierBlocked,
			Severity: model.RiskSeverityCritical,
			Action:   model.RiskActionReview,
			Metadata: map[string]any{"fee_enabled": false},
		}, true
	}
	if isCyberPolicySignal(joined) {
		return RiskSignalClassification{
			Source:   model.RiskSourceUpstreamPolicyError,
			Signal:   model.RiskSignalPolicyViolation,
			Severity: model.RiskSeverityHigh,
			Action:   model.RiskActionReview,
			Metadata: map[string]any{
				"fee_enabled":   false,
				"policy_family": model.RiskPolicyFamilyCyber,
			},
		}, true
	}
	if strings.Contains(joined, "policy_violation") ||
		strings.Contains(joined, "policy violation") ||
		strings.Contains(joined, "content violates usage guidelines") {
		feeEnabled := IsFeeEligiblePolicySignal(err)
		return RiskSignalClassification{
			Source:   model.RiskSourceUpstreamPolicyError,
			Signal:   model.RiskSignalPolicyViolation,
			Severity: model.RiskSeverityHigh,
			Action:   model.RiskActionReview,
			Metadata: map[string]any{"fee_enabled": feeEnabled},
		}, true
	}
	return RiskSignalClassification{}, false
}

func isCyberPolicySignal(joined string) bool {
	return strings.Contains(joined, "cyber_policy") ||
		strings.Contains(joined, "cyber policy") ||
		strings.Contains(joined, "cyber-security policy") ||
		strings.Contains(joined, "cybersecurity risk") ||
		strings.Contains(joined, "trusted access for cyber") ||
		strings.Contains(joined, "网络安全策略")
}

func NormalizeRiskSignalUserError(err *types.NewAPIError) *types.NewAPIError {
	if err == nil {
		return nil
	}
	// Gateway-authored moderation copy already has a safe message and stable
	// client code. Keep its diagnostic cause and image-specific instructions.
	if err.IsUserFacingMessage() && (err.GetErrorCode() == types.ErrorCode("content_policy_violation") || (err.CanonicalError() != nil && err.CanonicalError().Kind == types.ErrKindContentPolicy)) {
		return err
	}
	classification, ok := ClassifyRiskSignal(err)
	if !ok || classification.Signal != model.RiskSignalPolicyViolation {
		return err
	}
	message := UpstreamPolicyUserMessage
	if family, _ := classification.Metadata["policy_family"].(string); family == model.RiskPolicyFamilyCyber {
		message = CyberPolicyUserMessage
	}
	statusCode := err.StatusCode
	if statusCode < 400 || statusCode > 599 {
		statusCode = http.StatusForbidden
	}
	errorCode := types.ErrorCodeAccessDenied
	if IsViolationFeeCode(err.GetErrorCode()) {
		errorCode = err.GetErrorCode()
	}
	normalized := types.NewErrorWithStatusCode(
		errors.New(message),
		errorCode,
		statusCode,
		types.ErrOptionWithSkipRetry(),
		types.ErrOptionWithMetadata(err.Metadata),
	)
	normalized.OriginalErr = err
	return normalized
}

func IsFeeEligiblePolicySignal(err *types.NewAPIError) bool {
	if err == nil {
		return false
	}
	if IsViolationFeeCode(err.GetErrorCode()) {
		return true
	}
	// Fee eligibility is intentionally narrower than risk classification.
	// Generic policy-looking errors are audit signals only unless they match
	// an explicit fee allowlist marker.
	return HasCSAMViolationMarker(err)
}

func ShouldChargeRiskSignalViolationFee(err *types.NewAPIError) bool {
	classification, ok := ClassifyRiskSignal(err)
	if !ok {
		return false
	}
	if classification.Signal != model.RiskSignalPolicyViolation {
		return false
	}
	feeEnabled, _ := classification.Metadata["fee_enabled"].(bool)
	return feeEnabled
}

func RecordRiskSignalFromRelayError(c *gin.Context, info *relaycommon.RelayInfo, apiErr *types.NewAPIError) {
	if info == nil || apiErr == nil || !setting.RiskControlEnabled {
		return
	}
	classification, ok := ClassifyRiskSignal(apiErr)
	if !ok {
		return
	}
	if classification.Signal == model.RiskSignalPolicyViolation && isImageRelayInfo(info) {
		if classification.Metadata == nil {
			classification.Metadata = map[string]any{}
		}
		if _, hasFamily := classification.Metadata["policy_family"]; !hasFamily {
			classification.Metadata["policy_family"] = model.RiskPolicyFamilyImage
		}
	}
	mode := setting.NormalizeRiskControlMode(setting.RiskControlMode)
	if mode == setting.RiskControlModeOff {
		mode = setting.RiskControlModeShadow
	}
	oai := apiErr.ToOpenAIError()
	metadata := map[string]any{
		"status_code":         apiErr.StatusCode,
		"error_type":          apiErr.GetErrorType(),
		"error_code":          apiErr.GetErrorCode(),
		"upstream_error_type": oai.Type,
		"upstream_error_code": fmt.Sprintf("%v", oai.Code),
	}
	for k, v := range classification.Metadata {
		metadata[k] = v
	}
	action := classification.Action
	severity := classification.Severity
	if setting.IsRiskControlWhitelistedUser(info.UserId) {
		metadata["risk_whitelisted"] = true
		action = model.RiskActionLog
		if severity == model.RiskSeverityHigh || severity == model.RiskSeverityCritical {
			severity = model.RiskSeverityMedium
		}
	}
	addRiskRequestAudience(c, metadata)
	metadataJSON := common.MapToJsonStr(metadata)
	event := &model.RiskEvent{
		RequestId:    info.RequestId,
		UserId:       info.UserId,
		TokenId:      info.TokenId,
		ChannelId:    relayInfoChannelId(info),
		ModelName:    info.OriginModelName,
		Provider:     model.RiskProviderOpenAI,
		Source:       classification.Source,
		Signal:       classification.Signal,
		Severity:     severity,
		Mode:         mode,
		Action:       action,
		MetadataJson: metadataJSON,
	}
	if err := model.RecordRiskEvent(event); err != nil {
		logger.LogError(c, fmt.Sprintf("risk event write failed: %s", err.Error()))
		return
	}
	applyRiskEventDecision(c, event, classification, mode)
}

func applyRiskEventDecision(c *gin.Context, event *model.RiskEvent, classification RiskSignalClassification, mode string) {
	if event == nil {
		return
	}
	cyberRepeatPermanentDisableApplied := false
	if isCyberPolicyClassification(classification) {
		if !riskCyberEventUserIsEnabled(c, event) {
			return
		}
		cyberRepeatPermanentDisableApplied = applyRiskCyberRepeatPermanentDisable(c, event)
		if !cyberRepeatPermanentDisableApplied {
			if !riskCyberEventUserIsEnabled(c, event) {
				return
			}
			sendFirstRiskCyberWarningIfNeeded(c, event)
		}
	}
	if setting.IsRiskControlWhitelistedUser(event.UserId) {
		return
	}
	switch classification.Signal {
	case model.RiskSignalIdentifierBlocked:
		reasonSummary := "OpenAI safety identifier was blocked by upstream"
		item, created, queued := queueRiskReviewItem(c, event, reasonSummary)
		if queued {
			autoApplied := applyRiskAutoUserDisableDecision(c, event, item, reasonSummary)
			if created && !autoApplied {
				sendRiskReviewNoticeForItem(event, item)
			}
		}
		if mode == setting.RiskControlModeEnforce {
			restrictRiskProvider(c, event, model.RiskSignalIdentifierBlocked, reasonSummary)
		}
	case model.RiskSignalPolicyViolation:
		if isImagePolicyClassification(classification) {
			count, err := model.CountRiskEventsSinceForPolicyFamily(event.UserId, event.Provider, event.Signal, time.Now().Add(-riskPolicyReviewWindow), model.RiskPolicyFamilyImage)
			if err != nil {
				logger.LogError(c, fmt.Sprintf("risk image policy review threshold count failed: %s", err.Error()))
				return
			}
			if count >= riskImagePolicyReviewThreshold {
				reasonSummary := "Repeated image generation rejections reached review threshold"
				if item, created, queued := queueRiskReviewItem(c, event, reasonSummary); queued && created {
					sendRiskReviewNoticeForItem(event, item)
				}
			}
			return
		}
		if !cyberRepeatPermanentDisableApplied {
			if count, err := model.CountRiskEventsSinceExcludingPolicyFamily(event.UserId, event.Provider, event.Signal, time.Now().Add(-riskPolicyReviewWindow), model.RiskPolicyFamilyImage); err != nil {
				logger.LogError(c, fmt.Sprintf("risk policy review threshold count failed: %s", err.Error()))
			} else if count >= riskPolicyReviewThreshold {
				reasonSummary := "Repeated upstream policy violations reached review threshold"
				item, created, queued := queueRiskReviewItem(c, event, reasonSummary)
				if queued {
					autoApplied := applyRiskAutoUserDisableDecision(c, event, item, reasonSummary)
					if created && !autoApplied {
						sendRiskReviewNoticeForItem(event, item)
					}
				}
			}
		}
		if count, err := model.CountRiskEventsSinceExcludingPolicyFamily(event.UserId, event.Provider, event.Signal, time.Now().Add(-riskPolicyRestrictWindow), model.RiskPolicyFamilyImage); err != nil {
			logger.LogError(c, fmt.Sprintf("risk policy restrict threshold count failed: %s", err.Error()))
		} else if mode == setting.RiskControlModeEnforce && count >= riskPolicyRestrictThreshold {
			restrictRiskProvider(c, event, model.RiskSignalPolicyViolation, "Repeated upstream policy violations reached restrict threshold")
		}
	case model.RiskSignalModerationFlagged:
		minTopScore := setting.EffectiveOpenAIModerationActionMinScore()
		if model.RiskEventModerationActionScore(*event) < minTopScore {
			return
		}
		if count, err := model.CountModerationActionEligibleEventsSince(event.UserId, event.Provider, minTopScore, time.Now().Add(-riskModerationReviewWindow)); err != nil {
			logger.LogError(c, fmt.Sprintf("risk moderation review threshold count failed: %s", err.Error()))
		} else if count >= riskModerationReviewThreshold {
			reasonSummary := "Repeated moderation flags reached review threshold"
			item, created, queued := queueRiskReviewItem(c, event, reasonSummary)
			if queued {
				autoApplied := applyRiskAutoUserDisableDecision(c, event, item, reasonSummary)
				if created && !autoApplied {
					sendRiskReviewNoticeForItem(event, item)
				}
			}
		}
	}
}

func isCyberPolicyClassification(classification RiskSignalClassification) bool {
	if classification.Signal != model.RiskSignalPolicyViolation {
		return false
	}
	family, _ := classification.Metadata["policy_family"].(string)
	return family == model.RiskPolicyFamilyCyber
}

func riskCyberEventUserIsEnabled(c *gin.Context, event *model.RiskEvent) bool {
	if event == nil || event.UserId <= 0 {
		return false
	}
	var user model.User
	if err := model.DB.Select("id", "status").Where("id = ?", event.UserId).First(&user).Error; err != nil {
		logger.LogError(c, fmt.Sprintf("risk cyber user status lookup failed: user_id=%d err=%s", event.UserId, err.Error()))
		return false
	}
	return user.Status == common.UserStatusEnabled
}

func applyRiskCyberRepeatPermanentDisable(c *gin.Context, event *model.RiskEvent) bool {
	if setting.EffectiveRiskControlAutoUserDisableMode() != setting.RiskControlModeEnforce {
		return false
	}
	if event == nil || event.UserId <= 0 || setting.IsRiskControlWhitelistedUser(event.UserId) {
		return false
	}

	reasonSummary := "Cyber policy violation repeated after an automatic temporary disable"
	applyOnce := func(tx *gorm.DB) (bool, error) {
		var user model.User
		if err := tx.
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id", "role", "status").
			Where("id = ?", event.UserId).
			First(&user).Error; err != nil {
			return false, err
		}
		if user.Role == common.RoleRootUser {
			return false, errors.New("cannot disable root user")
		}
		if user.Status != common.UserStatusEnabled {
			return false, nil
		}

		hadPriorTemporaryDisable, err := hasHistoricalAutoRiskTemporaryUserDisableWithDB(tx, event.UserId)
		if err != nil {
			return false, err
		}
		if !hadPriorTemporaryDisable {
			return false, nil
		}

		disableClaimed, err := disableEnabledRiskUserWithDB(tx, event.UserId)
		if err != nil {
			return false, err
		}
		if !disableClaimed {
			return false, nil
		}

		item, _, err := model.UpsertRiskReviewItemFromEventWithDB(tx, event, reasonSummary)
		if err != nil {
			return false, err
		}
		if item == nil {
			return false, errors.New("risk review item was not created")
		}
		if err := model.UpsertRiskUserStateWithDB(tx, &model.RiskUserState{
			UserId:        event.UserId,
			State:         model.RiskStateFrozen,
			ReasonCode:    model.RiskSignalAutoDisableUser,
			ReasonSummary: reasonSummary,
			UpdatedBy:     "risk-control:auto",
		}); err != nil {
			return false, err
		}
		if err := recordRiskAutoUserDisableEventWithDB(tx, event, model.RiskSignalAutoDisableUser, reasonSummary, nil); err != nil {
			return false, err
		}
		if err := closeRiskReviewItemWithDB(tx, item, model.RiskReviewStatusDisabled, reasonSummary); err != nil {
			return false, err
		}
		return true, nil
	}

	applied := false
	var err error
	for attempt := 0; attempt < 8; attempt++ {
		applied = false
		err = model.DB.Transaction(func(tx *gorm.DB) error {
			var applyErr error
			applied, applyErr = applyOnce(tx)
			return applyErr
		})
		if err == nil || !isRetryableRiskTransactionError(err) {
			break
		}
		time.Sleep(time.Duration(attempt+1) * 5 * time.Millisecond)
	}
	if err != nil {
		logger.LogError(c, fmt.Sprintf("risk cyber repeat permanent disable failed: user_id=%d err=%s", event.UserId, err.Error()))
		return false
	}
	if !applied {
		return false
	}
	if err := invalidateUserCacheForRiskDisable(event.UserId); err != nil {
		logger.LogError(c, fmt.Sprintf("risk cyber repeat cache invalidate failed: user_id=%d err=%s", event.UserId, err.Error()))
	}
	SendRiskAccountDisabledNoticeForUser(event.UserId, event.Signal, riskReviewNoticeCategoryLine(event), riskEventEmailAudience(event))
	return true
}

func sendFirstRiskCyberWarningIfNeeded(c *gin.Context, event *model.RiskEvent) {
	if event == nil || event.UserId <= 0 || event.Provider == "" {
		return
	}
	eventAt := event.CreatedAt
	if eventAt.IsZero() {
		eventAt = time.Now()
	}

	metadata := map[string]any{
		"trigger_event_id":   event.Id,
		"policy_family":      model.RiskPolicyFamilyCyber,
		"warning_window":     "24h",
		riskEmailAudienceKey: riskEventEmailAudience(event),
	}
	if setting.IsRiskControlWhitelistedUser(event.UserId) {
		metadata["risk_whitelisted"] = true
	}
	warningEvent := &model.RiskEvent{
		RequestId:    event.RequestId,
		UserId:       event.UserId,
		TokenId:      event.TokenId,
		ChannelId:    event.ChannelId,
		ModelName:    event.ModelName,
		Provider:     event.Provider,
		Source:       model.RiskSourceAuto,
		Signal:       model.RiskSignalAutoCyberWarning,
		Severity:     model.RiskSeverityInfo,
		Mode:         event.Mode,
		Action:       model.RiskActionLog,
		MetadataJson: common.MapToJsonStr(metadata),
		CreatedAt:    eventAt,
	}
	claimed, err := model.ClaimRiskCyberWarningEvent(event, warningEvent, eventAt.Add(-riskPolicyReviewWindow))
	if err != nil {
		logger.LogError(c, fmt.Sprintf("risk cyber first-warning claim failed: user_id=%d err=%s", event.UserId, err.Error()))
		return
	}
	if !claimed {
		return
	}

	dispatchRiskCyberWarningNoticeForUser(event.UserId, eventAt, event.RequestId, event.ModelName, riskEventEmailAudience(event))
}

func queueRiskReviewItem(c *gin.Context, event *model.RiskEvent, reasonSummary string) (*model.RiskReviewItem, bool, bool) {
	item, created, err := model.UpsertRiskReviewItemFromEventWithResult(event, reasonSummary)
	if err != nil {
		logger.LogError(c, fmt.Sprintf("risk review item write failed: %s", err.Error()))
		return nil, false, false
	}
	return item, created, item != nil
}

func sendRiskReviewNoticeForItem(event *model.RiskEvent, item *model.RiskReviewItem) {
	if event == nil || item == nil {
		return
	}
	SendRiskReviewNoticeForUser(
		item.UserId,
		item.Signal,
		item.LastEventAt,
		riskReviewNoticeEffectLine(event),
		riskReviewNoticeCategoryLine(event),
		riskEventEmailAudience(event),
	)
}

type riskAutoUserDisableNotice struct {
	UserID       int
	Signal       string
	CategoryLine string
	RestoreAt    time.Time
	Temporary    bool
	Permanent    bool
}

func applyRiskAutoUserDisableDecision(c *gin.Context, event *model.RiskEvent, item *model.RiskReviewItem, reasonSummary string) bool {
	if setting.EffectiveRiskControlAutoUserDisableMode() != setting.RiskControlModeEnforce {
		return false
	}
	if event == nil || item == nil || event.UserId <= 0 {
		return false
	}
	if setting.IsRiskControlWhitelistedUser(event.UserId) {
		return false
	}

	categoryLine := riskReviewNoticeCategoryLine(event)
	notice := riskAutoUserDisableNotice{
		UserID:       event.UserId,
		Signal:       event.Signal,
		CategoryLine: categoryLine,
	}

	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var user model.User
		if err := tx.
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", event.UserId).
			Select("id", "role", "status").
			First(&user).Error; err != nil {
			return err
		}
		if user.Role == common.RoleRootUser {
			return errors.New("cannot disable root user")
		}
		if user.Status != common.UserStatusEnabled {
			return nil
		}

		var review model.RiskReviewItem
		if err := tx.
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", item.Id).
			First(&review).Error; err != nil {
			return err
		}
		if review.Status != model.RiskReviewStatusOpen {
			return nil
		}

		hadPriorTemporaryDisable, err := hasHistoricalAutoRiskTemporaryUserDisableWithDB(tx, event.UserId)
		if err != nil {
			return err
		}
		disableClaimed, err := disableEnabledRiskUserWithDB(tx, event.UserId)
		if err != nil {
			return err
		}
		if !disableClaimed {
			return nil
		}
		if hadPriorTemporaryDisable {
			if err := model.UpsertRiskUserStateWithDB(tx, &model.RiskUserState{
				UserId:        event.UserId,
				State:         model.RiskStateFrozen,
				ReasonCode:    model.RiskSignalAutoDisableUser,
				ReasonSummary: reasonSummary,
				UpdatedBy:     "risk-control:auto",
			}); err != nil {
				return err
			}
			if err := recordRiskAutoUserDisableEventWithDB(tx, event, model.RiskSignalAutoDisableUser, reasonSummary, nil); err != nil {
				return err
			}
			if err := closeRiskReviewItemWithDB(tx, &review, model.RiskReviewStatusDisabled, reasonSummary); err != nil {
				return err
			}
			notice.Permanent = true
			return nil
		}

		restoreAt := time.Now().Add(riskTemporaryUserDisableDuration)
		if err := model.UpsertRiskUserStateWithDB(tx, &model.RiskUserState{
			UserId:        event.UserId,
			State:         model.RiskStateFrozen,
			FrozenUntil:   &restoreAt,
			ReasonCode:    model.RiskSignalAutoTempDisableUser,
			ReasonSummary: reasonSummary,
			UpdatedBy:     "risk-control:auto",
		}); err != nil {
			return err
		}
		if err := recordRiskAutoUserDisableEventWithDB(tx, event, model.RiskSignalAutoTempDisableUser, reasonSummary, &restoreAt); err != nil {
			return err
		}
		if err := closeRiskReviewItemWithDB(tx, &review, model.RiskReviewStatusTempDisabled, reasonSummary); err != nil {
			return err
		}
		notice.RestoreAt = restoreAt
		notice.Temporary = true
		return nil
	})
	if err != nil {
		logger.LogError(c, fmt.Sprintf("risk auto user disable failed: user_id=%d signal=%s err=%s", event.UserId, event.Signal, err.Error()))
		return false
	}
	if !notice.Temporary && !notice.Permanent {
		return false
	}
	if err := invalidateUserCacheForRiskDisable(notice.UserID); err != nil {
		logger.LogError(c, fmt.Sprintf("risk auto user disable cache invalidate failed: user_id=%d err=%s", notice.UserID, err.Error()))
	}
	if notice.Permanent {
		SendRiskAccountDisabledNoticeForUser(notice.UserID, notice.Signal, notice.CategoryLine, riskEventEmailAudience(event))
		return true
	}
	SendRiskAccountTemporaryDisabledNoticeForUser(notice.UserID, notice.Signal, notice.CategoryLine, notice.RestoreAt, riskEventEmailAudience(event))
	return true
}

func disableEnabledRiskUserWithDB(tx *gorm.DB, userID int) (bool, error) {
	if tx == nil {
		tx = model.DB
	}
	if userID <= 0 {
		return false, errors.New("invalid user id")
	}
	result := tx.Model(&model.User{}).
		Where(
			"id = ? AND status = ? AND role <> ?",
			userID,
			common.UserStatusEnabled,
			common.RoleRootUser,
		).
		Update("status", common.UserStatusDisabled)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

func isRetryableRiskTransactionError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "sqlite_busy") ||
		strings.Contains(message, "database is locked") ||
		strings.Contains(message, "database table is locked") ||
		strings.Contains(message, "deadlock") ||
		strings.Contains(message, "serialization failure") ||
		strings.Contains(message, "sqlstate 40001") ||
		strings.Contains(message, "sqlstate 40p01") ||
		strings.Contains(message, "lock wait timeout")
}

// hasHistoricalAutoRiskTemporaryUserDisableWithDB intentionally looks at past
// automatic temporary-disable actions, not only the current risk_user_states
// row. The auto account policy is "first threshold => 6h temporary disable;
// the next true Cyber event, or a later qualifying threshold for another
// signal, after that automated warning => permanent disable".
func hasHistoricalAutoRiskTemporaryUserDisableWithDB(tx *gorm.DB, userID int) (bool, error) {
	if tx == nil {
		tx = model.DB
	}
	var count int64
	err := tx.Model(&model.RiskEvent{}).
		Where("user_id = ? AND action = ? AND signal = ?", userID, model.RiskActionDisableUser, model.RiskSignalAutoTempDisableUser).
		Count(&count).Error
	return count > 0, err
}

func recordRiskAutoUserDisableEventWithDB(tx *gorm.DB, trigger *model.RiskEvent, signal string, reasonSummary string, restoreAt *time.Time) error {
	if trigger == nil {
		return nil
	}
	metadata := map[string]any{
		"trigger_event_id":   trigger.Id,
		"trigger_signal":     trigger.Signal,
		riskEmailAudienceKey: riskEventEmailAudience(trigger),
		"reason_summary":     reasonSummary,
	}
	if restoreAt != nil {
		metadata["temporary_disable_until"] = restoreAt.Format(time.RFC3339)
	}
	return model.RecordRiskEventWithDB(tx, &model.RiskEvent{
		RequestId:      trigger.RequestId,
		UserId:         trigger.UserId,
		TokenId:        trigger.TokenId,
		ChannelId:      trigger.ChannelId,
		ModelName:      trigger.ModelName,
		Provider:       trigger.Provider,
		Source:         model.RiskSourceAuto,
		Signal:         signal,
		Severity:       trigger.Severity,
		Mode:           setting.RiskControlModeEnforce,
		Action:         model.RiskActionDisableUser,
		MetadataJson:   common.MapToJsonStr(metadata),
		CategoriesJson: "{}",
		ScoresJson:     "{}",
	})
}

func closeRiskReviewItemWithDB(tx *gorm.DB, item *model.RiskReviewItem, status string, reasonSummary string) error {
	if tx == nil {
		tx = model.DB
	}
	if item == nil || item.Id <= 0 {
		return nil
	}
	updates := map[string]any{
		"status":         status,
		"reason_summary": reasonSummary,
		"updated_at":     time.Now(),
		"open_key":       fmt.Sprintf("closed:%d:%s", item.Id, item.OpenKey),
	}
	return tx.Model(item).Updates(updates).Error
}

func riskReviewNoticeEffectLine(event *model.RiskEvent) string {
	if event != nil && event.Mode == setting.RiskControlModeEnforce {
		return "当前已进入人工审核，相关能力可能已被临时限制。"
	}
	return "当前已进入人工审核，暂未影响账号使用。"
}

func riskReviewNoticeCategoryLine(event *model.RiskEvent) string {
	if event == nil || event.Signal != model.RiskSignalModerationFlagged {
		return ""
	}
	categories := riskEventModerationCategoryLabels(event)
	if len(categories) == 0 {
		return ""
	}
	line := strings.Join(categories, "、")
	if topScore := riskEventModerationTopScore(event); topScore > 0 {
		line = fmt.Sprintf("%s（最高分 %.3f）", line, topScore)
	}
	return line
}

func riskReviewNoticeCategoryLineFromReviewItem(tx *gorm.DB, item *model.RiskReviewItem) string {
	if item == nil || item.Signal != model.RiskSignalModerationFlagged {
		return ""
	}
	if line := riskReviewNoticeCategoryLineFromReviewMetadata(item.MetadataJson); line != "" {
		return line
	}
	if tx == nil || item.LastEventId <= 0 {
		return ""
	}
	var event model.RiskEvent
	if err := tx.Where("id = ?", item.LastEventId).First(&event).Error; err != nil {
		return ""
	}
	return riskReviewNoticeCategoryLine(&event)
}

func riskReviewNoticeCategoryLineFromReviewMetadata(raw string) string {
	metadata := map[string]any{}
	if err := common.UnmarshalJsonStr(raw, &metadata); err != nil {
		return ""
	}
	keys := make([]string, 0)
	if categories, ok := metadata["categories"].([]any); ok {
		for _, category := range categories {
			if value, ok := category.(string); ok && strings.TrimSpace(value) != "" {
				keys = append(keys, strings.TrimSpace(value))
			}
		}
	}
	if len(keys) == 0 {
		if topCategory, _ := metadata["top_category"].(string); strings.TrimSpace(topCategory) != "" {
			keys = append(keys, strings.TrimSpace(topCategory))
		}
	}
	if len(keys) == 0 {
		return ""
	}
	sort.Strings(keys)
	labels := make([]string, 0, len(keys))
	seen := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		label := moderationCategoryUserLabel(key)
		if label == "" {
			continue
		}
		if _, ok := seen[label]; ok {
			continue
		}
		seen[label] = struct{}{}
		labels = append(labels, label)
	}
	if len(labels) == 0 {
		return ""
	}
	line := strings.Join(labels, "、")
	if topScore := riskMetadataTopScore(metadata); topScore > 0 {
		line = fmt.Sprintf("%s（最高分 %.3f）", line, topScore)
	}
	return line
}

func riskEventModerationCategoryLabels(event *model.RiskEvent) []string {
	keys := riskEventModerationCategoryKeys(event)
	labels := make([]string, 0, len(keys))
	seen := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		label := moderationCategoryUserLabel(key)
		if label == "" {
			continue
		}
		if _, ok := seen[label]; ok {
			continue
		}
		seen[label] = struct{}{}
		labels = append(labels, label)
	}
	return labels
}

func riskEventModerationCategoryKeys(event *model.RiskEvent) []string {
	if event == nil {
		return nil
	}
	categories := map[string]any{}
	if err := common.UnmarshalJsonStr(event.CategoriesJson, &categories); err == nil {
		keys := make([]string, 0, len(categories))
		for category, enabled := range categories {
			if enabled == true {
				keys = append(keys, category)
			}
		}
		sort.Strings(keys)
		if len(keys) > 0 {
			return keys
		}
	}
	metadata := map[string]any{}
	if err := common.UnmarshalJsonStr(event.MetadataJson, &metadata); err == nil {
		if topCategory, _ := metadata["top_category"].(string); strings.TrimSpace(topCategory) != "" {
			return []string{strings.TrimSpace(topCategory)}
		}
	}
	return nil
}

func riskEventModerationTopScore(event *model.RiskEvent) float64 {
	if event == nil {
		return 0
	}
	metadata := map[string]any{}
	if err := common.UnmarshalJsonStr(event.MetadataJson, &metadata); err != nil {
		return 0
	}
	return riskMetadataTopScore(metadata)
}

func riskMetadataTopScore(metadata map[string]any) float64 {
	switch score := metadata["top_score"].(type) {
	case float64:
		return score
	case float32:
		return float64(score)
	case int:
		return float64(score)
	default:
		return 0
	}
}

func restrictRiskProvider(c *gin.Context, event *model.RiskEvent, reasonCode string, reasonSummary string) {
	if event == nil || event.UserId <= 0 || event.Provider == "" {
		return
	}
	expiresAt := time.Now().Add(riskAutoProviderRestrictDuration)
	if err := model.UpsertRiskProviderState(&model.RiskProviderState{
		UserId:        event.UserId,
		Provider:      event.Provider,
		Scope:         model.RiskProviderScopeProvider,
		ScopeValue:    event.Provider,
		State:         model.RiskStateRestricted,
		ReasonCode:    reasonCode,
		ReasonSummary: reasonSummary,
		ExpiresAt:     &expiresAt,
		UpdatedBy:     "risk-control:auto",
	}); err != nil {
		logger.LogError(c, fmt.Sprintf("risk provider restrict write failed: %s", err.Error()))
	}
}

func ApplyRiskReviewAction(c *gin.Context, params RiskReviewActionParams) error {
	if params.ReviewItemID <= 0 {
		return fmt.Errorf("review item id is required")
	}
	action := strings.TrimSpace(params.Action)
	actor := strings.TrimSpace(params.Actor)
	if actor == "" {
		actor = "admin:unknown"
	}
	if action == RiskReviewAdminActionDisableUserSixHoursNotify {
		expiresAt := time.Now().Add(riskTemporaryUserDisableDuration)
		params.ExpiresAt = &expiresAt
	}

	var disabledNoticeUserID int
	var disabledNoticeSignal string
	var disabledNoticeCategoryLine string
	var tempDisabledNoticeUserID int
	var tempDisabledNoticeSignal string
	var tempDisabledNoticeCategoryLine string
	var tempDisabledNoticeRestoreAt time.Time
	var noticeAudience string
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var item model.RiskReviewItem
		if err := tx.Where("id = ?", params.ReviewItemID).First(&item).Error; err != nil {
			return err
		}
		noticeAudience = riskReviewEmailAudience(tx, &item)

		status, signal, riskAction, err := applyRiskReviewStateChange(tx, &item, action, actor, params)
		if err != nil {
			return err
		}
		if action == RiskReviewAdminActionDisableUserNotify {
			disabledNoticeUserID = item.UserId
			disabledNoticeSignal = item.Signal
			disabledNoticeCategoryLine = riskReviewNoticeCategoryLineFromReviewItem(tx, &item)
		}
		if action == RiskReviewAdminActionDisableUserSixHoursNotify {
			tempDisabledNoticeUserID = item.UserId
			tempDisabledNoticeSignal = item.Signal
			tempDisabledNoticeCategoryLine = riskReviewNoticeCategoryLineFromReviewItem(tx, &item)
			if params.ExpiresAt != nil {
				tempDisabledNoticeRestoreAt = *params.ExpiresAt
			}
		}

		metadata := map[string]any{
			"review_item_id":     item.Id,
			"admin_action":       action,
			"actor":              actor,
			riskEmailAudienceKey: noticeAudience,
		}
		if params.ReasonSummary != "" {
			metadata["reason_summary"] = params.ReasonSummary
		}
		if params.ExpiresAt != nil {
			metadata["expires_at"] = params.ExpiresAt.Format(time.RFC3339)
		}
		if err := model.RecordRiskEventWithDB(tx, &model.RiskEvent{
			UserId:         item.UserId,
			Provider:       item.Provider,
			Source:         model.RiskSourceManual,
			Signal:         signal,
			Severity:       item.Severity,
			Mode:           setting.NormalizeRiskControlMode(setting.RiskControlMode),
			Action:         riskAction,
			MetadataJson:   common.MapToJsonStr(metadata),
			CategoriesJson: "{}",
			ScoresJson:     "{}",
		}); err != nil {
			return err
		}

		now := time.Now()
		updates := map[string]any{
			"status":         status,
			"reason_summary": params.ReasonSummary,
			"updated_at":     now,
		}
		if status != model.RiskReviewStatusOpen {
			updates["open_key"] = fmt.Sprintf("closed:%d:%s", item.Id, item.OpenKey)
		}
		return tx.Model(&item).Updates(updates).Error
	})
	if err != nil {
		return err
	}
	if disabledNoticeUserID > 0 {
		if err := invalidateUserCacheForRiskDisable(disabledNoticeUserID); err != nil {
			logger.LogError(c, fmt.Sprintf("risk disable user cache invalidate failed: user_id=%d err=%s", disabledNoticeUserID, err.Error()))
		}
		SendRiskAccountDisabledNoticeForUser(disabledNoticeUserID, disabledNoticeSignal, disabledNoticeCategoryLine, noticeAudience)
	}
	if tempDisabledNoticeUserID > 0 {
		if err := invalidateUserCacheForRiskDisable(tempDisabledNoticeUserID); err != nil {
			logger.LogError(c, fmt.Sprintf("risk temporary disable user cache invalidate failed: user_id=%d err=%s", tempDisabledNoticeUserID, err.Error()))
		}
		SendRiskAccountTemporaryDisabledNoticeForUser(tempDisabledNoticeUserID, tempDisabledNoticeSignal, tempDisabledNoticeCategoryLine, tempDisabledNoticeRestoreAt, noticeAudience)
	}
	return nil
}

func invalidateUserCacheForRiskDisable(userID int) error {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if err := model.InvalidateUserCache(userID); err != nil {
			lastErr = err
			if attempt == 0 {
				time.Sleep(50 * time.Millisecond)
			}
			continue
		}
		return nil
	}
	return lastErr
}

func applyRiskReviewStateChange(tx *gorm.DB, item *model.RiskReviewItem, action string, actor string, params RiskReviewActionParams) (status string, signal string, riskAction string, err error) {
	switch action {
	case RiskReviewAdminActionDismiss:
		return model.RiskReviewStatusDismissed, model.RiskSignalManualDismiss, model.RiskActionNone, nil
	case RiskReviewAdminActionWarn:
		return model.RiskReviewStatusWarned, model.RiskSignalManualWarn, model.RiskActionLog, nil
	case RiskReviewAdminActionRestrictProvider:
		err := model.UpsertRiskProviderStateWithDB(tx, &model.RiskProviderState{
			UserId:        item.UserId,
			Provider:      item.Provider,
			Scope:         model.RiskProviderScopeProvider,
			ScopeValue:    item.Provider,
			State:         model.RiskStateRestricted,
			ReasonCode:    model.RiskSignalManualRestrict,
			ReasonSummary: params.ReasonSummary,
			ExpiresAt:     params.ExpiresAt,
			UpdatedBy:     actor,
		})
		return model.RiskReviewStatusRestricted, model.RiskSignalManualRestrict, model.RiskActionRestrictProvider, err
	case RiskReviewAdminActionFreezeUser:
		err := model.UpsertRiskUserStateWithDB(tx, &model.RiskUserState{
			UserId:        item.UserId,
			State:         model.RiskStateFrozen,
			FrozenUntil:   params.ExpiresAt,
			ReasonCode:    model.RiskSignalManualFreeze,
			ReasonSummary: params.ReasonSummary,
			UpdatedBy:     actor,
		})
		return model.RiskReviewStatusFrozen, model.RiskSignalManualFreeze, model.RiskActionFreeze, err
	case RiskReviewAdminActionDisableUserNotify:
		if err := model.DisableUserByIdWithDB(tx, item.UserId); err != nil {
			return model.RiskReviewStatusDisabled, model.RiskSignalManualDisableUser, model.RiskActionDisableUser, err
		}
		err := model.UpsertRiskUserStateWithDB(tx, &model.RiskUserState{
			UserId:        item.UserId,
			State:         model.RiskStateFrozen,
			ReasonCode:    model.RiskSignalManualDisableUser,
			ReasonSummary: params.ReasonSummary,
			UpdatedBy:     actor,
		})
		return model.RiskReviewStatusDisabled, model.RiskSignalManualDisableUser, model.RiskActionDisableUser, err
	case RiskReviewAdminActionDisableUserSixHoursNotify:
		if params.ExpiresAt == nil {
			expiresAt := time.Now().Add(riskTemporaryUserDisableDuration)
			params.ExpiresAt = &expiresAt
		}
		if err := model.DisableUserByIdWithDB(tx, item.UserId); err != nil {
			return model.RiskReviewStatusTempDisabled, model.RiskSignalManualTempDisableUser, model.RiskActionDisableUser, err
		}
		err := model.UpsertRiskUserStateWithDB(tx, &model.RiskUserState{
			UserId:        item.UserId,
			State:         model.RiskStateFrozen,
			FrozenUntil:   params.ExpiresAt,
			ReasonCode:    model.RiskSignalManualTempDisableUser,
			ReasonSummary: params.ReasonSummary,
			UpdatedBy:     actor,
		})
		return model.RiskReviewStatusTempDisabled, model.RiskSignalManualTempDisableUser, model.RiskActionDisableUser, err
	case RiskReviewAdminActionUnrestrict:
		err := model.UpsertRiskProviderStateWithDB(tx, &model.RiskProviderState{
			UserId:        item.UserId,
			Provider:      item.Provider,
			Scope:         model.RiskProviderScopeProvider,
			ScopeValue:    item.Provider,
			State:         model.RiskStateClear,
			ReasonCode:    model.RiskSignalManualUnrestrict,
			ReasonSummary: params.ReasonSummary,
			UpdatedBy:     actor,
		})
		return model.RiskReviewStatusResolved, model.RiskSignalManualUnrestrict, model.RiskActionNone, err
	case RiskReviewAdminActionUnfreeze:
		err := model.UpsertRiskUserStateWithDB(tx, &model.RiskUserState{
			UserId:        item.UserId,
			State:         model.RiskStateClear,
			ReasonCode:    model.RiskSignalManualUnfreeze,
			ReasonSummary: params.ReasonSummary,
			UpdatedBy:     actor,
		})
		return model.RiskReviewStatusResolved, model.RiskSignalManualUnfreeze, model.RiskActionNone, err
	default:
		return "", "", "", fmt.Errorf("unsupported risk review action: %s", action)
	}
}
