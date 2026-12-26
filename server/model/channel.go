package model

import (
	"crypto/sha256"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/types"

	"github.com/samber/lo"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Channel struct {
	Id                 int     `json:"id"`
	Type               int     `json:"type" gorm:"default:0"`
	Key                string  `json:"key" gorm:"not null"`
	OpenAIOrganization *string `json:"openai_organization"`
	TestModel          *string `json:"test_model"`
	Status             int     `json:"status" gorm:"default:1"`
	Name               string  `json:"name" gorm:"index"`
	Weight             *uint   `json:"weight" gorm:"default:0"`
	CreatedTime        int64   `json:"created_time" gorm:"bigint"`
	TestTime           int64   `json:"test_time" gorm:"bigint"`
	ResponseTime       int     `json:"response_time"` // in milliseconds
	BaseURL            *string `json:"base_url" gorm:"column:base_url;default:''"`
	Other              string  `json:"other"`
	Balance            float64 `json:"balance"` // in USD
	BalanceUpdatedTime int64   `json:"balance_updated_time" gorm:"bigint"`
	Models             string  `json:"models"`
	Group              string  `json:"group" gorm:"type:varchar(64);default:'default'"`
	UsedQuota          int64   `json:"used_quota" gorm:"bigint;default:0"`
	// UsedQuotaGlobal counts consumption billed through the global USD pricebook.
	// UsedQuota preserves historical domestic and pre-enterprise-split consumption.
	// Enterprise starts at zero on this rollout; historical counters are not rewritten.
	UsedQuotaEnterprise int64   `json:"used_quota_enterprise" gorm:"bigint;default:0"`
	UsedQuotaGlobal     int64   `json:"used_quota_global" gorm:"bigint;default:0"`
	ModelMapping        *string `json:"model_mapping" gorm:"type:text"`
	//MaxInputTokens     *int    `json:"max_input_tokens" gorm:"default:0"`
	StatusCodeMapping *string `json:"status_code_mapping" gorm:"type:varchar(1024);default:''"`
	Priority          *int64  `json:"priority" gorm:"bigint;default:0"`
	AutoBan           *int    `json:"auto_ban" gorm:"default:1"`
	OtherInfo         string  `json:"other_info"`
	Tag               *string `json:"tag" gorm:"index"`
	Setting           *string `json:"setting" gorm:"type:text"` // 渠道额外设置
	ParamOverride     *string `json:"param_override" gorm:"type:text"`
	HeaderOverride    *string `json:"header_override" gorm:"type:text"`
	Remark            *string `json:"remark" gorm:"type:varchar(255)" validate:"max=255"`
	// CooldownUntil is the unix-second timestamp until which this channel is
	// temporarily benched due to upstream rate limiting (e.g. "reached your limit"
	// / 429). The channel selector also checks the channel `Status` so the actual
	// status during cooldown is `ChannelStatusAutoDisabled`; this field only
	// records when the cooldown should auto-expire so a background reaper can
	// flip the status back to enabled.
	CooldownUntil int64 `json:"cooldown_until" gorm:"bigint;default:0;index"`

	// add after v0.8.5
	ChannelInfo ChannelInfo `json:"channel_info" gorm:"type:json"`

	OtherSettings string `json:"settings" gorm:"column:settings"` // 其他设置，存储azure版本等不需要检索的信息，详见dto.ChannelOtherSettings

	// cache info
	Keys []string `json:"-" gorm:"-"`
}

type ChannelInfo struct {
	IsMultiKey             bool                  `json:"is_multi_key"`                        // 是否多Key模式
	MultiKeySize           int                   `json:"multi_key_size"`                      // 多Key模式下的Key数量
	MultiKeyStatusList     map[int]int           `json:"multi_key_status_list"`               // key状态列表，key index -> status
	MultiKeyDisabledReason map[int]string        `json:"multi_key_disabled_reason,omitempty"` // key禁用原因列表，key index -> reason
	MultiKeyDisabledTime   map[int]int64         `json:"multi_key_disabled_time,omitempty"`   // key禁用时间列表，key index -> time
	MultiKeyPollingIndex   int                   `json:"multi_key_polling_index"`             // 多Key模式下轮询的key索引
	MultiKeyMode           constant.MultiKeyMode `json:"multi_key_mode"`
}

// Value implements driver.Valuer interface
func (c ChannelInfo) Value() (driver.Value, error) {
	return common.Marshal(&c)
}

// Scan implements sql.Scanner interface
func (c *ChannelInfo) Scan(value interface{}) error {
	bytesValue, _ := value.([]byte)
	return common.Unmarshal(bytesValue, c)
}

func (channel *Channel) GetKeys() []string {
	if channel.Key == "" {
		return []string{}
	}
	if len(channel.Keys) > 0 {
		return channel.Keys
	}
	trimmed := strings.TrimSpace(channel.Key)
	// If the key starts with '[', try to parse it as a JSON array (e.g., for Vertex AI scenarios)
	if strings.HasPrefix(trimmed, "[") {
		var arr []json.RawMessage
		if err := common.Unmarshal([]byte(trimmed), &arr); err == nil {
			res := make([]string, len(arr))
			for i, v := range arr {
				res[i] = string(v)
			}
			return res
		}
	}
	// Otherwise, fall back to splitting by newline
	keys := strings.Split(strings.Trim(channel.Key, "\n"), "\n")
	return keys
}

// KeyAt returns the credential that was selected at reservation. Dispatch must
// reuse this identity so polling sees the same upstream account; it does not
// rotate the channel's multi-key pointer.
func (channel *Channel) KeyAt(index int) (string, bool) {
	if channel == nil {
		return "", false
	}
	if !channel.ChannelInfo.IsMultiKey {
		if strings.TrimSpace(channel.Key) == "" {
			return "", false
		}
		return channel.Key, true
	}
	keys := channel.GetKeys()
	if index < 0 || index >= len(keys) {
		return "", false
	}
	if strings.TrimSpace(keys[index]) == "" {
		return "", false
	}
	return keys[index], true
}

// ChannelCredentialFingerprint returns a stable non-secret SHA-256 hex digest
// for matching a channel credential across multi-key reordering.
func ChannelCredentialFingerprint(key string) string {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(trimmed)))
}

