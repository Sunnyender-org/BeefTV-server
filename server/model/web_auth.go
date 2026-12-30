package model

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	WebAuthBeefTVClientID         = "beeftv-web"
	WebAuthTokenNamePrefix        = "beeftv-web:"
	WebAuthCodeTTLSeconds         = int64(120)
	WebAuthCodeChallengeS256      = "S256"
	WebAuthDefaultTokenTTLSeconds = int64(7 * 86400)
	WebAuthMinTokenTTLSeconds     = int64(3600)
	WebAuthMaxTokenTTLSeconds     = int64(30 * 86400)
	WebAuthMaxActiveTokensPerUser = 5
)

var (
	ErrWebAuthInvalidGrant       = errors.New("web auth invalid grant")
	ErrWebAuthCodeExpired        = errors.New("web auth code expired")
	ErrWebAuthCodeUsed           = errors.New("web auth code already used")
	ErrWebAuthMembershipRequired = errors.New("web auth membership required")
	ErrWebAuthUserDisabled       = errors.New("web auth user disabled")
	ErrWebAuthMaxTokensReached   = errors.New("max token count reached")
	ErrWebAuthTokenScopeMismatch = errors.New("web auth token scope mismatch")
)

type WebAuthCode struct {
	ID                  int    `json:"id" gorm:"primaryKey;autoIncrement"`
	CodeHash            string `json:"-" gorm:"type:char(64);uniqueIndex;not null"`
	ClientID            string `json:"client_id" gorm:"type:varchar(64);index;not null"`
	UserID              int    `json:"user_id" gorm:"index;not null"`
	RedirectURI         string `json:"redirect_uri" gorm:"type:varchar(512);not null"`
	CodeChallenge       string `json:"-" gorm:"type:varchar(128);not null"`
	CodeChallengeMethod string `json:"-" gorm:"type:varchar(16);not null;default:'S256'"`
	State               string `json:"state" gorm:"type:varchar(256);default:''"`
	Market              string `json:"market" gorm:"type:varchar(32);not null;default:''"`
	CreatedTime         int64  `json:"created_time" gorm:"bigint;not null;default:0"`
	ExpiresTime         int64  `json:"expires_time" gorm:"bigint;index;not null;default:0"`
	UsedTime            int64  `json:"used_time" gorm:"bigint;not null;default:0"`
	TokenID             int    `json:"token_id" gorm:"index;not null;default:0"`
}

func (WebAuthCode) TableName() string {
	return "beeftv_web_auth_codes"
}

func HashWebAuthCode(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

func CreateWebAuthCode(entry *WebAuthCode) error {
	if DB == nil {
		return errors.New("database is nil")
	}
	return DB.Create(entry).Error
}

func DeleteExpiredWebAuthCodes(now int64) error {
	if DB == nil {
		return nil
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	return DB.Where("expires_time < ? AND used_time = 0", now).Delete(&WebAuthCode{}).Error
}

func ExchangeWebAuthCode(
	ctx context.Context,
	codeHash string,
	clientID string,
	redirectURI string,
	expectedChallenge string,
	now int64,
	maxUserTokens int,
	buildToken func(userID int) (*Token, error),
) (*WebAuthCode, *Token, *User, error) {
	return ExchangeWebAuthCodeForMarket(ctx, codeHash, clientID, redirectURI, expectedChallenge, "", now, maxUserTokens, buildToken)
}

func ExchangeWebAuthCodeForMarket(
	ctx context.Context,
	codeHash string,
	clientID string,
	redirectURI string,
	expectedChallenge string,
	expectedMarket string,
	now int64,
	maxUserTokens int,
	buildToken func(userID int) (*Token, error),
) (*WebAuthCode, *Token, *User, error) {
	if DB == nil {
		return nil, nil, nil, errors.New("database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	var consumed WebAuthCode
	var mintedToken *Token
	var owner User
	var prunedKeys []string

	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row WebAuthCode
		if err := forUpdateTx(tx).Where("code_hash = ?", codeHash).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrWebAuthInvalidGrant
			}
			return err
		}
		if row.ClientID != clientID || row.RedirectURI != redirectURI || row.CodeChallengeMethod != WebAuthCodeChallengeS256 {
			return ErrWebAuthInvalidGrant
		}
		if expected := strings.TrimSpace(expectedMarket); expected != "" {
			rowMarket := strings.TrimSpace(row.Market)
			if rowMarket == "" {
				rowMarket = WalletMarketEnterprise
			}
			if rowMarket != expected {
				return ErrWebAuthInvalidGrant
			}
		}
		if row.UsedTime != 0 {
			return ErrWebAuthCodeUsed
		}
		if row.ExpiresTime < now {
			return ErrWebAuthCodeExpired
		}
		if subtle.ConstantTimeCompare([]byte(row.CodeChallenge), []byte(expectedChallenge)) != 1 {
			return ErrWebAuthInvalidGrant
		}

		res := tx.Model(&WebAuthCode{}).
			Where("code_hash = ? AND used_time = 0 AND expires_time >= ?", codeHash, now).
			Updates(map[string]any{"used_time": now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrWebAuthCodeUsed
		}

		if err := forUpdateTx(tx).First(&owner, row.UserID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrWebAuthInvalidGrant
			}
			return err
		}
		if owner.Status != common.UserStatusEnabled {
			return ErrWebAuthUserDisabled
		}

		allowed, _, err := HasUserWebEditionAccessWithDB(tx, row.UserID, now)
		if err != nil {
			return err
		}
		if !allowed {
			return ErrWebAuthMembershipRequired
		}

		tok, tokPrunedKeys, err := issueWebAuthTokenTx(tx, row.UserID, now, maxUserTokens, buildToken)
		if err != nil {
			return err
		}
		prunedKeys = append(prunedKeys, tokPrunedKeys...)
		if err := tx.Model(&WebAuthCode{}).Where("id = ?", row.ID).Update("token_id", tok.Id).Error; err != nil {
			return err
		}
		row.UsedTime = now
		row.TokenID = tok.Id
		consumed = row
		mintedToken = tok
		return nil
	})
	if err != nil {
		return nil, nil, nil, err
	}
	for _, key := range prunedKeys {
		invalidateTokenCacheAfterCommit(key)
	}
	return &consumed, mintedToken, &owner, nil
}

