package model

import (
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	WeComKFOriginCustomer   = 3
	WeComKFOriginEvent      = 4
	WeComKFOriginHumanReply = 5
	WeComKFOriginAgentReply = 6
)

type WeComKFMessage struct {
	ID               int64  `gorm:"primaryKey" json:"id"`
	MessageID        string `gorm:"size:128;uniqueIndex" json:"message_id"`
	AccountID        string `gorm:"size:128;index" json:"account_id"`
	CustomerID       string `gorm:"size:128;index" json:"customer_id,omitempty"`
	Origin           int    `gorm:"index" json:"origin"`
	SendTime         int64  `gorm:"index" json:"send_time"`
	ReceivedAt       int64  `json:"received_at"`
	Quarantined      bool   `json:"quarantined"`
	Payload          string `gorm:"type:text" json:"payload"`
	Processed        bool   `json:"processed"`
	ProcessAfter     int64  `json:"process_after"`
	ProcessError     string `gorm:"size:64" json:"process_error,omitempty"`
	MediaKey         string `gorm:"size:160" json:"-"`
	MediaType        string `gorm:"size:128" json:"media_type,omitempty"`
	MediaName        string `gorm:"size:255" json:"media_name,omitempty"`
	MediaSize        int64  `json:"media_size,omitempty"`
	HasMedia         bool   `json:"has_media"`
	MediaUnavailable bool   `json:"media_unavailable"`
}

type WeComKFInbox struct {
	AccountID      string `gorm:"size:128;primaryKey"`
	Cursor         string `gorm:"size:128"`
	Revision       int64
	Pending        bool
	CallbackToken  string `gorm:"size:128"`
	TokenExpiresAt int64
	NextAttempt    int64
	LastSync       int64
	Lease          string `gorm:"size:64"`
	LeaseUntil     int64
}

func NotifyWeComKF(account string, callbackToken string, callbackAt int64) error {
	row := WeComKFInbox{AccountID: account}
	if err := DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return err
	}
	updates := map[string]interface{}{"revision": gorm.Expr("revision + 1"), "pending": true}
	if callbackToken != "" && callbackAt > 0 {
		expires := callbackAt + 600
		updates["callback_token"] = gorm.Expr("CASE WHEN token_expires_at <= ? THEN ? ELSE callback_token END", expires, callbackToken)
		updates["token_expires_at"] = gorm.Expr("CASE WHEN token_expires_at <= ? THEN ? ELSE token_expires_at END", expires, expires)
	}
	// Notifications wake the inbox without cancelling rate-limit backoff or replacing a newer token.
	return DB.Model(&WeComKFInbox{}).Where("account_id = ?", account).Updates(updates).Error
}

func ClaimWeComKF(account, lease string) (*WeComKFInbox, error) {
	now := time.Now().Unix()
	if err := DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&WeComKFInbox{AccountID: account}).Error; err != nil {
		return nil, err
	}
	work := DB.Model(&WeComKFMessage{}).Select("account_id").Where("account_id = ? AND processed = ? AND process_after <= ? AND origin != ?", account, false, now, WeComKFOriginAgentReply)
	result := DB.Model(&WeComKFInbox{}).Where("account_id = ? AND lease_until < ? AND next_attempt <= ? AND (pending = ? OR last_sync < ? OR account_id IN (?))", account, now, now, true, now-300, work).Updates(map[string]interface{}{"lease": lease, "lease_until": now + 90})
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, nil
	}
	var row WeComKFInbox
	err := DB.Where("account_id = ? AND lease = ?", account, lease).First(&row).Error
	return &row, err
}

type WeComKFFailedSend struct {
	WeChatMsgID  string
	ProcessError string
}

