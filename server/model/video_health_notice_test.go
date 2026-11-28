package model

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func healthNoticeDB(t *testing.T) {
	db := deliveryDB(t)
	require.NoError(t, db.Migrator().DropTable(&VideoHealthNotice{}))
	require.NoError(t, db.AutoMigrate(&VideoHealthNotice{}))
	old := DB
	DB = db
	t.Cleanup(func() { DB = old })
}

func TestVideoHealthNoticeSurvivesRestartAndOnlyEscalatesOrRecovers(t *testing.T) {
	healthNoticeDB(t)
	ctx := context.Background()
	now := int64(1800000000)
	observe := func(level int, at int64) *VideoHealthNoticeClaim {
		c, e := ObserveVideoHealthNotice(ctx, VideoHealthNoticeObservation{Kind: "poll", Level: level, ObservedAt: at, Grace: 2 * time.Minute}, at)
		require.NoError(t, e)
		return c
	}
	require.Nil(t, observe(1, now))
	require.Nil(t, observe(1, now+119))
	first := observe(1, now+120)
	require.NotNil(t, first)
	require.Nil(t, observe(1, now+121), "second master cannot send while leased")
	require.NoError(t, FinishVideoHealthNotice(ctx, *first, now+121, true))
	DB = DB.Session(&gorm.Session{NewDB: true})
	require.Nil(t, observe(3, now+130), "escalations coalesce for five minutes")
	require.Nil(t, observe(1, now+1800), "acknowledged problem has no half-hour reminder")
	require.Nil(t, observe(3, now+200), "stale observations cannot advance state")
	bigger := observe(3, now+1900)
	require.NotNil(t, bigger)
	require.NoError(t, FinishVideoHealthNotice(ctx, *bigger, now+1900, true))
	require.Nil(t, observe(2, now+2000), "decreasing impact does not page")
	recovery := observe(0, now+2100)
	require.NotNil(t, recovery)
	require.Zero(t, recovery.Level)
	require.NoError(t, FinishVideoHealthNotice(ctx, *recovery, now+2100, true))
	require.Nil(t, observe(0, now+3000))
	require.Nil(t, observe(1, now+4000), "a new episode starts its own grace window")
	require.NotNil(t, observe(1, now+4120))
}

func TestVideoHealthNoticeTransientAndFailedSend(t *testing.T) {
	healthNoticeDB(t)
	ctx := context.Background()
	now := int64(1800000000)
	c, e := ObserveVideoHealthNotice(ctx, VideoHealthNoticeObservation{Kind: "saving", Level: 1, ObservedAt: now, Grace: time.Minute}, now)
	require.NoError(t, e)
	require.Nil(t, c)
	c, e = ObserveVideoHealthNotice(ctx, VideoHealthNoticeObservation{Kind: "saving", Level: 0, ObservedAt: now + 30, Grace: time.Minute}, now+30)
	require.NoError(t, e)
	require.Nil(t, c)
	c, e = ObserveVideoHealthNotice(ctx, VideoHealthNoticeObservation{Kind: "saving", Level: 2, ObservedAt: now + 60, Grace: 0}, now+60)
	require.NoError(t, e)
	require.NotNil(t, c)
	require.NoError(t, FinishVideoHealthNotice(ctx, *c, now+61, false))
	retry, e := ObserveVideoHealthNotice(ctx, VideoHealthNoticeObservation{Kind: "saving", Level: 2, ObservedAt: now + 120, Grace: 0}, now+120)
	require.NoError(t, e)
	require.Nil(t, retry)
	retry, e = ObserveVideoHealthNotice(ctx, VideoHealthNoticeObservation{Kind: "saving", Level: 2, ObservedAt: now + 362, Grace: 0}, now+362)
	require.NoError(t, e)
	require.NotNil(t, retry)
	require.NoError(t, FinishVideoHealthNotice(ctx, *c, now+363, true), "expired sender cannot acknowledge a newer lease")
	var row VideoHealthNotice
	require.NoError(t, DB.First(&row, "kind = ?", "saving").Error)
	require.Equal(t, retry.LeaseID, row.LeaseID)
	require.Zero(t, row.NotifiedLevel)
	require.NoError(t, FinishVideoHealthNotice(ctx, *retry, now+364, true))
}

func TestVideoHealthNoticeConcurrentMasters(t *testing.T) {
	healthNoticeDB(t)
	if DB.Dialector.Name() != "sqlite" {
		sql, e := DB.DB()
		require.NoError(t, e)
		sql.SetMaxOpenConns(12)
	}
	var claims atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, e := ObserveVideoHealthNotice(context.Background(), VideoHealthNoticeObservation{Kind: "saving", Level: 2, ObservedAt: 1800000000, Grace: 0}, 1800000000)
			if e != nil {
				t.Error(e)
				return
			}
			if c != nil {
				claims.Add(1)
			}
		}()
	}
	wg.Wait()
	require.EqualValues(t, 1, claims.Load())
}

func TestVideoHealthTerminalFailureImmediatelyEscalatesAfterDelay(t *testing.T) {
	healthNoticeDB(t)
	ctx := context.Background()
	now := int64(1800000000)
	observation := VideoHealthNoticeObservation{Kind: "delivery", Level: 1, ObservedAt: now, ImmediateLevel: 2}
	c, e := ObserveVideoHealthNotice(ctx, observation, now)
	require.NoError(t, e)
	require.NotNil(t, c)
	require.NoError(t, FinishVideoHealthNotice(ctx, *c, now, true))
	observation.Level = 2
	observation.ObservedAt = now + 30
	c, e = ObserveVideoHealthNotice(ctx, observation, now+30)
	require.NoError(t, e)
	require.NotNil(t, c, "terminal failure does not wait five minutes")
	require.NoError(t, FinishVideoHealthNotice(ctx, *c, now+30, true))
	observation.Level = 3
	observation.ObservedAt = now + 60
	c, e = ObserveVideoHealthNotice(ctx, observation, now+60)
	require.NoError(t, e)
	require.Nil(t, c, "volume escalation still coalesces")
}
