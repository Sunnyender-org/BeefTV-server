package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestInsertWithTxPersistsInviterId(t *testing.T) {
	prevDB := DB
	prevLogDB := LOG_DB
	prevQuota := common.QuotaForNewUser
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	DB = db
	LOG_DB = db
	common.QuotaForNewUser = 0
	t.Cleanup(func() {
		DB = prevDB
		LOG_DB = prevLogDB
		common.QuotaForNewUser = prevQuota
	})
	if err := db.AutoMigrate(&User{}); err != nil {
		t.Fatalf("migrate user: %v", err)
	}

	inviter := User{Username: "insert-tx-inviter", AffCode: "ITX1", Status: common.UserStatusEnabled}
	if err := db.Create(&inviter).Error; err != nil {
		t.Fatalf("create inviter: %v", err)
	}

	invitee := &User{Username: "insert-tx-invitee", Status: common.UserStatusEnabled}
	if err := db.Transaction(func(tx *gorm.DB) error {
		// Historical bug 5a375dd5: InsertWithTx created the row without
		// assigning user.InviterId, so OAuth registration stored inviter_id=0.
		return invitee.InsertWithTx(tx, inviter.Id)
	}); err != nil {
		t.Fatalf("InsertWithTx: %v", err)
	}
	if invitee.InviterId != inviter.Id {
		t.Fatalf("in-memory InviterId = %d, want %d (missing InsertWithTx assignment)", invitee.InviterId, inviter.Id)
	}

	var stored User
	if err := db.First(&stored, invitee.Id).Error; err != nil {
		t.Fatalf("load stored user: %v", err)
	}
	if stored.InviterId != inviter.Id {
		t.Fatalf("stored inviter_id = %d, want %d (missing InsertWithTx assignment)", stored.InviterId, inviter.Id)
	}
}
