package service

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// Called after task ownership and market checks. Historical results are copied
// on demand; new results enter the same durable queue at original completion.
func COSVideoDeliveryURL(ctx context.Context, task *model.Task) (string, error) {
	if task != nil && common.IsCOSPrimaryVideoKey(task.PrivateData.ResultObjectKey) {
		return ManagedVideoClientDeliveryURL(ctx, task.PrivateData.ResultObjectKey)
	}
	if cosVideoStore == nil || !common.GetEnvOrDefaultBool("COS_VIDEO_DELIVERY_ENABLED", false) {
		return "", nil
	}
	state, err := model.EnsureCOSVideoDelivery(model.DB.WithContext(ctx), task)
	if err != nil {
		return "", err
	}
	if state != "ready" {
		return "", nil
	}
	value, err := cosVideoStore.SignedClientURL(ctx, task.PrivateData.ResultObjectKey, managedVideoReadTTL)
	if errors.Is(err, errCOSVideoObjectMissing) {
		_ = model.RequeueMissingCOSVideoDelivery(model.DB.WithContext(ctx), task)
	}
	return value, err
}
