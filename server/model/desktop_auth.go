package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	DesktopAuthStatusPending   = "pending"
	DesktopAuthStatusApproved  = "approved"
	DesktopAuthStatusConsumed  = "consumed"
	DesktopAuthStatusDenied    = "denied"
	DesktopAuthStatusFailed    = "failed"
	DesktopAuthStatusCancelled = "cancelled"

	DesktopAuthBeefTVClientID = "beeftv-enterprise-v1"
)

var (
	ErrDesktopAuthExpired          = errors.New("desktop auth expired")
	ErrDesktopAuthAlreadyApproved  = errors.New("desktop auth already approved")
	ErrDesktopAuthNotPending       = errors.New("desktop auth not pending")
	ErrDesktopAuthNotApproved      = errors.New("desktop auth not approved")
	ErrDesktopAuthAlreadyFailed    = errors.New("desktop auth already failed")
	ErrDesktopAuthClientMismatch   = errors.New("desktop auth client mismatch")
	ErrDesktopAuthAlreadyConsumed  = errors.New("desktop auth already consumed")
	ErrDesktopAuthNotCancellable   = errors.New("desktop auth not cancellable")
	ErrDesktopAuthSlowDown         = errors.New("desktop auth slow down")
	ErrDesktopAuthConnectionDenied = errors.New("desktop auth connection denied")
)

type DesktopAuthDevice struct {
	Id             int            `json:"id"`
	DeviceCodeHash string         `json:"-" gorm:"type:char(64);uniqueIndex"`
	UserCode       string         `json:"user_code" gorm:"type:varchar(16);uniqueIndex"`
	ClientId       string         `json:"client_id" gorm:"type:varchar(64);index"`
	ClientVersion  string         `json:"client_version" gorm:"type:varchar(32)"`
	Hostname       string         `json:"hostname" gorm:"type:varchar(128)"`
	Scope          string         `json:"scope" gorm:"type:varchar(64)"`
	PreferredGroup string         `json:"preferred_group" gorm:"type:varchar(64)"`
	Market         string         `json:"market" gorm:"type:varchar(16);index"`
	EntryHost      string         `json:"entry_host" gorm:"type:varchar(255);default:''"`
	Status         string         `json:"status" gorm:"type:varchar(16);index"`
	UserId         int            `json:"user_id" gorm:"index"`
	TokenId        int            `json:"token_id" gorm:"index"`
	CreatedTime    int64          `json:"created_time" gorm:"bigint"`
	ExpiresTime    int64          `json:"expires_time" gorm:"bigint;index"`
	ApprovedTime   int64          `json:"approved_time" gorm:"bigint"`
	ConsumedTime   int64          `json:"consumed_time" gorm:"bigint"`
	DeniedTime     int64          `json:"denied_time" gorm:"bigint"`
	LastPolledTime int64          `json:"last_polled_time" gorm:"bigint"`
	TerminalReason string         `json:"terminal_reason" gorm:"type:varchar(64)"`
	TerminalTime   int64          `json:"terminal_time" gorm:"bigint"`
	DeletedAt      gorm.DeletedAt `gorm:"index"`
}

// Managed credentials are delivered only by the device or web authorization protocol.
// Include historical/revoked records so a general token UI cannot reveal or rename them.
func IsBeefTVManagedToken(tokenID, userID int) (bool, error) {
	if tokenID <= 0 || userID <= 0 || DB == nil {
		return false, nil
	}
	var count int64
	if err := DB.Unscoped().Model(&DesktopAuthDevice{}).
		Where("token_id = ? AND user_id = ? AND client_id = ?", tokenID, userID, DesktopAuthBeefTVClientID).
		Count(&count).Error; err != nil {
		return false, err
	}
	if count > 0 {
		return true, nil
	}
	if DB.Migrator().HasTable(&WebAuthCode{}) {
		var webCount int64
		if err := DB.Unscoped().Model(&WebAuthCode{}).
			Where("token_id = ? AND user_id = ?", tokenID, userID).
			Count(&webCount).Error; err != nil {
			return false, err
		}
		if webCount > 0 {
			return true, nil
		}
	}
	return false, nil
}

