package constant

type ContextKey string

const (
	ContextKeyTokenCountMeta  ContextKey = "token_count_meta"
	ContextKeyPromptTokens    ContextKey = "prompt_tokens"
	ContextKeyEstimatedTokens ContextKey = "estimated_tokens"

	ContextKeyOriginalModel    ContextKey = "original_model"
	ContextKeyRequestStartTime ContextKey = "request_start_time"

	/* token related keys */
	ContextKeyTokenUnlimited         ContextKey = "token_unlimited_quota"
	ContextKeyTokenKey               ContextKey = "token_key"
	ContextKeyTokenId                ContextKey = "token_id"
	ContextKeyTokenGroup             ContextKey = "token_group"
	ContextKeyTokenSpecificChannelId ContextKey = "specific_channel_id"
	ContextKeyTokenModelLimitEnabled ContextKey = "token_model_limit_enabled"
	ContextKeyTokenModelLimit        ContextKey = "token_model_limit"
	ContextKeyTokenCrossGroupRetry   ContextKey = "token_cross_group_retry"
	ContextKeyTokenDesktopManaged    ContextKey = "token_beeftv_desktop_managed"
	ContextKeyTokenWebManaged        ContextKey = "token_beeftv_web_managed"
	ContextKeyTeamExcludedModels     ContextKey = "beeftv_team_excluded_models"
	ContextKeyTeamId                 ContextKey = "beeftv_team_id"
	ContextKeyTeamPublicId           ContextKey = "beeftv_team_public_id"

	HeaderBeefTVTeamID   = "X-BeefTV-Team-ID"
	HeaderBeefTVPriority = "X-BeefTV-Priority"
	HeaderBeefTVExecPool = "X-BeefTV-Exec-Pool"

	ContextKeySubmitPriority ContextKey = "beeftv_submit_priority"
	ContextKeyExecPool       ContextKey = "beeftv_exec_pool"

	/* channel related keys */
	ContextKeyChannelId                ContextKey = "channel_id"
	ContextKeyChannelName              ContextKey = "channel_name"
	ContextKeyChannelCreateTime        ContextKey = "channel_create_time"
	ContextKeyChannelBaseUrl           ContextKey = "base_url"
	ContextKeyChannelType              ContextKey = "channel_type"
	ContextKeyChannelSetting           ContextKey = "channel_setting"
	ContextKeyChannelOtherSetting      ContextKey = "channel_other_setting"
	ContextKeyChannelParamOverride     ContextKey = "param_override"
	ContextKeyChannelHeaderOverride    ContextKey = "header_override"
	ContextKeyChannelOrganization      ContextKey = "channel_organization"
	ContextKeyChannelAutoBan           ContextKey = "auto_ban"
	ContextKeyChannelModelMapping      ContextKey = "model_mapping"
	ContextKeyChannelStatusCodeMapping ContextKey = "status_code_mapping"
	ContextKeyChannelIsMultiKey        ContextKey = "channel_is_multi_key"
	ContextKeyChannelMultiKeyIndex     ContextKey = "channel_multi_key_index"
	ContextKeyChannelKey               ContextKey = "channel_key"

	ContextKeyAutoGroup           ContextKey = "auto_group"
	ContextKeyAutoGroupIndex      ContextKey = "auto_group_index"
	ContextKeyAutoGroupRetryIndex ContextKey = "auto_group_retry_index"

	// ContextKeyRetryExcludedChannelIds holds channel IDs the relay loop has
	// already tried and failed within this single request. Channel selection
	// filters these out so the same dead upstream isn't re-picked before
	// asynchronous cooldown propagates to the channel cache.
	ContextKeyRetryExcludedChannelIds ContextKey = "retry_excluded_channel_ids"

	// ContextKeyRequiredChannelCapability carries a capability declared by the
	// client request that must be supported by the selected upstream channel.
	// It is set before distribution and reused by relay retries so a request can
	// never silently fall back to a channel that drops the requested tool.
	ContextKeyRequiredChannelCapability ContextKey = "required_channel_capability"

	// ContextKeySkipCursorNativeChannels excludes Cursor Native V2 channels
	// when the current request shape cannot be served by the Cursor SDK.
	ContextKeySkipCursorNativeChannels ContextKey = "skip_cursor_native_channels"

	// ContextKeySkipCursorAgentWebSearch excludes every type-62 Cursor channel,
	// Native V2 and the old harness, when hosted search cannot be served
	// faithfully and cannot be safely dropped (required/named/unfaithful hints).
	ContextKeySkipCursorAgentWebSearch ContextKey = "skip_cursor_agent_web_search"

	// ContextKeyVideoBatchEntry marks the OpenAI-compatible video create routes
	// so the relay can apply the request-count contract (n) before pricing and
	// pre-charge. Kling/Jimeng/Suno dedicated protocols and the single-video
	// read routes stay unmarked.
	ContextKeyVideoBatchEntry ContextKey = "video_batch_entry"

	// Type-64 usage-quality event keys. Protocol/relay sets these when the
	// Agent v1 wire actually emitted the corresponding event. Presence, not a
	// positive count, is what makes a field observed; an explicit 0 is observed.
	ContextKeyCursorAgentV1HostedSearchRequests ContextKey = "cursor_agent_v1_hosted_search_requests"
	ContextKeyCursorAgentV1HostedSearchObserved ContextKey = "cursor_agent_v1_hosted_search_observed"
	ContextKeyCursorAgentV1CompletedSearchCount ContextKey = "cursor_agent_v1_completed_search_count"
	ContextKeyCursorAgentV1CitationCount        ContextKey = "cursor_agent_v1_citation_count"
	ContextKeyCursorAgentV1ProgressEventCount   ContextKey = "cursor_agent_v1_progress_event_count"
	ContextKeyCursorAgentV1OutputDeltaObserved  ContextKey = "cursor_agent_v1_output_token_delta_observed"
	ContextKeyCursorAgentV1OutputDeltaCount     ContextKey = "cursor_agent_v1_output_token_delta"
	// ContextKeyCursorAgentV1TurnEndedObservation holds the latest type-64
	// TurnEnded snapshot as one typed value. It is log evidence only.
	ContextKeyCursorAgentV1TurnEndedObservation ContextKey = "cursor_agent_v1_turn_ended_observation"

	// ContextKeySkipOldCursorAgentChannels excludes non-V2 type-62 channels when
	// optional hosted search is filtered for Native V2 but must not reach the
	// old harness / SearXNG.
	ContextKeySkipOldCursorAgentChannels ContextKey = "skip_old_cursor_agent_channels"

	/* user related keys */
	ContextKeyUserId      ContextKey = "id"
	ContextKeyUserSetting ContextKey = "user_setting"
	ContextKeyUserQuota   ContextKey = "user_quota"
	ContextKeyUserStatus  ContextKey = "user_status"
	ContextKeyUserEmail   ContextKey = "user_email"
	ContextKeyUserGroup   ContextKey = "user_group"
	ContextKeyUsingGroup  ContextKey = "group"
	ContextKeyUserName    ContextKey = "username"

	ContextKeyLocalCountTokens ContextKey = "local_count_tokens"

	ContextKeySystemPromptOverride ContextKey = "system_prompt_override"

	// ContextKeyFileSourcesToCleanup stores file sources that need cleanup when request ends
	ContextKeyFileSourcesToCleanup ContextKey = "file_sources_to_cleanup"

	// ContextKeyAdminRejectReason stores an admin-only reject/block reason extracted from upstream responses.
	// It is not returned to end users, but can be persisted into consume/error logs for debugging.
	ContextKeyAdminRejectReason ContextKey = "admin_reject_reason"

	// ContextKeyAdminMetadata stores sanitized provider diagnostics for admin-only consume/error logs.
	// Values written here must not contain access tokens, refresh tokens, raw cookies, or profile ARNs.
	ContextKeyAdminMetadata ContextKey = "admin_metadata"

	// ContextKeyLanguage stores the user's language preference for i18n
	ContextKeyLanguage ContextKey = "language"
	ContextKeyIsStream ContextKey = "is_stream"

	// ContextKeyCodexResponsesWebSocketIngress marks the Phase 1 Codex
	// Responses WebSocket scaffold route before Distribute runs.
	ContextKeyCodexResponsesWebSocketIngress ContextKey = "codex_responses_websocket_ingress"

	// ContextKeyCodexResponsesWebSocketExecutionSessionID carries the
	// connection-stable execution session id for Codex Responses WebSocket
	// requests that do not already provide one in the request payload.
	ContextKeyCodexResponsesWebSocketExecutionSessionID ContextKey = "codex_responses_websocket_execution_session_id"

	// ContextKeyCodexResponsesWebSocketUpstreamSessionOwned is set only after
	// the CPA sidecar confirms websocket_new/websocket_reused ownership.
	ContextKeyCodexResponsesWebSocketUpstreamSessionOwned ContextKey = "codex_responses_websocket_upstream_session_owned"

	// ContextKeyCodexAutoReviewCompatibilityModel records the concrete model
	// selected for the legacy codex-auto-review Responses sentinel. The value is
	// always a real model name and must be applied before authorization, routing,
	// pricing, billing, logging, and upstream request conversion.
	ContextKeyCodexAutoReviewCompatibilityModel ContextKey = "codex_auto_review_compatibility_model"

	ContextKeyWorkBuddyRequestedModel ContextKey = "workbuddy_requested_model"
)
