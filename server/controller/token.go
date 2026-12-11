package controller

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
)

var errTokenGroupNotAllowed = errors.New("token group not allowed")

func tokenSiteScopeForRequest(c *gin.Context) string {
	if middleware.GetSiteContext(c).Market == service.SiteMarketEnterprise {
		return model.WalletMarketEnterprise
	}
	if middleware.GetSiteContext(c).Market == service.SiteMarketGlobal {
		return model.WalletMarketGlobal
	}
	return model.WalletMarketDomestic
}

// validateTokenGroup enforces that a user can only bind a token to a group
// that is part of their own user-group's usable-groups map (or "auto" when
// cross-group retry is enabled for their group). Previously, any user could
// POST {"group":"gpt-vip"} and escalate into a premium channel pool.
//
// userRole is the caller's role from the JWT middleware (c.GetInt("role")).
// Admin / Root users bypass the usable-groups check — they intentionally
// need to be able to bind a token to any group for testing and support.
//
// Returns the sanitised group to persist, plus an error if the requested
// group is not allowed for this user.
func validateTokenGroup(userId int, userRole int, requestedGroup string) (string, error) {
	requestedGroup = strings.TrimSpace(requestedGroup)
	// Empty group = use the user's own default. Callers treat "" as "fall
	// back to user.Group at relay time", so we leave it alone.
	if requestedGroup == "" {
		return "", nil
	}
	// Admins / root can bind to any group (unchanged behaviour for them).
	if userRole >= common.RoleAdminUser {
		return requestedGroup, nil
	}
	userGroup, err := model.GetUserGroup(userId, false)
	if err != nil {
		return "", err
	}
	// "auto" is a pseudo-group that walks the admin-configured auto-groups
	// list, gated internally by GetUserAutoGroup. Accept it iff the user's
	// usable-groups intersect with at least one auto-group entry.
	if requestedGroup == "auto" {
		if len(service.GetUserAutoGroup(userGroup)) == 0 {
			return "", fmt.Errorf("%w: user group %q is not allowed to use the 'auto' token group", errTokenGroupNotAllowed, userGroup)
		}
		return "auto", nil
	}
	if !service.GroupInUserUsableGroups(userGroup, requestedGroup) {
		return "", fmt.Errorf("%w: user group %q is not allowed to use token group %q", errTokenGroupNotAllowed, userGroup, requestedGroup)
	}
	return requestedGroup, nil
}

func buildMaskedTokenResponse(token *model.Token) *model.Token {
	if token == nil {
		return nil
	}
	now := common.GetTimestamp()
	maskedToken := *token
	maskedToken.Key = token.GetMaskedKey()
	maskedToken.Status = token.EffectiveStatus(now)
	maskedToken.CanEnable = token.CanEnableAt(now)
	return &maskedToken
}

func buildMaskedTokenResponses(tokens []*model.Token) []*model.Token {
	maskedTokens := make([]*model.Token, 0, len(tokens))
	for _, token := range tokens {
		maskedTokens = append(maskedTokens, buildMaskedTokenResponse(token))
	}
	return maskedTokens
}

func populateEnterpriseManagedTokens(userID int, scope string, tokens []*model.Token) error {
	if scope != model.WalletMarketEnterprise || len(tokens) == 0 {
		return nil
	}
	ids := make([]int, 0, len(tokens))
	teamIDs := make([]int, 0)
	for _, t := range tokens {
		if t != nil && t.Id > 0 {
			ids = append(ids, t.Id)
		}
		if t != nil && t.TeamID > 0 {
			teamIDs = append(teamIDs, t.TeamID)
		}
	}
	managedIDs, err := model.GetBeefTVManagedTokenIDs(userID, ids)
	if err != nil {
		return err
	}
	var teamsMap map[int]model.BeefTVTeam
	if len(teamIDs) > 0 {
		teamsMap, err = model.GetBeefTVTeamsMapByIDs(teamIDs)
		if err != nil {
			return err
		}
	}
	for _, t := range tokens {
		if t != nil {
			t.Managed = managedIDs[t.Id]
			if t.TeamID > 0 {
				if team, ok := teamsMap[t.TeamID]; ok {
					t.TeamPublicID = team.PublicID
					t.TeamName = team.Name
				}
			}
		}
	}
	return nil
}

