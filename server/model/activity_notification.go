package model

// ActivityRewardNotification is emitted when a user-facing activity reward
// lands in the account. The service layer may attach external delivery such as
// email/webhook without making the model package depend on service.
type ActivityRewardNotification struct {
	UserId  int
	Title   string
	Content string
	Market  string
}

// ActivityRewardNotifyHook is intentionally a package-level hook to avoid a
// model -> service import cycle. Hook implementations must be cheap and should
// offload network work.
var ActivityRewardNotifyHook func(ActivityRewardNotification)

func RecordActivityRewardNotice(userId int, title string, content string) {
	RecordActivityReward(ActivityRewardNotification{UserId: userId, Title: title, Content: content, Market: WalletMarketDomestic}, content)
}

// Keep audit detail separate from user-facing copy. The reward owns its wallet.
func RecordActivityReward(notification ActivityRewardNotification, auditContent string) {
	if notification.UserId <= 0 || notification.Content == "" {
		return
	}
	market := normalizeWalletMarket(notification.Market)
	if market == WalletMarketDomestic {
		RecordLog(notification.UserId, LogTypeSystem, auditContent)
	} else {
		RecordLogForMarket(notification.UserId, LogTypeSystem, auditContent, market)
	}
	if ActivityRewardNotifyHook != nil {
		ActivityRewardNotifyHook(notification)
	}
}
