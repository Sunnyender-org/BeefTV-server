package model

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const UserNameMaxLength = 20

// UserDisplayNameMaxLength is the shared rune cap for User.DisplayName validation
// and enterprise partner display names (e.g. "pccooler:<uid>").
const UserDisplayNameMaxLength = 64

// User if you add sensitive fields, don't forget to clean them in setupLogin function.
// Otherwise, the sensitive information will be saved on local storage in plain text!
type User struct {
	Id               int     `json:"id"`
	Username         string  `json:"username" gorm:"unique;index" validate:"max=20"`
	Password         string  `json:"password" gorm:"not null;" validate:"min=8,max=20"`
	OriginalPassword string  `json:"original_password" gorm:"-:all"` // this field is only for Password change verification, don't save it to database!
	DisplayName      string  `json:"display_name" gorm:"index" validate:"max=64"`
	Role             int     `json:"role" gorm:"type:int;default:1"`   // admin, common
	Status           int     `json:"status" gorm:"type:int;default:1"` // enabled, disabled
	Email            string  `json:"email" gorm:"index" validate:"max=50"`
	GitHubId         string  `json:"github_id" gorm:"column:github_id;index"`
	DiscordId        string  `json:"discord_id" gorm:"column:discord_id;index"`
	OidcId           string  `json:"oidc_id" gorm:"column:oidc_id;index"`
	GoogleId         string  `json:"google_id" gorm:"column:google_id;index"`
	WeChatId         string  `json:"wechat_id" gorm:"column:wechat_id;index"`
	TelegramId       string  `json:"telegram_id" gorm:"column:telegram_id;index"`
	VerificationCode string  `json:"verification_code" gorm:"-:all"`                         // this field is only for Email verification, don't save it to database!
	AccessToken      *string `json:"-" gorm:"type:char(32);column:access_token;uniqueIndex"` // this token is for system management; never serialized (see controller.GenerateAccessToken for the owner-only handoff)
	Quota            int     `json:"quota" gorm:"type:int;default:0"`
	UsedQuota        int     `json:"used_quota" gorm:"type:int;default:0;column:used_quota"` // used quota
	RequestCount     int     `json:"request_count" gorm:"type:int;default:0;"`               // request number
	Group            string  `json:"group" gorm:"type:varchar(64);default:'default'"`
	AffCode          string  `json:"aff_code" gorm:"type:varchar(32);column:aff_code;uniqueIndex"`
	AffCount         int     `json:"aff_count" gorm:"type:int;default:0;column:aff_count"`
	AffQuota         int     `json:"aff_quota" gorm:"type:int;default:0;column:aff_quota"`           // 邀请剩余额度
	AffHistoryQuota  int     `json:"aff_history_quota" gorm:"type:int;default:0;column:aff_history"` // 邀请历史额度
	// AffRateOverride 单用户邀请返佣比例（覆盖全局 QuotaForInviterRate）。
	// nil = 使用全局；0~1 之间的浮点数 = 该用户作为邀请人时按此比例返佣。
	// 仅 admin 可设置；通过专用 endpoint /api/user/:id/aff_rate 写入，
	// 不进入 Edit() allowlist，避免被普通 UpdateUser 路径误写。
	AffRateOverride        *float64 `json:"aff_rate_override,omitempty" gorm:"column:aff_rate_override"`
	RiskControlWhitelisted bool     `json:"risk_control_whitelisted" gorm:"-"`
	InviterId              int      `json:"inviter_id" gorm:"type:int;column:inviter_id;index"`
	RegisterIp             string   `json:"register_ip" gorm:"type:varchar(64);column:register_ip;index"`
	// RegistrationMarket is request-scoped only. Global/enterprise signups keep
	// the shared inviter relationship but do not pay domestic registration bonuses.
	RegistrationMarket          string         `json:"-" gorm:"-"`
	DeletedAt                   gorm.DeletedAt `gorm:"index"`
	LinuxDOId                   string         `json:"linux_do_id" gorm:"column:linux_do_id;index"`
	Setting                     string         `json:"setting" gorm:"type:text;column:setting"`
	QuotaAlertNotifiedThreshold int            `json:"-" gorm:"not null;default:0"`
	QuotaAlertNotifiedAt        int64          `json:"-" gorm:"not null;default:0"`
	Remark                      string         `json:"remark,omitempty" gorm:"type:varchar(255)" validate:"max=255"`
	StripeCustomer              string         `json:"stripe_customer" gorm:"type:varchar(64);column:stripe_customer;index"`
	PaymentRiskExempt           bool           `json:"-" gorm:"not null;default:false;column:payment_risk_exempt"`
	PaymentRiskResetAt          int64          `json:"-" gorm:"not null;default:0;column:payment_risk_reset_at"`
}

func (user *User) ToBaseUser() *UserBase {
	cache := &UserBase{
		Id:       user.Id,
		Group:    user.Group,
		Quota:    user.Quota,
		Status:   user.Status,
		Username: user.Username,
		Setting:  user.Setting,
		Email:    user.Email,
		Role:     user.Role,
	}
	return cache
}

func (user *User) GetAccessToken() string {
	if user.AccessToken == nil {
		return ""
	}
	return *user.AccessToken
}

func (user *User) SetAccessToken(token string) {
	user.AccessToken = &token
}

func (user *User) GetSetting() dto.UserSetting {
	setting := dto.UserSetting{}
	if user.Setting != "" {
		err := json.Unmarshal([]byte(user.Setting), &setting)
		if err != nil {
			common.SysLog("failed to unmarshal setting: " + err.Error())
		}
	}
	return setting
}

func (user *User) SetSetting(setting dto.UserSetting) {
	settingBytes, err := json.Marshal(setting)
	if err != nil {
		common.SysLog("failed to marshal setting: " + err.Error())
		return
	}
	user.Setting = string(settingBytes)
}

// UpdateUserSetting persists ONLY the setting column and refreshes ONLY the
// cached Setting field.
//
// Settings writes (language, sidebar, notification preferences) are how a user
// can trigger a cache refresh without touching their balance. Routing them
// through the generic User.Update used to hand the whole cached user snapshot —
// Quota included — back to Redis, so a concurrent HINCRBY delta could be
// reverted and spent quota restored (GHSA-j6gc-4893-qwmp). This helper keeps
// the write scoped to the column that actually changed.
func UpdateUserSetting(userId int, setting dto.UserSetting) error {
	if userId <= 0 {
		return errors.New("id 为空！")
	}
	settingBytes, err := json.Marshal(setting)
	if err != nil {
		return err
	}
	settingValue := string(settingBytes)
	if err := DB.Model(&User{}).Where("id = ?", userId).Update("setting", settingValue).Error; err != nil {
		return err
	}
	return updateUserSettingCache(userId, settingValue)
}

// MutateUserSettingCAS performs a compare-and-swap read-modify-write on the
// user's setting JSON column and refreshes only the cached Setting field.
// Concurrent admin and self-service writers retry on conflict instead of
// overwriting each other's fields.
func MutateUserSettingCAS(userId int, mutate func(current *dto.UserSetting) (changed bool, err error)) (dto.UserSetting, error) {
	if userId <= 0 {
		return dto.UserSetting{}, errors.New("id 为空！")
	}
	if mutate == nil {
		return dto.UserSetting{}, errors.New("setting mutator is required")
	}

	const maxAttempts = 5
	for attempt := 0; attempt < maxAttempts; attempt++ {
		var row struct {
			Setting sql.NullString `gorm:"column:setting"`
		}
		if err := DB.Model(&User{}).
			Select("setting").
			Where("id = ?", userId).
			Take(&row).Error; err != nil {
			return dto.UserSetting{}, err
		}

		settings := dto.UserSetting{}
		if row.Setting.Valid && strings.TrimSpace(row.Setting.String) != "" {
			if err := common.UnmarshalJsonStr(row.Setting.String, &settings); err != nil {
				return dto.UserSetting{}, fmt.Errorf("decode user setting: %w", err)
			}
		}

		changed, err := mutate(&settings)
		if err != nil {
			return dto.UserSetting{}, err
		}
		if !changed {
			return settings, nil
		}

		settingBytes, err := json.Marshal(settings)
		if err != nil {
			return dto.UserSetting{}, err
		}
		settingValue := string(settingBytes)
		if row.Setting.Valid && settingValue == row.Setting.String {
			return settings, nil
		}

		query := DB.Model(&User{}).Where("id = ?", userId)
		if row.Setting.Valid {
			query = query.Where("setting = ?", row.Setting.String)
		} else {
			query = query.Where("setting IS NULL")
		}
		result := query.Update("setting", settingValue)
		if result.Error != nil {
			return dto.UserSetting{}, result.Error
		}
		if result.RowsAffected == 1 {
			if cacheErr := updateUserSettingCache(userId, settingValue); cacheErr != nil {
				return settings, cacheErr
			}
			return settings, nil
		}
	}
	return dto.UserSetting{}, errors.New("user setting changed concurrently; please retry")
}

// 根据用户角色生成默认的边栏配置
func generateDefaultSidebarConfigForRole(userRole int) string {
	defaultConfig := map[string]interface{}{}

	// 聊天区域 - 所有用户都可以访问
	defaultConfig["chat"] = map[string]interface{}{
		"enabled":    true,
		"playground": true,
		"chat":       true,
	}

	// 控制台区域 - 所有用户都可以访问
	defaultConfig["console"] = map[string]interface{}{
		"enabled":    true,
		"detail":     true,
		"token":      true,
		"log":        true,
		"midjourney": true,
		"task":       true,
	}

	// 个人中心区域 - 所有用户都可以访问
	defaultConfig["personal"] = map[string]interface{}{
		"enabled":  true,
		"topup":    true,
		"personal": true,
	}

	// 管理员区域 - 根据角色决定
	if userRole == common.RoleAdminUser {
		// 管理员可以访问管理员区域，但不能访问系统设置
		defaultConfig["admin"] = map[string]interface{}{
			"enabled":    true,
			"channel":    true,
			"models":     true,
			"business":   true,
			"redemption": true,
			"user":       true,
			"setting":    false, // 管理员不能访问系统设置
		}
	} else if userRole == common.RoleRootUser {
		// 超级管理员可以访问所有功能
		defaultConfig["admin"] = map[string]interface{}{
			"enabled":    true,
			"channel":    true,
			"models":     true,
			"business":   true,
			"redemption": true,
			"user":       true,
			"setting":    true,
		}
	}
	// 普通用户不包含admin区域

	// 转换为JSON字符串
	configBytes, err := json.Marshal(defaultConfig)
	if err != nil {
		common.SysLog("生成默认边栏配置失败: " + err.Error())
		return ""
	}

	return string(configBytes)
}

