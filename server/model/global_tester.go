package model

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const TesterUnit = 500000
const DefaultTesterInvite = "https://discord.gg/JkhrHE6RM"

type GlobalTesterClaim struct {
	UserID     int   `json:"user_id" gorm:"primaryKey;autoIncrement:false"`
	Baseline   int   `json:"-"`
	Granted    int   `json:"-"`
	Paused     bool  `json:"paused"`
	CreatedAt  int64 `json:"created_at"`
	OperatorID int   `json:"operator_id"`
}
type GlobalTesterGrant struct {
	ID         int   `json:"id"`
	UserID     int   `json:"user_id" gorm:"not null;uniqueIndex:idx_global_tester_tier,priority:1"`
	Tier       int   `json:"tier" gorm:"not null;uniqueIndex:idx_global_tester_tier,priority:2"`
	Quota      int   `json:"-"`
	CreatedAt  int64 `json:"created_at"`
	OperatorID int   `json:"operator_id"`
}
type GlobalTesterRecord struct {
	At     int    `json:"at"`
	Amount int    `json:"amount"`
	Time   string `json:"time"`
}
type GlobalTesterView struct {
	Enrolled  bool                 `json:"enrolled"`
	Enabled   bool                 `json:"enabled"`
	InviteURL string               `json:"invite_url"`
	Spent     float64              `json:"spent"`
	Granted   int                  `json:"granted"`
	Paused    bool                 `json:"paused"`
	Pending   bool                 `json:"pending"`
	Records   []GlobalTesterRecord `json:"records"`
}

// Historical thresholds remain available when reading existing grant records.
var testerThresholds = [...]int{0, 8, 25, 50}
var testerGrants = [...]int{10, 20, 30, 40}

func GlobalTesterConfig() (bool, string) {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	enabled, ok := common.OptionMap["GlobalTesterEnabled"]
	if !ok {
		enabled = "true"
	}
	invite, ok := common.OptionMap["GlobalTesterInviteURL"]
	if !ok {
		invite = DefaultTesterInvite
	}
	if ValidateTesterInvite(invite) != nil {
		invite = ""
	}
	return enabled == "true", invite
}
func ValidateTesterInvite(raw string) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("请输入有效的 HTTPS Discord 邀请链接")
	}
	host := strings.ToLower(u.Hostname())
	path := strings.Trim(u.Path, "/")
	if host == "discord.com" || host == "www.discord.com" {
		if !strings.HasPrefix(path, "invite/") {
			return errors.New("Discord 链接必须是邀请链接")
		}
		path = strings.TrimPrefix(path, "invite/")
	} else if host != "discord.gg" {
		return errors.New("仅支持 discord.gg 或 discord.com/invite 邀请链接")
	}
	if path == "" {
		return errors.New("邀请代码不能为空")
	}
	for _, c := range path {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return errors.New("无效的邀请代码")
		}
	}
	return nil
}

// A write on the global wallet serializes enrollment and all grants, including SQLite.
// Claim, wallet and receipt are committed together. No domestic wallet mutation occurs.
func ApplyGlobalTester(userID, operatorID int, action string) error {
	enabled, _ := GlobalTesterConfig()
	if !enabled && (action == "enroll" || action == "settle" || action == "resume") {
		return errors.New("海外内测额度活动已暂停")
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		var user User
		if err := tx.Select("id", "status").First(&user, userID).Error; err != nil {
			return err
		}
		if user.Status != common.UserStatusEnabled {
			return errors.New("用户已停用")
		}
		if err := ensureUserWalletWithDB(tx, userID, WalletMarketGlobal); err != nil {
			return err
		}
		if err := tx.Model(&UserWallet{}).Where("user_id = ? AND market = ?", userID, WalletMarketGlobal).Update("quota", gorm.Expr("quota + 0")).Error; err != nil {
			return err
		}
		var wallet UserWallet
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id = ? AND market = ?", userID, WalletMarketGlobal).First(&wallet).Error; err != nil {
			return err
		}
		if action == "enroll" {
			claim := GlobalTesterClaim{UserID: userID, Baseline: wallet.UsedQuota, CreatedAt: time.Now().Unix(), OperatorID: operatorID}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&claim).Error; err != nil {
				return err
			}
		}
		var claim GlobalTesterClaim
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&claim, userID).Error; err != nil {
			return err
		}
		switch action {
		case "pause":
			return tx.Model(&claim).Update("paused", true).Error
		case "resume":
			claim.Paused = false
		case "enroll", "settle":
		default:
			return errors.New("无效操作")
		}
		if claim.Paused {
			return nil
		}
		spent := wallet.UsedQuota - claim.Baseline
		delta := 0
		target := 0
		for i, at := range testerThresholds[:1] {
			target += testerGrants[i] * TesterUnit
			if spent < at*TesterUnit {
				continue
			}
			// The locked claim is the current committed snapshot on MySQL too.
			if claim.Granted >= target {
				continue
			}
			grant := GlobalTesterGrant{UserID: userID, Tier: i, Quota: testerGrants[i] * TesterUnit, CreatedAt: time.Now().Unix(), OperatorID: operatorID}
			if err := tx.Create(&grant).Error; err != nil {
				return err
			}
			delta += grant.Quota
		}
		if delta > 0 {
			if err := IncreaseUserQuotaForMarketWithDB(tx, userID, WalletMarketGlobal, delta); err != nil {
				return err
			}
		}
		return tx.Model(&claim).Updates(map[string]interface{}{"granted": claim.Granted + delta, "paused": claim.Paused}).Error
	})
	if err == nil {
		ResetWalletQuotaAlertIfRecovered(userID, WalletMarketGlobal)
	}
	return err
}
func GetGlobalTester(userID int) (GlobalTesterView, error) {
	enabled, invite := GlobalTesterConfig()
	v := GlobalTesterView{Enabled: enabled, InviteURL: invite, Records: []GlobalTesterRecord{}}
	var claim GlobalTesterClaim
	err := DB.First(&claim, userID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return v, nil
	}
	if err != nil {
		return v, err
	}
	wallet, err := GetUserWalletForMarket(userID, WalletMarketGlobal)
	if err != nil {
		return v, err
	}
	v.Enrolled = true
	v.Paused = claim.Paused
	v.Granted = claim.Granted / TesterUnit
	v.Spent = float64(max(0, wallet.UsedQuota-claim.Baseline)) / TesterUnit
	var grants []GlobalTesterGrant
	if err := DB.Where("user_id = ?", userID).Order("tier").Find(&grants).Error; err != nil {
		return v, err
	}
	target := 0
	for i, at := range testerThresholds[:1] {
		if v.Spent >= float64(at) {
			target += testerGrants[i]
		}
	}
	v.Pending = enabled && !v.Paused && target > v.Granted
	for _, g := range grants {
		if g.Tier < 0 || g.Tier >= len(testerThresholds) {
			return v, fmt.Errorf("invalid tester tier %d", g.Tier)
		}
		v.Records = append(v.Records, GlobalTesterRecord{At: testerThresholds[g.Tier], Amount: g.Quota / TesterUnit, Time: time.Unix(g.CreatedAt, 0).UTC().Format(time.RFC3339)})
	}
	return v, nil
}
