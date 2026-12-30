package model

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
)

type Token struct {
	Id                   int            `json:"id"`
	UserId               int            `json:"user_id" gorm:"index"`
	Key                  string         `json:"key" gorm:"type:char(48);uniqueIndex"`
	Status               int            `json:"status" gorm:"default:1"`
	Name                 string         `json:"name" gorm:"index" `
	CreatedTime          int64          `json:"created_time" gorm:"bigint"`
	AccessedTime         int64          `json:"accessed_time" gorm:"bigint"`
	ExpiredTime          int64          `json:"expired_time" gorm:"bigint;default:-1"` // -1 means never expired
	RemainQuota          int            `json:"remain_quota" gorm:"default:0"`
	UnlimitedQuota       bool           `json:"unlimited_quota"`
	ModelLimitsEnabled   bool           `json:"model_limits_enabled"`
	ModelLimits          string         `json:"model_limits" gorm:"type:text"`
	AllowIps             *string        `json:"allow_ips" gorm:"default:''"`
	UsedQuota            int            `json:"used_quota" gorm:"default:0"` // used quota
	Group                string         `json:"group" gorm:"default:''"`
	CrossGroupRetry      bool           `json:"cross_group_retry"` // 跨分组重试，仅auto分组有效
	SiteScope            string         `json:"site_scope" gorm:"type:varchar(16);default:'domestic';index"`
	TeamID               int            `json:"-" gorm:"default:0;index"`
	TeamPublicID         string         `json:"team_public_id,omitempty" gorm:"-"`
	TeamName             string         `json:"team_name,omitempty" gorm:"-"`
	Managed              bool           `json:"managed,omitempty" gorm:"-"`
	BeefTVDesktopManaged bool           `json:"-" gorm:"-"`
	BeefTVWebManaged     bool           `json:"-" gorm:"-"`
	CanEnable            bool           `json:"can_enable" gorm:"-"`
	DeletedAt            gorm.DeletedAt `gorm:"index"`
}

func (token *Token) CanEnableAt(now int64) bool {
	if token == nil {
		return false
	}
	if token.ExpiredTime != -1 && token.ExpiredTime <= now {
		return false
	}
	if !token.UnlimitedQuota && token.RemainQuota <= 0 {
		return false
	}
	return true
}

func (token *Token) EffectiveStatus(now int64) int {
	if token == nil {
		return 0
	}
	if token.Status != common.TokenStatusEnabled {
		return token.Status
	}
	if token.ExpiredTime != -1 && token.ExpiredTime <= now {
		return common.TokenStatusExpired
	}
	if !token.UnlimitedQuota && token.RemainQuota <= 0 {
		return common.TokenStatusExhausted
	}
	return token.Status
}

func (token *Token) AllowsExhaustedQuotaRecovery(now int64) bool {
	if token == nil || token.DeletedAt.Valid {
		return false
	}
	if token.Status != common.TokenStatusEnabled && token.Status != common.TokenStatusExhausted {
		return false
	}
	return token.ExpiredTime == -1 || token.ExpiredTime > now
}

func (token *Token) EffectiveSiteScope() string {
	if token != nil && (token.SiteScope == WalletMarketGlobal || token.SiteScope == WalletMarketEnterprise) {
		return token.SiteScope
	}
	return WalletMarketDomestic
}

func (token *Token) Clean() {
	token.Key = ""
	token.Managed = false
	token.CanEnable = false
}

func MaskTokenKey(key string) string {
	if key == "" {
		return ""
	}
	if len(key) <= 4 {
		return strings.Repeat("*", len(key))
	}
	if len(key) <= 8 {
		return key[:2] + "****" + key[len(key)-2:]
	}
	return key[:4] + "**********" + key[len(key)-4:]
}

func (token *Token) GetFullKey() string {
	return token.Key
}

func (token *Token) GetMaskedKey() string {
	return MaskTokenKey(token.Key)
}

// ParseTokenAllowIps splits newline- or comma-separated IP/CIDR entries,
// removes spaces and empty items, and deduplicates while preserving order.
func ParseTokenAllowIps(raw string) []string {
	cleanIps := strings.NewReplacer(" ", "", "\t", "", ",", "\n", "，", "\n", "\r", "\n").Replace(raw)
	if cleanIps == "" {
		return []string{}
	}
	seen := make(map[string]struct{})
	ipLimits := make([]string, 0)
	for _, entry := range strings.Split(cleanIps, "\n") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if _, exists := seen[entry]; !exists {
			seen[entry] = struct{}{}
			ipLimits = append(ipLimits, entry)
		}
	}
	return ipLimits
}