// CheckUserExistOrDeleted check if user exist or deleted, if not exist, return false, nil, if deleted or exist, return true, nil
func CheckUserExistOrDeleted(username string, email string) (bool, error) {
	var user User

	// err := DB.Unscoped().First(&user, "username = ? or email = ?", username, email).Error
	// check email if empty
	var err error
	if email == "" {
		err = DB.Unscoped().First(&user, "username = ?", username).Error
	} else {
		err = DB.Unscoped().First(&user, "username = ? or email = ?", username, email).Error
	}
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// not exist, return false, nil
			return false, nil
		}
		// other error, return false, err
		return false, err
	}
	// exist, return true, nil
	return true, nil
}

func GetMaxUserId() int {
	var user User
	DB.Unscoped().Last(&user)
	return user.Id
}

func GetAllUsers(pageInfo *common.PageInfo, markets ...string) (users []*User, total int64, err error) {
	// Start transaction
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	// Get total count within transaction
	query := scopeAdminUsersByMarket(tx.Unscoped().Model(&User{}), firstOptionalString(markets))
	err = query.Count(&total).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// Get paginated users within same transaction
	err = query.Order("id desc").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Omit("password").Find(&users).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}
	if err = hydrateInviteCounts(tx, users); err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// Commit transaction
	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}

	return users, total, nil
}

func SearchUsers(keyword string, group string, startIdx int, num int, markets ...string) ([]*User, int64, error) {
	var users []*User
	var total int64
	var err error

	// 开始事务
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	// 构建基础查询
	query := scopeAdminUsersByMarket(tx.Unscoped().Model(&User{}), firstOptionalString(markets))

	// 构建搜索条件
	likeCondition := "username LIKE ? OR email LIKE ? OR display_name LIKE ?"

	// 尝试将关键字转换为整数ID
	keywordInt, err := strconv.Atoi(keyword)
	if err == nil {
		// 如果是数字，同时搜索ID和其他字段
		likeCondition = "id = ? OR " + likeCondition
		if group != "" {
			query = query.Where("("+likeCondition+") AND "+commonGroupCol+" = ?",
				keywordInt, "%"+keyword+"%", "%"+keyword+"%", "%"+keyword+"%", group)
		} else {
			query = query.Where(likeCondition,
				keywordInt, "%"+keyword+"%", "%"+keyword+"%", "%"+keyword+"%")
		}
	} else {
		// 非数字关键字，只搜索字符串字段
		if group != "" {
			query = query.Where("("+likeCondition+") AND "+commonGroupCol+" = ?",
				"%"+keyword+"%", "%"+keyword+"%", "%"+keyword+"%", group)
		} else {
			query = query.Where(likeCondition,
				"%"+keyword+"%", "%"+keyword+"%", "%"+keyword+"%")
		}
	}

	// 获取总数
	err = query.Count(&total).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// 获取分页数据
	err = query.Omit("password").Order("id desc").Limit(num).Offset(startIdx).Find(&users).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}
	if err = hydrateInviteCounts(tx, users); err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// 提交事务
	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}

	return users, total, nil
}

func hydrateInviteCounts(tx *gorm.DB, users []*User) error {
	if len(users) == 0 {
		return nil
	}
	ids := make([]int, 0, len(users))
	for _, user := range users {
		if user != nil {
			ids = append(ids, user.Id)
		}
	}
	if len(ids) == 0 {
		return nil
	}

	type inviteCountRow struct {
		InviterId int
		Count     int64
	}
	var rows []inviteCountRow
	if err := tx.Model(&User{}).
		Select("inviter_id, COUNT(*) AS count").
		Where("inviter_id IN ?", ids).
		Group("inviter_id").
		Scan(&rows).Error; err != nil {
		return err
	}
	counts := make(map[int]int, len(rows))
	for _, row := range rows {
		counts[row.InviterId] = int(row.Count)
	}
	for _, user := range users {
		if user != nil {
			user.AffCount = counts[user.Id]
		}
	}
	return nil
}

func GetUserById(id int, selectAll bool) (*User, error) {
	if id == 0 {
		return nil, errors.New("id 为空！")
	}
	user := User{Id: id}
	var err error = nil
	if selectAll {
		err = DB.First(&user, "id = ?", id).Error
	} else {
		err = DB.Omit("password").First(&user, "id = ?", id).Error
	}
	return &user, err
}

func GetUserIdByAffCode(affCode string) (int, error) {
	affCode = strings.TrimSpace(affCode)
	if affCode == "" {
		return 0, errors.New("affCode 为空！")
	}
	var user User
	err := DB.Select("id").First(&user, "aff_code = ?", affCode).Error
	return user.Id, err
}