// FindEnabledKeyByFingerprint locates the enabled multi-key credential matching
// fingerprint while respecting MultiKeyStatusList.
func (channel *Channel) FindEnabledKeyByFingerprint(fingerprint string) (string, int, bool) {
	if channel == nil || fingerprint == "" {
		return "", 0, false
	}
	statusList := channel.ChannelInfo.MultiKeyStatusList
	for idx, key := range channel.GetKeys() {
		if ChannelCredentialFingerprint(key) != fingerprint {
			continue
		}
		if statusList != nil {
			if status, exists := statusList[idx]; exists && status != common.ChannelStatusEnabled {
				return "", 0, false
			}
		}
		return key, idx, true
	}
	return "", 0, false
}

func (channel *Channel) GetNextEnabledKey() (string, int, *types.NewAPIError) {
	// If not in multi-key mode, return the original key string directly.
	if !channel.ChannelInfo.IsMultiKey {
		return channel.Key, 0, nil
	}

	// Obtain all keys (split by \n)
	keys := channel.GetKeys()
	if len(keys) == 0 {
		// No keys available, return error, should disable the channel
		return "", 0, types.NewError(errors.New("no keys available"), types.ErrorCodeChannelNoAvailableKey)
	}

	lock := GetChannelPollingLock(channel.Id)
	lock.Lock()
	defer lock.Unlock()

	statusList := channel.ChannelInfo.MultiKeyStatusList
	// helper to get key status, default to enabled when missing
	getStatus := func(idx int) int {
		if statusList == nil {
			return common.ChannelStatusEnabled
		}
		if status, ok := statusList[idx]; ok {
			return status
		}
		return common.ChannelStatusEnabled
	}

	// Collect indexes of enabled keys
	enabledIdx := make([]int, 0, len(keys))
	for i := range keys {
		if getStatus(i) == common.ChannelStatusEnabled {
			enabledIdx = append(enabledIdx, i)
		}
	}
	// If no specific status list or none enabled, return an explicit error so caller can
	// properly handle a channel with no available keys (e.g. mark channel disabled).
	// Returning the first key here caused requests to keep using an already-disabled key.
	if len(enabledIdx) == 0 {
		return "", 0, types.NewError(errors.New("no enabled keys"), types.ErrorCodeChannelNoAvailableKey)
	}

	switch channel.ChannelInfo.MultiKeyMode {
	case constant.MultiKeyModeRandom:
		// Randomly pick one enabled key
		selectedIdx := enabledIdx[common.GetRandomInt(len(enabledIdx))]
		return keys[selectedIdx], selectedIdx, nil
	case constant.MultiKeyModePolling:
		// Use channel-specific lock to ensure thread-safe polling

		channelInfo, err := CacheGetChannelInfo(channel.Id)
		if err != nil {
			return "", 0, types.NewError(err, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
		}
		//println("before polling index:", channel.ChannelInfo.MultiKeyPollingIndex)
		defer func() {
			if common.DebugEnabled {
				println(fmt.Sprintf("channel %d polling index: %d", channel.Id, channel.ChannelInfo.MultiKeyPollingIndex))
			}
			if !common.MemoryCacheEnabled {
				_ = channel.SaveChannelInfo()
			} else {
				// CacheUpdateChannel(channel)
			}
		}()
		// Start from the saved polling index and look for the next enabled key
		start := channelInfo.MultiKeyPollingIndex
		if start < 0 || start >= len(keys) {
			start = 0
		}
		for i := 0; i < len(keys); i++ {
			idx := (start + i) % len(keys)
			if getStatus(idx) == common.ChannelStatusEnabled {
				// update polling index for next call (point to the next position)
				channel.ChannelInfo.MultiKeyPollingIndex = (idx + 1) % len(keys)
				return keys[idx], idx, nil
			}
		}
		// Fallback – should not happen, but return first enabled key
		return keys[enabledIdx[0]], enabledIdx[0], nil
	default:
		// Unknown mode, default to first enabled key (or original key string)
		return keys[enabledIdx[0]], enabledIdx[0], nil
	}
}

func (channel *Channel) SaveChannelInfo() error {
	return DB.Model(channel).Update("channel_info", channel.ChannelInfo).Error
}

func (channel *Channel) GetModels() []string {
	if channel.Models == "" {
		return []string{}
	}
	return strings.Split(strings.Trim(channel.Models, ","), ",")
}

func (channel *Channel) GetGroups() []string {
	if channel.Group == "" {
		return []string{}
	}
	groups := strings.Split(strings.Trim(channel.Group, ","), ",")
	for i, group := range groups {
		groups[i] = strings.TrimSpace(group)
	}
	return groups
}

func (channel *Channel) GetOtherInfo() map[string]interface{} {
	otherInfo := make(map[string]interface{})
	if channel.OtherInfo != "" {
		err := common.Unmarshal([]byte(channel.OtherInfo), &otherInfo)
		if err != nil {
			common.SysLog(fmt.Sprintf("failed to unmarshal other info: channel_id=%d, tag=%s, name=%s, error=%v", channel.Id, channel.GetTag(), channel.Name, err))
		}
	}
	return otherInfo
}

func (channel *Channel) SetOtherInfo(otherInfo map[string]interface{}) {
	otherInfoBytes, err := common.Marshal(otherInfo)
	if err != nil {
		common.SysLog(fmt.Sprintf("failed to marshal other info: channel_id=%d, tag=%s, name=%s, error=%v", channel.Id, channel.GetTag(), channel.Name, err))
		return
	}
	channel.OtherInfo = string(otherInfoBytes)
}

func (channel *Channel) GetTag() string {
	if channel.Tag == nil {
		return ""
	}
	return *channel.Tag
}

func (channel *Channel) SetTag(tag string) {
	channel.Tag = &tag
}

func (channel *Channel) GetAutoBan() bool {
	if channel.AutoBan == nil {
		return false
	}
	return *channel.AutoBan == 1
}

func (channel *Channel) Save() error {
	return DB.Save(channel).Error
}

func (channel *Channel) SaveWithoutKey() error {
	if channel.Id == 0 {
		return errors.New("channel ID is 0")
	}
	return DB.Omit("key").Save(channel).Error
}

func GetAllChannels(startIdx int, num int, selectAll bool, idSort bool) ([]*Channel, error) {
	var channels []*Channel
	var err error
	order := "priority desc"
	if idSort {
		order = "id desc"
	}
	if selectAll {
		err = DB.Order(order).Find(&channels).Error
	} else {
		err = DB.Order(order).Limit(num).Offset(startIdx).Omit("key").Find(&channels).Error
	}
	return channels, err
}

func GetChannelsByTag(tag string, idSort bool, selectAll bool) ([]*Channel, error) {
	var channels []*Channel
	order := "priority desc"
	if idSort {
		order = "id desc"
	}
	query := DB.Where("tag = ?", tag).Order(order)
	if !selectAll {
		query = query.Omit("key")
	}
	err := query.Find(&channels).Error
	return channels, err
}

func SearchChannels(keyword string, group string, model string, idSort bool) ([]*Channel, error) {
	var channels []*Channel
	modelsCol := "`models`"

	// 如果是 PostgreSQL，使用双引号
	if common.UsingPostgreSQL {
		modelsCol = `"models"`
	}

	baseURLCol := "`base_url`"
	// 如果是 PostgreSQL，使用双引号
	if common.UsingPostgreSQL {
		baseURLCol = `"base_url"`
	}

	order := "priority desc"
	if idSort {
		order = "id desc"
	}

	// 构造基础查询
	baseQuery := DB.Model(&Channel{}).Omit("key")

	// 构造WHERE子句
	var whereClause string
	var args []interface{}
	if group != "" && group != "null" {
		var groupCondition string
		if common.UsingMySQL {
			groupCondition = `CONCAT(',', ` + commonGroupCol + `, ',') LIKE ?`
		} else {
			// sqlite, PostgreSQL
			groupCondition = `(',' || ` + commonGroupCol + ` || ',') LIKE ?`
		}
		whereClause = "(id = ? OR name LIKE ? OR " + commonKeyCol + " = ? OR " + baseURLCol + " LIKE ?) AND " + modelsCol + ` LIKE ? AND ` + groupCondition
		args = append(args, common.String2Int(keyword), "%"+keyword+"%", keyword, "%"+keyword+"%", "%"+model+"%", "%,"+group+",%")
	} else {
		whereClause = "(id = ? OR name LIKE ? OR " + commonKeyCol + " = ? OR " + baseURLCol + " LIKE ?) AND " + modelsCol + " LIKE ?"
		args = append(args, common.String2Int(keyword), "%"+keyword+"%", keyword, "%"+keyword+"%", "%"+model+"%")
	}

	// 执行查询
	err := baseQuery.Where(whereClause, args...).Order(order).Find(&channels).Error
	if err != nil {
		return nil, err
	}
	return channels, nil
}

func GetChannelById(id int, selectAll bool) (*Channel, error) {
	channel := &Channel{Id: id}
	var err error = nil
	if selectAll {
		err = DB.First(channel, "id = ?", id).Error
	} else {
		err = DB.Omit("key").First(channel, "id = ?", id).Error
	}
	if err != nil {
		return nil, err
	}
	if channel == nil {
		return nil, errors.New("channel not found")
	}
	return channel, nil
}

func BatchInsertChannels(channels []Channel) error {
	if len(channels) == 0 {
		return nil
	}
	tx := DB.Begin()
	if tx.Error != nil {
		return tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	for _, chunk := range lo.Chunk(channels, 50) {
		if err := tx.Create(&chunk).Error; err != nil {
			tx.Rollback()
			return err
		}
		for _, channel_ := range chunk {
			if err := channel_.AddAbilities(tx); err != nil {
				tx.Rollback()
				return err
			}
		}
	}
	return tx.Commit().Error
}

func BatchDeleteChannels(ids []int) error {
	if len(ids) == 0 {
		return nil
	}
	// 使用事务 分批删除channel表和abilities表
	tx := DB.Begin()
	if tx.Error != nil {
		return tx.Error
	}
	for _, chunk := range lo.Chunk(ids, 200) {
		if err := tx.Where("id in (?)", chunk).Delete(&Channel{}).Error; err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Where("channel_id in (?)", chunk).Delete(&Ability{}).Error; err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit().Error
}

func (channel *Channel) GetPriority() int64 {
	if channel.Priority == nil {
		return 0
	}
	return *channel.Priority
}

func (channel *Channel) GetWeight() int {
	if channel.Weight == nil {
		return 0
	}
	return int(*channel.Weight)
}

func (channel *Channel) GetBaseURL() string {
	if channel.BaseURL == nil {
		return ""
	}
	url := *channel.BaseURL
	if url == "" {
		url = constant.ChannelBaseURLs[channel.Type]
	}
	return url
}

func (channel *Channel) GetModelMapping() string {
	if channel.ModelMapping == nil {
		return ""
	}
	return *channel.ModelMapping
}

func (channel *Channel) GetStatusCodeMapping() string {
	if channel.StatusCodeMapping == nil {
		return ""
	}
	return *channel.StatusCodeMapping
}

func (channel *Channel) Insert() error {
	var err error
	err = DB.Create(channel).Error
	if err != nil {
		return err
	}
	err = channel.AddAbilities(nil)
	return err
}

func (channel *Channel) Update() error {
	// If this is a multi-key channel, recalculate MultiKeySize based on the current key list to avoid inconsistency after editing keys
	if channel.ChannelInfo.IsMultiKey {
		var keyStr string
		if channel.Key != "" {
			keyStr = channel.Key
		} else {
			// If key is not provided, read the existing key from the database
			if existing, err := GetChannelById(channel.Id, true); err == nil {
				keyStr = existing.Key
			}
		}
		// Parse the key list (supports newline separation or JSON array)
		keys := []string{}
		if keyStr != "" {
			trimmed := strings.TrimSpace(keyStr)
			if strings.HasPrefix(trimmed, "[") {
				var arr []json.RawMessage
				if err := common.Unmarshal([]byte(trimmed), &arr); err == nil {
					keys = make([]string, len(arr))
					for i, v := range arr {
						keys[i] = string(v)
					}
				}
			}
			if len(keys) == 0 { // fallback to newline split
				keys = strings.Split(strings.Trim(keyStr, "\n"), "\n")
			}
		}
		channel.ChannelInfo.MultiKeySize = len(keys)
		// Clean up status data that exceeds the new key count to prevent index out of range
		if channel.ChannelInfo.MultiKeyStatusList != nil {
			for idx := range channel.ChannelInfo.MultiKeyStatusList {
				if idx >= channel.ChannelInfo.MultiKeySize {
					delete(channel.ChannelInfo.MultiKeyStatusList, idx)
				}
			}
		}
	}
	err := DB.Model(channel).Updates(channel).Error
	if err != nil {
		return err
	}
	DB.Model(channel).First(channel, "id = ?", channel.Id)
	err = channel.UpdateAbilities(nil)
	return err
}

func (channel *Channel) UpdateResponseTime(responseTime int64) {
	err := DB.Model(channel).Select("response_time", "test_time").Updates(Channel{
		TestTime:     common.GetTimestamp(),
		ResponseTime: int(responseTime),
	}).Error
	if err != nil {
		common.SysLog(fmt.Sprintf("failed to update response time: channel_id=%d, error=%v", channel.Id, err))
	}
}

func (channel *Channel) UpdateTestResult(responseTime int64, success bool, reason string) {
	updates := map[string]interface{}{
		"test_time":     common.GetTimestamp(),
		"response_time": int(responseTime),
	}

	otherInfo := channel.GetOtherInfo()
	otherInfo["last_test_success"] = success
	otherInfo["last_test_time"] = common.GetTimestamp()
	if success {
		delete(otherInfo, "last_test_reason")
	} else {
		otherInfo["last_test_reason"] = reason
	}
	channel.SetOtherInfo(otherInfo)
	updates["other_info"] = channel.OtherInfo

	err := DB.Model(channel).Updates(updates).Error
	if err != nil {
		common.SysLog(fmt.Sprintf("failed to update test result: channel_id=%d, error=%v", channel.Id, err))
	}
}

func (channel *Channel) UpdateBalance(balance float64) {
	err := DB.Model(channel).Select("balance_updated_time", "balance").Updates(Channel{
		BalanceUpdatedTime: common.GetTimestamp(),
		Balance:            balance,
	}).Error
	if err != nil {
		common.SysLog(fmt.Sprintf("failed to update balance: channel_id=%d, error=%v", channel.Id, err))
	}
}

func (channel *Channel) Delete() error {
	var err error
	err = DB.Delete(channel).Error
	if err != nil {
		return err
	}
	err = channel.DeleteAbilities()
	return err
}

var channelStatusLock sync.Mutex

// channelPollingLocks stores locks for each channel.id to ensure thread-safe polling
var channelPollingLocks sync.Map

// GetChannelPollingLock returns or creates a mutex for the given channel ID
func GetChannelPollingLock(channelId int) *sync.Mutex {
	if lock, exists := channelPollingLocks.Load(channelId); exists {
		return lock.(*sync.Mutex)
	}
	// Create new lock for this channel
	newLock := &sync.Mutex{}
	actual, _ := channelPollingLocks.LoadOrStore(channelId, newLock)
	return actual.(*sync.Mutex)
}

// CleanupChannelPollingLocks removes locks for channels that no longer exist
// This is optional and can be called periodically to prevent memory leaks
func CleanupChannelPollingLocks() {
	var activeChannelIds []int
	DB.Model(&Channel{}).Pluck("id", &activeChannelIds)

	activeChannelSet := make(map[int]bool)
	for _, id := range activeChannelIds {
		activeChannelSet[id] = true
	}

	channelPollingLocks.Range(func(key, value interface{}) bool {
		channelId := key.(int)
		if !activeChannelSet[channelId] {
			channelPollingLocks.Delete(channelId)
		}
		return true
	})
}

func handlerMultiKeyUpdate(channel *Channel, usingKey string, status int, reason string) {
	handlerMultiKeyUpdateAtIndex(channel, usingKey, nil, status, reason)
}

func handlerMultiKeyUpdateAtIndex(channel *Channel, usingKey string, exactIndex *int, status int, reason string) {
	keys := channel.GetKeys()
	if len(keys) == 0 {
		channel.Status = status
	} else {
		keyIndex := -1
		if exactIndex != nil {
			if *exactIndex >= 0 && *exactIndex < len(keys) {
				keyIndex = *exactIndex
			}
		} else {
			for i, key := range keys {
				if key == usingKey {
					keyIndex = i
					break
				}
			}
		}
		if keyIndex < 0 {
			return
		}
		if channel.ChannelInfo.MultiKeyStatusList == nil {
			channel.ChannelInfo.MultiKeyStatusList = make(map[int]int)
		}
		for savedIndex := range channel.ChannelInfo.MultiKeyStatusList {
			if savedIndex < 0 || savedIndex >= len(keys) {
				delete(channel.ChannelInfo.MultiKeyStatusList, savedIndex)
				delete(channel.ChannelInfo.MultiKeyDisabledReason, savedIndex)
				delete(channel.ChannelInfo.MultiKeyDisabledTime, savedIndex)
			}
		}
		if status == common.ChannelStatusEnabled {
			delete(channel.ChannelInfo.MultiKeyStatusList, keyIndex)
		} else {
			channel.ChannelInfo.MultiKeyStatusList[keyIndex] = status
			if channel.ChannelInfo.MultiKeyDisabledReason == nil {
				channel.ChannelInfo.MultiKeyDisabledReason = make(map[int]string)
			}
			if channel.ChannelInfo.MultiKeyDisabledTime == nil {
				channel.ChannelInfo.MultiKeyDisabledTime = make(map[int]int64)
			}
			channel.ChannelInfo.MultiKeyDisabledReason[keyIndex] = reason
			channel.ChannelInfo.MultiKeyDisabledTime[keyIndex] = common.GetTimestamp()
		}
		allDisabled := true
		for index := range keys {
			keyStatus := common.ChannelStatusEnabled
			if saved, ok := channel.ChannelInfo.MultiKeyStatusList[index]; ok {
				keyStatus = saved
			}
			if keyStatus == common.ChannelStatusEnabled {
				allDisabled = false
				break
			}
		}
		if allDisabled {
			channel.Status = common.ChannelStatusAutoDisabled
			info := channel.GetOtherInfo()
			info["status_reason"] = "All keys are disabled"
			info["status_time"] = common.GetTimestamp()
			channel.SetOtherInfo(info)
		}
	}
}

func UpdateChannelStatus(channelId int, usingKey string, status int, reason string) bool {
	return updateChannelStatus(channelId, usingKey, nil, status, reason)
}

// UpdateChannelStatusByKeyIndex updates the exact multi-key entry selected by
// a server-owned attempt. It avoids ambiguous string lookup when a channel has
// duplicate raw key values.
func UpdateChannelStatusByKeyIndex(channelId int, keyIndex int, status int, reason string) bool {
	if channelId <= 0 || keyIndex < 0 || DB == nil {
		return false
	}
	// Serialize same-process readers/writers (including GetNextEnabledKey),
	// while the row lock below covers other processes. SQLite ignores FOR
	// UPDATE but its write conflict aborts the transaction; the bounded retry
	// then re-reads the winning ChannelInfo instead of overwriting it.
	pollingLock := GetChannelPollingLock(channelId)
	pollingLock.Lock()
	defer pollingLock.Unlock()

	var committed Channel
	beforeStatus := 0
	hasEnabledKey := false
	var transactionErr error
	for attempt := 0; attempt < 5; attempt++ {
		transactionErr = DB.Transaction(func(tx *gorm.DB) error {
			var channel Channel
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", channelId).First(&channel).Error; err != nil {
				return err
			}
			keys := channel.GetKeys()
			if !channel.ChannelInfo.IsMultiKey || keyIndex >= len(keys) {
				return errors.New("invalid multi-key channel index")
			}
			beforeStatus = channel.Status
			handlerMultiKeyUpdateAtIndex(&channel, "", &keyIndex, status, reason)

			hasEnabledKey = false
			for index := range keys {
				keyStatus := common.ChannelStatusEnabled
				if channel.ChannelInfo.MultiKeyStatusList != nil {
					if saved, ok := channel.ChannelInfo.MultiKeyStatusList[index]; ok {
						keyStatus = saved
					}
				}
				if keyStatus == common.ChannelStatusEnabled {
					hasEnabledKey = true
					break
				}
			}
			if !hasEnabledKey {
				channel.Status = common.ChannelStatusAutoDisabled
				channel.CooldownUntil = 0
			} else if status == common.ChannelStatusEnabled && channel.Status == common.ChannelStatusAutoDisabled && channel.CooldownUntil == 0 {
				// Re-enabling any key revives a channel that was permanently disabled
				// solely because all of its keys were disabled.
				channel.Status = common.ChannelStatusEnabled
			}

			result := tx.Model(&Channel{}).Where("id = ?", channelId).Updates(map[string]interface{}{
				"channel_info":   channel.ChannelInfo,
				"status":         channel.Status,
				"cooldown_until": channel.CooldownUntil,
				"other_info":     channel.OtherInfo,
			})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return errors.New("multi-key channel status update lost")
			}
			committed = channel
			return nil
		})
		if transactionErr == nil {
			break
		}
		if !isRetryableChannelStatusTransactionError(transactionErr) {
			return false
		}
		time.Sleep(time.Duration(attempt+1) * 5 * time.Millisecond)
	}
	if transactionErr != nil {
		common.SysLog(fmt.Sprintf("failed to update multi-key channel status: channel_id=%d, index=%d, error=%v", channelId, keyIndex, transactionErr))
		return false
	}

	if common.MemoryCacheEnabled {
		channelSyncLock.Lock()
		if cached := channelsIDM[channelId]; cached != nil {
			cached.ChannelInfo = committed.ChannelInfo
			cached.Status = committed.Status
			cached.CooldownUntil = committed.CooldownUntil
			cached.OtherInfo = committed.OtherInfo
		}
		channelSyncLock.Unlock()
		if beforeStatus != committed.Status {
			CacheUpdateChannelStatus(channelId, committed.Status)
		}
	}
	if beforeStatus != committed.Status || !hasEnabledKey {
		if err := UpdateAbilityStatus(channelId, committed.Status == common.ChannelStatusEnabled); err != nil {
			common.SysLog(fmt.Sprintf("failed to update ability status: channel_id=%d, error=%v", channelId, err))
		}
	}
	return true
}

func isRetryableChannelStatusTransactionError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "database is locked") ||
		strings.Contains(message, "database table is locked") ||
		strings.Contains(message, "deadlock") ||
		strings.Contains(message, "serialization") ||
		strings.Contains(message, "lock wait timeout")
}

