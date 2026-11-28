package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"time"
)

func StartGlobalTesterTask() {
	if !common.IsMasterNode {
		return
	}
	go func() {
		for {
			if enabled, _ := model.GlobalTesterConfig(); enabled {
				last := 0
				for {
					var claims []model.GlobalTesterClaim
					if err := model.DB.Where("user_id > ? AND paused = ? AND granted < ?", last, false, 10*model.TesterUnit).Order("user_id").Limit(100).Find(&claims).Error; err != nil {
						common.SysError("global tester scan: " + err.Error())
						break
					}
					if len(claims) == 0 {
						break
					}
					for _, c := range claims {
						last = c.UserID
						if err := model.ApplyGlobalTester(c.UserID, 0, "settle"); err != nil {
							common.SysError("global tester settlement: " + err.Error())
						}
					}
				}
			}
			time.Sleep(30 * time.Second)
		}
	}()
}