func GetAllTokens(c *gin.Context) {
	userId := c.GetInt("id")
	pageInfo := common.GetPageQuery(c)
	scope := tokenSiteScopeForRequest(c)
	tokens, err := model.GetAllUserTokens(userId, pageInfo.GetStartIdx(), pageInfo.GetPageSize(), scope)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if err := populateEnterpriseManagedTokens(userId, scope, tokens); err != nil {
		common.ApiError(c, err)
		return
	}
	model.OverlayCachedTokenStates(tokens)
	total, _ := model.CountUserTokens(userId, scope)
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(buildMaskedTokenResponses(tokens))
	common.ApiSuccess(c, pageInfo)
}

func SearchTokens(c *gin.Context) {
	userId := c.GetInt("id")
	keyword := c.Query("keyword")
	token := c.Query("token")

	pageInfo := common.GetPageQuery(c)
	scope := tokenSiteScopeForRequest(c)

	tokens, total, err := model.SearchUserTokens(userId, keyword, token, pageInfo.GetStartIdx(), pageInfo.GetPageSize(), scope)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if err := populateEnterpriseManagedTokens(userId, scope, tokens); err != nil {
		common.ApiError(c, err)
		return
	}
	model.OverlayCachedTokenStates(tokens)
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(buildMaskedTokenResponses(tokens))
	common.ApiSuccess(c, pageInfo)
}

func GetToken(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	scope := tokenSiteScopeForRequest(c)
	token, err := model.GetTokenByIds(id, userId, scope)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if err := populateEnterpriseManagedTokens(userId, scope, []*model.Token{token}); err != nil {
		common.ApiError(c, err)
		return
	}
	model.OverlayCachedTokenStates([]*model.Token{token})
	common.ApiSuccess(c, buildMaskedTokenResponse(token))
}

func GetTokenKey(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token, err := model.GetTokenByIds(id, userId, tokenSiteScopeForRequest(c))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if token.EffectiveSiteScope() == model.WalletMarketEnterprise {
		managed, err := model.IsBeefTVManagedToken(token.Id, userId)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		if managed {
			c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "此连接由桌面应用管理"})
			return
		}
	}
	common.ApiSuccess(c, gin.H{
		"key": token.GetFullKey(),
	})
}

func GetTokenStatus(c *gin.Context) {
	tokenId := c.GetInt("token_id")
	userId := c.GetInt("id")
	token, err := model.GetTokenByIds(tokenId, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	expiredAt := token.ExpiredTime
	if expiredAt == -1 {
		expiredAt = 0
	}
	c.JSON(http.StatusOK, gin.H{
		"object":          "credit_summary",
		"total_granted":   token.RemainQuota,
		"total_used":      0, // not supported currently
		"total_available": token.RemainQuota,
		"expires_at":      expiredAt * 1000,
	})
}

func GetTokenUsage(c *gin.Context) {
	authHeader := c.GetHeader("Authorization")
	if authHeader == "" {
		c.JSON(http.StatusUnauthorized, gin.H{
			"success": false,
			"message": "No Authorization header",
		})
		return
	}

	parts := strings.Split(authHeader, " ")
	if len(parts) != 2 || strings.ToLower(parts[0]) != "bearer" {
		c.JSON(http.StatusUnauthorized, gin.H{
			"success": false,
			"message": "Invalid Bearer token",
		})
		return
	}
	tokenKey := parts[1]

	token, err := model.GetTokenByKey(strings.TrimPrefix(tokenKey, "sk-"), false)
	if err != nil {
		common.SysError("failed to get token by key: " + err.Error())
		common.ApiErrorI18n(c, i18n.MsgTokenGetInfoFailed)
		return
	}

	expiredAt := token.ExpiredTime
	if expiredAt == -1 {
		expiredAt = 0
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    true,
		"message": "ok",
		"data": gin.H{
			"object":               "token_usage",
			"name":                 token.Name,
			"total_granted":        token.RemainQuota + token.UsedQuota,
			"total_used":           token.UsedQuota,
			"total_available":      token.RemainQuota,
			"unlimited_quota":      token.UnlimitedQuota,
			"model_limits":         token.GetModelLimitsMap(),
			"model_limits_enabled": token.ModelLimitsEnabled,
			"expires_at":           expiredAt,
		},
	})
}

type tokenUpsertRequest struct {
	model.Token
	Subnet              *string `json:"subnet"`
	UpdateRemainQuota   *bool   `json:"update_remain_quota"`
	ExpectedRemainQuota *int    `json:"expected_remain_quota"`
	TeamPublicID        string  `json:"team_public_id"`
}