// NormalizeAndValidateTokenAllowIps validates every entry as an IP address or
// CIDR block using the shared ParseTokenAllowIps parser and joins with "\n".
func NormalizeAndValidateTokenAllowIps(raw *string) (*string, error) {
	if raw == nil {
		return nil, nil
	}
	entries := ParseTokenAllowIps(*raw)
	if len(entries) > 100 {
		return nil, errors.New("IP 白名单最多支持 100 条规则")
	}
	for _, entry := range entries {
		if strings.Contains(entry, "/") {
			if _, _, err := net.ParseCIDR(entry); err != nil {
				return nil, fmt.Errorf("IP 白名单格式不正确：%s", entry)
			}
		} else if net.ParseIP(entry) == nil {
			return nil, fmt.Errorf("IP 白名单格式不正确：%s", entry)
		}
	}
	joined := strings.Join(entries, "\n")
	return &joined, nil
}

func (token *Token) GetIpLimits() []string {
	if token == nil || token.AllowIps == nil {
		return []string{}
	}
	return ParseTokenAllowIps(*token.AllowIps)
}

func GetAllUserTokens(userId int, startIdx int, num int, siteScopes ...string) ([]*Token, error) {
	var tokens []*Token
	query := DB.Where("user_id = ?", userId)
	if len(siteScopes) > 0 && siteScopes[0] != "" {
		query = query.Where("site_scope = ?", siteScopes[0])
	}
	err := query.Order("id desc").Limit(num).Offset(startIdx).Find(&tokens).Error
	return tokens, err
}

// sanitizeLikePattern 校验并清洗用户输入的 LIKE 搜索模式。
// 规则：
//  1. 转义 ! 和 _（使用 ! 作为 ESCAPE 字符，兼容 MySQL/PostgreSQL/SQLite）
//  2. 连续的 % 合并为单个 %
//  3. 最多允许 2 个 %
//  4. 含 % 时（模糊搜索），去掉 % 后关键词长度必须 >= 2
//  5. 不含 % 时按精确匹配
func sanitizeLikePattern(input string) (string, error) {
	// 1. 先转义 ESCAPE 字符 ! 自身，再转义 _
	//    使用 ! 而非 \ 作为 ESCAPE 字符，避免 MySQL 中反斜杠的字符串转义问题
	input = strings.ReplaceAll(input, "!", "!!")
	input = strings.ReplaceAll(input, `_`, `!_`)

	// 2. 连续的 % 直接拒绝
	if strings.Contains(input, "%%") {
		return "", errors.New("搜索模式中不允许包含连续的 % 通配符")
	}

	// 3. 统计 % 数量，不得超过 2
	count := strings.Count(input, "%")
	if count > 2 {
		return "", errors.New("搜索模式中最多允许包含 2 个 % 通配符")
	}

	// 4. 含 % 时，去掉 % 后关键词长度必须 >= 2
	if count > 0 {
		stripped := strings.ReplaceAll(input, "%", "")
		if len(stripped) < 2 {
			return "", errors.New("使用模糊搜索时，关键词长度至少为 2 个字符")
		}
		return input, nil
	}

	// 5. 无 % 时，精确全匹配
	return input, nil
}

const searchHardLimit = 100