// IsRegisterIPAlreadyUsed returns true if any (incl. soft-deleted) user has
// registered from the given IP. Used by the registration handlers ONLY when
// common.RegisterIPLimitEnabled is on (admin toggle, default off). For IPv6
// the comparison happens at /64 granularity via NormalizeRegisterIPKey, so a
// single subscriber can't trivially evade by jumping inside their own /64
// allocation.
func IsRegisterIPAlreadyUsed(registerIP string) (bool, error) {
	registerIP = strings.TrimSpace(registerIP)
	if registerIP == "" {
		return false, nil
	}

	registerIPKey := common.NormalizeRegisterIPKey(registerIP)
	var count int64
	query := DB.Unscoped().Model(&User{})
	if strings.HasSuffix(registerIPKey, "/64") {
		prefix := strings.TrimSuffix(registerIPKey, "/64")
		query = query.Where(
			"register_ip = ? OR register_ip = ? OR register_ip LIKE ?",
			registerIP,
			registerIPKey,
			prefix+"%",
		)
	} else {
		query = query.Where("register_ip = ? OR register_ip = ?", registerIP, registerIPKey)
	}
	err := query.Count(&count).Error
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

func DeleteUserById(id int) (err error) {
	if id == 0 {
		return errors.New("id 为空！")
	}
	user := User{Id: id}
	return user.Delete()
}

func HardDeleteUserById(id int) error {
	if id == 0 {
		return errors.New("id 为空！")
	}
	err := DB.Unscoped().Delete(&User{}, "id = ?", id).Error
	return err
}

// ListInviteesByInviterId 返回某用户邀请过的用户列表，按 id 倒序分页。
// 只返回前端展示用字段，避免把敏感列（access_token、setting 等）取回。
func ListInviteesByInviterId(inviterId, offset, limit int) (users []User, total int64, err error) {
	if inviterId <= 0 {
		return nil, 0, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	tx := DB.Model(&User{}).Where("inviter_id = ?", inviterId)
	if err = tx.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	err = tx.Select("id", "username", "display_name", "email", "used_quota", "request_count").
		Order("id desc").
		Limit(limit).
		Offset(offset).
		Find(&users).Error
	return users, total, err
}

func CountInviteesByInviterId(inviterId int) (int64, error) {
	if inviterId <= 0 {
		return 0, nil
	}
	var total int64
	err := DB.Model(&User{}).Where("inviter_id = ?", inviterId).Count(&total).Error
	return total, err
}

// inviteInviterTx records one invite on the inviter in a single conditional
// UPDATE, on the caller's handle.
//
// The previous read-modify-write (load the whole row, mutate it, DB.Save) had two
// defects: two concurrent invites each applied their increment to the same
// snapshot so one was lost, and Save rewrote *every* column of that snapshot, so
// any concurrent change to the same row (a wallet debit, an identity bind) was
// silently reverted.
//
// It moves all three columns together because that is the historical contract of
// this primitive. `aff_count` and the reward amounts have DIFFERENT definitions
// (rewarded invites vs current live invitees) and different gates, and that
// divergence is recorded rather than silently unified — see the semantics note in
// docs/specs/identity-uniqueness-rollout-2026-09-24.md. The caller applies the
// reward gate; this primitive itself does not.
//
// It reports whether a row was updated so the caller can decide what a missing
// inviter means: `inviteUser` treats it as an error, registration logs it and
// still creates the account.
func inviteInviterTx(tx *gorm.DB, inviterId int) (bool, error) {
	if inviterId <= 0 {
		return false, nil
	}
	reward := common.QuotaForInviter
	result := tx.Model(&User{}).Where("id = ?", inviterId).Updates(map[string]interface{}{
		"aff_count":   gorm.Expr("aff_count + 1"),
		"aff_quota":   gorm.Expr("aff_quota + ?", reward),
		"aff_history": gorm.Expr("aff_history + ?", reward),
	})
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

// inviteUser records one successful invite on the inviter.
func inviteUser(inviterId int) error {
	credited, err := inviteInviterTx(DB, inviterId)
	if err != nil {
		return err
	}
	if !credited {
		return errors.New("inviter not found")
	}
	return nil
}

// creditInviterForRegistrationTx records the inviter's reward for one
// registration, INSIDE the transaction that inserts the invitee row.
//
// This is the part the row lock alone could not fix. `aff_count` is re-derived by
// an absolute `COUNT(invitees)` in ReassignUserInviter, and a registration used to
// commit its row first and apply `+1` afterwards. A recount that took the
// inviter's lock in between therefore counted an invitee whose increment had not
// been applied yet, and the later `+1` then double-counted it: the lock
// serialises parent-row updates, it does not bind the child rows the COUNT saw.
// With the increment in the invitee's own transaction, the row and the `+1`
// become visible together — and because the `+1` needs the same parent lock
// before that transaction can commit, a recount can never observe one without the
// other.
func creditInviterForRegistrationTx(tx *gorm.DB, inviterId int, market string) error {
	if tx == nil || inviterId <= 0 || IsOverseasAffiliateMarket(market) {
		return nil
	}
	if common.QuotaForInviter <= 0 {
		// Preserved from the original behaviour: the counters only move while the
		// reward is enabled. That is one of the two definitions `aff_count` carries
		// (see the semantics note); it is not unified here.
		return nil
	}
	credited, err := inviteInviterTx(tx, inviterId)
	if err != nil {
		return err
	}
	if !credited {
		// The invitee account is still created; losing the reward for a vanished
		// inviter must not fail a registration. This matches the previous
		// best-effort behaviour.
		common.SysLog(fmt.Sprintf("inviter %d not found while crediting registration reward", inviterId))
	}
	return nil
}

type affiliateRewardLogBuilder func(inviterId, invitedUserId int, reward int64, rate float64, rateSource string) string

// RewardInviterForTopup 被邀请人每次充值到账后给邀请人按比例返佣。
// invitedUserId: 充值的用户 ID
// topupQuota:    本次返佣基数 quota。普通充值传到账额度；补给包传实际支付金额折算额度。
// 返佣结果写入邀请人的 AffQuota / AffHistoryQuota，需走 TransferAffQuota 手动划转到余额。
// 失败只 log 不抛 — 返佣是 topup 的副作用，不能反向影响已成功的充值。
//
// 比例优先级：inviter.aff_rate_override (per-user) > common.QuotaForInviterRate (global)
// 即使全局 = 0（关闭返佣），只要 inviter 设了 override > 0，仍然返佣。
func RewardInviterForTopup(invitedUserId int, topupQuota int) {
	if topupQuota <= 0 {
		return
	}
	rewardInviterForAffiliateBase(invitedUserId, int64(topupQuota), "topup", func(inviterId, invitedUserId int, reward int64, rate float64, rateSource string) string {
		return fmt.Sprintf("邀请用户 %d 充值获得返佣 %s（比例 %.2f%% [%s]）",
			invitedUserId, logger.LogQuota(int(reward)), rate*100, rateSource)
	})
}

func subscriptionAffiliateCommissionBaseQuota(priceAmount float64) (quota int64, ok bool) {
	if priceAmount < 0.01 || math.IsNaN(priceAmount) || math.IsInf(priceAmount, 0) {
		return 0, false
	}
	if common.QuotaPerUnit <= 0 {
		common.SysError(fmt.Sprintf("subscription affiliate commission skipped: invalid QuotaPerUnit=%f", common.QuotaPerUnit))
		return 0, false
	}
	const maxBaseQuota = int64(math.MaxInt64 / 2)
	if priceAmount > float64(maxBaseQuota)/common.QuotaPerUnit {
		common.SysLog(fmt.Sprintf("refused suspicious subscription aff base: price=%f quota_per_unit=%f (exceeds int64 guard)",
			priceAmount, common.QuotaPerUnit))
		return 0, false
	}
	defer func() {
		if r := recover(); r != nil {
			common.SysLog(fmt.Sprintf("subscription aff base calculation panic recovered: price=%f quota_per_unit=%f panic=%v",
				priceAmount, common.QuotaPerUnit, r))
			quota = 0
			ok = false
		}
	}()
	base := decimal.NewFromFloat(priceAmount).Mul(decimal.NewFromFloat(common.QuotaPerUnit))
	if !base.IsPositive() {
		return 0, false
	}
	if base.GreaterThan(decimal.NewFromInt(maxBaseQuota)) {
		common.SysLog(fmt.Sprintf("refused suspicious subscription aff base: price=%f quota_per_unit=%f base=%s (exceeds int64 guard)",
			priceAmount, common.QuotaPerUnit, base.String()))
		return 0, false
	}
	return base.IntPart(), true
}

// RewardInviterForSubscriptionPurchase gives the inviter commission for a paid
// subscription order. It is a post-payment side effect and must not roll back a
// successful subscription if the commission write fails.
func RewardInviterForSubscriptionPurchase(invitedUserId int, planId int, tradeNo string, priceAmount float64) {
	tradeNo = strings.TrimSpace(tradeNo)
	if planId <= 0 || tradeNo == "" {
		return
	}
	baseQuota, ok := subscriptionAffiliateCommissionBaseQuota(priceAmount)
	if !ok {
		return
	}
	rewardInviterForAffiliateBase(invitedUserId, baseQuota, "subscription", func(inviterId, invitedUserId int, reward int64, rate float64, rateSource string) string {
		return fmt.Sprintf("邀请用户 %d 购买订阅获得返佣 %s（套餐 %d，订单 %s，比例 %.2f%% [%s]）",
			invitedUserId, logger.LogQuota(int(reward)), planId, tradeNo, rate*100, rateSource)
	})
}

func rewardInviterForAffiliateBase(invitedUserId int, baseQuota int64, source string, buildLog affiliateRewardLogBuilder) {
	if baseQuota <= 0 {
		return
	}
	var invitee struct {
		InviterId int `gorm:"column:inviter_id"`
	}
	if err := DB.Model(&User{}).Where("id = ?", invitedUserId).Select("inviter_id").Scan(&invitee).Error; err != nil {
		common.SysError(fmt.Sprintf("aff commission lookup inviter failed: source=%s user=%d err=%s", source, invitedUserId, err.Error()))
		return
	}
	inviterId := invitee.InviterId
	if inviterId <= 0 {
		return
	}
	// 取 inviter 的 override（可能为 NULL）。
	// 钱流 G3：override 查询必须 fail-closed —— 万一 inviter 显式设了 0%，
	// 查询失败 fallback 全局会让本应不返佣的人收到错款。宁可暂不结算，
	// admin 在 SysLog 看到错误后手工处理，比 silent 错发更安全。
	var inviterCfg struct {
		AffRateOverride *float64 `gorm:"column:aff_rate_override"`
	}
	if err := DB.Model(&User{}).Where("id = ?", inviterId).Select("aff_rate_override").Scan(&inviterCfg).Error; err != nil {
		common.SysError(fmt.Sprintf("aff commission lookup override failed (FAIL-CLOSED, no payout): source=%s inviter=%d invited=%d base=%d err=%s",
			source, inviterId, invitedUserId, baseQuota, err.Error()))
		return
	}
	rate := common.QuotaForInviterRate
	rateSource := "global"
	if inviterCfg.AffRateOverride != nil {
		rate = *inviterCfg.AffRateOverride
		rateSource = "override"
	}
	if rate <= 0 {
		return
	}
	reward := int64(float64(baseQuota) * rate)
	if reward <= 0 {
		return
	}
	if reward > MaxSingleQuotaIncrease {
		common.SysLog(fmt.Sprintf("refused suspicious aff reward: source=%s inviter=%d invited=%d reward=%d (exceeds cap)",
			source, inviterId, invitedUserId, reward))
		return
	}
	err := DB.Model(&User{}).Where("id = ?", inviterId).Updates(map[string]interface{}{
		"aff_quota":   gorm.Expr("aff_quota + ?", reward),
		"aff_history": gorm.Expr("aff_history + ?", reward),
	}).Error
	if err != nil {
		common.SysError(fmt.Sprintf("aff commission credit failed: source=%s inviter=%d invited=%d reward=%d err=%s",
			source, inviterId, invitedUserId, reward, err.Error()))
		return
	}
	RecordActivityRewardNotice(inviterId, "邀请返佣已到账", buildLog(inviterId, invitedUserId, reward, rate, rateSource))
}

func (user *User) TransferAffQuotaToQuota(quota int) (*AffiliateTransfer, error) {
	// 检查quota是否小于最小额度
	if float64(quota) < common.QuotaPerUnit {
		return nil, fmt.Errorf("转移额度最小为%s！", logger.LogQuota(int(common.QuotaPerUnit)))
	}

	// 开始数据库事务
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, tx.Error
	}
	defer tx.Rollback() // 确保在函数退出时事务能回滚

	// 加锁查询用户以确保数据一致性
	err := forUpdateTx(tx).First(&user, user.Id).Error
	if err != nil {
		return nil, err
	}

	// 再次检查用户的AffQuota是否足够（快速失败，权威判定见下方条件更新）
	if user.AffQuota < quota {
		return nil, errors.New("邀请额度不足！")
	}

	// 原子、带守卫地划转：`aff_quota >= ?` 让扣减在三种数据库上都是
	// single-winner，因此不会重复消费或透支；同时只更新这两列，不再用整行
	// 快照回写（旧的 tx.Save(user) 会把内存快照里的每一列盖回数据库）。
	result := tx.Model(&User{}).
		Where("id = ? AND aff_quota >= ?", user.Id, quota).
		Updates(map[string]interface{}{
			"aff_quota": gorm.Expr("aff_quota - ?", quota),
			"quota":     gorm.Expr("quota + ?", quota),
		})
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected != 1 {
		return nil, errors.New("邀请额度不足！")
	}

	transfer, err := createAffiliateTransferTx(tx, user.Id, quota, common.GetTimestamp(), WalletMarketDomestic, "")
	if err != nil {
		return nil, err
	}

	// 提交事务
	if err := tx.Commit().Error; err != nil {
		return nil, err
	}
	// 余额列已变更：显式同步缓存，避免读到旧快照（缓存由原子 delta 路径维护，
	// 这里只做失效，下一次读取从数据库重建）。
	if err := InvalidateUserCache(user.Id); err != nil {
		common.SysLog("failed to invalidate user cache after affiliate transfer: " + err.Error())
	}
	ResetWalletQuotaAlertIfRecovered(user.Id, WalletMarketDomestic)
	RecordActivityRewardNotice(user.Id, "邀请收益已到账", fmt.Sprintf("邀请收益划转到余额 %s（划转记录 %d）",
		logger.LogQuota(quota), transfer.Id))
	return transfer, nil
}

func (user *User) Insert(inviterId int) error {
	var err error
	if user.Password != "" {
		user.Password, err = common.Password2Hash(user.Password)
		if err != nil {
			return err
		}
	}
	user.Quota = common.QuotaForNewUser
	//user.SetAccessToken(common.GetUUID())
	user.AffCode = common.GetRandomString(4)
	if inviterId != 0 {
		user.InviterId = inviterId
	}

	// 初始化用户设置，包括默认的边栏配置
	if user.Setting == "" {
		defaultSetting := dto.UserSetting{}
		// 这里暂时不设置SidebarModules，因为需要在用户创建后根据角色设置
		user.SetSetting(defaultSetting)
	}

	// The insert and the identity reservation are one transaction: if the address
	// was claimed between the controller's pre-check and here, the account is not
	// created at all instead of being created holding a taken address.
	result := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(user).Error; err != nil {
			return err
		}
		if err := ClaimEmailIdentityTx(tx, user.Id, user.Email); err != nil {
			return err
		}
		// The inviter's reward commits with the invitee row, so a concurrent
		// recount cannot see the row without its increment.
		return creditInviterForRegistrationTx(tx, inviterId, user.RegistrationMarket)
	})
	if result != nil {
		if errors.Is(result, ErrIdentityTaken) {
			return ErrEmailAlreadyBound
		}
		return result
	}

	// 用户创建成功后，根据角色初始化边栏配置
	// 用 ID 反查（DB.Create 已回填 user.Id），避免依赖 username 唯一性
	var createdUser User
	if err := DB.Where("id = ?", user.Id).First(&createdUser).Error; err == nil {
		// 生成基于角色的默认边栏配置
		defaultSidebarConfig := generateDefaultSidebarConfigForRole(createdUser.Role)
		if defaultSidebarConfig != "" {
			currentSetting := createdUser.GetSetting()
			currentSetting.SidebarModules = defaultSidebarConfig
			createdUser.SetSetting(currentSetting)
			if err := createdUser.Update(false); err != nil {
				common.SysError(fmt.Sprintf("初始化新用户 %s (角色: %d) 边栏配置失败: %v", createdUser.Username, createdUser.Role, err))
			} else {
				common.SysLog(fmt.Sprintf("为新用户 %s (角色: %d) 初始化边栏配置", createdUser.Username, createdUser.Role))
			}
		}
	}

	if common.QuotaForNewUser > 0 {
		RecordLog(user.Id, LogTypeSystem, fmt.Sprintf("新用户注册赠送 %s", logger.LogQuota(common.QuotaForNewUser)))
	}
	applyRegistrationInviteBonuses(user.Id, inviterId, user.RegistrationMarket)
	return nil
}

