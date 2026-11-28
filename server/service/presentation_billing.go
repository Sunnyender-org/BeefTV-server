package service

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const (
	PresentationBillingModelName = "presentation"

	PresentationBaseQuotaOption     = "PresentationBaseQuota"
	PresentationPerSlideQuotaOption = "PresentationPerSlideQuota"

	defaultPresentationBaseQuota     = 10000
	defaultPresentationPerSlideQuota = 2000
)

var ErrPresentationInsufficientQuota = errors.New("presentation quota insufficient")

func CalculatePresentationQuota(slideCount int) int {
	count := normalizePresentationSlideCount(slideCount)
	return presentationQuotaOption(PresentationBaseQuotaOption, defaultPresentationBaseQuota) +
		count*presentationQuotaOption(PresentationPerSlideQuotaOption, defaultPresentationPerSlideQuota)
}

func PreConsumePresentationQuota(_ context.Context, userID int, quota int) error {
	if quota <= 0 {
		return nil
	}
	if err := model.DecreaseUserQuotaStrict(userID, quota); err != nil {
		if errors.Is(err, model.ErrInsufficientWalletQuota) {
			return ErrPresentationInsufficientQuota
		}
		return err
	}
	return nil
}

func RefundPresentationPreConsume(_ context.Context, userID int, quota int, reason string) error {
	if quota <= 0 {
		return nil
	}
	if err := model.IncreaseUserQuota(userID, quota, false); err != nil {
		common.SysLog(fmt.Sprintf("presentation preconsume refund failed user=%d quota=%d reason=%q err=%s", userID, quota, reason, err.Error()))
		return err
	}
	return nil
}

func presentationQuotaOption(key string, fallback int) int {
	common.OptionMapRWMutex.RLock()
	raw := common.OptionMap[key]
	common.OptionMapRWMutex.RUnlock()
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}