func SearchUserTokens(userId int, keyword string, token string, offset int, limit int, siteScopes ...string) (tokens []*Token, total int64, err error) {
	// model 层强制截断
	if limit <= 0 || limit > searchHardLimit {
		limit = searchHardLimit
	}
	if offset < 0 {
		offset = 0
	}

	if token != "" {
		token = strings.TrimPrefix(token, "sk-")
	}

	// 超量用户（令牌数超过上限）只允许精确搜索，禁止模糊搜索
	maxTokens := operation_setting.GetMaxUserTokens()
	hasFuzzy := strings.Contains(keyword, "%") || strings.Contains(token, "%")
	if hasFuzzy {
		count, err := CountUserTokens(userId)
		if err != nil {
			common.SysLog("failed to count user tokens: " + err.Error())
			return nil, 0, errors.New("获取令牌数量失败")
		}
		if int(count) > maxTokens {
			return nil, 0, errors.New("令牌数量超过上限，仅允许精确搜索，请勿使用 % 通配符")
		}
	}

	baseQuery := DB.Model(&Token{}).Where("user_id = ?", userId)
	if len(siteScopes) > 0 && siteScopes[0] != "" {
		baseQuery = baseQuery.Where("site_scope = ?", siteScopes[0])
	}

	// 非空才加 LIKE 条件，空则跳过（不过滤该字段）
	if keyword != "" {
		keywordPattern, err := sanitizeLikePattern(keyword)
		if err != nil {
			return nil, 0, err
		}
		baseQuery = baseQuery.Where("name LIKE ? ESCAPE '!'", keywordPattern)
	}
	if token != "" {
		tokenPattern, err := sanitizeLikePattern(token)
		if err != nil {
			return nil, 0, err
		}
		baseQuery = baseQuery.Where(quotedTokenKeyColumn()+" LIKE ? ESCAPE '!'", tokenPattern)
	}

	// 先查匹配总数（用于分页，受 maxTokens 上限保护，避免全表 COUNT）
	err = baseQuery.Limit(maxTokens).Count(&total).Error
	if err != nil {
		common.SysError("failed to count search tokens: " + err.Error())
		return nil, 0, errors.New("搜索令牌失败")
	}

	// 再分页查数据
	err = baseQuery.Order("id desc").Offset(offset).Limit(limit).Find(&tokens).Error
	if err != nil {
		common.SysError("failed to search tokens: " + err.Error())
		return nil, 0, errors.New("搜索令牌失败")
	}
	return tokens, total, nil
}

func ValidateUserToken(key string) (token *Token, err error) {
	if key == "" {
		return nil, ErrTokenNotProvided
	}
	token, err = GetTokenByKey(key, false)
	if err == nil {
		authoritative, leaseErr := EnforceBeefTVMintedTokenLease(token)
		if leaseErr != nil {
			return token, ErrTokenInvalid
		}
		token.BeefTVDesktopManaged = authoritative
		scope := token.EffectiveSiteScope()
		if !authoritative && (scope == WalletMarketEnterprise || scope == WalletMarketGlobal) {
			isWebManaged, webErr := IsBeefTVWebAuthTokenID(token.Id)
			if webErr != nil {
				common.SysError("validate web auth token provenance failed: " + webErr.Error())
				return nil, errors.New("令牌权限校验暂时不可用，请稍后重试")
			}
			token.BeefTVWebManaged = isWebManaged
		} else {
			token.BeefTVWebManaged = false
		}
		switch token.EffectiveStatus(common.GetTimestamp()) {
		case common.TokenStatusEnabled:
			return token, nil
		case common.TokenStatusExpired:
			if !common.RedisEnabled {
				token.Status = common.TokenStatusExpired
				if err := token.SelectUpdate(); err != nil {
					common.SysLog("failed to update token status" + err.Error())
				}
			}
			return token, ErrTokenInvalid
		case common.TokenStatusExhausted:
			if !common.RedisEnabled {
				token.Status = common.TokenStatusExhausted
				if err := token.SelectUpdate(); err != nil {
					common.SysLog("failed to update token status" + err.Error())
				}
			}
			return token, ErrTokenInvalid
		default:
			return token, ErrTokenInvalid
		}
	}
	common.SysLog("ValidateUserToken: failed to get token: " + err.Error())
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrTokenInvalid
	}
	return nil, fmt.Errorf("%w: %v", ErrDatabase, err)
}

func GetTokenByIds(id int, userId int, siteScopes ...string) (*Token, error) {
	if id == 0 || userId == 0 {
		return nil, errors.New("id 或 userId 为空！")
	}
	token := Token{Id: id, UserId: userId}
	var err error = nil
	query := DB.Where("id = ? AND user_id = ?", id, userId)
	if len(siteScopes) > 0 && siteScopes[0] != "" {
		query = query.Where("site_scope = ?", siteScopes[0])
	}
	err = query.First(&token).Error
	return &token, err
}

func GetTokenByUserAndName(userId int, name string) (*Token, error) {
	if userId == 0 || strings.TrimSpace(name) == "" {
		return nil, errors.New("userId 或 name 为空！")
	}
	token := Token{}
	err := DB.First(&token, "user_id = ? AND name = ?", userId, name).Error
	return &token, err
}

func GetTokenById(id int) (*Token, error) {
	if id == 0 {
		return nil, errors.New("id 为空！")
	}
	token := Token{Id: id}
	err := DB.First(&token, "id = ?", id).Error
	return &token, err
}