func SaveWeComKFPage(row *WeComKFInbox, messages []WeComKFMessage, cursor string, complete bool, failedSends ...WeComKFFailedSend) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		now := time.Now().Unix()
		updates := map[string]interface{}{"cursor": cursor}
		if complete {
			updates["last_sync"] = now
		}
		result := tx.Model(&WeComKFInbox{}).Where("account_id = ? AND lease = ? AND lease_until > ?", row.AccountID, row.Lease, now).Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			// MySQL can report zero changed rows for a valid no-op update (e.g. same cursor & same second).
			// Re-verify the still-live lease before declaring lease loss.
			var matched int64
			if err := tx.Model(&WeComKFInbox{}).Where("account_id = ? AND lease = ? AND lease_until > ?", row.AccountID, row.Lease, now).Count(&matched).Error; err != nil {
				return err
			}
			if matched != 1 {
				return errors.New("lost inbox lease")
			}
		}
		if len(messages) > 0 {
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&messages).Error; err != nil {
				return err
			}
		}
		for _, failed := range failedSends {
			if failed.WeChatMsgID == "" {
				continue
			}
			if err := tx.Model(&WeComKFMessage{}).Where(
				"account_id = ? AND message_id = ? AND origin = ?",
				row.AccountID,
				"reply:"+failed.WeChatMsgID,
				WeComKFOriginAgentReply,
			).Updates(map[string]interface{}{
				"processed":     false,
				"process_error": failed.ProcessError,
			}).Error; err != nil {
				return err
			}
		}
		if complete {
			return tx.Model(&WeComKFInbox{}).Where("account_id = ? AND lease = ? AND revision = ?", row.AccountID, row.Lease, row.Revision).Updates(map[string]interface{}{"pending": false, "callback_token": "", "token_expires_at": 0}).Error
		}
		return nil
	})
}

func ReleaseWeComKF(row *WeComKFInbox) {
	DB.Model(&WeComKFInbox{}).Where("account_id = ? AND lease = ? AND lease_until > ?", row.AccountID, row.Lease, time.Now().Unix()).Updates(map[string]interface{}{"lease": "", "lease_until": 0})
}

func ListWeComKFMessages(account string, before int64) ([]WeComKFMessage, error) {
	messages := []WeComKFMessage{}
	q := DB.Where("account_id = ?", account).Order("id desc").Limit(50)
	if before > 0 {
		q = q.Where("id < ?", before)
	}
	err := q.Find(&messages).Error
	return messages, err
}

func BackoffWeComKF(row *WeComKFInbox) {
	DB.Model(&WeComKFInbox{}).Where("account_id = ? AND lease = ? AND lease_until > ?", row.AccountID, row.Lease, time.Now().Unix()).Update("next_attempt", time.Now().Unix()+120)
}

// Ascending IDs allow each consumer to maintain an independent durable cursor.
func ListWeComKFFeedback(account string, after int64) ([]WeComKFMessage, error) {
	messages := []WeComKFMessage{}
	err := DB.Where("account_id = ? AND id > ?", account, after).Order("id asc").Limit(50).Find(&messages).Error
	return messages, err
}

func PendingWeComKFMessages(account string) ([]WeComKFMessage, error) {
	rows := []WeComKFMessage{}
	err := DB.Where("account_id = ? AND processed = ? AND process_after <= ? AND origin != ?", account, false, time.Now().Unix(), WeComKFOriginAgentReply).Order("process_after asc, id asc").Limit(50).Find(&rows).Error
	return rows, err
}

func UpdateWeComKFWork(lease *WeComKFInbox, id int64, updates map[string]interface{}) error {
	held := DB.Model(&WeComKFInbox{}).Select("1").Where("account_id = ? AND lease = ? AND lease_until > ?", lease.AccountID, lease.Lease, time.Now().Unix())
	result := DB.Model(&WeComKFMessage{}).Where("account_id = ? AND id = ? AND EXISTS (?)", lease.AccountID, id, held).Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 1 {
		return nil
	}
	// MySQL can report zero changed rows for a valid no-op update. Check the still-live lease.
	held = DB.Model(&WeComKFInbox{}).Select("1").Where("account_id = ? AND lease = ? AND lease_until > ?", lease.AccountID, lease.Lease, time.Now().Unix())
	var matched int64
	if err := DB.Model(&WeComKFMessage{}).Where("account_id = ? AND id = ? AND EXISTS (?)", lease.AccountID, id, held).Count(&matched).Error; err != nil {
		return err
	}
	if matched != 1 {
		return errors.New("lost inbox lease")
	}
	return nil
}

func GetWeComKFMessage(account string, id int64) (*WeComKFMessage, error) {
	var row WeComKFMessage
	err := DB.Where("account_id = ? AND id = ?", account, id).First(&row).Error
	return &row, err
}