func issueWebAuthTokenTx(
	tx *gorm.DB,
	userID int,
	now int64,
	maxUserTokens int,
	buildToken func(userID int) (*Token, error),
) (*Token, []string, error) {
	var prunedKeys []string
	var webTokenIDs []int
	if err := tx.Model(&WebAuthCode{}).
		Where("user_id = ? AND token_id > 0", userID).
		Distinct("token_id").
		Pluck("token_id", &webTokenIDs).Error; err != nil {
		return nil, nil, err
	}
	if len(webTokenIDs) > 0 {
		var existingTokens []Token
		if err := tx.Where("user_id = ? AND id IN ?", userID, webTokenIDs).
			Order("created_time ASC, id ASC").
			Find(&existingTokens).Error; err != nil {
			return nil, nil, err
		}
		var deleteIDs []int
		activeTokens := make([]Token, 0, len(existingTokens))
		for _, t := range existingTokens {
			if (t.ExpiredTime != -1 && t.ExpiredTime <= now) || t.Status != common.TokenStatusEnabled {
				deleteIDs = append(deleteIDs, t.Id)
				if t.Key != "" {
					prunedKeys = append(prunedKeys, t.Key)
				}
				continue
			}
			activeTokens = append(activeTokens, t)
		}
		keepLimit := WebAuthMaxActiveTokensPerUser - 1
		if keepLimit < 0 {
			keepLimit = 0
		}
		if len(activeTokens) > keepLimit {
			excess := len(activeTokens) - keepLimit
			for i := 0; i < excess; i++ {
				deleteIDs = append(deleteIDs, activeTokens[i].Id)
				if activeTokens[i].Key != "" {
					prunedKeys = append(prunedKeys, activeTokens[i].Key)
				}
			}
		}
		if len(deleteIDs) > 0 {
			if err := tx.Where("user_id = ? AND id IN ?", userID, deleteIDs).Delete(&Token{}).Error; err != nil {
				return nil, nil, err
			}
		}
	}

	if maxUserTokens > 0 {
		var tokenCount int64
		if err := tx.Model(&Token{}).Where("user_id = ?", userID).Count(&tokenCount).Error; err != nil {
			return nil, nil, err
		}
		if int(tokenCount) >= maxUserTokens {
			return nil, nil, ErrWebAuthMaxTokensReached
		}
	}

	tok, err := buildToken(userID)
	if err != nil {
		return nil, nil, err
	}
	if err := tx.Create(tok).Error; err != nil {
		return nil, nil, err
	}
	return tok, prunedKeys, nil
}