func GetTokenByKey(key string, fromDB bool) (*Token, error) {
	if !fromDB && common.RedisEnabled && common.RDB != nil {
		if token, err := cacheGetTokenByKey(key); err == nil {
			return token, nil
		}
	}
	readSeq := tokenCacheWriteSeq.Load()
	flushEpochBefore := batchTokenFlushEpoch.Load()
	var token Token
	if err := DB.Where(quotedTokenKeyColumn()+" = ?", key).First(&token).Error; err != nil {
		return nil, err
	}
	canRefill := shouldUpdateRedis(true, nil) && tokenCacheWriteSeq.Load() == readSeq
	var pendingSeq int64
	if common.BatchUpdateEnabled {
		pendingDelta, flushEpochNow, seq := pendingTokenQuotaSnapshot(token.Id)
		pendingSeq = seq
		if flushEpochBefore%2 != 0 || flushEpochNow != flushEpochBefore {
			// A batch flush overlapped our DB SELECT; skip cold refill so we never
			// cache an overstated or double-debited balance.
			canRefill = false
		} else if pendingDelta != 0 {
			adjusted := token.RemainQuota + pendingDelta
			if adjusted < 0 {
				adjusted = 0
			}
			token.RemainQuota = adjusted
		}
	}
	if canRefill && tokenCacheWriteSeq.Load() == readSeq {
		if err := cacheSetTokenIfAbsent(token); err != nil {
			common.SysLog("failed to populate token cache: " + err.Error())
		} else if tokenCacheWriteSeq.Load() != readSeq || (common.BatchUpdateEnabled && batchTokenPendingSeq.Load() != pendingSeq) {
			// A concurrent admin mutation or batch debit landed while populating the
			// cold hash; evict it so subsequent reads reload authoritative state.
			_ = cacheDeleteToken(token.Key)
		}
	}
	return &token, nil
}

func quotedTokenKeyColumn() string {
	if commonKeyCol != "" {
		return commonKeyCol
	}
	if common.UsingPostgreSQL {
		return `"key"`
	}
	return "`key`"
}

func (token *Token) Insert() error {
	var err error
	err = DB.Create(token).Error
	return err
}

// Update persists all admin-editable token fields and invalidates the Redis
// cache post-commit so subsequent reads reload authoritative DB state.
func (token *Token) Update() error {
	err := DB.Model(token).Select("name", "status", "expired_time", "remain_quota", "unlimited_quota",
		"model_limits_enabled", "model_limits", "allow_ips", "group", "cross_group_retry").Updates(token).Error
	if err != nil {
		return err
	}
	invalidateTokenCacheAfterCommit(token.Key)
	return nil
}

// UpdateSync commits all admin-editable fields to SQL DB and synchronously
// invalidates the Redis cache post-commit.
func (token *Token) UpdateSync() error {
	return token.Update()
}

// UpdateWithoutQuota updates non-quota token metadata without overwriting live
// remain_quota or unlimited_quota in either the database or Redis, then updates
// the live Redis hash post-commit (falling back to invalidation on Redis error).
func (token *Token) UpdateWithoutQuota() error {
	origStatus := token.Status
	liveCore, hasLiveCache := cacheGetTokenCoreState(token.Key)
	var currentDB Token
	if err := DB.First(&currentDB, token.Id).Error; err != nil {
		return err
	}
	if currentDB.Status == common.TokenStatusDisabled || (hasLiveCache && liveCore.status == common.TokenStatusDisabled) {
		token.Status = common.TokenStatusDisabled
	}
	if err := DB.Model(token).Select("name", "status", "expired_time",
		"model_limits_enabled", "model_limits", "allow_ips", "group", "cross_group_retry").Updates(token).Error; err != nil {
		token.Status = origStatus
		return err
	}
	noteTokenCacheMutation()
	written, cachedStatus, cacheErr := cacheUpdateTokenMetadata(*token)
	if cacheErr != nil {
		common.SysLog("failed to update token metadata cache, invalidating key: " + cacheErr.Error())
		invalidateTokenCacheAfterCommit(token.Key)
		return nil
	}
	if written {
		token.Status = cachedStatus
	}
	return nil
}

