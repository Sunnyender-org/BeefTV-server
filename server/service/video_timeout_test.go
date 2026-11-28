package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestVideoSubmitTimeoutDefaultCoversObservedCreateWaits(t *testing.T) {
	t.Setenv("VIDEO_SUBMIT_TIMEOUT_SECONDS", "")
	require.Equal(t, 180*time.Second, VideoSubmitTimeout())
	t.Setenv("VIDEO_SUBMIT_TIMEOUT_SECONDS", "5")
	require.Equal(t, 15*time.Second, VideoSubmitTimeout())
	t.Setenv("VIDEO_SUBMIT_TIMEOUT_SECONDS", "900")
	require.Equal(t, 300*time.Second, VideoSubmitTimeout())
}