func resolveRequestAllowIps(allowIps, subnet *string) *string {
	if allowIps != nil && strings.TrimSpace(*allowIps) != "" {
		return allowIps
	}
	if subnet != nil && strings.TrimSpace(*subnet) != "" {
		return subnet
	}
	if allowIps != nil {
		return allowIps
	}
	return subnet
}

func AddToken(c *gin.Context) {
	if operation_setting.IsManualTokenCreationDisabled() && c.GetInt("role") < common.RoleAdminUser {
		c.JSON(http.StatusForbidden, gin.H{
			"success": false,
			"message": "当前已暂停创建新的外部 API Key，请使用 BeefTV 客户端登录或通过官方 MCP / CLI 接入",
		})
		return
	}
	req := tokenUpsertRequest{}
	err := c.ShouldBindJSON(&req)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token := req.Token
	normalizedAllowIps, allowErr := model.NormalizeAndValidateTokenAllowIps(resolveRequestAllowIps(token.AllowIps, req.Subnet))
	if allowErr != nil {
		common.ApiErrorMsg(c, allowErr.Error())
		return
	}
	token.AllowIps = normalizedAllowIps
	if len(token.Name) > 50 {
		common.ApiErrorI18n(c, i18n.MsgTokenNameTooLong)
		return
	}
	// 非无限额度时，检查额度值是否超出有效范围
	if !token.UnlimitedQuota {
		if token.RemainQuota < 0 {
			common.ApiErrorI18n(c, i18n.MsgTokenQuotaNegative)
			return
		}
		maxQuotaValue := int((1000000000 * common.QuotaPerUnit))
		if token.RemainQuota > maxQuotaValue {
			common.ApiErrorI18n(c, i18n.MsgTokenQuotaExceedMax, map[string]any{"Max": maxQuotaValue})
			return
		}
	}
	// 检查用户令牌数量是否已达上限
	maxTokens := operation_setting.GetMaxUserTokens()
	count, err := model.CountUserTokens(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if int(count) >= maxTokens {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": fmt.Sprintf("已达到最大令牌数量限制 (%d)", maxTokens),
		})
		return
	}
	// Enforce that the user can only bind this token to a group they are
	// themselves allowed to use (prevents privilege escalation from the
	// default user-group into premium channel groups like gpt-vip).
	// Admins / root bypass this check — see validateTokenGroup.
	scope := tokenSiteScopeForRequest(c)
	safeGroup := service.GlobalUserGroup
	boundTeamID := 0
	if scope == model.WalletMarketEnterprise {
		safeGroup = service.EnterpriseUserGroup
		token.CrossGroupRetry = false
		if reqTeamPublicID := strings.TrimSpace(req.TeamPublicID); reqTeamPublicID != "" {
			team, tErr := model.GetBeefTVTeamByPublicID(reqTeamPublicID)
			if tErr != nil {
				writeBeefTVDomainError(c, tErr)
				return
			}
			state, sErr := model.GetBeefTVTeamBillingState(team.ID, c.GetInt("id"), time.Now())
			if sErr != nil {
				writeBeefTVDomainError(c, sErr)
				return
			}
			boundTeamID = state.Team.ID
		}
	}
	if scope == model.WalletMarketDomestic {
		safeGroup, err = validateTokenGroup(c.GetInt("id"), c.GetInt("role"), token.Group)
		if err != nil {
			common.ApiError(c, err)
			return
		}
	}
	key, err := common.GenerateKey()
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgTokenGenerateFailed)
		common.SysLog("failed to generate token key: " + err.Error())
		return
	}
	cleanToken := model.Token{
		UserId:             c.GetInt("id"),
		Name:               token.Name,
		Key:                key,
		CreatedTime:        common.GetTimestamp(),
		AccessedTime:       common.GetTimestamp(),
		ExpiredTime:        token.ExpiredTime,
		RemainQuota:        token.RemainQuota,
		UnlimitedQuota:     token.UnlimitedQuota,
		ModelLimitsEnabled: token.ModelLimitsEnabled,
		ModelLimits:        token.ModelLimits,
		AllowIps:           token.AllowIps,
		Group:              safeGroup,
		CrossGroupRetry:    token.CrossGroupRetry,
		SiteScope:          scope,
		TeamID:             boundTeamID,
	}
	err = cleanToken.Insert()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordSuccessfulAnalyticsOperation(c, model.AnalyticsEventAPIKeyCreated, strconv.Itoa(cleanToken.Id), "/console/token")
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    gin.H{"id": cleanToken.Id},
	})
}