// UpdateWithQuotaDelta applies an atomic SQL delta to remain_quota (clamped to
// [0, maxQuota]) while updating token metadata, then applies the same clamped
// delta to the live Redis hash post-commit if its cache_gen is unchanged
// (falling back to invalidation on rebuild or Redis error).
func (token *Token) UpdateWithQuotaDelta(delta int, maxQuota int, now int64) error {
	callerDisabled := token.Status == common.TokenStatusDisabled
	allowIpsVal := ""
	if token.AllowIps != nil {
		allowIpsVal = *token.AllowIps
	}
	liveCore, hasLiveCache := cacheGetTokenCoreState(token.Key)
	observedGen := absentCacheGenSentinel
	if hasLiveCache {
		observedGen = liveCore.cacheGen
	}
	var committed Token
	err := DB.Transaction(func(tx *gorm.DB) error {
		var before Token
		if err := tx.First(&before, token.Id).Error; err != nil {
			return err
		}
		forceDisabled := callerDisabled || before.Status == common.TokenStatusDisabled || (hasLiveCache && liveCore.status == common.TokenStatusDisabled)

		updates := map[string]any{
			"name":                 token.Name,
			"expired_time":         token.ExpiredTime,
			"unlimited_quota":      false,
			"remain_quota":         gorm.Expr("CASE WHEN remain_quota + ? < 0 THEN 0 WHEN remain_quota + ? > ? THEN ? ELSE remain_quota + ? END", delta, delta, maxQuota, maxQuota, delta),
			"model_limits_enabled": token.ModelLimitsEnabled,
			"model_limits":         token.ModelLimits,
			"allow_ips":            allowIpsVal,
			"group":                token.Group,
			"cross_group_retry":    token.CrossGroupRetry,
		}
		if err := tx.Model(&Token{}).Where("id = ?", token.Id).Updates(updates).Error; err != nil {
			return err
		}
		var fresh Token
		if err := tx.First(&fresh, token.Id).Error; err != nil {
			return err
		}
		effectiveRemain := fresh.RemainQuota
		effectivePrevStatus := fresh.Status
		if hasLiveCache && (liveCore.remain != before.RemainQuota || liveCore.status != before.Status) {
			nextProj := int64(liveCore.remain) + int64(delta)
			if nextProj < 0 {
				nextProj = 0
			} else if nextProj > int64(maxQuota) {
				nextProj = int64(maxQuota)
			}
			effectiveRemain = int(nextProj)
			effectivePrevStatus = liveCore.status
		}
		canEnable := (fresh.ExpiredTime == -1 || fresh.ExpiredTime > now) && effectiveRemain > 0
		nextStatus := fresh.Status
		if forceDisabled {
			nextStatus = common.TokenStatusDisabled
		} else if (effectivePrevStatus == common.TokenStatusExpired || effectivePrevStatus == common.TokenStatusExhausted ||
			fresh.Status == common.TokenStatusExpired || fresh.Status == common.TokenStatusExhausted) && canEnable {
			nextStatus = common.TokenStatusEnabled
		} else if (effectivePrevStatus == common.TokenStatusEnabled || fresh.Status == common.TokenStatusEnabled) && effectiveRemain <= 0 {
			nextStatus = common.TokenStatusExhausted
		}
		if nextStatus != fresh.Status {
			if err := tx.Model(&Token{}).Where("id = ?", token.Id).Update("status", nextStatus).Error; err != nil {
				return err
			}
			fresh.Status = nextStatus
		}
		committed = fresh
		return nil
	})
	if err != nil {
		return err
	}
	noteTokenCacheMutation()
	code, cachedRemain, cachedStatus, cacheErr := cacheUpdateTokenWithQuotaDelta(committed, delta, maxQuota, observedGen)
	if cacheErr != nil {
		common.SysLog("failed to update token quota delta cache, invalidating key: " + cacheErr.Error())
		invalidateTokenCacheAfterCommit(committed.Key)
	} else if code == -1 {
		invalidateTokenCacheAfterCommit(committed.Key)
	} else if code == 1 {
		committed.RemainQuota = cachedRemain
		if cachedStatus == common.TokenStatusDisabled {
			committed.Status = cachedStatus
		}
	}
	*token = committed
	return nil
}

func (token *Token) SelectUpdate() error {
	// This can update zero values
	err := DB.Model(token).Select("accessed_time", "status").Updates(token).Error
	if err != nil {
		return err
	}
	invalidateTokenCacheAfterCommit(token.Key)
	return nil
}

