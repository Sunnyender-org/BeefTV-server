package model

import (
	"database/sql"
	"sync"
	"testing"

	"gorm.io/gorm/schema"
)

func TestLogSchemaDropsUnusedIndexesAndEmptyStringDefaults(t *testing.T) {
	db := setupConsumeLogTestDB(t)

	var indexNames []string
	if err := db.Raw(`SELECT name FROM sqlite_master WHERE type = 'index' AND tbl_name = 'logs'`).Scan(&indexNames).Error; err != nil {
		t.Fatalf("failed to list logs indexes: %v", err)
	}
	indexSet := make(map[string]struct{}, len(indexNames))
	for _, name := range indexNames {
		indexSet[name] = struct{}{}
	}

	droppedIndexes := []string{
		"idx_logs_site_variant",
		"idx_logs_entry_host",
		"idx_logs_token_site_scope",
		"idx_logs_pricebook_id",
		"idx_logs_pricing_version",
		"idx_logs_billing_currency",
	}
	for _, idx := range droppedIndexes {
		if _, exists := indexSet[idx]; exists {
			t.Errorf("expected unused index %q to be absent on logs", idx)
		}
	}

	keptIndexes := []string{
		"idx_logs_request_id",
		"ux_logs_billing_key",
		"idx_logs_market",
		"idx_created_at_type",
		"idx_uid_type_cat",
	}
	for _, idx := range keptIndexes {
		if _, exists := indexSet[idx]; !exists {
			t.Errorf("expected index %q to exist on logs (got %v)", idx, indexNames)
		}
	}

	parsed, err := schema.Parse(&Log{}, &sync.Map{}, db.NamingStrategy)
	if err != nil {
		t.Fatalf("failed to parse Log schema: %v", err)
	}
	noDefaultCols := []string{
		"request_id",
		"entry_host",
		"pricebook_id",
		"pricing_version",
		"billing_currency",
	}
	for _, col := range noDefaultCols {
		field, ok := parsed.FieldsByDBName[col]
		if !ok {
			t.Fatalf("missing Log schema field for column %q", col)
		}
		if field.HasDefaultValue {
			t.Errorf("expected column %q HasDefaultValue=false, got true (default=%q)", col, field.DefaultValue)
		}
	}

	entry := &Log{
		UserId: 1,
		Type:   LogTypeConsume,
	}
	if err := db.Create(entry).Error; err != nil {
		t.Fatalf("failed to insert Log row: %v", err)
	}

	var reqID, entryHost, pricebookID, pricingVersion, billingCurrency sql.NullString
	var market, siteVariant, tokenSiteScope sql.NullString
	row := db.Raw(
		`SELECT request_id, entry_host, pricebook_id, pricing_version, billing_currency, market, site_variant, token_site_scope FROM logs WHERE id = ?`,
		entry.Id,
	).Row()
	if err := row.Scan(&reqID, &entryHost, &pricebookID, &pricingVersion, &billingCurrency, &market, &siteVariant, &tokenSiteScope); err != nil {
		t.Fatalf("failed to query inserted Log row: %v", err)
	}

	emptyChecks := []struct {
		name string
		val  sql.NullString
	}{
		{"request_id", reqID},
		{"entry_host", entryHost},
		{"pricebook_id", pricebookID},
		{"pricing_version", pricingVersion},
		{"billing_currency", billingCurrency},
	}
	for _, c := range emptyChecks {
		if !c.val.Valid || c.val.String != "" {
			t.Errorf("expected %s to be non-NULL empty string, got valid=%v val=%q", c.name, c.val.Valid, c.val.String)
		}
	}

	defaultChecks := []struct {
		name string
		val  sql.NullString
		want string
	}{
		{"market", market, "domestic"},
		{"site_variant", siteVariant, "cn"},
		{"token_site_scope", tokenSiteScope, "domestic"},
	}
	for _, c := range defaultChecks {
		if !c.val.Valid || c.val.String != c.want {
			t.Errorf("expected %s=%q, got valid=%v val=%q", c.name, c.want, c.val.Valid, c.val.String)
		}
	}
}