func DeleteToken(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	err := model.DeleteTokenById(id, userId, tokenSiteScopeForRequest(c))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
}

func UpdateToken(c *gin.Context) {
	userId := c.GetInt("id")
	statusOnly := c.Query("status_only")
	req := tokenUpsertRequest{}
	err := c.ShouldBindJSON(&req)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token := req.Token
	updateQuota := req.UpdateRemainQuota == nil || *req.UpdateRemainQuota
	if statusOnly == "" {
		normalizedAllowIps, allowErr := model.NormalizeAndValidateTokenAllowIps(resolveRequestAllowIps(token.AllowIps, req.Subnet))
		if allowErr != nil {
			common.ApiErrorMsg(c, allowErr.Error())
			return
		}
		token.AllowIps = normalizedAllowIps
	}
	if len(token.Name) > 50 {
		common.ApiErrorI18n(c, i18n.MsgTokenNameTooLong)
		return
	}
	maxQuotaValue := int(1000000000 * common.QuotaPerUnit)
	if statusOnly == "" && updateQuota && !token.UnlimitedQuota {
		if token.RemainQuota < 0 {
			common.ApiErrorI18n(c, i18n.MsgTokenQuotaNegative)
			return
		}
		if token.RemainQuota > maxQuotaValue {
			common.ApiErrorI18n(c, i18n.MsgTokenQuotaExceedMax, map[string]any{"Max": maxQuotaValue})
			return
		}
	}
	scope := tokenSiteScopeForRequest(c)
	cleanToken, err := model.GetTokenByIds(token.Id, userId, scope)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if scope == model.WalletMarketEnterprise {
		managed, err := model.IsBeefTVManagedToken(cleanToken.Id, userId)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		if managed {
			c.JSON(http.StatusForbidden, gin.H{
				"success": false,
				"message": "此连接由桌面应用管理",
			})
			return
		}
	}
	if statusOnly != "" {
		projected := *cleanToken
		model.OverlayCachedTokenStates([]*model.Token{&projected})
		if token.Status == common.TokenStatusEnabled {
			now := common.GetTimestamp()
			if projected.ExpiredTime != -1 && projected.ExpiredTime <= now {
				common.ApiErrorI18n(c, i18n.MsgTokenExpiredCannotEnable)
				return
			}
			if !projected.UnlimitedQuota && projected.RemainQuota <= 0 {
				common.ApiErrorI18n(c, i18n.MsgTokenExhaustedCannotEable)
				return
			}
		}
		if err := cleanToken.UpdateStatus(token.Status); err != nil {
			common.ApiError(c, err)
			return
		}
		projected.Status = token.Status
		cleanToken = &projected
	} else {
		// Re-validate the group on every update — a previously-saved
		// token must not be retargeted to a privileged group after the
		// fact. Uses the same check as AddToken (admin/root bypass).
		safeGroup := service.GlobalUserGroup
		if scope == model.WalletMarketEnterprise {
			safeGroup = service.EnterpriseUserGroup
			token.CrossGroupRetry = false
		}
		if cleanToken.EffectiveSiteScope() == model.WalletMarketDomestic {
			var verr error
			safeGroup, verr = validateTokenGroup(userId, c.GetInt("role"), token.Group)
			if verr != nil {
				common.ApiError(c, verr)
				return
			}
		}
		// If you add more fields, please also update token.Update()
		cleanToken.Name = token.Name
		cleanToken.ExpiredTime = token.ExpiredTime
		cleanToken.ModelLimitsEnabled = token.ModelLimitsEnabled
		cleanToken.ModelLimits = token.ModelLimits
		if token.AllowIps != nil {
			cleanToken.AllowIps = token.AllowIps
		}
		cleanToken.Group = safeGroup
		cleanToken.CrossGroupRetry = token.CrossGroupRetry
		now := common.GetTimestamp()
		if !updateQuota {
			projected := *cleanToken
			model.OverlayCachedTokenStates([]*model.Token{&projected})
			projected.ExpiredTime = cleanToken.ExpiredTime
			wasAutoStopped := cleanToken.Status == common.TokenStatusExpired ||
				cleanToken.Status == common.TokenStatusExhausted ||
				projected.Status == common.TokenStatusExpired ||
				projected.Status == common.TokenStatusExhausted
			manuallyDisabled := cleanToken.Status == common.TokenStatusDisabled ||
				projected.Status == common.TokenStatusDisabled
			if manuallyDisabled {
				cleanToken.Status = common.TokenStatusDisabled
			} else if wasAutoStopped && projected.CanEnableAt(now) {
				cleanToken.Status = common.TokenStatusEnabled
			}
			err = cleanToken.UpdateWithoutQuota()
			if err != nil {
				common.ApiError(c, err)
				return
			}
			model.OverlayCachedTokenStates([]*model.Token{cleanToken})
		} else if !token.UnlimitedQuota && req.ExpectedRemainQuota != nil && !cleanToken.UnlimitedQuota {
			if *req.ExpectedRemainQuota < -maxQuotaValue || *req.ExpectedRemainQuota > maxQuotaValue {
				common.ApiErrorI18n(c, i18n.MsgInvalidParams)
				return
			}
			delta := token.RemainQuota - *req.ExpectedRemainQuota
			err = cleanToken.UpdateWithQuotaDelta(delta, maxQuotaValue, now)
			if err != nil {
				common.ApiError(c, err)
				return
			}
		} else {
			projected := *cleanToken
			model.OverlayCachedTokenStates([]*model.Token{&projected})
			manuallyDisabled := cleanToken.Status == common.TokenStatusDisabled ||
				projected.Status == common.TokenStatusDisabled
			cleanToken.RemainQuota = token.RemainQuota
			cleanToken.UnlimitedQuota = token.UnlimitedQuota
			if manuallyDisabled {
				cleanToken.Status = common.TokenStatusDisabled
			} else if (cleanToken.Status == common.TokenStatusExpired || cleanToken.Status == common.TokenStatusExhausted ||
				projected.Status == common.TokenStatusExpired || projected.Status == common.TokenStatusExhausted) &&
				cleanToken.CanEnableAt(now) {
				cleanToken.Status = common.TokenStatusEnabled
			} else if !cleanToken.UnlimitedQuota && cleanToken.RemainQuota <= 0 && cleanToken.Status == common.TokenStatusEnabled {
				cleanToken.Status = common.TokenStatusExhausted
			}
			err = cleanToken.UpdateSync()
			if err != nil {
				common.ApiError(c, err)
				return
			}
		}
	}
	if err := populateEnterpriseManagedTokens(userId, scope, []*model.Token{cleanToken}); err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    buildMaskedTokenResponse(cleanToken),
	})
}