// UpdateStatus mutates only tokens.status in the database so security-critical
// actions like revoking a leaked key commit independently of Redis availability,
// then updates or invalidates the token cache post-commit.
func (token *Token) UpdateStatus(status int) error {
	if err := DB.Model(&Token{}).Where("id = ?", token.Id).Update("status", status).Error; err != nil {
		return err
	}
	token.Status = status
	noteTokenCacheMutation()
	if common.RedisEnabled && common.RDB != nil && token.Key != "" {
		if cacheErr := cacheUpdateTokenStatus(token.Key, status); cacheErr != nil {
			common.SysLog("failed to update token status cache, invalidating key: " + cacheErr.Error())
			invalidateTokenCacheAfterCommit(token.Key)
		}
	}
	return nil
}

func (token *Token) Delete() error {
	err := DB.Delete(token).Error
	if err != nil {
		return err
	}
	invalidateTokenCacheAfterCommit(token.Key)
	return nil
}

func (token *Token) IsModelLimitsEnabled() bool {
	return token.ModelLimitsEnabled
}

func (token *Token) GetModelLimits() []string {
	if token.ModelLimits == "" {
		return []string{}
	}
	return strings.Split(token.ModelLimits, ",")
}

func (token *Token) GetModelLimitsMap() map[string]bool {
	limits := token.GetModelLimits()
	limitsMap := make(map[string]bool)
	for _, limit := range limits {
		limitsMap[limit] = true
	}
	return limitsMap
}

func DeleteTokenById(id int, userId int, siteScopes ...string) (err error) {
	// Why we need userId here? In case user want to delete other's token.
	if id == 0 || userId == 0 {
		return errors.New("id 或 userId 为空！")
	}
	token := Token{Id: id, UserId: userId}
	query := DB.Where("id = ? AND user_id = ?", id, userId)
	if len(siteScopes) > 0 && siteScopes[0] != "" {
		query = query.Where("site_scope = ?", siteScopes[0])
	}
	err = query.First(&token).Error
	if err != nil {
		return err
	}
	return token.Delete()
}

func IncreaseTokenQuota(tokenId int, key string, quota int) error {
	if quota < 0 {
		return errors.New("quota 不能为负数！")
	}
	if common.BatchUpdateEnabled {
		if common.RedisEnabled {
			if err := cacheIncrTokenQuota(key, int64(quota)); err != nil {
				common.SysLog("failed to increase token quota: " + err.Error())
			}
		}
		addNewRecord(BatchUpdateTypeTokenQuota, tokenId, quota)
		return nil
	}
	if err := increaseTokenQuota(tokenId, quota); err != nil {
		return err
	}
	if common.RedisEnabled {
		if err := cacheIncrTokenQuota(key, int64(quota)); err != nil {
			common.SysLog("failed to increase token quota cache, invalidating key: " + err.Error())
			invalidateTokenCacheAfterCommit(key)
		}
	}
	return nil
}

func increaseTokenQuota(id int, quota int) (err error) {
	err = DB.Model(&Token{}).Where("id = ?", id).Updates(
		map[string]interface{}{
			"remain_quota":  gorm.Expr("remain_quota + ?", quota),
			"used_quota":    gorm.Expr("used_quota - ?", quota),
			"accessed_time": common.GetTimestamp(),
		},
	).Error
	return err
}

func DecreaseTokenQuota(id int, key string, quota int) error {
	if quota < 0 {
		return errors.New("quota 不能为负数！")
	}
	if common.BatchUpdateEnabled {
		if common.RedisEnabled {
			if err := cacheDecrTokenQuota(key, int64(quota)); err != nil {
				common.SysLog("failed to decrease token quota: " + err.Error())
			}
		}
		addNewRecord(BatchUpdateTypeTokenQuota, id, -quota)
		return nil
	}
	if err := decreaseTokenQuota(id, quota); err != nil {
		return err
	}
	if common.RedisEnabled {
		if err := cacheDecrTokenQuota(key, int64(quota)); err != nil {
			common.SysLog("failed to decrease token quota cache, invalidating key: " + err.Error())
			invalidateTokenCacheAfterCommit(key)
		}
	}
	return nil
}

