package setting

var InfiniEnabled = false
var InfiniBaseURL = ""
var InfiniKeyId = ""
var InfiniSecretKey = ""
var InfiniWebhookSecret = ""
var InfiniUnitPrice = 1.0

// InfiniDiscount Infini 通道整体折扣率（0~1，1.0 表示原价、0.98 = 9.8 折）。
// 在 InfiniUnitPrice 的基础上再乘一次，方便运营把"调价倍率"和"促销折扣"分开管理：
// 比如把 InfiniUnitPrice 维持在 1.0（贴合 CNY 价），然后用 InfiniDiscount=0.98
// 给走稳定币的用户一个 2% 的优惠。
var InfiniDiscount = 1.0
var InfiniMinTopUp = 1
var InfiniNotifyURL = ""
var InfiniReturnURL = ""

// InfiniUSDExchangeRate Infini 渠道独立的 USD/CNY 汇率。
// 0 = 沿用全局 operation_setting.USDExchangeRate（默认）；>0 = 仅作用于 Infini 通道。
// 校验范围 [5.0, 10.0]，越界拒绝写入（参见 model/option.go switch case）。
var InfiniUSDExchangeRate = 0.0

// InfiniBFShopWebhookURL 可选的外部 Infini 回调转发目标（留空默认关闭转发，未知订单按 404 处理）。
var InfiniBFShopWebhookURL = ""
