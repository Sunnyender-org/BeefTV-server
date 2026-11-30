package model

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestNewGormConfigIgnoresRecordNotFoundAndLogsRealErrors(t *testing.T) {
	defaultCfg := newGormConfig()
	if !defaultCfg.PrepareStmt {
		t.Fatal("expected PrepareStmt to remain enabled")
	}
	if defaultCfg.Logger == nil {
		t.Fatal("expected explicit GORM logger to be configured")
	}

	var buf bytes.Buffer
	db, err := gorm.Open(sqlite.Open(":memory:"), newGormConfigForWriter(&buf))
	if err != nil {
		t.Fatalf("open sqlite memory db: %v", err)
	}
	type sampleRow struct {
		ID string `gorm:"primaryKey"`
	}
	if err := db.AutoMigrate(&sampleRow{}); err != nil {
		t.Fatalf("automigrate: %v", err)
	}

	// Production logger config must stay silent on expected record-not-found lookups.
	var missing sampleRow
	err = db.WithContext(context.Background()).First(&missing, "id = ?", "missing-key").Error
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("expected ErrRecordNotFound, got %v", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("expected no log output for record-not-found, got: %s", buf.String())
	}

	// Real SQL errors must still be logged.
	if err := db.Exec("SELECT * FROM nonexistent_table_for_logger_test").Error; err == nil {
		t.Fatal("expected SQL error on nonexistent table")
	}
	if buf.Len() == 0 {
		t.Fatal("expected real SQL error to be logged")
	}
}
