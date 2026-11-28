package service

import (
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/bytedance/gopkg/util/gopool"
)

func init() {
	model.ActivityRewardNotifyHook = func(notification model.ActivityRewardNotification) {
		if notification.UserId <= 0 || notification.Content == "" {
			return
		}
		gopool.Go(func() {
			if err := notifyActivityReward(notification); err != nil {
				common.SysLog(fmt.Sprintf("failed to notify user %d for activity reward: %s", notification.UserId, err.Error()))
			}
		})
	}
}

func notifyActivityReward(notification model.ActivityRewardNotification) error {
	user, err := model.GetUserById(notification.UserId, true)
	if err != nil {
		return err
	}
	title := notification.Title
	if title == "" {
		title = "权益已到账"
	}
	market := notification.Market
	if market == "" {
		market = model.WalletMarketDomestic
	}
	return NotifyUser(user.Id, user.Email, user.GetSetting(), dto.NewNotify(dto.NotifyTypeActivityReward, title, notification.Content, nil), market)
}
