package common

import (
	"context"
	"sync"
	"time"
)

const webhookDedupTTL = 72 * time.Hour
const webhookDedupPrefix = "webhook:event:"

var memoryDedup sync.Map

func IsWebhookEventProcessed(eventId string) bool {
	if eventId == "" {
		return false
	}
	key := webhookDedupPrefix + eventId

	if RedisEnabled && RDB != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		exists, err := RDB.Exists(ctx, key).Result()
		if err == nil {
			return exists > 0
		}
	}

	_, loaded := memoryDedup.Load(key)
	return loaded
}

func MarkWebhookEventProcessed(eventId string) {
	if eventId == "" {
		return
	}
	key := webhookDedupPrefix + eventId

	if RedisEnabled && RDB != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		RDB.Set(ctx, key, "1", webhookDedupTTL)
	}

	memoryDedup.Store(key, struct{}{})
}
