package controller

import (
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

func TestIsManagedVideoObjectMissing(t *testing.T) {
	require.True(t, service.IsManagedVideoObjectMissing(service.ErrCOSVideoObjectMissing))
	require.True(t, service.IsManagedVideoObjectMissing(errors.New("wrapped: object not found")))
	require.False(t, service.IsManagedVideoObjectMissing(errors.New("network timeout")))
	require.False(t, service.IsManagedVideoObjectMissing(nil))
}