// InsertWithTx inserts a new user within an existing transaction.
// This is used for OAuth registration where user creation and binding need to be atomic.
// Post-creation tasks (sidebar config, logs, inviter rewards) are handled after the transaction commits.
func (user *User) InsertWithTx(tx *gorm.DB, inviterId int) error {
	var err error
	if user.Password != "" {
		user.Password, err = common.Password2Hash(user.Password)
		if err != nil {
			return err
		}
	}
	user.Quota = common.QuotaForNewUser
	user.AffCode = common.GetRandomString(4)
	// Persist the resolved inviter in the same transaction as the OAuth account.
	user.InviterId = inviterId

	// 初始化用户设置
	if user.Setting == "" {
		defaultSetting := dto.UserSetting{}
		user.SetSetting(defaultSetting)
	}

	result := tx.Create(user)
	if result.Error != nil {
		return result.Error
	}

	// Reserve the address on the same transaction as the row, so a concurrent
	// registration or bind that already claimed it aborts this account creation
	// instead of producing two holders.
	if err := ClaimEmailIdentityTx(tx, user.Id, user.Email); err != nil {
		if errors.Is(err, ErrIdentityTaken) {
			return ErrEmailAlreadyBound
		}
		return err
	}
	// The inviter's reward commits with the invitee row (see
	// creditInviterForRegistrationTx).
	return creditInviterForRegistrationTx(tx, inviterId, user.RegistrationMarket)
}

// FinalizeOAuthUserCreation performs post-transaction tasks for OAuth user creation.
// This should be called after the transaction commits successfully.
func (user *User) FinalizeOAuthUserCreation(inviterId int) {
	// 用户创建成功后，根据角色初始化边栏配置
	var createdUser User
	if err := DB.Where("id = ?", user.Id).First(&createdUser).Error; err == nil {
		defaultSidebarConfig := generateDefaultSidebarConfigForRole(createdUser.Role)
		if defaultSidebarConfig != "" {
			currentSetting := createdUser.GetSetting()
			currentSetting.SidebarModules = defaultSidebarConfig
			createdUser.SetSetting(currentSetting)
			if err := createdUser.Update(false); err != nil {
				common.SysError(fmt.Sprintf("初始化新用户 %s (角色: %d) 边栏配置失败: %v", createdUser.Username, createdUser.Role, err))
			} else {
				common.SysLog(fmt.Sprintf("为新用户 %s (角色: %d) 初始化边栏配置", createdUser.Username, createdUser.Role))
			}
		}
	}

	if common.QuotaForNewUser > 0 {
		RecordLog(user.Id, LogTypeSystem, fmt.Sprintf("新用户注册赠送 %s", logger.LogQuota(common.QuotaForNewUser)))
	}
	applyRegistrationInviteBonuses(user.Id, inviterId, user.RegistrationMarket)
}

// applyRegistrationInviteBonuses performs the post-commit, non-counter parts of
// the registration reward: the invitee's own bonus and the audit log lines.
//
// The inviter's `aff_count`/`aff_quota`/`aff_history` move is NOT here any more:
// it runs inside the transaction that inserts the invitee row
// (creditInviterForRegistrationTx), because an after-commit increment could be
// double-counted by a concurrent re-derivation. Keeping it here as well would pay
// the reward twice.
func applyRegistrationInviteBonuses(userId int, inviterId int, market string) {
	if inviterId == 0 || IsOverseasAffiliateMarket(market) {
		return
	}
	if common.QuotaForInvitee > 0 {
		_ = IncreaseUserQuota(userId, common.QuotaForInvitee, true)
		RecordLog(userId, LogTypeSystem, fmt.Sprintf("使用邀请码赠送 %s", logger.LogQuota(common.QuotaForInvitee)))
	}
	if common.QuotaForInviter > 0 {
		RecordLog(inviterId, LogTypeSystem, fmt.Sprintf("邀请用户赠送 %s", logger.LogQuota(common.QuotaForInviter)))
	}
}

// Update persists the caller's profile fields without rewriting any
// money-carrying column.
//
// Excluded, and written only by their owning atomic paths:
//   - wallet: quota, used_quota, request_count
//   - affiliate counters: aff_quota, aff_history (the commission balance and
//     lifetime gross), aff_count
//   - identity columns: email, wechat_id, github_id, discord_id, oidc_id,
//     google_id, telegram_id, linux_do_id. These are owned by the bind paths,
//     which reserve the value in `user_identity_claims` in the same transaction.
//     Left in, any generic write driven by a row read earlier — generating an
//     access token, minting an affiliate code, refreshing the sidebar settings —
//     would write the old address back over a bind that has already moved it and
//     released its claim, which would leave two accounts on one address while the
//     claim table said one owner.
//
// All of these are read-modify-written by dedicated conditional updates
// (increaseUserQuota/decreaseUserQuota, RewardInviterForTopup,
// the withdrawal guard, the affiliate market transfers, inviteUser), while this
// generic update is driven by a struct the caller may have read long before. Left
// in, that snapshot revives commission the user has already spent and erases
// commission credited since the read.
//
// Edit's allow-list (username/display_name/group/role/remark/password) already
// excludes all of them, so it needs no Omit.
//
//  1. The write used to be `Updates(*(caller struct))`, so a stale non-zero
//     quota was written straight back over a concurrent deduction
//     (GHSA-j6gc-4893-qwmp at the database layer, matching upstream
//     dfc0d6324b40c1d6c2972e524409f933541bfb0f).
//  2. The pre-read that produced the cache payload ignored its error, so a
//     missing row silently "succeeded" and pushed the caller's values into
//     Redis for an account that does not exist.
//
// The row is re-read after the write so the cache refresh always carries the
// authoritative post-write values.
func (user *User) Update(updatePassword bool) error {
	if user == nil || user.Id == 0 {
		return errors.New("id 为空！")
	}
	var err error
	if updatePassword {
		user.Password, err = common.Password2Hash(user.Password)
		if err != nil {
			return err
		}
	}
	newUser := *user

	current := User{}
	if err = DB.First(&current, user.Id).Error; err != nil {
		return err
	}
	if err = DB.Model(&current).
		Omit(
			// Wallet columns: owned by the atomic quota paths.
			"quota", "used_quota", "request_count",
			"quota_alert_notified_threshold", "quota_alert_notified_at",
			// Affiliate counter columns: owned by inviteUser, the reward path,
			// the withdrawal path and the affiliate market transfers, all of
			// which update them atomically. A generic profile write must not
			// carry a stale snapshot of them either, or it revives already-spent
			// commission and erases commission credited since the read.
			// Note the column is aff_history (not aff_history_quota).
			"aff_quota", "aff_history", "aff_count",
			// Identity columns: owned by the claiming bind paths. See the doc
			// comment above — writing them from a stale snapshot would desync the
			// row from `user_identity_claims`, which is the whole guarantee.
			"email", "wechat_id", "github_id", "discord_id", "oidc_id",
			"google_id", "telegram_id", "linux_do_id",
			// Direct payment risk control overrides: owned exclusively by
			// PUT /api/user/:id/payment_risk so generic profile saves never
			// clobber admin exemptions or risk-reset timestamps.
			"payment_risk_exempt", "payment_risk_reset_at",
		).
		Updates(newUser).Error; err != nil {
		return err
	}
	if err = DB.First(user, user.Id).Error; err != nil {
		return err
	}

	// Update cache (identity/settings only; never quota)
	return updateUserCache(*user)
}

