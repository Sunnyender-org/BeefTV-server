package model

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"reflect"
	"sync"

	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var videoCatalogSaveMu sync.Mutex
var ErrVideoCatalogChanged = errors.New("价格已更新，请刷新后重试")

func videoStorageVersion(raw string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(raw))) }
func GetStoredVideoCatalog() (map[string]ratio_setting.VideoModelSpec, string, error) {
	var row Option
	err := DB.Where("key = ?", ratio_setting.VideoCatalogOptionKey).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		row.Value = "{}"
	} else if err != nil {
		return nil, "", err
	}
	rows, skipped, err := ratio_setting.ParseVideoCatalogResilient(row.Value)
	if err != nil {
		return nil, videoStorageVersion(row.Value), err
	}
	if len(rows) == 0 && len(skipped) > 0 {
		for modelID, skipErr := range skipped {
			return nil, videoStorageVersion(row.Value), fmt.Errorf("stored video catalog entry %q invalid: %w", modelID, skipErr)
		}
	}
	for modelID, skipErr := range skipped {
		common.SysError(fmt.Sprintf("GetStoredVideoCatalog skipped unsupported entry %q: %v", modelID, skipErr))
	}
	return rows, videoStorageVersion(row.Value), nil
}
func GetVideoCatalogStorageVersion() (string, error) {
	_, version, err := GetStoredVideoCatalog()
	return version, err
}
func SaveVideoCatalogOption(expected, value string) error {
	if _, err := ratio_setting.ParseVideoCatalog(value); err != nil {
		return err
	}
	videoCatalogSaveMu.Lock()
	defer videoCatalogSaveMu.Unlock()
	err := DB.Transaction(func(tx *gorm.DB) error {
		row := Option{Key: ratio_setting.VideoCatalogOptionKey, Value: "{}"}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
			return err
		}
		if err := tx.Where("key = ?", row.Key).First(&row).Error; err != nil {
			return err
		}
		if expected == "" || videoStorageVersion(row.Value) != expected {
			return ErrVideoCatalogChanged
		}
		result := tx.Model(&Option{}).Where("key = ? AND value = ?", row.Key, row.Value).Update("value", value)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrVideoCatalogChanged
		}
		return nil
	})
	if err != nil {
		return err
	}
	return updateOptionMap(ratio_setting.VideoCatalogOptionKey, value)
}

// Old editors can still save unrelated models, but may not silently edit a
// video price whose authority has moved to the catalog.
func validateLegacyVideoPriceWrite(key, value string) error {
	var old string
	switch key {
	case ratio_setting.VideoPriceLadderOptionKey:
		old = ratio_setting.VideoPriceLadder2JSONString()
	case ratio_setting.TokenBoxVideoPriceOptionKey:
		old = ratio_setting.TokenBoxVideoPriceJSON()
	case ratio_setting.WorkBuddyCNYPricebookOptionKey:
		old = ratio_setting.WorkBuddyCNYPricebook2JSONString()
	default:
		return nil
	}
	var before, after map[string]any
	if err := common.UnmarshalJsonStr(old, &before); err != nil {
		return err
	}
	if err := common.UnmarshalJsonStr(value, &after); err != nil {
		return err
	}
	for id := range ratio_setting.EffectiveVideoCatalog() {
		if _, ok := ratio_setting.ConfiguredVideoModel(id); ok && !reflect.DeepEqual(before[id], after[id]) {
			return fmt.Errorf("视频模型 %s 的价格请在视频模型价格页面修改", id)
		}
	}
	return nil
}