func updateChannelStatus(channelId int, usingKey string, exactIndex *int, status int, reason string) bool {
	if status == common.ChannelStatusEnabled {
		channel, err := GetChannelById(channelId, false)
		if err != nil || channel.Type == constant.ChannelTypeSIWC {
			return false
		}
	}
	if common.MemoryCacheEnabled {
		channelStatusLock.Lock()
		defer channelStatusLock.Unlock()

		channelCache, _ := CacheGetChannel(channelId)
		if channelCache == nil {
			return false
		}
		if channelCache.ChannelInfo.IsMultiKey {
			// Use per-channel lock to prevent concurrent map read/write with GetNextEnabledKey
			pollingLock := GetChannelPollingLock(channelId)
			pollingLock.Lock()
			// 如果是多Key模式，更新缓存中的状态
			handlerMultiKeyUpdateAtIndex(channelCache, usingKey, exactIndex, status, reason)
			pollingLock.Unlock()
			//CacheUpdateChannel(channelCache)
			//return true
		} else {
			// 如果缓存渠道存在，且状态已是目标状态，直接返回
			if channelCache.Status == status {
				return false
			}
			CacheUpdateChannelStatus(channelId, status)
		}
	}

	shouldUpdateAbilities := false
	defer func() {
		if shouldUpdateAbilities {
			err := UpdateAbilityStatus(channelId, status == common.ChannelStatusEnabled)
			if err != nil {
				common.SysLog(fmt.Sprintf("failed to update ability status: channel_id=%d, error=%v", channelId, err))
			}
		}
	}()
	channel, err := GetChannelById(channelId, true)
	if err != nil {
		return false
	} else {
		if !channel.ChannelInfo.IsMultiKey && channel.Status == status {
			return false
		}

		if channel.ChannelInfo.IsMultiKey {
			beforeStatus := channel.Status
			// Protect map writes with the same per-channel lock used by readers
			pollingLock := GetChannelPollingLock(channelId)
			pollingLock.Lock()
			handlerMultiKeyUpdateAtIndex(channel, usingKey, exactIndex, status, reason)
			pollingLock.Unlock()
			if beforeStatus != channel.Status {
				shouldUpdateAbilities = true
			}
		} else {
			info := channel.GetOtherInfo()
			info["status_reason"] = reason
			info["status_time"] = common.GetTimestamp()
			channel.SetOtherInfo(info)
			channel.Status = status
			if status == common.ChannelStatusEnabled {
				channel.CooldownUntil = 0
			}
			shouldUpdateAbilities = true
		}
		err = channel.SaveWithoutKey()
		if err != nil {
			common.SysLog(fmt.Sprintf("failed to update channel status: channel_id=%d, status=%d, error=%v", channel.Id, status, err))
			return false
		}
	}
	return true
}