func GetBeefTVManagedTokenIDs(userID int, tokenIDs []int) (map[int]bool, error) {
	out := make(map[int]bool)
	if userID == 0 || len(tokenIDs) == 0 || DB == nil {
		return out, nil
	}
	var matched []int
	err := DB.Unscoped().Model(&DesktopAuthDevice{}).
		Where("user_id = ? AND client_id = ? AND token_id IN ?", userID, DesktopAuthBeefTVClientID, tokenIDs).
		Distinct("token_id").
		Pluck("token_id", &matched).Error
	if err != nil {
		return nil, err
	}
	for _, id := range matched {
		out[id] = true
	}
	if DB.Migrator().HasTable(&WebAuthCode{}) {
		var webMatched []int
		if err := DB.Unscoped().Model(&WebAuthCode{}).
			Where("user_id = ? AND token_id IN ?", userID, tokenIDs).
			Distinct("token_id").
			Pluck("token_id", &webMatched).Error; err != nil {
			return nil, err
		}
		for _, id := range webMatched {
			out[id] = true
		}
	}
	return out, nil
}

// ListBeefTVManagedTokenIDs returns BeefTV desktop-minted token IDs
// (including revoked/soft-deleted ones) for the same user and market so a
// reconnected desktop session can recover pre-migration tasks.
// When limit <= 0, all desktop token IDs for the user and market are returned.
func ListBeefTVManagedTokenIDs(userID int, market string, limit int) ([]int, error) {
	if userID <= 0 || DB == nil {
		return nil, nil
	}
	q := DB.Unscoped().Model(&DesktopAuthDevice{}).
		Where("user_id = ? AND client_id = ? AND token_id > 0", userID, DesktopAuthBeefTVClientID)
	if market != "" {
		q = q.Where("market = ?", market)
	}
	q = q.Order("id desc")
	if limit > 0 {
		q = q.Limit(limit)
	}
	var ids []int
	if err := q.Pluck("token_id", &ids).Error; err != nil {
		return nil, err
	}
	seen := make(map[int]struct{}, len(ids))
	out := make([]int, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

func HashDesktopDeviceCode(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

func IsRetryableDesktopAuthClient(clientId string) bool {
	return clientId == DesktopAuthBeefTVClientID
}

func CreateDesktopAuthDevice(device *DesktopAuthDevice) error {
	return DB.Create(device).Error
}

func GetDesktopAuthDeviceByCodeHash(hash string) (*DesktopAuthDevice, error) {
	device := DesktopAuthDevice{}
	err := DB.First(&device, "device_code_hash = ?", hash).Error
	return &device, err
}

func GetDesktopAuthDeviceByUserCode(userCode string) (*DesktopAuthDevice, error) {
	device := DesktopAuthDevice{}
	err := DB.First(&device, "user_code = ?", userCode).Error
	return &device, err
}

func IsConsumedDesktopAuthTokenForUser(tokenId int, userId int) (bool, error) {
	return isConsumedDesktopAuthToken(tokenId, userId, "")
}

func IsConsumedDesktopAuthTokenForClient(tokenId int, userId int, clientId string) (bool, error) {
	if clientId == "" {
		return false, nil
	}
	return isConsumedDesktopAuthToken(tokenId, userId, clientId)
}

func isConsumedDesktopAuthToken(tokenId int, userId int, clientId string) (bool, error) {
	if tokenId == 0 || userId == 0 {
		return false, nil
	}
	var count int64
	query := DB.Unscoped().Model(&DesktopAuthDevice{}).
		Where("token_id = ? AND user_id = ? AND status = ?", tokenId, userId, DesktopAuthStatusConsumed).
		Limit(1)
	if clientId != "" {
		query = query.Where("client_id = ?", clientId)
	}
	err := query.Count(&count).Error
	return count > 0, err
}

func GetDesktopAuthDeviceForConnection(tokenId int, userId int, clientId string, market string) (*DesktopAuthDevice, error) {
	if tokenId == 0 || userId == 0 || clientId == "" {
		return nil, ErrDesktopAuthConnectionDenied
	}
	device := DesktopAuthDevice{}
	query := DB.Unscoped().Where(
		"token_id = ? AND user_id = ? AND client_id = ? AND status IN ?",
		tokenId,
		userId,
		clientId,
		[]string{DesktopAuthStatusApproved, DesktopAuthStatusConsumed},
	)
	if market != "" {
		query = query.Where("market = ?", market)
	}
	err := query.Order("id desc").First(&device).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrDesktopAuthConnectionDenied
		}
		return nil, err
	}
	return &device, nil
}

func ApproveDesktopAuthDevice(userCode string, userId int, token *Token) (*DesktopAuthDevice, error) {
	device := DesktopAuthDevice{}
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&device, "user_code = ?", userCode).Error; err != nil {
			return err
		}
		if device.ExpiresTime < common.GetTimestamp() {
			return ErrDesktopAuthExpired
		}
		if device.Status == DesktopAuthStatusApproved {
			if device.UserId == userId {
				return nil
			}
			return ErrDesktopAuthAlreadyApproved
		}
		if device.Status != DesktopAuthStatusPending {
			return ErrDesktopAuthNotPending
		}
		if err := tx.Create(token).Error; err != nil {
			return err
		}
		device.Status = DesktopAuthStatusApproved
		device.UserId = userId
		device.TokenId = token.Id
		device.ApprovedTime = common.GetTimestamp()
		return tx.Save(&device).Error
	})
	return &device, err
}

