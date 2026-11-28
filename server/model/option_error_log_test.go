package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpdateOptionMapAppliesErrorLogEnabled(t *testing.T) {
	previousEnabled := constant.ErrorLogEnabled

	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	previousValue, hadPreviousValue := common.OptionMap["ErrorLogEnabled"]
	common.OptionMapRWMutex.Unlock()

	t.Cleanup(func() {
		constant.ErrorLogEnabled = previousEnabled
		common.OptionMapRWMutex.Lock()
		defer common.OptionMapRWMutex.Unlock()
		if hadPreviousValue {
			common.OptionMap["ErrorLogEnabled"] = previousValue
		} else {
			delete(common.OptionMap, "ErrorLogEnabled")
		}
	})

	require.NoError(t, updateOptionMap("ErrorLogEnabled", "true"))
	assert.True(t, constant.ErrorLogEnabled)

	common.OptionMapRWMutex.RLock()
	assert.Equal(t, "true", common.OptionMap["ErrorLogEnabled"])
	common.OptionMapRWMutex.RUnlock()

	require.NoError(t, updateOptionMap("ErrorLogEnabled", "false"))
	assert.False(t, constant.ErrorLogEnabled)
}