func EnableChannelByTag(tag string) error {
	err := DB.Model(&Channel{}).Where("tag = ? AND type <> ?", tag, constant.ChannelTypeSIWC).Update("status", common.ChannelStatusEnabled).Error
	if err != nil {
		return err
	}
	err = UpdateAbilityStatusByTag(tag, true)
	return err
}

func EnableChannelsAndAbilitiesByTag(tag string) error {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return errors.New("channel tag is required")
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&Channel{}).Where("tag = ? AND type <> ?", tag, constant.ChannelTypeSIWC).Updates(map[string]any{
			"status":         common.ChannelStatusEnabled,
			"cooldown_until": 0,
		}).Error; err != nil {
			return err
		}
		return tx.Model(&Ability{}).Where("tag = ?", tag).Update("enabled", true).Error
	})
	if err == nil {
		InitChannelCache()
	}
	return err
}

func DisableChannelByTag(tag string) error {
	err := DB.Model(&Channel{}).Where("tag = ?", tag).Update("status", common.ChannelStatusManuallyDisabled).Error
	if err != nil {
		return err
	}
	err = UpdateAbilityStatusByTag(tag, false)
	return err
}

func EditChannelByTag(tag string, newTag *string, modelMapping *string, models *string, group *string, priority *int64, weight *uint, paramOverride *string, headerOverride *string) error {
	updateData := Channel{}
	shouldReCreateAbilities := false
	updatedTag := tag
	// 如果 newTag 不为空且不等于 tag，则更新 tag
	if newTag != nil && *newTag != tag {
		updateData.Tag = newTag
		updatedTag = *newTag
	}
	if modelMapping != nil && *modelMapping != "" {
		updateData.ModelMapping = modelMapping
	}
	if models != nil && *models != "" {
		shouldReCreateAbilities = true
		updateData.Models = *models
	}
	if group != nil && *group != "" {
		shouldReCreateAbilities = true
		updateData.Group = *group
	}
	if priority != nil {
		updateData.Priority = priority
	}
	if weight != nil {
		updateData.Weight = weight
	}
	if paramOverride != nil {
		updateData.ParamOverride = paramOverride
	}
	if headerOverride != nil {
		updateData.HeaderOverride = headerOverride
	}

	err := DB.Model(&Channel{}).Where("tag = ?", tag).Updates(updateData).Error
	if err != nil {
		return err
	}
	if shouldReCreateAbilities {
		channels, err := GetChannelsByTag(updatedTag, false, false)
		if err == nil {
			for _, channel := range channels {
				err = channel.UpdateAbilities(nil)
				if err != nil {
					common.SysLog(fmt.Sprintf("failed to update abilities: channel_id=%d, tag=%s, error=%v", channel.Id, channel.GetTag(), err))
				}
			}
		}
	} else {
		err := UpdateAbilityByTag(tag, newTag, priority, weight)
		if err != nil {
			return err
		}
	}
	return nil
}