// ReserveWebToolQuota atomically debits wallet + token quota in a single SQL
// transaction. For finite-quota tokens it folds any unflushed negative batch
// delta into the required DB remainder so BATCH_UPDATE_ENABLED=true cannot
// overspend a capped API key.
func ReserveWebToolQuota(userID, tokenID int, tokenKey, market string, quota int) error {
	if quota < 0 {
		return errors.New("quota 不能为负数！")
	}
	if quota == 0 {
		return nil
	}
	now := common.GetTimestamp()
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := DecreaseUserQuotaStrictForMarketWithDB(tx, userID, market, quota); err != nil {
			return err
		}
		if tokenID <= 0 {
			return nil
		}
		requiredRemain := quota
		if common.BatchUpdateEnabled {
			if pendingDelta, _, _ := pendingTokenQuotaSnapshot(tokenID); pendingDelta < 0 {
				requiredRemain += -pendingDelta
			}
		}
		result := tx.Model(&Token{}).
			Where(
				"id = ? AND user_id = ? AND status = ? AND (expired_time <= ? OR expired_time > ?) AND (unlimited_quota = ? OR remain_quota >= ?)",
				tokenID, userID, common.TokenStatusEnabled, 0, now, true, requiredRemain,
			).
			Updates(map[string]interface{}{
				"remain_quota":  gorm.Expr("remain_quota - ?", quota),
				"used_quota":    gorm.Expr("used_quota + ?", quota),
				"accessed_time": now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrTokenQuotaInsufficient
		}
		return nil
	})
	if err != nil {
		return err
	}
	if tokenID > 0 && common.RedisEnabled {
		if cacheErr := cacheDecrTokenQuota(tokenKey, int64(quota)); cacheErr != nil {
			common.SysLog("failed to decrease token quota cache, invalidating key: " + cacheErr.Error())
			invalidateTokenCacheAfterCommit(tokenKey)
		}
	}
	return nil
}

// RefundWebToolQuota atomically refunds wallet + token quota in a single SQL
// transaction (bypassing batch buffering on tokens so immediate retries never
// see stale SQL balances and restarts never drop refunds).
func RefundWebToolQuota(userID, tokenID int, tokenKey, market string, quota int) error {
	if quota < 0 {
		return errors.New("quota 不能为负数！")
	}
	if quota == 0 {
		return nil
	}
	now := common.GetTimestamp()
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := IncreaseUserQuotaForMarketWithDB(tx, userID, market, quota); err != nil {
			return err
		}
		if tokenID <= 0 {
			return nil
		}
		return tx.Model(&Token{}).
			Where("id = ? AND user_id = ?", tokenID, userID).
			Updates(map[string]interface{}{
				"remain_quota":  gorm.Expr("remain_quota + ?", quota),
				"used_quota":    gorm.Expr("used_quota - ?", quota),
				"accessed_time": now,
			}).Error
	})
	if err != nil {
		return err
	}
	if tokenID > 0 && common.RedisEnabled {
		if cacheErr := cacheIncrTokenQuota(tokenKey, int64(quota)); cacheErr != nil {
			common.SysLog("failed to increase token quota cache, invalidating key: " + cacheErr.Error())
			invalidateTokenCacheAfterCommit(tokenKey)
		}
	}
	return nil
}

