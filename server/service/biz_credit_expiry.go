package service

import (
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const bizCreditExpirySweepInterval = 15 * time.Minute

// RunBizCreditExpirySweeper periodically expires overdue Enterprise Biz credit
// lots and reconciles wallet balances. No-op when Biz credits mode is disabled.
func RunBizCreditExpirySweeper() {
	if !common.IsBizCreditsEnabled() {
		return
	}
	runSweep := func() {
		users, expiredQuota, err := model.ExpireAllDueBizCreditLots(time.Now())
		if err != nil {
			common.SysError(fmt.Sprintf("biz credit expiry sweeper failed: %v", err))
			return
		}
		if users > 0 && expiredQuota > 0 {
			common.SysLog(fmt.Sprintf("biz credit expiry sweeper completed: users=%d expired_credits=%d", users, common.QuotaToBizCredits(expiredQuota)))
		}
		_, _ = model.PruneExpiredBizPartnerNonces(time.Now())
	}
	runSweep()
	ticker := time.NewTicker(bizCreditExpirySweepInterval)
	defer ticker.Stop()
	for range ticker.C {
		runSweep()
	}
}
