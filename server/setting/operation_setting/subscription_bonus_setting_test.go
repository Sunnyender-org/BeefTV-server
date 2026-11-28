package operation_setting

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
)

func TestSubscriptionBonusBalanceAmountToQuota(t *testing.T) {
	assert.Equal(t, int64(10*common.QuotaPerUnit), BalanceAmountToQuota(10))
	assert.Equal(t, int64(100*common.QuotaPerUnit), BalanceAmountToQuota(100))
	assert.Equal(t, int64(0), BalanceAmountToQuota(0))
}
