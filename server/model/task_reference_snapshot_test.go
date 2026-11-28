package model

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestTaskPrivateDataRoundTripsReferenceKeysWithoutChangingEmptyValue(t *testing.T) {
	v, err := (TaskPrivateData{}).Value()
	require.NoError(t, err)
	require.Nil(t, v)
	original := TaskPrivateData{ReferenceVideoObjectKeys: []string{"transient/video/v1/example"}}
	v, err = original.Value()
	require.NoError(t, err)
	var decoded TaskPrivateData
	require.NoError(t, decoded.Scan(v))
	require.Equal(t, original.ReferenceVideoObjectKeys, decoded.ReferenceVideoObjectKeys)
	require.NoError(t, decoded.Scan(nil))
	require.Empty(t, decoded.ReferenceVideoObjectKeys)
}
