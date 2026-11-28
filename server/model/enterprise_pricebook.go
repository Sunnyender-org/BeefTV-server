package model

import (
	"errors"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func GetEnterpriseCNYPricebookOption() (map[string]ratio_setting.EnterpriseCNYModelPrice, string, error) {
	raw := "{}"
	var row Option
	err := DB.Where("key = ?", ratio_setting.EnterpriseCNYPricebookOptionKey).First(&row).Error
	if err == nil {
		raw = row.Value
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, "", err
	}
	prices, err := ratio_setting.ParseEnterpriseCNYPricebook(raw)
	return prices, ratio_setting.EnterpriseCNYPricebookVersionForJSON(raw), err
}

func UpdateEnterpriseCNYPricebookOption(expectedVersion, raw string) error {
	prices, err := ratio_setting.ParseEnterpriseCNYPricebook(raw)
	if err != nil {
		return err
	}
	if expectedVersion == "" {
		return errors.New("缺少价格版本，请刷新后重试")
	}
	if len(prices) == 0 {
		return errors.New("企业价目表至少需要一个模型，不能清空已启用的报价")
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		var row Option
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("key = ?", ratio_setting.EnterpriseCNYPricebookOptionKey).First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			row = Option{Key: ratio_setting.EnterpriseCNYPricebookOptionKey, Value: "{}"}
			if err = tx.Create(&row).Error; err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if ratio_setting.EnterpriseCNYPricebookVersionForJSON(row.Value) != expectedVersion {
			return ErrOptionVersionConflict
		}
		// The value predicate also guards concurrent writers on SQLite (FOR UPDATE
		// is not supported there), without requiring database-specific SQL.
		result := tx.Model(&Option{}).Where("key = ? AND value = ?", row.Key, row.Value).Update("value", raw)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrOptionVersionConflict
		}
		return nil
	})
	if err != nil {
		return err
	}
	return updateOptionMap(ratio_setting.EnterpriseCNYPricebookOptionKey, raw)
}