func ConsumeDesktopAuthDevice(codeHash string) (*DesktopAuthDevice, error) {
	device := DesktopAuthDevice{}
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&device, "device_code_hash = ?", codeHash).Error; err != nil {
			return err
		}
		if device.ExpiresTime < common.GetTimestamp() {
			return ErrDesktopAuthExpired
		}
		if device.Status != DesktopAuthStatusApproved || device.TokenId == 0 {
			return ErrDesktopAuthNotApproved
		}
		device.Status = DesktopAuthStatusConsumed
		device.ConsumedTime = common.GetTimestamp()
		return tx.Save(&device).Error
	})
	return &device, err
}

func AcknowledgeDesktopAuthDevice(codeHash string, clientId string) (*DesktopAuthDevice, error) {
	device := DesktopAuthDevice{}
	promoted := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&device, "device_code_hash = ?", codeHash).Error; err != nil {
			return err
		}
		if device.ClientId != clientId {
			return ErrDesktopAuthClientMismatch
		}
		if !IsRetryableDesktopAuthClient(device.ClientId) {
			return ErrDesktopAuthNotApproved
		}
		if device.Status == DesktopAuthStatusConsumed {
			return nil
		}
		if device.ExpiresTime < common.GetTimestamp() {
			return ErrDesktopAuthExpired
		}
		if device.Status != DesktopAuthStatusApproved || device.TokenId == 0 {
			return ErrDesktopAuthNotApproved
		}
		device.Status = DesktopAuthStatusConsumed
		device.ConsumedTime = common.GetTimestamp()
		if err := tx.Model(&Token{}).Where("id = ?", device.TokenId).Update("expired_time", int64(-1)).Error; err != nil {
			return err
		}
		promoted = true
		return tx.Save(&device).Error
	})
	if err != nil {
		return &device, err
	}
	if promoted {
		refreshBeefTVTokenCache(device.TokenId)
	}
	return &device, nil
}

func CancelDesktopAuthDevice(codeHash string, clientId string) (*DesktopAuthDevice, error) {
	device := DesktopAuthDevice{}
	var tokenKey string
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&device, "device_code_hash = ?", codeHash).Error; err != nil {
			return err
		}
		if device.ClientId != clientId {
			return ErrDesktopAuthClientMismatch
		}
		if !IsRetryableDesktopAuthClient(device.ClientId) {
			return ErrDesktopAuthNotCancellable
		}
		if device.Status == DesktopAuthStatusCancelled {
			key, keyErr := desktopAuthTokenKeyByID(tx, device.TokenId)
			tokenKey = key
			return keyErr
		}
		if device.Status == DesktopAuthStatusConsumed {
			return ErrDesktopAuthAlreadyConsumed
		}
		if device.Status != DesktopAuthStatusPending && device.Status != DesktopAuthStatusApproved {
			return ErrDesktopAuthNotCancellable
		}
		key, delErr := deleteDesktopAuthMintedToken(tx, &device)
		if delErr != nil {
			return delErr
		}
		tokenKey = key
		now := common.GetTimestamp()
		device.Status = DesktopAuthStatusCancelled
		device.TerminalReason = "cancelled"
		device.TerminalTime = now
		return tx.Save(&device).Error
	})
	if err != nil {
		return &device, err
	}
	if err := invalidateDesktopAuthTokenCache(tokenKey); err != nil {
		return &device, err
	}
	return &device, nil
}