// UpdateChannelUsedQuota accumulates a settled charge on the channel counter
// that matches the wallet market it was billed in, so USD (global pricebook)
// and CNY (domestic) consumption never share one number.
func UpdateChannelUsedQuota(id int, market string, quota int) {
	batchType, column := channelUsedQuotaColumn(market)
	if common.BatchUpdateEnabled {
		addNewRecord(batchType, id, quota)
		return
	}
	updateChannelUsedQuotaColumn(id, column, quota)
}

// UpdateChannelUsedQuotaWithDB uses the same currency-specific counter as
// regular relay settlement, atomically with a durable online task.
func UpdateChannelUsedQuotaWithDB(tx *gorm.DB, id int, market string, quota int) error {
	if tx == nil {
		return errors.New("database transaction is nil")
	}
	if quota == 0 {
		return nil
	}
	_, column := channelUsedQuotaColumn(market)
	result := tx.Model(&Channel{}).Where("id = ?", id).Update(column, gorm.Expr(column+" + ?", quota))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func channelUsedQuotaColumn(market string) (int, string) {
	if normalizeWalletMarket(market) == WalletMarketEnterprise {
		return BatchUpdateTypeChannelUsedQuotaEnterprise, "used_quota_enterprise"
	}
	if normalizeWalletMarket(market) == WalletMarketGlobal {
		return BatchUpdateTypeChannelUsedQuotaGlobal, "used_quota_global"
	}
	return BatchUpdateTypeChannelUsedQuota, "used_quota"
}

func updateChannelUsedQuota(id int, quota int) {
	updateChannelUsedQuotaColumn(id, "used_quota", quota)
}

func updateChannelUsedQuotaGlobal(id int, quota int) {
	updateChannelUsedQuotaColumn(id, "used_quota_global", quota)
}

func updateChannelUsedQuotaColumn(id int, column string, quota int) {
	err := DB.Model(&Channel{}).Where("id = ?", id).Update(column, gorm.Expr(column+" + ?", quota)).Error
	if err != nil {
		common.SysLog(fmt.Sprintf("failed to update channel %s: channel_id=%d, delta_quota=%d, error=%v", column, id, quota, err))
	}
}

func DeleteChannelByStatus(status int64) (int64, error) {
	result := DB.Where("status = ?", status).Delete(&Channel{})
	return result.RowsAffected, result.Error
}

func DeleteDisabledChannel() (int64, error) {
	result := DB.Where("status = ? or status = ?", common.ChannelStatusAutoDisabled, common.ChannelStatusManuallyDisabled).Delete(&Channel{})
	return result.RowsAffected, result.Error
}

func GetPaginatedTags(offset int, limit int) ([]*string, error) {
	var tags []*string
	err := DB.Model(&Channel{}).Select("DISTINCT tag").Where("tag != ''").Offset(offset).Limit(limit).Find(&tags).Error
	return tags, err
}

func SearchTags(keyword string, group string, model string, idSort bool) ([]*string, error) {
	var tags []*string
	modelsCol := "`models`"

	// 如果是 PostgreSQL，使用双引号
	if common.UsingPostgreSQL {
		modelsCol = `"models"`
	}

	baseURLCol := "`base_url`"
	// 如果是 PostgreSQL，使用双引号
	if common.UsingPostgreSQL {
		baseURLCol = `"base_url"`
	}

	order := "priority desc"
	if idSort {
		order = "id desc"
	}

	// 构造基础查询
	baseQuery := DB.Model(&Channel{}).Omit("key")

	// 构造WHERE子句
	var whereClause string
	var args []interface{}
	if group != "" && group != "null" {
		var groupCondition string
		if common.UsingMySQL {
			groupCondition = `CONCAT(',', ` + commonGroupCol + `, ',') LIKE ?`
		} else {
			// sqlite, PostgreSQL
			groupCondition = `(',' || ` + commonGroupCol + ` || ',') LIKE ?`
		}
		whereClause = "(id = ? OR name LIKE ? OR " + commonKeyCol + " = ? OR " + baseURLCol + " LIKE ?) AND " + modelsCol + ` LIKE ? AND ` + groupCondition
		args = append(args, common.String2Int(keyword), "%"+keyword+"%", keyword, "%"+keyword+"%", "%"+model+"%", "%,"+group+",%")
	} else {
		whereClause = "(id = ? OR name LIKE ? OR " + commonKeyCol + " = ? OR " + baseURLCol + " LIKE ?) AND " + modelsCol + " LIKE ?"
		args = append(args, common.String2Int(keyword), "%"+keyword+"%", keyword, "%"+keyword+"%", "%"+model+"%")
	}

	subQuery := baseQuery.Where(whereClause, args...).
		Select("tag").
		Where("tag != ''").
		Order(order)

	err := DB.Table("(?) as sub", subQuery).
		Select("DISTINCT tag").
		Find(&tags).Error

	if err != nil {
		return nil, err
	}

	return tags, nil
}

func (channel *Channel) ValidateSettings() error {
	channelParams := &dto.ChannelSettings{}
	if channel.Setting != nil && *channel.Setting != "" {
		err := common.Unmarshal([]byte(*channel.Setting), channelParams)
		if err != nil {
			return err
		}
	}
	if channelParams.ClaudeCodeSafeguardsEnabled && channel.Type != constant.ChannelTypeAnthropic {
		return errors.New("Claude Code 安全检查仅支持原生 Anthropic 渠道")
	}
	if settings := channelParams.LaoliVideo; settings != nil {
		if channel.Type != constant.ChannelTypeSora {
			return errors.New("Laoli video requires the Sora video protocol")
		}
		for _, prices := range []map[string]map[string]float64{settings.Prices, settings.EnterprisePrices} {
			for name, rates := range prices {
				for resolution, rate := range rates {
					supported := name == "seedance-2.0" && (resolution == "720p" || resolution == "1080p") || name == "seedance-2.5" && (resolution == "480p" || resolution == "720p")
					if !supported || !(rate > 0) || math.IsInf(rate, 0) {
						return errors.New("invalid Laoli video model, resolution or sell price")
					}
				}
			}
		}
	}
	if seconds := channelParams.CodexResponseHeaderTimeoutSeconds; seconds != nil && (*seconds < 1 || *seconds > 45) {
		return errors.New("Codex 首响应等待时间须为 1–45 秒，留空使用默认值")
	}
	if !dto.IsValidMediaDeliveryMode(channelParams.MediaDeliveryMode) {
		return errors.New("媒体交付方式仅支持 cos 或 direct")
	}
	if channelParams.VideoMaxConcurrent < 0 {
		return errors.New("视频渠道并发上限不能为负数")
	}
	if channelParams.VideoDispatchMaxInflight < 0 {
		return errors.New("视频渠道上游派发水位上限不能为负数")
	}
	if mps := channelParams.MPSUpscale; mps != nil {
		if channel.Type != constant.ChannelTypeTencent {
			return errors.New("MPS 加价配置仅支持腾讯云渠道")
		}
		if _, ok := mps.EffectiveMarkup(); !ok {
			return errors.New("MPS 加价倍率须为 1.0–10.0 之间的有限数字，且模型键名不能为空或含首尾空格")
		}
	}
	return nil
}

func (channel *Channel) GetSetting() dto.ChannelSettings {
	setting := dto.ChannelSettings{}
	if channel.Setting != nil && *channel.Setting != "" {
		err := common.Unmarshal([]byte(*channel.Setting), &setting)
		if err != nil {
			common.SysLog(fmt.Sprintf("failed to unmarshal setting: channel_id=%d, error=%v", channel.Id, err))
			channel.Setting = nil // 清空设置以避免后续错误
			_ = channel.Save()    // 保存修改
		}
	}
	return setting
}

func (channel *Channel) SetSetting(setting dto.ChannelSettings) {
	settingBytes, err := common.Marshal(setting)
	if err != nil {
		common.SysLog(fmt.Sprintf("failed to marshal setting: channel_id=%d, error=%v", channel.Id, err))
		return
	}
	channel.Setting = common.GetPointer[string](string(settingBytes))
}

func UpdateCursorNativeRuntimeProfile(channelID int, expectedKey, profile string) error {
	if channelID <= 0 || (profile != dto.CursorNativeRuntimeProfileSDK && profile != dto.CursorNativeRuntimeProfileSand) {
		return errors.New("cursor native runtime profile update is invalid")
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		var channel Channel
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", channelID).First(&channel).Error; err != nil {
			return err
		}
		if (channel.Type != constant.ChannelTypeCursorAgent && channel.Type != constant.ChannelTypeCursorAgentV1) || channel.ChannelInfo.IsMultiKey {
			return errors.New("channel no longer supports Cursor runtime profile updates")
		}
		if expectedKey != "" && channel.Key != expectedKey {
			return errors.New("Cursor credential changed while validating Sand access")
		}
		settings := dto.ChannelSettings{}
		if channel.Setting != nil && strings.TrimSpace(*channel.Setting) != "" {
			if err := common.Unmarshal([]byte(*channel.Setting), &settings); err != nil {
				return err
			}
		}
		settings.CursorNativeRuntimeProfile = profile
		encoded, err := common.Marshal(settings)
		if err != nil {
			return err
		}
		return tx.Model(&Channel{}).Where("id = ?", channelID).Update("setting", string(encoded)).Error
	})
	if err == nil {
		InitChannelCache()
	}
	return err
}