type TokenBatch struct {
	Ids []int `json:"ids"`
}

func DeleteTokenBatch(c *gin.Context) {
	tokenBatch := TokenBatch{}
	if err := c.ShouldBindJSON(&tokenBatch); err != nil || len(tokenBatch.Ids) == 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	userId := c.GetInt("id")
	count, err := model.BatchDeleteTokens(tokenBatch.Ids, userId, tokenSiteScopeForRequest(c))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    count,
	})
}

func GetTokenKeysBatch(c *gin.Context) {
	tokenBatch := TokenBatch{}
	if err := c.ShouldBindJSON(&tokenBatch); err != nil || len(tokenBatch.Ids) == 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if len(tokenBatch.Ids) > 100 {
		common.ApiErrorI18n(c, i18n.MsgBatchTooMany, map[string]any{"Max": 100})
		return
	}
	userId := c.GetInt("id")
	tokens, err := model.GetTokenKeysByIds(tokenBatch.Ids, userId, tokenSiteScopeForRequest(c))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	var enterpriseIDs []int
	for _, t := range tokens {
		if t.EffectiveSiteScope() == model.WalletMarketEnterprise {
			enterpriseIDs = append(enterpriseIDs, t.Id)
		}
	}
	var managedSet map[int]bool
	if len(enterpriseIDs) > 0 {
		managedSet, err = model.GetBeefTVManagedTokenIDs(userId, enterpriseIDs)
		if err != nil {
			common.ApiError(c, err)
			return
		}
	}
	keysMap := make(map[int]string, len(tokens))
	for _, t := range tokens {
		if managedSet[t.Id] {
			continue
		}
		keysMap[t.Id] = t.GetFullKey()
	}
	common.ApiSuccess(c, gin.H{"keys": keysMap})
}
