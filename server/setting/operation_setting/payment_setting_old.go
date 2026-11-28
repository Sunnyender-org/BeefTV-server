/**
此文件为旧版支付设置文件，如需增加新的参数、变量等，请在 payment_setting.go 中添加
This file is the old version of the payment settings file. If you need to add new parameters, variables, etc., please add them in payment_setting.go
*/

package operation_setting

import (
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
)

var PayAddress = ""
var CustomCallbackAddress = ""
var EpayId = ""
var EpayKey = ""
var Price = 7.3
var MinTopUp = 20
var USDExchangeRate = 7.3

// USDExchangeRateLastSync FX 汇率上次自动同步的 Unix 时间戳（秒）。
// 0 = 从未同步过（首次部署或同步任务从未跑通）。由 service/fx_sync_task.go 写入。
var USDExchangeRateLastSync int64 = 0

// fxSyncEnabled 是否启用每日 FX 自动同步。默认 true。
// 关闭后 service/fx_sync_task.go 在每次 tick 跳过写入，admin 手动设置的
// USDExchangeRate 不会被 cron 覆盖。事故 / 调试 / 临时锁定汇率时使用。
//
// 用 atomic.Bool 是因为 fx_sync_task ticker 协程读、admin update 协程写，
// 裸 bool 在 -race 下会报数据竞争，部分平台甚至可能 torn read。
var fxSyncEnabled atomic.Bool

func init() {
	fxSyncEnabled.Store(true)
}

// FXSyncEnabled 当前是否启用 FX 自动同步。
func FXSyncEnabled() bool {
	return fxSyncEnabled.Load()
}

// SetFXSyncEnabled 切换 FX 自动同步开关。仅 model.updateOptionMap 调用。
func SetFXSyncEnabled(v bool) {
	fxSyncEnabled.Store(v)
}

var PayMethods = []map[string]string{
	{
		"name":  "支付宝",
		"color": "rgba(var(--semi-blue-5), 1)",
		"type":  "alipay",
	},
	{
		"name":  "微信",
		"color": "rgba(var(--semi-green-5), 1)",
		"type":  "wxpay",
	},
	{
		"name":      "自定义1",
		"color":     "black",
		"type":      "custom1",
		"min_topup": "50",
	},
}

func UpdatePayMethodsByJsonString(jsonString string) error {
	PayMethods = make([]map[string]string, 0)
	return common.Unmarshal([]byte(jsonString), &PayMethods)
}

func PayMethods2JsonString() string {
	jsonBytes, err := common.Marshal(PayMethods)
	if err != nil {
		return "[]"
	}
	return string(jsonBytes)
}

func ContainsPayMethod(method string) bool {
	for _, payMethod := range PayMethods {
		if payMethod["type"] == method {
			return true
		}
	}
	return false
}