func (channel *Channel) GetOtherSettings() dto.ChannelOtherSettings {
	setting := dto.ChannelOtherSettings{}
	if channel.OtherSettings != "" {
		err := common.UnmarshalJsonStr(channel.OtherSettings, &setting)
		if err != nil {
			common.SysLog(fmt.Sprintf("failed to unmarshal setting: channel_id=%d, error=%v", channel.Id, err))
			channel.OtherSettings = "{}" // 清空设置以避免后续错误
			_ = channel.Save()           // 保存修改
		}
	}
	return setting
}

func (channel *Channel) SetOtherSettings(setting dto.ChannelOtherSettings) {
	settingBytes, err := common.Marshal(setting)
	if err != nil {
		common.SysLog(fmt.Sprintf("failed to marshal setting: channel_id=%d, error=%v", channel.Id, err))
		return
	}
	channel.OtherSettings = string(settingBytes)
}

func (channel *Channel) GetParamOverride() map[string]interface{} {
	paramOverride := make(map[string]interface{})
	if channel.ParamOverride != nil && *channel.ParamOverride != "" {
		err := common.Unmarshal([]byte(*channel.ParamOverride), &paramOverride)
		if err != nil {
			common.SysLog(fmt.Sprintf("failed to unmarshal param override: channel_id=%d, error=%v", channel.Id, err))
		}
	}
	return paramOverride
}