func TestDropUnusedLogIndexesRemovesLegacyIndexesAndPreservesActive(t *testing.T) {
	db := setupConsumeLogTestDB(t)

	legacy := []struct {
		name string
		col  string
	}{
		{"idx_logs_site_variant", "site_variant"},
		{"idx_logs_entry_host", "entry_host"},
		{"idx_logs_token_site_scope", "token_site_scope"},
		{"idx_logs_pricebook_id", "pricebook_id"},
		{"idx_logs_pricing_version", "pricing_version"},
		{"idx_logs_billing_currency", "billing_currency"},
	}
	for _, item := range legacy {
		if err := db.Exec("CREATE INDEX IF NOT EXISTS " + item.name + " ON logs (" + item.col + ")").Error; err != nil {
			t.Fatalf("failed to create legacy index %s: %v", item.name, err)
		}
	}

	// AutoMigrate alone never drops indexes no longer declared on Log.
	if err := db.AutoMigrate(&Log{}); err != nil {
		t.Fatalf("AutoMigrate failed: %v", err)
	}
	for _, item := range legacy {
		if !db.Migrator().HasIndex(&Log{}, item.name) {
			t.Fatalf("expected legacy index %s to survive AutoMigrate before cleanup", item.name)
		}
	}

	if err := DropUnusedLogIndexesWithDB(db); err != nil {
		t.Fatalf("DropUnusedLogIndexesWithDB failed: %v", err)
	}
	for _, item := range legacy {
		if db.Migrator().HasIndex(&Log{}, item.name) {
			t.Errorf("expected legacy index %s to be dropped", item.name)
		}
	}

	keptIndexes := []string{
		"idx_logs_request_id",
		"ux_logs_billing_key",
		"idx_logs_market",
		"idx_created_at_type",
		"idx_uid_type_cat",
	}
	for _, idx := range keptIndexes {
		if !db.Migrator().HasIndex(&Log{}, idx) {
			t.Errorf("expected active index %s to be preserved", idx)
		}
	}

	// Second run must be an idempotent no-op.
	if err := DropUnusedLogIndexesWithDB(db); err != nil {
		t.Fatalf("second DropUnusedLogIndexesWithDB failed: %v", err)
	}
}

func TestBuildDropPGLogEmptyStringDefaultsSQL(t *testing.T) {
	if got := buildDropPGLogEmptyStringDefaultsSQL("public", "logs", nil); got != "" {
		t.Fatalf("expected empty DDL for nil cols, got %q", got)
	}

	gotSubset := buildDropPGLogEmptyStringDefaultsSQL("public", "logs", []string{"request_id", "entry_host"})
	wantSubset := `ALTER TABLE "public"."logs" ALTER COLUMN "request_id" DROP DEFAULT, ALTER COLUMN "entry_host" DROP DEFAULT`
	if gotSubset != wantSubset {
		t.Fatalf("subset DDL mismatch:\ngot:  %s\nwant: %s", gotSubset, wantSubset)
	}

	gotFull := buildDropPGLogEmptyStringDefaultsSQL("public", "logs", logEmptyStringDefaultColumns)
	wantFull := `ALTER TABLE "public"."logs" ALTER COLUMN "request_id" DROP DEFAULT, ALTER COLUMN "entry_host" DROP DEFAULT, ALTER COLUMN "pricebook_id" DROP DEFAULT, ALTER COLUMN "pricing_version" DROP DEFAULT, ALTER COLUMN "billing_currency" DROP DEFAULT`
	if gotFull != wantFull {
		t.Fatalf("full DDL mismatch:\ngot:  %s\nwant: %s", gotFull, wantFull)
	}

	if err := dropPGLogEmptyStringDefaults(nil); err != nil {
		t.Fatalf("expected nil db to be no-op, got %v", err)
	}
	db := setupConsumeLogTestDB(t)
	if err := dropPGLogEmptyStringDefaults(db); err != nil {
		t.Fatalf("expected sqlite db to be no-op, got %v", err)
	}
}
