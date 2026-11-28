package model

import (
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestFalUpscaleImageNeverEnqueuesMP4Delivery(t *testing.T) {
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
	db := deliveryDB(t)
	image := Task{TaskID: "topaz-image", Platform: constant.TaskPlatformFalUpscale, Action: "upscale_image", Status: TaskStatusSuccess, PrivateData: TaskPrivateData{ResultURL: "https://v3.fal.media/image.png", BillingState: TaskBillingSettled}}
	require.NoError(t, db.Create(&image).Error)
	require.NoError(t, enqueueVideoDelivery(db, &image))
	var count int64
	require.NoError(t, db.Model(&VideoDelivery{}).Count(&count).Error)
	require.Zero(t, count)
	video := Task{TaskID: "topaz-video", Platform: constant.TaskPlatformFalUpscale, Action: "upscale_video", Status: TaskStatusSuccess, PrivateData: TaskPrivateData{ResultURL: "https://v3.fal.media/video.mp4", BillingState: TaskBillingSettled}}
	require.NoError(t, db.Create(&video).Error)
	require.NoError(t, enqueueVideoDelivery(db, &video))
	require.NoError(t, enqueueVideoDelivery(db, &video))
	require.NoError(t, db.Model(&VideoDelivery{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}