func (channel *Channel) GetHeaderOverride() map[string]interface{} {
	headerOverride := make(map[string]interface{})
	if channel.HeaderOverride != nil && *channel.HeaderOverride != "" {
		err := common.Unmarshal([]byte(*channel.HeaderOverride), &headerOverride)
		if err != nil {
			common.SysLog(fmt.Sprintf("failed to unmarshal header override: channel_id=%d, error=%v", channel.Id, err))
		}
	}
	return headerOverride
}

func GetChannelsByIds(ids []int) ([]*Channel, error) {
	var channels []*Channel
	err := DB.Where("id in (?)", ids).Find(&channels).Error
	return channels, err
}

func BatchSetChannelTag(ids []int, tag *string) error {
	// 开启事务
	tx := DB.Begin()
	if tx.Error != nil {
		return tx.Error
	}

	// 更新标签
	err := tx.Model(&Channel{}).Where("id in (?)", ids).Update("tag", tag).Error
	if err != nil {
		tx.Rollback()
		return err
	}

	// update ability status
	channels, err := GetChannelsByIds(ids)
	if err != nil {
		tx.Rollback()
		return err
	}

	for _, channel := range channels {
		err = channel.UpdateAbilities(tx)
		if err != nil {
			tx.Rollback()
			return err
		}
	}

	// 提交事务
	return tx.Commit().Error
}