// DirectIssueWebAuthToken mints a beeftv-web session token directly after
// verifying credentials (without requiring paid web entitlement so Free users
// can enter the read-only locked workspace shell with real account identity).
func DirectIssueWebAuthToken(
	ctx context.Context,
	clientID string,
	userID int,
	now int64,
	maxUserTokens int,
	buildToken func(userID int) (*Token, error),
) (*Token, *User, error) {
	if DB == nil {
		return nil, nil, errors.New("database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(clientID) != WebAuthBeefTVClientID || userID <= 0 {
		return nil, nil, ErrWebAuthInvalidGrant
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	rawGrant, err := common.GenerateRandomCharsKey(48)
	if err != nil {
		return nil, nil, err
	}

	var mintedToken *Token
	var owner User
	var prunedKeys []string

	err = DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := forUpdateTx(tx).First(&owner, userID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrWebAuthInvalidGrant
			}
			return err
		}
		if owner.Status != common.UserStatusEnabled {
			return ErrWebAuthUserDisabled
		}
		tok, tokPrunedKeys, err := issueWebAuthTokenTx(tx, userID, now, maxUserTokens, buildToken)
		if err != nil {
			return err
		}
		prunedKeys = append(prunedKeys, tokPrunedKeys...)
		provenance := &WebAuthCode{
			CodeHash:            HashWebAuthCode("direct:" + rawGrant),
			ClientID:            clientID,
			UserID:              userID,
			RedirectURI:         "direct-login",
			CodeChallenge:       "direct-login",
			CodeChallengeMethod: WebAuthCodeChallengeS256,
			State:               "direct-login",
			TokenID:             tok.Id,
			CreatedTime:         now,
			ExpiresTime:         now,
			UsedTime:            now,
		}
		if err := tx.Create(provenance).Error; err != nil {
			return err
		}
		mintedToken = tok
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	for _, key := range prunedKeys {
		invalidateTokenCacheAfterCommit(key)
	}
	return mintedToken, &owner, nil
}

func RevokeBeefTVWebToken(ctx context.Context, rawToken string, tokenID int, userID int) (bool, error) {
	return RevokeBeefTVWebTokenForMarket(ctx, rawToken, tokenID, userID, "")
}

func RevokeBeefTVWebTokenForMarket(ctx context.Context, rawToken string, tokenID int, userID int, expectedMarket string) (bool, error) {
	if DB == nil {
		return false, errors.New("database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	db := DB.WithContext(ctx)
	var token Token
	var err error
	trimmed := strings.TrimSpace(rawToken)
	if trimmed != "" {
		trimmed = strings.TrimPrefix(trimmed, "sk-")
		err = db.Where(quotedTokenKeyColumn()+" = ?", trimmed).First(&token).Error
	} else if tokenID > 0 {
		q := db.Where("id = ?", tokenID)
		if userID > 0 {
			q = q.Where("user_id = ?", userID)
		}
		err = q.First(&token).Error
	} else {
		return false, ErrWebAuthInvalidGrant
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	scope := token.EffectiveSiteScope()
	if token.Id <= 0 || (scope != WalletMarketEnterprise && scope != WalletMarketGlobal) {
		return false, ErrWebAuthTokenScopeMismatch
	}
	expected := strings.TrimSpace(expectedMarket)
	if expected != "" && scope != expected {
		return false, ErrWebAuthTokenScopeMismatch
	}
	var provenanceCount int64
	if err := db.Unscoped().Model(&WebAuthCode{}).
		Where("token_id = ? AND user_id = ?", token.Id, token.UserId).
		Count(&provenanceCount).Error; err != nil {
		return false, err
	}
	if provenanceCount == 0 {
		return false, ErrWebAuthTokenScopeMismatch
	}
	if err := token.Delete(); err != nil {
		return false, err
	}
	return true, nil
}

// HasWebAuthTokenForConnection reports whether tokenID was legitimately minted
// via Web OAuth exchange (beeftv-web) for userID.
func HasWebAuthTokenForConnection(tokenID int, userID int, clientID string) (bool, error) {
	if DB == nil || tokenID <= 0 || userID <= 0 || strings.TrimSpace(clientID) == "" {
		return false, nil
	}
	var count int64
	if err := DB.Unscoped().Model(&WebAuthCode{}).
		Where("token_id = ? AND user_id = ? AND client_id = ? AND used_time > 0", tokenID, userID, strings.TrimSpace(clientID)).
		Count(&count).Error; err != nil {
		if !DB.Migrator().HasTable(&WebAuthCode{}) {
			return false, nil
		}
		return false, err
	}
	return count > 0, nil
}

// IsBeefTVWebAuthTokenID reports whether tokenID belongs to a minted
// beeftv-web first-party Web Edition credential.
func IsBeefTVWebAuthTokenID(tokenID int) (bool, error) {
	if tokenID <= 0 || DB == nil {
		return false, nil
	}
	if !DB.Migrator().HasTable(&WebAuthCode{}) {
		return false, nil
	}
	var count int64
	if err := DB.Unscoped().Model(&WebAuthCode{}).
		Where("token_id = ? AND client_id = ? AND used_time > 0", tokenID, WebAuthBeefTVClientID).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}