// ReserveWebToolTeamQuota atomically debits a BeefTV team's shared pool + member spend cap
// and the API key's remaining quota in a single SQL transaction, never touching personal wallets.
func ReserveWebToolTeamQuota(teamID, userID, tokenID int, tokenKey string, quota int, now time.Time) (string, error) {
	if quota < 0 {
		return "", errors.New("quota 不能为负数！")
	}
	if now.IsZero() {
		now = time.Now()
	}
	nowUnix := now.Unix()
	var billingMonth string
	err := DB.Transaction(func(tx *gorm.DB) error {
		var bmErr error
		billingMonth, bmErr = DecreaseTeamQuotaStrictWithDB(tx, teamID, userID, int64(quota), now)
		if bmErr != nil {
			return bmErr
		}
		if tokenID <= 0 || quota == 0 {
			return nil
		}
		requiredRemain := quota
		if common.BatchUpdateEnabled {
			if pendingDelta, _, _ := pendingTokenQuotaSnapshot(tokenID); pendingDelta < 0 {
				requiredRemain += -pendingDelta
			}
		}
		result := tx.Model(&Token{}).
			Where(
				"id = ? AND user_id = ? AND status = ? AND (expired_time <= ? OR expired_time > ?) AND (unlimited_quota = ? OR remain_quota >= ?)",
				tokenID, userID, common.TokenStatusEnabled, 0, nowUnix, true, requiredRemain,
			).
			Updates(map[string]interface{}{
				"remain_quota":  gorm.Expr("remain_quota - ?", quota),
				"used_quota":    gorm.Expr("used_quota + ?", quota),
				"accessed_time": nowUnix,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrTokenQuotaInsufficient
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if tokenID > 0 && quota > 0 && common.RedisEnabled {
		if cacheErr := cacheDecrTokenQuota(tokenKey, int64(quota)); cacheErr != nil {
			common.SysLog("failed to decrease token quota cache, invalidating key: " + cacheErr.Error())
			invalidateTokenCacheAfterCommit(tokenKey)
		}
	}
	return billingMonth, nil
}

// RefundWebToolTeamQuota atomically refunds a BeefTV team's shared pool + member counters
// and the API key's remaining quota in a single SQL transaction.
func RefundWebToolTeamQuota(teamID, userID, tokenID int, tokenKey, billingMonth string, quota int, now time.Time) error {
	if quota < 0 {
		return errors.New("quota 不能为负数！")
	}
	if now.IsZero() {
		now = time.Now()
	}
	nowUnix := now.Unix()
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := RefundTeamQuotaWithDB(tx, teamID, userID, int64(quota), billingMonth, true, now); err != nil {
			return err
		}
		if tokenID <= 0 || quota == 0 {
			return nil
		}
		return tx.Model(&Token{}).
			Where("id = ? AND user_id = ?", tokenID, userID).
			Updates(map[string]interface{}{
				"remain_quota":  gorm.Expr("remain_quota + ?", quota),
				"used_quota":    gorm.Expr("used_quota - ?", quota),
				"accessed_time": nowUnix,
			}).Error
	})
	if err != nil {
		return err
	}
	if tokenID > 0 && quota > 0 && common.RedisEnabled {
		if cacheErr := cacheIncrTokenQuota(tokenKey, int64(quota)); cacheErr != nil {
			common.SysLog("failed to increase token quota cache, invalidating key: " + cacheErr.Error())
			invalidateTokenCacheAfterCommit(tokenKey)
		}
	}
	return nil
}

func decreaseTokenQuota(id int, quota int) (err error) {
	err = DB.Model(&Token{}).Where("id = ?", id).Updates(
		map[string]interface{}{
			"remain_quota":  gorm.Expr("remain_quota - ?", quota),
			"used_quota":    gorm.Expr("used_quota + ?", quota),
			"accessed_time": common.GetTimestamp(),
		},
	).Error
	return err
}

// CountUserTokens returns total number of tokens for the given user, used for pagination
func CountUserTokens(userId int, siteScopes ...string) (int64, error) {
	var total int64
	query := DB.Model(&Token{}).Where("user_id = ?", userId)
	if len(siteScopes) > 0 && siteScopes[0] != "" {
		query = query.Where("site_scope = ?", siteScopes[0])
	}
	err := query.Count(&total).Error
	return total, err
}

// BatchDeleteTokens 删除指定用户的一组令牌，返回成功删除数量
func BatchDeleteTokens(ids []int, userId int, siteScopes ...string) (int, error) {
	if len(ids) == 0 {
		return 0, errors.New("ids 不能为空！")
	}

	tx := DB.Begin()

	var tokens []Token
	query := tx.Where("user_id = ? AND id IN (?)", userId, ids)
	if len(siteScopes) > 0 && siteScopes[0] != "" {
		query = query.Where("site_scope = ?", siteScopes[0])
	}
	if err := query.Find(&tokens).Error; err != nil {
		tx.Rollback()
		return 0, err
	}

	deleteQuery := tx.Where("user_id = ? AND id IN (?)", userId, ids)
	if len(siteScopes) > 0 && siteScopes[0] != "" {
		deleteQuery = deleteQuery.Where("site_scope = ?", siteScopes[0])
	}
	if err := deleteQuery.Delete(&Token{}).Error; err != nil {
		tx.Rollback()
		return 0, err
	}

	if err := tx.Commit().Error; err != nil {
		return 0, err
	}

	for _, t := range tokens {
		invalidateTokenCacheAfterCommit(t.Key)
	}

	return len(tokens), nil
}

func GetTokenKeysByIds(ids []int, userId int, siteScopes ...string) ([]Token, error) {
	var tokens []Token
	query := DB.Select("id", quotedTokenKeyColumn(), "site_scope").Where("user_id = ? AND id IN (?)", userId, ids)
	if len(siteScopes) > 0 && siteScopes[0] != "" {
		query = query.Where("site_scope = ?", siteScopes[0])
	}
	err := query.Find(&tokens).Error
	return tokens, err
}
