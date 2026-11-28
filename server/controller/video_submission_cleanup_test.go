package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestVideoPreFundingFailureReleasesAdapterSnapshots(t *testing.T) {
	for _, status := range []int{http.StatusPaymentRequired, http.StatusRequestEntityTooLarge, http.StatusServiceUnavailable} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Set(service.VideoSubmissionContextKey, &model.VideoSubmission{ID: "unfunded"})
		keys := []string{"transient/video/v1/pre-funding-snapshot"}
		var released []string
		restore := service.SetReferenceVideoCleanupForTest(func(got []string) bool { released = append(released, got...); return true })
		info := &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{ReferenceVideoObjectKeys: keys}}
		finishFailedTaskRelay(c, info, nil)
		require.Empty(t, released, "successful submissions retain their references")
		finishFailedTaskRelay(c, info, &dto.TaskError{StatusCode: status, Message: "rejected before funding"})
		require.Equal(t, keys, released)
		require.Nil(t, service.ReservedVideoTask(c))
		restore()
	}
}