// BatchSetChannelExternalAPIDisabled updates setting.external_api_disabled on
// the selected channels inside a single transaction while preserving all other
// JSON settings on each channel.
func BatchSetChannelExternalAPIDisabled(ids []int, disabled bool) (int, error) {
	uniqueIDs := make([]int, 0, len(ids))
	seen := make(map[int]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
	}
	if len(uniqueIDs) == 0 {
		return 0, errors.New("未选择有效渠道")
	}
	sort.Ints(uniqueIDs)

	errSettingConflict := errors.New("channel setting concurrent modification")
	const maxAttempts = 5
	for attempt := 0; attempt < maxAttempts; attempt++ {
		updated := 0
		err := DB.Transaction(func(tx *gorm.DB) error {
			var channels []*Channel
			if err := forUpdateTx(tx).Where("id in (?)", uniqueIDs).Order("id ASC").Find(&channels).Error; err != nil {
				return err
			}
			if len(channels) == 0 {
				return errors.New("未找到对应渠道")
			}
			for _, ch := range channels {
				settingsMap := map[string]any{}
				currentSetting := ""
				if ch.Setting != nil {
					currentSetting = *ch.Setting
				}
				if strings.TrimSpace(currentSetting) != "" {
					if err := json.Unmarshal([]byte(currentSetting), &settingsMap); err != nil {
						return fmt.Errorf("渠道 #%d 的设置 JSON 格式异常，无法批量修改: %w", ch.Id, err)
					}
					if settingsMap == nil {
						settingsMap = map[string]any{}
					}
				}
				if disabled {
					settingsMap["external_api_disabled"] = true
				} else {
					delete(settingsMap, "external_api_disabled")
				}
				nextSetting := ""
				if len(settingsMap) > 0 {
					encoded, err := json.Marshal(settingsMap)
					if err != nil {
						return err
					}
					nextSetting = string(encoded)
				}
				if nextSetting == currentSetting {
					continue
				}
				updateTx := tx.Model(&Channel{}).Where("id = ?", ch.Id)
				if ch.Setting == nil {
					updateTx = updateTx.Where("setting IS NULL OR setting = ''")
				} else {
					updateTx = updateTx.Where("setting = ?", currentSetting)
				}
				res := updateTx.Update("setting", nextSetting)
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected == 0 {
					return errSettingConflict
				}
			}
			updated = len(channels)
			return nil
		})
		if errors.Is(err, errSettingConflict) {
			continue
		}
		if err != nil {
			return 0, err
		}
		return updated, nil
	}
	return 0, errors.New("渠道设置并发冲突，请重试")
}

// CountAllChannels returns total channels in DB
func CountAllChannels() (int64, error) {
	var total int64
	err := DB.Model(&Channel{}).Count(&total).Error
	return total, err
}

// CountAllTags returns number of non-empty distinct tags
func CountAllTags() (int64, error) {
	var total int64
	err := DB.Model(&Channel{}).Where("tag is not null AND tag != ''").Distinct("tag").Count(&total).Error
	return total, err
}

// Get channels of specified type with pagination
func GetChannelsByType(startIdx int, num int, idSort bool, channelType int) ([]*Channel, error) {
	var channels []*Channel
	order := "priority desc"
	if idSort {
		order = "id desc"
	}
	err := DB.Where("type = ?", channelType).Order(order).Limit(num).Offset(startIdx).Omit("key").Find(&channels).Error
	return channels, err
}

// Count channels of specific type
func CountChannelsByType(channelType int) (int64, error) {
	var count int64
	err := DB.Model(&Channel{}).Where("type = ?", channelType).Count(&count).Error
	return count, err
}

// Return map[type]count for all channels
func CountChannelsGroupByType() (map[int64]int64, error) {
	type result struct {
		Type  int64 `gorm:"column:type"`
		Count int64 `gorm:"column:count"`
	}
	var results []result
	err := DB.Model(&Channel{}).Select("type, count(*) as count").Group("type").Find(&results).Error
	if err != nil {
		return nil, err
	}
	counts := make(map[int64]int64)
	for _, r := range results {
		counts[r.Type] = r.Count
	}
	return counts, nil
}