func (user *User) Edit(updatePassword bool) error {
	var err error
	if updatePassword {
		user.Password, err = common.Password2Hash(user.Password)
		if err != nil {
			return err
		}
	}

	if user.Id == 0 {
		return errors.New("id 为空！")
	}
	newUser := *user
	// Allow-list write: the balance columns are deliberately absent, so an
	// administrator edit can never move money.
	updates := map[string]interface{}{
		"username":     newUser.Username,
		"display_name": newUser.DisplayName,
		"group":        newUser.Group,
		"role":         newUser.Role,
		"remark":       newUser.Remark,
	}
	if updatePassword {
		updates["password"] = newUser.Password
	}

	current := User{}
	if err = DB.First(&current, user.Id).Error; err != nil {
		return err
	}
	if err = DB.Model(&current).Updates(updates).Error; err != nil {
		return err
	}
	// Re-read so the cache refresh carries the authoritative row (matching
	// upstream EditWithTx), instead of the caller's pre-write snapshot.
	if err = DB.First(user, user.Id).Error; err != nil {
		return err
	}

	// Update cache
	return updateUserCache(*user)
}

// ErrEmailAlreadyBound is returned when another account already holds the
// address, so the caller can answer with the existing "email taken" contract
// instead of a generic database error.
var ErrEmailAlreadyBound = errors.New("邮箱地址已被占用")

// ErrWeChatAlreadyBound is the WeChat equivalent of ErrEmailAlreadyBound.
var ErrWeChatAlreadyBound = errors.New("该微信账号已被绑定")

// ErrBindTargetMissing is returned when the account being bound no longer
// exists.
var ErrBindTargetMissing = errors.New("用户不存在")

// ErrTelegramAlreadyBound is the Telegram equivalent of ErrEmailAlreadyBound.
var ErrTelegramAlreadyBound = errors.New("该 Telegram 账户已被绑定")

// ErrIdentityAlreadyBound is the generic answer for provider identities whose
// handlers do not have dedicated copy of their own.
var ErrIdentityAlreadyBound = errors.New("该身份已被占用")

// bindUserIdentity is the single implementation behind every "bind this identity
// to the signed-in account" path.
//
// Uniqueness is enforced by the `user_identity_claims` unique key, not by a
// read-then-write guard. The old guard could not hold: SELECT ... FOR UPDATE
// locks nothing when the row does not exist (PostgreSQL), MySQL gap locking
// depends on the isolation level and the index actually used, and an
// account-scoped single-use verification code only stops account A's code being
// redeemed by account B — it does not stop two accounts from each holding their
// own valid proof for the same value.
//
// The claim and the column write share one transaction, so the race decision is
// atomic and both roll back together. Only the one column is written: a whole-row
// User.Update here would rewrite quota (and every other identity column) from a
// pre-request snapshot.
func bindUserIdentity(kind string, userID int, value string, alreadyBound error, invalidTarget error) error {
	// nil expectation: these entry points keep their no-compare-and-set contract.
	return bindUserIdentityExpecting(kind, userID, value, nil, alreadyBound, invalidTarget)
}

// bindUserIdentityExpecting is bindUserIdentity plus a compare-and-set on the value
// being replaced.
//
// expectedCurrent is explicit about presence:
//   - nil: no compare-and-set (the ordinary bind entry points).
//   - &"": the account must still hold NO value of this kind — so two concurrent
//     FIRST binds cannot overwrite each other without proof.
//   - &value: the account must still hold exactly that value.
//
// It is checked under the account lock AND again in the UPDATE's WHERE clause, so a
// writer that ignores the lock (an old slot of the previous build, which writes
// `users` directly) cannot make the replacement land on a value nobody proved.
func bindUserIdentityExpecting(kind string, userID int, value string, expectedCurrent *string, alreadyBound error, invalidTarget error) error {
	column, ok := identityKindColumns[kind]
	if !ok {
		return fmt.Errorf("identity claim: unsupported kind %q", kind)
	}
	trimmed := strings.TrimSpace(value)
	if userID <= 0 || trimmed == "" {
		return invalidTarget
	}
	normalized := NormalizeIdentityValue(kind, trimmed)
	var expected *string
	if expectedCurrent != nil {
		normalizedExpected := NormalizeIdentityValue(kind, *expectedCurrent)
		expected = &normalizedExpected
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		// Serialise every identity change of this account on its own row before the
		// previous value is read: two concurrent binds to different targets would
		// otherwise both read the same old value and each release it, orphaning the
		// target the other one did not keep.
		if err := lockIdentityOwnerTx(tx, userID); err != nil {
			return err
		}
		var current User
		if err := tx.Select("id", column).Where("id = ?", userID).First(&current).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrBindTargetMissing
			}
			return err
		}
		currentValue := NormalizeIdentityValue(kind, identityValueFromUser(&current, kind))
		if expected != nil && currentValue != *expected {
			// The account no longer holds what the caller proved (or, for an
			// expectation of "unbound", it is no longer unbound). This covers the
			// value changing between the caller's read and this lock, and it also
			// covers re-verifying an address the account has since moved away from.
			return ErrIdentityReplaced
		}
		if currentValue == normalized {
			// The account already holds this value. Re-verifying it must stay
			// possible, and it must not start failing for the legacy accounts that
			// share a normalised value with another row (the 5 recorded groups).
			// Reserving it is best-effort: a `conflicted` reservation is owned by
			// nobody and correctly stays that way, and that must not turn a no-op
			// re-bind into an error.
			if err := ClaimIdentityTx(tx, kind, normalized, userID); err != nil && !errors.Is(err, ErrIdentityTaken) {
				return err
			}
			return nil
		}
		previous := identityValueFromUser(&current, kind)
		if err := SetUserIdentityColumnTxExpecting(tx, kind, userID, trimmed, expected); err != nil {
			if errors.Is(err, ErrIdentityTaken) {
				return alreadyBound
			}
			return err
		}
		// The account no longer holds its previous value, so it must stop
		// reserving it: otherwise the address would stay locked to an account
		// that does not carry it any more. Only a claim this account owns is
		// released — a `conflicted` reservation is left alone.
		if previous != "" && NormalizeIdentityValue(kind, previous) != normalized {
			if err := ReleaseIdentityClaimTx(tx, kind, previous, userID); err != nil {
				return err
			}
		}
		return nil
	})
}

// BindUserEmail assigns a verified email address to userID.
func BindUserEmail(userID int, email string) error {
	return bindUserIdentity(IdentityKindEmail, userID, email, ErrEmailAlreadyBound, errors.New("无效的用户或邮箱"))
}

// BindUserEmailExpectingCurrent assigns a verified email address, but only if the
// account still holds exactly expectedCurrent at the moment of the write.
//
// The email confirm handler always passes the address its proof was about:
//   - &"": the flow or the read found the account unbound, so it must still be
//     unbound — otherwise two first binds could overwrite each other unproven;
//   - &<address>: the account must still hold that address, which also makes a
//     same-address re-verification fail if the account has since moved.
//
// A nil expectation means no compare-and-set and is only used by the internal
// writers that own their row.
func BindUserEmailExpectingCurrent(userID int, email string, expectedCurrent *string) error {
	return bindUserIdentityExpecting(IdentityKindEmail, userID, email, expectedCurrent, ErrEmailAlreadyBound, errors.New("无效的用户或邮箱"))
}

// BindUserWeChatId assigns a verified WeChat identity to userID.
func BindUserWeChatId(userID int, wechatId string) error {
	return bindUserIdentity(IdentityKindWeChat, userID, wechatId, ErrWeChatAlreadyBound, errors.New("无效的用户或微信账号"))
}

// BindUserTelegramId assigns a verified Telegram identity to userID. Provider ids
// stay case-sensitive; only surrounding whitespace is removed.
func BindUserTelegramId(userID int, telegramId string) error {
	return bindUserIdentity(IdentityKindTelegram, userID, telegramId, ErrTelegramAlreadyBound, errors.New("无效的 Telegram 账号"))
}

// BindUserProviderIdentity assigns a built-in OAuth provider identity (GitHub,
// Discord, OIDC, Google, LinuxDO) to userID.
func BindUserProviderIdentity(kind string, userID int, value string) error {
	return bindUserIdentity(kind, userID, value, ErrIdentityAlreadyBound, errors.New("无效的身份标识"))
}

// identityKindByBindingType maps the public ClearBinding names onto claim kinds.
// The custom-provider binding ("oauth"/generic) is not here: it lives in
// user_oauth_bindings and is released through that table.
var identityKindByBindingType = map[string]string{
	"email":    IdentityKindEmail,
	"github":   IdentityKindGitHub,
	"discord":  IdentityKindDiscord,
	"oidc":     IdentityKindOIDC,
	"google":   IdentityKindGoogle,
	"wechat":   IdentityKindWeChat,
	"telegram": IdentityKindTelegram,
	"linuxdo":  IdentityKindLinuxDO,
}

func (user *User) ClearBinding(bindingType string) error {
	if user.Id == 0 {
		return errors.New("user id is empty")
	}

	bindingColumnMap := map[string]string{
		"email":    "email",
		"github":   "github_id",
		"discord":  "discord_id",
		"oidc":     "oidc_id",
		"google":   "google_id",
		"wechat":   "wechat_id",
		"telegram": "telegram_id",
		"linuxdo":  "linux_do_id",
	}

	column, ok := bindingColumnMap[bindingType]
	if !ok {
		return errors.New("invalid binding type")
	}

	// Clearing releases the claim the account held on the value, otherwise the
	// value stays reserved by an account that no longer carries it. The value is
	// read INSIDE the transaction and under the account lock, so it is the one the
	// row actually holds at that moment — the same lock the bind path takes, so a
	// clear racing a bind cannot release the value the bind just claimed.
	if err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockIdentityOwnerTx(tx, user.Id); err != nil {
			return err
		}
		var locked User
		if err := tx.Select("id", column).Where("id = ?", user.Id).First(&locked).Error; err != nil {
			return err
		}
		previous := identityValueFromUser(&locked, bindingType)
		if err := tx.Model(&User{}).Where("id = ?", user.Id).Update(column, "").Error; err != nil {
			return err
		}
		if kind, ok := identityKindByBindingType[bindingType]; ok && previous != "" {
			if err := ReleaseIdentityClaimTx(tx, kind, previous, user.Id); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}

	if err := DB.Where("id = ?", user.Id).First(user).Error; err != nil {
		return err
	}

	return updateUserCache(*user)
}