// ListRecentWeComKFConversationMessages returns recent customer, human-servicer, and
// agent-reply messages (excluding quarantined records) within the given send_time window,
// newest first. Service-layer grouping inspects agent ProcessError to distinguish
// delivered replies, in-flight/uncertain claims, and async msg_send_fail deliveries.
func ListRecentWeComKFConversationMessages(account string, sinceSendTime int64, limit int) ([]WeComKFMessage, error) {
	if limit <= 0 || limit > 2000 {
		limit = 2000
	}
	rows := []WeComKFMessage{}
	err := DB.Where(
		"account_id = ? AND quarantined = ? AND customer_id <> '' AND send_time >= ? AND origin IN (?, ?, ?)",
		account,
		false,
		sinceSendTime,
		WeComKFOriginCustomer,
		WeComKFOriginHumanReply,
		WeComKFOriginAgentReply,
	).Order("send_time desc, id desc").Limit(limit).Find(&rows).Error
	return rows, err
}

func GetLatestWeComKFCustomerMessage(account, customerID string, sinceSendTime int64) (*WeComKFMessage, error) {
	var row WeComKFMessage
	err := DB.Where(
		"account_id = ? AND customer_id = ? AND origin = ? AND quarantined = ? AND send_time >= ?",
		account,
		customerID,
		WeComKFOriginCustomer,
		false,
		sinceSendTime,
	).Order("send_time desc, id desc").First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// GetLatestWeComKFConversationMessageExcluding returns the latest effective conversation
// turn (excluding a specified claim message_id and asynchronously failed agent replies)
// for optimistic concurrency checks.
func GetLatestWeComKFConversationMessageExcluding(account, customerID, excludeMessageID string, sinceSendTime int64) (*WeComKFMessage, error) {
	var row WeComKFMessage
	q := DB.Where(
		"account_id = ? AND customer_id = ? AND quarantined = ? AND send_time >= ? AND (origin IN (?, ?) OR (origin = ? AND process_error NOT LIKE ?))",
		account,
		customerID,
		false,
		sinceSendTime,
		WeComKFOriginCustomer,
		WeComKFOriginHumanReply,
		WeComKFOriginAgentReply,
		"send_failed:%",
	)
	if excludeMessageID != "" {
		q = q.Where("message_id <> ?", excludeMessageID)
	}
	err := q.Order("send_time desc, id desc").First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func HasActiveWeComKFReplyInFlight(account, customerID, excludeMessageID string, sinceReceivedAt int64) (bool, error) {
	var count int64
	err := DB.Model(&WeComKFMessage{}).Where(
		"account_id = ? AND customer_id = ? AND origin = ? AND processed = ? AND message_id <> ? AND process_error LIKE ? AND received_at >= ?",
		account,
		customerID,
		WeComKFOriginAgentReply,
		false,
		excludeMessageID,
		"sending:%",
		sinceReceivedAt,
	).Limit(1).Count(&count).Error
	return count > 0, err
}

// ClaimWeComKFReply atomically reserves a deterministic MessageID before calling WeCom send_msg.
// Uses a per-attempt owner nonce and always reads back the stored row so ownership checks stay
// exact on MySQL with CLIENT_FOUND_ROWS enabled (matching ClaimImageSubmission).
func ClaimWeComKFReply(msg *WeComKFMessage) (*WeComKFMessage, bool, error) {
	claimMarker := "sending:" + common.GetUUID()
	msg.ProcessError = claimMarker
	if err := DB.Clauses(clause.OnConflict{DoNothing: true}).Create(msg).Error; err != nil {
		return nil, false, err
	}
	var stored WeComKFMessage
	if err := DB.Where("account_id = ? AND message_id = ?", msg.AccountID, msg.MessageID).First(&stored).Error; err != nil {
		return nil, false, err
	}
	*msg = stored
	if stored.ProcessError == claimMarker && !stored.Processed {
		return nil, true, nil
	}
	return &stored, false, nil
}

func CompleteWeComKFReply(account string, id int64, payload string, sendTime int64) error {
	return DB.Model(&WeComKFMessage{}).Where("account_id = ? AND id = ? AND origin = ?", account, id, WeComKFOriginAgentReply).Updates(map[string]interface{}{
		"processed":     true,
		"process_error": "",
		"payload":       payload,
		"send_time":     sendTime,
	}).Error
}

func MarkWeComKFReplyError(account string, id int64, processError string) error {
	return DB.Model(&WeComKFMessage{}).Where("account_id = ? AND id = ? AND origin = ?", account, id, WeComKFOriginAgentReply).Updates(map[string]interface{}{
		"processed":     false,
		"process_error": processError,
	}).Error
}

func DeleteWeComKFReplyClaim(account string, id int64) error {
	return DB.Where("account_id = ? AND id = ? AND origin = ? AND processed = ?", account, id, WeComKFOriginAgentReply, false).Delete(&WeComKFMessage{}).Error
}
