package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOnlineExperienceCancelledIsAcceptedAsPublicTerminal(t *testing.T) {
	require.True(t, IsPublicAnalyticsEventType("experience_cancelled"))
}
