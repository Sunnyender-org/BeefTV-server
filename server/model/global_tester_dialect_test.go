package model

import (
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"os"
	"sync"
	"testing"
	"time"
)

func TestGlobalTesterExternalDialects(t *testing.T) {
	for _, name := range []string{"mysql", "postgres"} {
		t.Run(name, func(t *testing.T) {
			dsn := os.Getenv("TESTER_" + name + "_DSN")
			if dsn == "" {
				t.Skip("optional isolated dialect database")
			}
			var d gorm.Dialector
			if name == "mysql" {
				d = mysql.Open(dsn)
			} else {
				d = postgres.Open(dsn)
			}
			db, e := gorm.Open(d, &gorm.Config{})
			require.NoError(t, e)
			old := DB
			DB = db
			defer func() { DB = old }()
			require.NoError(t, db.AutoMigrate(&User{}, &UserWallet{}, &GlobalTesterClaim{}, &GlobalTesterGrant{}))
			u := User{AffCode: fmt.Sprintf("%x", time.Now().UnixNano()), Username: fmt.Sprintf("tt-%d", time.Now().UnixNano()), Status: common.UserStatusEnabled, Quota: 456}
			require.NoError(t, db.Create(&u).Error)
			var wg sync.WaitGroup
			errs := make(chan error, 12)
			for i := 0; i < 12; i++ {
				wg.Add(1)
				go func() { defer wg.Done(); errs <- ApplyGlobalTester(u.Id, 1, "enroll") }()
			}
			wg.Wait()
			close(errs)
			for err := range errs {
				require.NoError(t, err)
			}
			v, e := GetGlobalTester(u.Id)
			require.NoError(t, e)
			require.Equal(t, 10, v.Granted)
			require.Len(t, v.Records, 1)
			for _, usage := range []int{8, 50} {
				require.NoError(t, ApplyGlobalTester(u.Id, 1, "pause"))
				require.NoError(t, db.Model(&UserWallet{}).Where("user_id = ?", u.Id).Update("used_quota", usage*TesterUnit).Error)
				concurrentErrors := make(chan error, 12)
				for i := 0; i < 12; i++ {
					wg.Add(1)
					go func() { defer wg.Done(); concurrentErrors <- ApplyGlobalTester(u.Id, 1, "resume") }()
				}
				wg.Wait()
				close(concurrentErrors)
				for err := range concurrentErrors {
					require.NoError(t, err)
				}
			}
			v, e = GetGlobalTester(u.Id)
			require.NoError(t, e)
			require.Equal(t, 10, v.Granted)
			require.Len(t, v.Records, 1)
			require.NoError(t, db.First(&u, u.Id).Error)
			require.Equal(t, 456, u.Quota)
		})
	}
}