// identityValueFromUser reads the identity value matching a ClearBinding name
// from an already-loaded row.
func identityValueFromUser(user *User, bindingType string) string {
	if user == nil {
		return ""
	}
	switch bindingType {
	case "email":
		return user.Email
	case "github":
		return user.GitHubId
	case "discord":
		return user.DiscordId
	case "oidc":
		return user.OidcId
	case "google":
		return user.GoogleId
	case "wechat":
		return user.WeChatId
	case "telegram":
		return user.TelegramId
	case "linuxdo":
		return user.LinuxDOId
	}
	return ""
}

func (user *User) Delete() error {
	if user.Id == 0 {
		return errors.New("id 为空！")
	}
	if err := DB.Delete(user).Error; err != nil {
		return err
	}

	// 清除缓存
	return invalidateUserCache(user.Id)
}

// HardDelete removes the row entirely and releases the identity claims it held.
//
// The release is required: a hard-deleted row no longer exists to reserve its
// address (unlike a soft delete, which CheckUserExistOrDeleted and GetMaxUserId
// keep treating as reserved), so leaving the claim behind would block a value
// that belongs to nobody.
func (user *User) HardDelete() error {
	if user.Id == 0 {
		return errors.New("id 为空！")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := lockIdentityOwnerTx(tx, user.Id); err != nil {
			return err
		}
		if err := tx.Unscoped().Delete(user).Error; err != nil {
			return err
		}
		if err := ReleaseIdentitiesForHardDelete(tx, user.Id); err != nil {
			return err
		}
		return nil
	})
}

// NormalizeEmail canonicalizes an email address using the shared identity rule
// (trimmed and lowercased) so registration, login, and password reset agree.
func NormalizeEmail(email string) string {
	return NormalizeIdentityValue(IdentityKindEmail, email)
}

// GetUniqueUserByEmail returns the single live (non-deleted) account holding
// the given email address (case-insensitive and whitespace-trimmed).
//
// Fast path uses the unique claim_key index on user_identity_claims (O(1)) so
// normal email login and password reset avoid scanning users. Unbackfilled or
// test databases without a claim row fall back to a bounded (Limit 2) narrow
// projection on users, re-checked in Go so accent-insensitive collations
// cannot match look-alike addresses.
func GetUniqueUserByEmail(email string) (*User, error) {
	normalized := NormalizeEmail(email)
	if normalized == "" {
		return nil, ErrEmailIdentityNotFound
	}
	var claim UserIdentityClaim
	claimErr := DB.Where("claim_key = ?", ClaimKeyFor(IdentityKindEmail, normalized)).First(&claim).Error
	if claimErr == nil {
		if claim.Status == identityClaimStatusConflicted {
			return nil, ErrEmailIdentityAmbiguous
		}
		if claim.Status == identityClaimStatusClaimed && claim.UserId > 0 && identityBackfillCompleted(DB) {
			var matched User
			if err := DB.Where("id = ?", claim.UserId).First(&matched).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil, ErrEmailIdentityNotFound
				}
				return nil, err
			}
			if NormalizeEmail(matched.Email) == normalized {
				return &matched, nil
			}
		}
	} else if !errors.Is(claimErr, gorm.ErrRecordNotFound) && !isMissingTableError(claimErr) {
		return nil, claimErr
	}

	var candidates []User
	if err := DB.Model(&User{}).Select("id", "email").Where("LOWER(TRIM(email)) = ?", normalized).Limit(2).Find(&candidates).Error; err != nil {
		return nil, err
	}
	var matchedID int
	for i := range candidates {
		if NormalizeEmail(candidates[i].Email) != normalized {
			continue
		}
		if matchedID != 0 {
			return nil, ErrEmailIdentityAmbiguous
		}
		matchedID = candidates[i].Id
	}
	if matchedID == 0 {
		return nil, ErrEmailIdentityNotFound
	}
	var matched User
	if err := DB.First(&matched, matchedID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrEmailIdentityNotFound
		}
		return nil, err
	}
	return &matched, nil
}

func isMissingTableError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table") || strings.Contains(msg, "doesn't exist") || strings.Contains(msg, "does not exist")
}

// ValidateAndFill check password & user status
func (user *User) ValidateAndFill() (err error) {
	// When querying with struct, GORM will only query with non-zero fields,
	// that means if your field's value is 0, '', false or other zero values,
	// it won't be used to build query conditions
	password := user.Password
	username := strings.TrimSpace(user.Username)
	if username == "" || password == "" {
		return ErrUserEmptyCredentials
	}
	// First check exact username; if not found and the input looks like an email,
	// resolve uniquely by normalized email (matching upstream new-api).
	err = DB.Where("username = ?", username).First(user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) && strings.Contains(username, "@") {
		var matched *User
		matched, err = GetUniqueUserByEmail(username)
		if err == nil {
			*user = *matched
		}
	}
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, ErrEmailIdentityNotFound) || errors.Is(err, ErrEmailIdentityAmbiguous) {
			return ErrInvalidCredentials
		}
		return fmt.Errorf("%w: %v", ErrDatabase, err)
	}
	if user.Password == "" {
		return ErrInvalidCredentials
	}
	okay := common.ValidatePasswordAndHash(password, user.Password)
	if !okay {
		return ErrInvalidCredentials
	}
	if user.Status != common.UserStatusEnabled {
		return ErrUserBanned
	}
	return nil
}

func (user *User) FillUserById() error {
	if user.Id == 0 {
		return errors.New("id 为空！")
	}
	DB.Where(User{Id: user.Id}).First(user)
	return nil
}

func (user *User) FillUserByEmail() error {
	if strings.TrimSpace(user.Email) == "" {
		return errors.New("email 为空！")
	}
	matched, err := GetUniqueUserByEmail(user.Email)
	if err != nil {
		return err
	}
	*user = *matched
	return nil
}

func (user *User) FillUserByGitHubId() error {
	if user.GitHubId == "" {
		return errors.New("GitHub id 为空！")
	}
	DB.Where(User{GitHubId: user.GitHubId}).First(user)
	return nil
}

// UpdateGitHubId updates the user's GitHub ID (used for migration from login to numeric ID)
//
// The claim is what makes the migration safe when two replicas handle the same
// webhook: the new id is reserved before it is written, and a failure rolls the
// reservation back with the write.
func (user *User) UpdateGitHubId(newGitHubId string) error {
	if user.Id == 0 {
		return errors.New("user id is empty")
	}
	if strings.TrimSpace(newGitHubId) == "" {
		return errors.New("GitHub id 为空！")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := SetUserIdentityColumnTx(tx, IdentityKindGitHub, user.Id, newGitHubId); err != nil {
			if errors.Is(err, ErrIdentityTaken) {
				return ErrIdentityTaken
			}
			return err
		}
		user.GitHubId = strings.TrimSpace(newGitHubId)
		return nil
	})
}

func (user *User) FillUserByDiscordId() error {
	if user.DiscordId == "" {
		return errors.New("discord id 为空！")
	}
	DB.Where(User{DiscordId: user.DiscordId}).First(user)
	return nil
}

func (user *User) FillUserByOidcId() error {
	if user.OidcId == "" {
		return errors.New("oidc id 为空！")
	}
	DB.Where(User{OidcId: user.OidcId}).First(user)
	return nil
}

func (user *User) FillUserByGoogleId() error {
	if user.GoogleId == "" {
		return errors.New("Google id 为空！")
	}
	DB.Where(User{GoogleId: user.GoogleId}).First(user)
	return nil
}

func (user *User) FillUserByWeChatId() error {
	if user.WeChatId == "" {
		return errors.New("WeChat id 为空！")
	}
	DB.Where(User{WeChatId: user.WeChatId}).First(user)
	return nil
}

func (user *User) FillUserByTelegramId() error {
	if user.TelegramId == "" {
		return errors.New("Telegram id 为空！")
	}
	err := DB.Where(User{TelegramId: user.TelegramId}).First(user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return errors.New("该 Telegram 账户未绑定")
	}
	return nil
}

// identityHolderUserIDs returns up to `limit` account ids holding the value.
//
// Every occupancy query in this package goes through it, so the rule
// (normalisation + which rows count) cannot drift between callers. A soft-deleted
// row still counts: CheckUserExistOrDeleted, GetMaxUserId and the registration
// path all use Unscoped(), so a soft-deleted account keeps its address reserved
// in this fork. HardDelete releases the claim because the row is gone entirely.
//
// The previous per-type helpers used `Find(...).RowsAffected == 1`, which
// answered "not taken" for a value held by two or more accounts — the exact
// ambiguity these queries exist to detect.
func identityHolderUserIDs(kind string, value string, limit int) ([]int, error) {
	// The exact comparison happens in Go (see findIdentityHolders): a SQL `=` on a
	// provider column would inherit MySQL's case-insensitive collation and report
	// a different account as holding the value.
	return findIdentityHolders(DB, kind, value, 0, limit)
}

// IsIdentityAlreadyTaken reports whether any account (including soft-deleted)
// already holds this value under the shared normalisation rule.
func IsIdentityAlreadyTaken(kind string, value string) bool {
	ids, err := identityHolderUserIDs(kind, value, 1)
	if err != nil {
		common.SysLog(fmt.Sprintf("identity occupancy query failed: kind=%s err=%v", kind, err))
		// Fail closed: treating an unreadable state as "free" would let a second
		// account take a value that may already be held.
		return true
	}
	return len(ids) > 0
}

func IsEmailAlreadyTaken(email string) bool {
	return IsIdentityAlreadyTaken(IdentityKindEmail, email)
}

func IsWeChatIdAlreadyTaken(wechatId string) bool {
	return IsIdentityAlreadyTaken(IdentityKindWeChat, wechatId)
}