func TouchDesktopAuthPendingPoll(codeHash string, interval int64) error {
	if interval <= 0 {
		return nil
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		device := DesktopAuthDevice{}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&device, "device_code_hash = ?", codeHash).Error; err != nil {
			return err
		}
		if device.Status != DesktopAuthStatusPending {
			return nil
		}
		now := common.GetTimestamp()
		if device.LastPolledTime > 0 && now-device.LastPolledTime < interval {
			return ErrDesktopAuthSlowDown
		}
		return tx.Model(&device).Update("last_polled_time", now).Error
	})
}

func DenyDesktopAuthDevice(userCode string, userId int) (*DesktopAuthDevice, error) {
	device := DesktopAuthDevice{}
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&device, "user_code = ?", userCode).Error; err != nil {
			return err
		}
		if device.ExpiresTime < common.GetTimestamp() {
			return ErrDesktopAuthExpired
		}
		if device.Status != DesktopAuthStatusPending {
			return ErrDesktopAuthNotPending
		}
		device.Status = DesktopAuthStatusDenied
		device.UserId = userId
		device.DeniedTime = common.GetTimestamp()
		return tx.Save(&device).Error
	})
	return &device, err
}

func FailDesktopAuthDevice(userCode string, userId int, reason string) (*DesktopAuthDevice, error) {
	device := DesktopAuthDevice{}
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&device, "user_code = ?", userCode).Error; err != nil {
			return err
		}
		if device.ExpiresTime < common.GetTimestamp() {
			return ErrDesktopAuthExpired
		}
		if device.Status == DesktopAuthStatusFailed {
			if device.UserId == userId && device.TerminalReason == reason {
				return nil
			}
			return ErrDesktopAuthAlreadyFailed
		}
		if device.Status != DesktopAuthStatusPending {
			return ErrDesktopAuthNotPending
		}
		device.Status = DesktopAuthStatusFailed
		device.UserId = userId
		device.TerminalReason = reason
		device.TerminalTime = common.GetTimestamp()
		return tx.Save(&device).Error
	})
	return &device, err
}

