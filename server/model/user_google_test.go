package model

import (
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestGoogleUserBindingHelpers(t *testing.T) {
	prevDB := DB
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	DB = db
	t.Cleanup(func() { DB = prevDB })

	if err := DB.AutoMigrate(&User{}); err != nil {
		t.Fatalf("migrate user: %v", err)
	}

	if IsGoogleIdAlreadyTaken("google-sub-123") {
		t.Fatal("google id should be free before insert")
	}

	created := User{Username: "google_user", Password: "password", GoogleId: "google-sub-123"}
	if err := DB.Create(&created).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	if !IsGoogleIdAlreadyTaken("google-sub-123") {
		t.Fatal("google id should be taken after insert")
	}

	found := User{GoogleId: "google-sub-123"}
	if err := found.FillUserByGoogleId(); err != nil {
		t.Fatalf("fill by google id: %v", err)
	}
	if found.Id != created.Id {
		t.Fatalf("expected user id %d, got %d", created.Id, found.Id)
	}
}