func IsGitHubIdAlreadyTaken(githubId string) bool {
	return IsIdentityAlreadyTaken(IdentityKindGitHub, githubId)
}

func IsDiscordIdAlreadyTaken(discordId string) bool {
	return IsIdentityAlreadyTaken(IdentityKindDiscord, discordId)
}

func IsOidcIdAlreadyTaken(oidcId string) bool {
	return IsIdentityAlreadyTaken(IdentityKindOIDC, oidcId)
}

func IsGoogleIdAlreadyTaken(googleId string) bool {
	return IsIdentityAlreadyTaken(IdentityKindGoogle, googleId)
}

func IsTelegramIdAlreadyTaken(telegramId string) bool {
	return IsIdentityAlreadyTaken(IdentityKindTelegram, telegramId)
}

// ErrEmailIdentityAmbiguous is returned when an address resolves to more than one
// live account, which is the case for the 5 legacy duplicate groups. A
// multi-row password reset would hand the same new password to every account
// sharing the address, so it is refused instead.
var ErrEmailIdentityAmbiguous = errors.New("该邮箱对应多个账户，请使用用户名登录或联系管理员")

// ErrEmailIdentityNotFound is returned when no live account holds the address.
var ErrEmailIdentityNotFound = errors.New("该邮箱未注册")

// ResetUserPasswordByEmail resets the password of the single account that owns
// the address.
//
// It refuses to act on an ambiguous address (more than one live holder) and never
// touches a soft-deleted row, so a reset can only ever affect exactly one
// confirmed account id. The previous implementation ran a blanket
// `Update("password", ...)` over every matching row.
func ResetUserPasswordByEmail(email string, password string) error {
	if strings.TrimSpace(email) == "" || password == "" {
		return errors.New("邮箱地址或密码为空！")
	}
	user, err := GetUniqueUserByEmail(email)
	if err != nil {
		return err
	}
	hashedPassword, err := common.Password2Hash(password)
	if err != nil {
		return err
	}
	return DB.Model(&User{}).Where("id = ?", user.Id).Update("password", hashedPassword).Error
}

func IsAdmin(userId int) bool {
	if userId == 0 {
		return false
	}
	var user User
	err := DB.Where("id = ?", userId).Select("role").Find(&user).Error
	if err != nil {
		common.SysLog("no such user " + err.Error())
		return false
	}
	return user.Role >= common.RoleAdminUser
}

//// IsUserEnabled checks user status from Redis first, falls back to DB if needed
//func IsUserEnabled(id int, fromDB bool) (status bool, err error) {
//	defer func() {
//		// Update Redis cache asynchronously on successful DB read
//		if shouldUpdateRedis(fromDB, err) {
//			gopool.Go(func() {
//				if err := updateUserStatusCache(id, status); err != nil {
//					common.SysError("failed to update user status cache: " + err.Error())
//				}
//			})
//		}
//	}()
//	if !fromDB && common.RedisEnabled {
//		// Try Redis first
//		status, err := getUserStatusCache(id)
//		if err == nil {
//			return status == common.UserStatusEnabled, nil
//		}
//		// Don't return error - fall through to DB
//	}
//	fromDB = true
//	var user User
//	err = DB.Where("id = ?", id).Select("status").Find(&user).Error
//	if err != nil {
//		return false, err
//	}
//
//	return user.Status == common.UserStatusEnabled, nil
//}

func ValidateAccessToken(token string) (*User, error) {
	if token == "" {
		return nil, nil
	}
	token = strings.Replace(token, "Bearer ", "", 1)
	user := &User{}
	err := DB.Where("access_token = ?", token).First(user).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: %v", ErrDatabase, err)
	}
	return user, nil
}

// GetUserQuota gets quota from Redis first, falls back to DB if needed
func GetUserQuota(id int, fromDB bool) (quota int, err error) {
	defer func() {
		// Update Redis cache asynchronously on successful DB read
		if shouldUpdateRedis(fromDB, err) {
			gopool.Go(func() {
				if err := updateUserQuotaCache(id, quota); err != nil {
					common.SysLog("failed to update user quota cache: " + err.Error())
				}
			})
		}
	}()
	if !fromDB && common.RedisEnabled {
		quota, err := getUserQuotaCache(id)
		if err == nil {
			return quota, nil
		}
		// Don't return error - fall through to DB
	}
	fromDB = true
	err = DB.Model(&User{}).Where("id = ?", id).Select("quota").Find(&quota).Error
	if err != nil {
		return 0, err
	}

	return quota, nil
}

func GetUserUsedQuota(id int) (quota int, err error) {
	err = DB.Model(&User{}).Where("id = ?", id).Select("used_quota").Find(&quota).Error
	return quota, err
}

func InvalidateUserCache(userId int) error {
	return invalidateUserCache(userId)
}

func DisableUserByIdWithDB(db *gorm.DB, id int) error {
	if id <= 0 {
		return errors.New("invalid user id")
	}
	if db == nil {
		db = DB
	}
	var user User
	if err := db.Where("id = ?", id).Select("id", "role", "status").First(&user).Error; err != nil {
		return err
	}
	if user.Role == common.RoleRootUser {
		return errors.New("cannot disable root user")
	}
	if user.Status == common.UserStatusDisabled {
		return errors.New("user already disabled")
	}
	if user.Status != common.UserStatusEnabled {
		return fmt.Errorf("user status %d cannot be disabled", user.Status)
	}
	return db.Model(&User{}).Where("id = ?", id).Update("status", common.UserStatusDisabled).Error
}

func GetUserEmail(id int) (email string, err error) {
	err = DB.Model(&User{}).Where("id = ?", id).Select("email").Find(&email).Error
	return email, err
}

// GetUserGroup gets group from Redis first, falls back to DB if needed
func GetUserGroup(id int, fromDB bool) (group string, err error) {
	defer func() {
		// Update Redis cache asynchronously on successful DB read
		if shouldUpdateRedis(fromDB, err) {
			gopool.Go(func() {
				if err := updateUserGroupCache(id, group); err != nil {
					common.SysLog("failed to update user group cache: " + err.Error())
				}
			})
		}
	}()
	if !fromDB && common.RedisEnabled {
		group, err := getUserGroupCache(id)
		if err == nil {
			return group, nil
		}
		// Don't return error - fall through to DB
	}
	fromDB = true
	groupCol := commonGroupCol
	if groupCol == "" {
		groupCol = "`group`"
	}
	err = DB.Model(&User{}).Where("id = ?", id).Select(groupCol).Find(&group).Error
	if err != nil {
		return "", err
	}

	return group, nil
}

// GetUserSetting gets setting from Redis first, falls back to DB if needed
func GetUserSetting(id int, fromDB bool) (settingMap dto.UserSetting, err error) {
	var setting string
	defer func() {
		// Update Redis cache asynchronously on successful DB read
		if shouldUpdateRedis(fromDB, err) {
			gopool.Go(func() {
				if err := updateUserSettingCache(id, setting); err != nil {
					common.SysLog("failed to update user setting cache: " + err.Error())
				}
			})
		}
	}()
	if !fromDB && common.RedisEnabled {
		setting, err := getUserSettingCache(id)
		if err == nil {
			return setting, nil
		}
		// Don't return error - fall through to DB
	}
	fromDB = true
	// can be nil setting
	var safeSetting sql.NullString
	err = DB.Model(&User{}).Where("id = ?", id).Select("setting").Find(&safeSetting).Error
	if err != nil {
		return settingMap, err
	}
	if safeSetting.Valid {
		setting = safeSetting.String
	} else {
		setting = ""
	}
	userBase := &UserBase{
		Setting: setting,
	}
	return userBase.GetSetting(), nil
}

// ClaimFeedbackSurvey marks the account-level survey modal as shown exactly
// once. The compare-and-swap update makes concurrent tabs or devices race to a
// single winner without relying on browser storage.
func ClaimFeedbackSurvey(id int, shownAt int64) (bool, error) {
	if id <= 0 {
		return false, errors.New("invalid user id")
	}
	if shownAt <= 0 {
		return false, errors.New("invalid feedback survey shown time")
	}

	const maxAttempts = 5
	for attempt := 0; attempt < maxAttempts; attempt++ {
		var row struct {
			Setting sql.NullString `gorm:"column:setting"`
		}
		if err := DB.Model(&User{}).
			Select("setting").
			Where("id = ?", id).
			Take(&row).Error; err != nil {
			return false, err
		}

		settings := dto.UserSetting{}
		if row.Setting.Valid && strings.TrimSpace(row.Setting.String) != "" {
			if err := common.UnmarshalJsonStr(row.Setting.String, &settings); err != nil {
				return false, fmt.Errorf("decode user setting: %w", err)
			}
		}
		if settings.FeedbackSurveyShownAt > 0 {
			return false, nil
		}

		settings.FeedbackSurveyShownAt = shownAt
		settingBytes, err := common.Marshal(settings)
		if err != nil {
			return false, fmt.Errorf("encode user setting: %w", err)
		}

		query := DB.Model(&User{}).Where("id = ?", id)
		if row.Setting.Valid {
			query = query.Where("setting = ?", row.Setting.String)
		} else {
			query = query.Where("setting IS NULL")
		}
		result := query.Update("setting", string(settingBytes))
		if result.Error != nil {
			return false, result.Error
		}
		if result.RowsAffected == 1 {
			if err := invalidateUserCache(id); err != nil {
				common.SysError(fmt.Sprintf("invalidate feedback survey user cache failed: user_id=%d, error=%v", id, err))
			}
			return true, nil
		}
	}

	return false, errors.New("user setting changed concurrently; please retry")
}

// MaxSingleQuotaIncrease 单次 quota 增加上限（事故 2026-04-17 加）
// 约对应 $2,000,000 USD（1e15 quota / QuotaPerUnit 500000 = $2M）；
// 正常单笔充值 + 邀请奖励绝不会超过这个。
// int64 max 是 9.22e18，这里留 2 个量级的 safety margin 防止累加溢出。
const MaxSingleQuotaIncrease = 1_000_000_000_000_000 // 1e15