func DeleteExpiredDesktopAuthDevices(now int64) error {
	var tokenKeys []string
	err := DB.Transaction(func(tx *gorm.DB) error {
		var devices []DesktopAuthDevice
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("expires_time < ? AND status != ?", now, DesktopAuthStatusConsumed).
			Find(&devices).Error; err != nil {
			return err
		}
		for i := range devices {
			fresh := DesktopAuthDevice{}
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&fresh, devices[i].Id).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					continue
				}
				return err
			}
			if fresh.Status == DesktopAuthStatusConsumed || fresh.ExpiresTime >= now {
				continue
			}
			if !IsRetryableDesktopAuthClient(fresh.ClientId) {
				continue
			}
			key, err := deleteDesktopAuthMintedToken(tx, &fresh)
			if err != nil {
				return err
			}
			if key != "" {
				tokenKeys = append(tokenKeys, key)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, key := range tokenKeys {
		if err := invalidateDesktopAuthTokenCache(key); err != nil {
			return err
		}
	}
	return DB.Where("expires_time < ? AND status != ?", now, DesktopAuthStatusConsumed).Delete(&DesktopAuthDevice{}).Error
}

func deleteDesktopAuthMintedToken(tx *gorm.DB, device *DesktopAuthDevice) (string, error) {
	if device == nil || device.TokenId == 0 {
		return "", nil
	}
	token := Token{}
	err := tx.Unscoped().Where("id = ?", device.TokenId).First(&token).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if token.DeletedAt.Valid {
		return token.Key, nil
	}
	if err := tx.Delete(&token).Error; err != nil {
		return "", err
	}
	return token.Key, nil
}

func desktopAuthTokenKeyByID(tx *gorm.DB, tokenId int) (string, error) {
	if tokenId == 0 {
		return "", nil
	}
	token := Token{}
	err := tx.Unscoped().Where("id = ?", tokenId).First(&token).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return token.Key, nil
}

func invalidateDesktopAuthTokenCache(tokenKey string) error {
	if tokenKey == "" || !common.RedisEnabled || common.RDB == nil {
		return nil
	}
	return cacheDeleteToken(tokenKey)
}

func lookupBeefTVDesktopAuthByTokenID(tokenId int) (*DesktopAuthDevice, error) {
	if tokenId == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	device := DesktopAuthDevice{}
	err := DB.Unscoped().Where("token_id = ? AND client_id = ?", tokenId, DesktopAuthBeefTVClientID).
		Order("id desc").First(&device).Error
	if err != nil {
		return nil, err
	}
	return &device, nil
}

// EnforceBeefTVMintedTokenLease is the auth-time fence for BeefTV keys.
// Generic Beefex and manual enterprise keys are unchanged (authoritative=false).
// Cache contents are not trusted: cancelled/revoked/unacked-expired sessions
// are denied even if a delayed cacheSetToken reinserted the hash.
func EnforceBeefTVMintedTokenLease(token *Token) (authoritative bool, err error) {
	if token == nil || token.Id == 0 || token.EffectiveSiteScope() != WalletMarketEnterprise {
		return false, nil
	}
	device, err := lookupBeefTVDesktopAuthByTokenID(token.Id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return true, err
	}
	now := common.GetTimestamp()
	switch device.Status {
	case DesktopAuthStatusConsumed:
		if common.RedisEnabled {
			live := new(Token)
			liveErr := DB.Where(quotedTokenKeyColumn()+" = ?", token.Key).First(live).Error
			if liveErr != nil {
				return true, ErrTokenInvalid
			}
			*token = *live
		}
		return true, nil
	case DesktopAuthStatusApproved:
		if device.ExpiresTime < now {
			return true, ErrTokenInvalid
		}
		if common.RedisEnabled {
			live := new(Token)
			liveErr := DB.Where(quotedTokenKeyColumn()+" = ?", token.Key).First(live).Error
			if liveErr != nil {
				return true, ErrTokenInvalid
			}
			*token = *live
		}
		return true, nil
	default:
		return true, ErrTokenInvalid
	}
}

// IsBeefTVDesktopManagedTokenID reports whether tokenID belongs to an active
// BeefTV desktop-auth device lease. Used by background retry/fallback paths
// that hold only a persisted token_id rather than a live TokenAuth request.
func IsBeefTVDesktopManagedTokenID(tokenID int) bool {
	if tokenID <= 0 || DB == nil {
		return false
	}
	device, err := lookupBeefTVDesktopAuthByTokenID(tokenID)
	if err != nil || device == nil {
		return false
	}
	switch device.Status {
	case DesktopAuthStatusConsumed:
		return true
	case DesktopAuthStatusApproved:
		return device.ExpiresTime >= common.GetTimestamp()
	default:
		return false
	}
}

func ReapExpiredUnackedDesktopAuth(device *DesktopAuthDevice) error {
	if device == nil || !IsRetryableDesktopAuthClient(device.ClientId) {
		return nil
	}
	if device.Status == DesktopAuthStatusConsumed {
		return nil
	}
	if device.ExpiresTime >= common.GetTimestamp() {
		return nil
	}
	var tokenKey string
	err := DB.Transaction(func(tx *gorm.DB) error {
		fresh := DesktopAuthDevice{}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&fresh, device.Id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if fresh.Status == DesktopAuthStatusConsumed || fresh.ExpiresTime >= common.GetTimestamp() {
			return nil
		}
		key, err := deleteDesktopAuthMintedToken(tx, &fresh)
		tokenKey = key
		return err
	})
	if err != nil {
		return err
	}
	return invalidateDesktopAuthTokenCache(tokenKey)
}

func refreshBeefTVTokenCache(tokenId int) {
	if tokenId == 0 || !common.RedisEnabled || common.RDB == nil {
		return
	}
	token := Token{}
	if err := DB.First(&token, tokenId).Error; err != nil {
		return
	}
	_ = cacheSetToken(token)
}