func IncreaseUserQuota(id int, quota int, db bool) (err error) {
	if quota < 0 {
		return errors.New("quota 不能为负数！")
	}
	// 🔒 单次增加上限守卫 — 防止调用方（含伪造回调 / 配置异常）注入天价 quota
	if int64(quota) > MaxSingleQuotaIncrease {
		common.SysLog(fmt.Sprintf("refused suspicious quota increase: user=%d quota=%d (exceeds cap %d)",
			id, quota, MaxSingleQuotaIncrease))
		return errors.New("quota 单次增加超过安全上限，已拒绝")
	}
	gopool.Go(func() {
		err := cacheIncrUserQuota(id, int64(quota))
		if err != nil {
			common.SysLog("failed to increase user quota: " + err.Error())
		}
	})
	if !db && common.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeUserQuota, id, quota)
		return nil
	}
	return increaseUserQuota(id, quota)
}

func increaseUserQuota(id int, quota int) (err error) {
	err = DB.Model(&User{}).Where("id = ?", id).Update("quota", gorm.Expr("quota + ?", quota)).Error
	if err != nil {
		return err
	}
	if quota > 0 {
		ResetWalletQuotaAlertIfRecovered(id, WalletMarketDomestic)
	}
	return nil
}

func DecreaseUserQuota(id int, quota int, db bool) (err error) {
	if quota < 0 {
		return errors.New("quota 不能为负数！")
	}
	gopool.Go(func() {
		err := cacheDecrUserQuota(id, int64(quota))
		if err != nil {
			common.SysLog("failed to decrease user quota: " + err.Error())
		}
	})
	if !db && common.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeUserQuota, id, -quota)
		return nil
	}
	return decreaseUserQuota(id, quota)
}

func decreaseUserQuota(id int, quota int) (err error) {
	err = DB.Model(&User{}).Where("id = ?", id).Update("quota", gorm.Expr("quota - ?", quota)).Error
	if err != nil {
		return err
	}
	return err
}

// ErrInsufficientWalletQuota is returned by DecreaseUserQuotaStrict when the
// requested decrement would take the user's wallet below zero. Pre-consume
// paths should propagate this as a "quota insufficient" client error and
// reject the request before touching upstream — that is the whole point of
// the strict variant.
var ErrInsufficientWalletQuota = errors.New("用户钱包额度不足")

// DecreaseUserQuotaStrict atomically deducts `quota` from the user's wallet,
// refusing the operation when the resulting balance would be negative. The
// guard is a conditional UPDATE (`WHERE quota >= ?`) so it closes the
// classic TOCTOU race that the older naive `decreaseUserQuota` left open:
// two concurrent pre-consumes can no longer both read a $0.50 snapshot and
// each subtract $0.30.
//
// Use this for pre-consume / lock paths where rejecting is correct. Relay
// settle-time overruns use DecreaseUserQuotaForMarket so the full actual cost
// can make that market wallet negative. DecreaseUserQuotaCapped remains for
// workflows whose explicit contract keeps excess consumption as shortfall.
func DecreaseUserQuotaStrict(id int, quota int) error {
	if err := DecreaseUserQuotaStrictWithDB(DB, id, quota); err != nil {
		return err
	}
	if quota == 0 {
		return nil
	}
	gopool.Go(func() {
		if err := cacheDecrUserQuota(id, int64(quota)); err != nil {
			common.SysLog("failed to decrease user quota cache: " + err.Error())
		}
	})
	return nil
}

// DecreaseUserQuotaStrictWithDB reserves wallet quota through the supplied
// database handle. It intentionally has no cache side effects so callers can
// include it in a larger transaction and invalidate the user cache only after
// that transaction commits.
func DecreaseUserQuotaStrictWithDB(tx *gorm.DB, id int, quota int) error {
	if quota < 0 {
		return errors.New("quota 不能为负数！")
	}
	if quota == 0 {
		return nil
	}
	if tx == nil {
		return errors.New("database transaction is nil")
	}
	res := tx.Model(&User{}).
		Where("id = ? AND quota >= ?", id, quota).
		Update("quota", gorm.Expr("quota - ?", quota))
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrInsufficientWalletQuota
	}
	return nil
}

// DecreaseUserQuotaCapped deducts up to `quota` from the user's wallet,
// stopping at a balance of 0. Returns the unrecovered shortfall (the part
// of `quota` we could NOT take). Use this for settle-time overruns: the
// upstream model has already run + been paid for, so refusing to settle
// would just leave the same loss in a different bucket. Capping at 0 and
// surfacing the shortfall lets the platform record it as a known loss
// without surprising the user with a negative balance.
//
// Implementation:
//  1. Read the current quota.
//  2. Compute applied = min(quota, max(0, current)).
//  3. Atomic conditional UPDATE so concurrent settles can't race past 0.
//  4. Caller is responsible for logging shortfall > 0 to ops channels.
func DecreaseUserQuotaCapped(id int, quota int) (applied int, shortfall int, err error) {
	if quota < 0 {
		return 0, 0, errors.New("quota 不能为负数！")
	}
	if quota == 0 {
		return 0, 0, nil
	}
	var user User
	if err = DB.Select("quota").Where("id = ?", id).First(&user).Error; err != nil {
		return 0, quota, err
	}
	current := user.Quota
	if current <= 0 {
		return 0, quota, nil
	}
	applied = quota
	if applied > current {
		applied = current
	}
	res := DB.Model(&User{}).
		Where("id = ? AND quota >= ?", id, applied).
		Update("quota", gorm.Expr("quota - ?", applied))
	if res.Error != nil {
		return 0, quota, res.Error
	}
	if res.RowsAffected == 0 {
		// Race: another goroutine drained the wallet between our read and
		// the conditional UPDATE. Treat the whole amount as shortfall;
		// caller logs the loss and moves on.
		return 0, quota, nil
	}
	gopool.Go(func() {
		if err := cacheDecrUserQuota(id, int64(applied)); err != nil {
			common.SysLog("failed to decrease user quota cache: " + err.Error())
		}
	})
	return applied, quota - applied, nil
}

func DeltaUpdateUserQuota(id int, delta int) (err error) {
	if delta == 0 {
		return nil
	}
	if delta > 0 {
		return IncreaseUserQuota(id, delta, false)
	} else {
		return DecreaseUserQuota(id, -delta, false)
	}
}

//func GetRootUserEmail() (email string) {
//	DB.Model(&User{}).Where("role = ?", common.RoleRootUser).Select("email").Find(&email)
//	return email
//}

func GetRootUser() (user *User) {
	DB.Where("role = ?", common.RoleRootUser).First(&user)
	return user
}

func UpdateUserUsedQuotaAndRequestCount(id int, quota int) {
	if common.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeUsedQuota, id, quota)
		addNewRecord(BatchUpdateTypeRequestCount, id, 1)
		return
	}
	updateUserUsedQuotaAndRequestCount(id, quota, 1)
}

// UpdateUserUsedQuotaAndRequestCountDelta applies reconciliation deltas without
// forcing every stage of one logical upstream Run to count as a new request.
func UpdateUserUsedQuotaAndRequestCountDelta(id int, quota int, count int) {
	if common.BatchUpdateEnabled {
		if quota != 0 {
			addNewRecord(BatchUpdateTypeUsedQuota, id, quota)
		}
		if count != 0 {
			addNewRecord(BatchUpdateTypeRequestCount, id, count)
		}
		return
	}
	updateUserUsedQuotaAndRequestCount(id, quota, count)
}

func updateUserUsedQuotaAndRequestCount(id int, quota int, count int) {
	err := DB.Model(&User{}).Where("id = ?", id).Updates(
		map[string]interface{}{
			"used_quota":    gorm.Expr("used_quota + ?", quota),
			"request_count": gorm.Expr("request_count + ?", count),
		},
	).Error
	if err != nil {
		common.SysLog("failed to update user used quota and request count: " + err.Error())
		return
	}

	//// 更新缓存
	//if err := invalidateUserCache(id); err != nil {
	//	common.SysError("failed to invalidate user cache: " + err.Error())
	//}
}

func updateUserUsedQuota(id int, quota int) {
	err := DB.Model(&User{}).Where("id = ?", id).Updates(
		map[string]interface{}{
			"used_quota": gorm.Expr("used_quota + ?", quota),
		},
	).Error
	if err != nil {
		common.SysLog("failed to update user used quota: " + err.Error())
	}
}

func updateUserRequestCount(id int, count int) {
	err := DB.Model(&User{}).Where("id = ?", id).Update("request_count", gorm.Expr("request_count + ?", count)).Error
	if err != nil {
		common.SysLog("failed to update user request count: " + err.Error())
	}
}

// GetUsernameById gets username from Redis first, falls back to DB if needed
func GetUsernameById(id int, fromDB bool) (username string, err error) {
	defer func() {
		// Update Redis cache asynchronously on successful DB read
		if shouldUpdateRedis(fromDB, err) {
			gopool.Go(func() {
				if err := updateUserNameCache(id, username); err != nil {
					common.SysLog("failed to update user name cache: " + err.Error())
				}
			})
		}
	}()
	if !fromDB && common.RedisEnabled {
		username, err := getUserNameCache(id)
		if err == nil {
			return username, nil
		}
		// Don't return error - fall through to DB
	}
	fromDB = true
	err = DB.Model(&User{}).Where("id = ?", id).Select("username").Find(&username).Error
	if err != nil {
		return "", err
	}

	return username, nil
}

func IsLinuxDOIdAlreadyTaken(linuxDOId string) bool {
	var user User
	err := DB.Unscoped().Where("linux_do_id = ?", linuxDOId).First(&user).Error
	return !errors.Is(err, gorm.ErrRecordNotFound)
}

func (user *User) FillUserByLinuxDOId() error {
	if user.LinuxDOId == "" {
		return errors.New("linux do id is empty")
	}
	err := DB.Where("linux_do_id = ?", user.LinuxDOId).First(user).Error
	return err
}

func RootUserExists() bool {
	var user User
	err := DB.Where("role = ?", common.RoleRootUser).First(&user).Error
	if err != nil {
		return false
	}
	return true
}
