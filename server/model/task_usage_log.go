package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Billing-key ranges are the btree-sargable form of a `prefix:` match.
// `LIKE 'video-reserve:%'` is not indexable on PostgreSQL without a
// varchar_pattern_ops index; the next ASCII character after ':' is ';'.
const (
	videoAcceptBillingKeyMin         = "video-accept:"
	videoAcceptBillingKeyMax         = "video-accept;"
	videoTerminalBillingKeyMin       = "video-terminal:"
	videoTerminalBillingKeyMax       = "video-terminal;"
	videoDeliveryRefundBillingKeyMin = "video-delivery-refund:"
	videoDeliveryRefundBillingKeyMax = "video-delivery-refund;"
	videoReserveBillingKeyMin        = "video-reserve:"
	videoReserveBillingKeyMax        = "video-reserve;"

	deferredCursorHarnessUsagePattern = `%"usage_deferred":true%`

	// Column-only SQL predicates shared by row filtering, exclusion counting,
	// and PostgreSQL partial index DDL so predicates never drift.
	deferredUsagePredicateCols             = `other LIKE '` + deferredCursorHarnessUsagePattern + `'`
	legacyTaskAdjPredicateCols             = `type IN (2, 6) AND other LIKE '%"task_id":%' AND other LIKE '%"actual_quota":%' AND request_id <> ''`
	videoReserveBillingKeyRangeSQL         = "billing_key >= '" + videoReserveBillingKeyMin + "' AND billing_key < '" + videoReserveBillingKeyMax + "'"
	typedVideoAdjPredicateCols             = "((billing_key >= '" + videoAcceptBillingKeyMin + "' AND billing_key < '" + videoAcceptBillingKeyMax + "') OR (billing_key >= '" + videoTerminalBillingKeyMin + "' AND billing_key < '" + videoTerminalBillingKeyMax + "') OR (billing_key >= '" + videoDeliveryRefundBillingKeyMin + "' AND billing_key < '" + videoDeliveryRefundBillingKeyMax + "'))"
	deferredUsageMatchSQL                  = `logs.other LIKE '` + deferredCursorHarnessUsagePattern + `'`
	legacyTaskAdjustmentMatchSQL           = `logs.type IN (2, 6) AND logs.other LIKE '%"task_id":%' AND logs.other LIKE '%"actual_quota":%' AND logs.request_id <> ''`
	typedVideoAdjustmentMatchSQL           = "((logs.billing_key >= '" + videoAcceptBillingKeyMin + "' AND logs.billing_key < '" + videoAcceptBillingKeyMax + "') OR (logs.billing_key >= '" + videoTerminalBillingKeyMin + "' AND logs.billing_key < '" + videoTerminalBillingKeyMax + "') OR (logs.billing_key >= '" + videoDeliveryRefundBillingKeyMin + "' AND logs.billing_key < '" + videoDeliveryRefundBillingKeyMax + "'))"
	pairedVideoReserveErrorExistsSQL       = "logs.type = 5 AND logs.request_id <> '' AND EXISTS (SELECT 1 FROM logs AS reservation WHERE reservation.user_id = logs.user_id AND reservation.request_id = logs.request_id AND reservation." + videoReserveBillingKeyRangeSQL + ")"
	logPartialIndexAdvisoryLockID    int64 = 0x6265656674766c69
)

type pgPartialIndexDef struct {
	table     string
	name      string
	keyCols   string
	predicate string
}

func logPartialIndexDefs() []pgPartialIndexDef {
	return []pgPartialIndexDef{
		{
			table:     "logs",
			name:      "idx_logs_video_reserve_user_req",
			keyCols:   "user_id, request_id",
			predicate: videoReserveBillingKeyRangeSQL,
		},
		{
			table:     "logs",
			name:      "idx_logs_usage_deferred_created_at",
			keyCols:   "created_at, type, id",
			predicate: deferredUsagePredicateCols,
		},
		{
			table:     "logs",
			name:      "idx_logs_legacy_task_adj_created_at",
			keyCols:   "created_at, type, id",
			predicate: legacyTaskAdjPredicateCols,
		},
		{
			table:     "logs",
			name:      "idx_logs_video_adj_created_at",
			keyCols:   "created_at, type, id",
			predicate: typedVideoAdjPredicateCols,
		},
	}
}

func quotePGIdent(ident string) string {
	return `"` + strings.ReplaceAll(ident, `"`, `""`) + `"`
}

type pgResolvedTable struct {
	schemaName string
	tableName  string
	tableOID   int64
	skip       bool
}

// ensurePGPartialIndexes creates PostgreSQL partial indexes concurrently
// without blocking writes. Uses a single dedicated *sql.Conn with a
// non-blocking session advisory lock, schema-qualified DDL, indrelid/key-column
// verification, and per-table active-build detection so concurrent blue-green
// slots never race or drop active builds.
func ensurePGPartialIndexes(db *gorm.DB, lockID int64, label string, defs []pgPartialIndexDef) error {
	if db == nil || db.Dialector == nil || db.Dialector.Name() != "postgres" || len(defs) == 0 {
		return nil
	}
	sqlDB, err := db.DB()
	if err != nil {
		return fmt.Errorf("%s index migration failed to get sql.DB: %w", label, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("%s index migration failed to acquire dedicated connection: %w", label, err)
	}
	defer conn.Close()

	var locked bool
	if err := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1)", lockID).Scan(&locked); err != nil {
		return fmt.Errorf("%s index migration failed to acquire advisory lock: %w", label, err)
	}
	if !locked {
		common.SysLog(fmt.Sprintf("skipping PostgreSQL %s partial index check: another instance holds the advisory lock", label))
		return nil
	}
	defer func() {
		unlockCtx, unlockCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer unlockCancel()
		_, _ = conn.ExecContext(unlockCtx, "SELECT pg_advisory_unlock($1)", lockID)
	}()

	resolvedTables := make(map[string]pgResolvedTable, len(defs))
	for _, def := range defs {
		tbl, ok := resolvedTables[def.table]
		if !ok {
			var schemaName, tableName string
			var tableOID int64
			err = conn.QueryRowContext(ctx, `
				SELECT n.nspname, c.relname, c.oid
				FROM pg_class c
				JOIN pg_namespace n ON n.oid = c.relnamespace
				WHERE c.oid = to_regclass($1)
			`, def.table).Scan(&schemaName, &tableName, &tableOID)
			if err != nil {
				// Table not created yet (or unreachable via search_path); skip safely.
				resolvedTables[def.table] = pgResolvedTable{skip: true}
				continue
			}
			var activeBuilds int
			if err := conn.QueryRowContext(ctx, "SELECT count(*) FROM pg_stat_progress_create_index WHERE relid = $1", tableOID).Scan(&activeBuilds); err != nil {
				return fmt.Errorf("%s index migration failed to inspect pg_stat_progress_create_index for %s: %w", label, def.table, err)
			}
			if activeBuilds > 0 {
				qualifiedTable := quotePGIdent(schemaName) + "." + quotePGIdent(tableName)
				common.SysLog(fmt.Sprintf("skipping PostgreSQL %s partial index check: %d build(s) already active on %s", label, activeBuilds, qualifiedTable))
				resolvedTables[def.table] = pgResolvedTable{skip: true}
				continue
			}
			tbl = pgResolvedTable{schemaName: schemaName, tableName: tableName, tableOID: tableOID}
			resolvedTables[def.table] = tbl
		}
		if tbl.skip {
			continue
		}
		qualifiedTable := quotePGIdent(tbl.schemaName) + "." + quotePGIdent(tbl.tableName)

		var idxRelID int64
		var valid bool
		var keyCols string
		err := conn.QueryRowContext(ctx, `
			SELECT i.indrelid, i.indisvalid,
			       COALESCE((
			           SELECT string_agg(a.attname, ', ' ORDER BY k.ord)
			           FROM unnest(i.indkey) WITH ORDINALITY AS k(attnum, ord)
			           LEFT JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum
			       ), '') AS key_cols
			FROM pg_class c
			JOIN pg_namespace n ON n.oid = c.relnamespace
			JOIN pg_index i ON i.indexrelid = c.oid
			WHERE n.nspname = $1 AND c.relname = $2
		`, tbl.schemaName, def.name).Scan(&idxRelID, &valid, &keyCols)
		if err == nil {
			if idxRelID != tbl.tableOID {
				common.SysError(fmt.Sprintf("%s partial index %s.%s belongs to unexpected table oid=%d (expected %d); skipping", label, tbl.schemaName, def.name, idxRelID, tbl.tableOID))
				continue
			}
			if valid {
				if keyCols != def.keyCols {
					common.SysError(fmt.Sprintf("%s partial index %s.%s has unexpected key columns (%s != %s); manual review required", label, tbl.schemaName, def.name, keyCols, def.keyCols))
				}
				continue
			}
			qualifiedIdx := quotePGIdent(tbl.schemaName) + "." + quotePGIdent(def.name)
			common.SysLog(fmt.Sprintf("dropping invalid PostgreSQL %s index before recreate: %s", label, qualifiedIdx))
			if _, err := conn.ExecContext(ctx, "DROP INDEX CONCURRENTLY IF EXISTS "+qualifiedIdx); err != nil {
				return fmt.Errorf("failed to drop invalid %s index %s: %w", label, qualifiedIdx, err)
			}
		}
		createSQL := fmt.Sprintf(
			"CREATE INDEX CONCURRENTLY IF NOT EXISTS %s ON %s (%s) WHERE %s",
			quotePGIdent(def.name),
			qualifiedTable,
			def.keyCols,
			def.predicate,
		)
		common.SysLog(fmt.Sprintf("creating PostgreSQL %s partial index concurrently: %s.%s", label, tbl.schemaName, def.name))
		if _, err := conn.ExecContext(ctx, createSQL); err != nil {
			return fmt.Errorf("failed to create %s index %s.%s: %w", label, tbl.schemaName, def.name, err)
		}
	}
	return nil
}

var logEmptyStringDefaultColumns = []string{
	"request_id",
	"entry_host",
	"pricebook_id",
	"pricing_version",
	"billing_currency",
}

func unusedLogIndexNames() []string {
	return []string{
		"idx_logs_site_variant",
		"idx_logs_entry_host",
		"idx_logs_token_site_scope",
		"idx_logs_pricebook_id",
		"idx_logs_pricing_version",
		"idx_logs_billing_currency",
	}
}

func buildDropPGLogEmptyStringDefaultsSQL(schemaName, tableName string, cols []string) string {
	if len(cols) == 0 {
		return ""
	}
	parts := make([]string, 0, len(cols))
	for _, col := range cols {
		parts = append(parts, "ALTER COLUMN "+quotePGIdent(col)+" DROP DEFAULT")
	}
	return fmt.Sprintf(
		"ALTER TABLE %s.%s %s",
		quotePGIdent(schemaName),
		quotePGIdent(tableName),
		strings.Join(parts, ", "),
	)
}

// dropPGLogEmptyStringDefaults removes legacy ”::character varying defaults
// from the five Log varchar columns before AutoMigrate runs. On
// gorm.io/driver/postgres@v1.5.2, empty string defaults fail regex parsing in
// ColumnTypes and trigger an ACCESS EXCLUSIVE `ALTER COLUMN ... TYPE varchar(N)`
// on every startup even when tags omit `default:”`.
func dropPGLogEmptyStringDefaults(db *gorm.DB) error {
	if db == nil || db.Dialector == nil || db.Dialector.Name() != "postgres" {
		return nil
	}
	sqlDB, err := db.DB()
	if err != nil {
		common.SysError("log default cleanup failed to get sql.DB: " + err.Error())
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		common.SysError("log default cleanup failed to acquire dedicated connection: " + err.Error())
		return nil
	}
	defer conn.Close()

	var schemaName, tableName string
	var tableOID int64
	err = conn.QueryRowContext(ctx, `
		SELECT n.nspname, c.relname, c.oid
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.oid = to_regclass('logs')
	`).Scan(&schemaName, &tableName, &tableOID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			common.SysError("log default cleanup failed to resolve logs table: " + err.Error())
		}
		return nil
	}

	rows, err := conn.QueryContext(ctx, `
		SELECT a.attname
		FROM pg_attribute a
		JOIN pg_attrdef ad ON ad.adrelid = a.attrelid AND ad.adnum = a.attnum
		WHERE a.attrelid = $1
		  AND NOT a.attisdropped
		  AND a.attname IN ('request_id', 'entry_host', 'pricebook_id', 'pricing_version', 'billing_currency')
		  AND pg_get_expr(ad.adbin, ad.adrelid) = $2
	`, tableOID, "''::character varying")
	if err != nil {
		common.SysError("log default cleanup failed to inspect column defaults: " + err.Error())
		return nil
	}
	found := make(map[string]struct{}, len(logEmptyStringDefaultColumns))
	for rows.Next() {
		var col string
		if scanErr := rows.Scan(&col); scanErr != nil {
			_ = rows.Close()
			common.SysError("log default cleanup failed to scan column default: " + scanErr.Error())
			return nil
		}
		found[col] = struct{}{}
	}
	if err := rows.Close(); err != nil {
		common.SysError("log default cleanup failed to close rows: " + err.Error())
		return nil
	}
	if err := rows.Err(); err != nil {
		common.SysError("log default cleanup row iteration failed: " + err.Error())
		return nil
	}

	matched := make([]string, 0, len(found))
	for _, col := range logEmptyStringDefaultColumns {
		if _, ok := found[col]; ok {
			matched = append(matched, col)
		}
	}
	if len(matched) == 0 {
		return nil
	}

	ddl := buildDropPGLogEmptyStringDefaultsSQL(schemaName, tableName, matched)
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		common.SysError("log default cleanup failed to start transaction: " + err.Error())
		return nil
	}
	defer func() {
		_ = tx.Rollback()
	}()
	if _, err := tx.ExecContext(ctx, "SET LOCAL lock_timeout = '3s'"); err != nil {
		common.SysError("log default cleanup failed to set lock_timeout: " + err.Error())
		return nil
	}
	if _, err := tx.ExecContext(ctx, ddl); err != nil {
		common.SysError(fmt.Sprintf("log default cleanup skipped (will retry on next boot): %v", err))
		return nil
	}
	if err := tx.Commit(); err != nil {
		common.SysError(fmt.Sprintf("log default cleanup commit failed (will retry on next boot): %v", err))
		return nil
	}
	common.SysLog(fmt.Sprintf("dropped legacy empty-string defaults on %s.%s: %s", schemaName, tableName, strings.Join(matched, ", ")))
	return nil
}

// dropPGUnusedIndexes drops unused non-primary, non-unique PostgreSQL indexes
// concurrently using the same advisory-lock and active-build guards as
// ensurePGPartialIndexes.
func dropPGUnusedIndexes(db *gorm.DB, lockID int64, label, table string, indexNames []string) error {
	if db == nil || db.Dialector == nil || db.Dialector.Name() != "postgres" || len(indexNames) == 0 {
		return nil
	}
	sqlDB, err := db.DB()
	if err != nil {
		return fmt.Errorf("%s unused index cleanup failed to get sql.DB: %w", label, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("%s unused index cleanup failed to acquire dedicated connection: %w", label, err)
	}
	defer conn.Close()

	var locked bool
	if err := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1)", lockID).Scan(&locked); err != nil {
		return fmt.Errorf("%s unused index cleanup failed to acquire advisory lock: %w", label, err)
	}
	if !locked {
		common.SysLog(fmt.Sprintf("skipping PostgreSQL %s unused index cleanup: another instance holds the advisory lock", label))
		return nil
	}
	defer func() {
		unlockCtx, unlockCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer unlockCancel()
		_, _ = conn.ExecContext(unlockCtx, "SELECT pg_advisory_unlock($1)", lockID)
	}()

	var schemaName, tableName string
	var tableOID int64
	err = conn.QueryRowContext(ctx, `
		SELECT n.nspname, c.relname, c.oid
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.oid = to_regclass($1)
	`, table).Scan(&schemaName, &tableName, &tableOID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("%s unused index cleanup failed to resolve %s: %w", label, table, err)
	}

	var activeBuilds int
	if err := conn.QueryRowContext(ctx, "SELECT count(*) FROM pg_stat_progress_create_index WHERE relid = $1", tableOID).Scan(&activeBuilds); err != nil {
		return fmt.Errorf("%s unused index cleanup failed to inspect pg_stat_progress_create_index for %s: %w", label, table, err)
	}
	if activeBuilds > 0 {
		qualifiedTable := quotePGIdent(schemaName) + "." + quotePGIdent(tableName)
		common.SysLog(fmt.Sprintf("skipping PostgreSQL %s unused index cleanup: %d build(s) already active on %s", label, activeBuilds, qualifiedTable))
		return nil
	}

	for _, idxName := range indexNames {
		var idxRelID int64
		var isPrimary, isUnique bool
		err := conn.QueryRowContext(ctx, `
			SELECT i.indrelid, i.indisprimary, i.indisunique
			FROM pg_class c
			JOIN pg_namespace n ON n.oid = c.relnamespace
			JOIN pg_index i ON i.indexrelid = c.oid
			WHERE n.nspname = $1 AND c.relname = $2
		`, schemaName, idxName).Scan(&idxRelID, &isPrimary, &isUnique)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return fmt.Errorf("%s unused index cleanup failed to inspect index %s.%s: %w", label, schemaName, idxName, err)
		}
		if idxRelID != tableOID || isPrimary || isUnique {
			common.SysError(fmt.Sprintf("%s unused index %s.%s failed safety check (indrelid=%d expected=%d primary=%v unique=%v); skipping", label, schemaName, idxName, idxRelID, tableOID, isPrimary, isUnique))
			continue
		}
		qualifiedIdx := quotePGIdent(schemaName) + "." + quotePGIdent(idxName)
		common.SysLog(fmt.Sprintf("dropping unused PostgreSQL %s index concurrently: %s", label, qualifiedIdx))
		if _, err := conn.ExecContext(ctx, "DROP INDEX CONCURRENTLY IF EXISTS "+qualifiedIdx); err != nil {
			return fmt.Errorf("failed to drop unused %s index %s: %w", label, qualifiedIdx, err)
		}
	}
	return nil
}

// DropUnusedLogIndexesWithDB removes the six legacy single-column Log indexes
// that have no WHERE callers. Uses concurrent drop on PostgreSQL and standard
// migrator DropIndex on other dialects.
func DropUnusedLogIndexesWithDB(db *gorm.DB) error {
	if db == nil || db.Dialector == nil {
		return nil
	}
	if db.Dialector.Name() == "postgres" {
		return dropPGUnusedIndexes(db, logPartialIndexAdvisoryLockID, "log", "logs", unusedLogIndexNames())
	}
	for _, name := range unusedLogIndexNames() {
		if db.Migrator().HasIndex(&Log{}, name) {
			if err := db.Migrator().DropIndex(&Log{}, name); err != nil {
				return fmt.Errorf("failed to drop unused log index %s: %w", name, err)
			}
		}
	}
	return nil
}

// EnsureLogQueryIndexesWithDB creates PostgreSQL partial indexes supporting
// fast admin/user log filtering and exclusion counting without blocking writes,
// and drops the six unused legacy single-column Log indexes.
func EnsureLogQueryIndexesWithDB(db *gorm.DB) error {
	if err := ensurePGPartialIndexes(db, logPartialIndexAdvisoryLockID, "log", logPartialIndexDefs()); err != nil {
		return err
	}
	return dropPGUnusedIndexes(db, logPartialIndexAdvisoryLockID, "log", "logs", unusedLogIndexNames())
}

// Only the console request view folds adjustment rows. The stored journal and
// statistics queries continue to use their original amounts and row identities.
//
// Hide children by typed identity. Do not correlate JSON blobs against the full
// log table: `other LIKE '%"is_task":true%'` cannot use an index.
func excludeTaskAdjustments(tx *gorm.DB) *gorm.DB {
	return excludeTaskAdjustmentsForUser(tx, 0)
}

func excludeTaskAdjustmentsForUser(tx *gorm.DB, userID int) *gorm.DB {
	// Legacy task settlement rows carry task_id plus actual_quota. They are not
	// receipts; projectTaskUsageLogs still reads them after the page is loaded.
	// Guard all nullable columns explicitly so 3-valued SQL logic matches
	// positive exclusion counts.
	tx = tx.Where("(logs.type IS NULL OR logs.other IS NULL OR logs.request_id IS NULL OR NOT (" + legacyTaskAdjustmentMatchSQL + "))")
	// Video journals keep reserve / accept / terminal / delivery-refund as separate
	// rows. Only video-reserve:* is a receipt. NULL billing_key must stay visible:
	// SQL inequality on NULL is unknown and would otherwise drop ordinary usage.
	// Inline literals keep PostgreSQL partial-index predicate matching deterministic.
	tx = tx.Where("(logs.billing_key IS NULL OR NOT " + typedVideoAdjustmentMatchSQL + ")")
	// Failed submissions also write a same-request error row with empty other.
	// Single-user queries materialize the user's reserve-key set via IN; admin
	// queries use EXISTS backed by idx_logs_video_reserve_user_req.
	// Do not LIKE-scan the log table.
	if userID > 0 {
		return tx.Where("(logs.type IS NULL OR logs.user_id IS NULL OR logs.type <> ? OR logs.user_id <> ? OR logs.request_id IS NULL OR logs.request_id = '' OR logs.request_id NOT IN (SELECT reservation.request_id FROM logs AS reservation WHERE reservation.user_id = ? AND reservation.request_id <> '' AND reservation."+videoReserveBillingKeyRangeSQL+"))",
			LogTypeError, userID, userID)
	}
	return tx.Where("(logs.type IS NULL OR logs.type <> ? OR logs.request_id IS NULL OR logs.request_id = '' OR NOT EXISTS (SELECT 1 FROM logs AS reservation WHERE reservation.user_id = logs.user_id AND reservation.request_id = logs.request_id AND reservation."+videoReserveBillingKeyRangeSQL+"))",
		LogTypeError)
}

func projectTaskUsageLogs(logs []*Log) error {
	return projectTaskUsageLogsWithMode(logs, true)
}

func projectTaskUsageLogsForAdmin(logs []*Log) error {
	return projectTaskUsageLogsWithMode(logs, false)
}

func projectTaskUsageLogsWithMode(logs []*Log, customerFacing bool) error {
	// One bounded batch per page, avoiding one task-table scan per row.
	cast := "CAST(private_data AS TEXT)"
	if common.UsingMySQL {
		cast = "CAST(private_data AS CHAR)"
	}
	clauses := []string{}
	args := []interface{}{}
	for _, log := range logs {
		other, _ := common.StrToMap(log.Other)
		if log.Type != LogTypeConsume || (other["is_task"] != true && other["video_submission"] != true) || log.RequestId == "" {
			continue
		}
		if taskID, ok := other["task_id"].(string); other["video_submission"] == true && ok && taskID != "" {
			// The reserve belongs to the first channel; a journaled face
			// fallback changes the task's channel. Check that history below.
			clauses = append(clauses, "(user_id = ? AND task_id = ?)")
			args = append(args, log.UserId, taskID)
		} else {
			clauses = append(clauses, "(user_id = ? AND channel_id = ? AND "+cast+" LIKE ? ESCAPE '!')")
			args = append(args, log.UserId, log.ChannelId, "%"+escapeLikeLiteral(log.RequestId)+"%")
		}
	}
	if len(clauses) == 0 {
		return nil
	}
	var tasks []Task
	if err := DB.Where(strings.Join(clauses, " OR "), args...).Find(&tasks).Error; err != nil {
		return err
	}

	for _, log := range logs {
		other, err := common.StrToMap(log.Other)
		if err != nil || log.Type != LogTypeConsume || (other["is_task"] != true && other["video_submission"] != true) || log.RequestId == "" {
			continue
		}
		var task *Task
		for i := range tasks {
			candidate := &tasks[i]
			identityMatches := candidate.PrivateData.FundingRequestID == log.RequestId
			// New submission journals carry the public task ID. Some adapters
			// use that ID, rather than the HTTP request ID, for funding.
			if taskID, ok := other["task_id"].(string); other["video_submission"] == true && ok && taskID != "" {
				identityMatches = candidate.TaskID == taskID
			}
			channelMatches := candidate.ChannelId == log.ChannelId
			if other["video_submission"] == true && candidate.PrivateData.VideoSubmissionID != "" && candidate.PrivateData.VideoSubmitAttempt >= 1 && candidate.PrivateData.VideoFaceFallback != nil {
				channelMatches = channelMatches || candidate.PrivateData.VideoFaceFallback.ChannelID == log.ChannelId
			}
			if candidate.UserId == log.UserId && channelMatches && identityMatches && candidate.Group == log.Group && candidate.PrivateData.TokenId == log.TokenId && taskUsageMarket(candidate.PrivateData.WalletMarket) == taskUsageMarket(log.Market) {
				if task != nil {
					task = nil
					break
				} // Ambiguous legacy identity: retain the journal row.
				task = candidate
			}
		}
		if task == nil {
			// A task may have been pruned while its journal is retained. The
			// reservation plus committed adjustments still gives the paid net.
			var adjustments []Log
			query := LOG_DB.Where("user_id = ? AND token_id = ? AND request_id = ? AND market = ?", log.UserId, log.TokenId, log.RequestId, log.Market)
			publicTask, _ := other["task_id"].(string)
			typedReserve := other["video_submission"] == true && publicTask != "" && log.BillingKey != nil && *log.BillingKey == "video-reserve:"+publicTask
			if typedReserve {
				query = query.Where("channel_id = ? OR billing_key IN ?", log.ChannelId, []string{"video-accept:" + publicTask, "video-terminal:" + publicTask, "video-delivery-refund:" + publicTask})
			} else {
				query = query.Where("channel_id = ?", log.ChannelId)
			}
			if err := query.Where("other LIKE ? AND (other LIKE ? OR other LIKE ?)", `%"task_id":%`, `%"actual_quota":%`, `%"video_submission":true%`).Where("id <> ?", log.Id).Order("id asc").Find(&adjustments).Error; err != nil {
				return err
			}
			net := log.Quota
			finalChannel := log.ChannelId
			prunedTokens := 0
			otherChanged := false
			if customerFacing {
				otherChanged = sanitizeOtherVideoSecondBilling(other)
			}
			for _, adjustment := range adjustments {
				detail, _ := common.StrToMap(adjustment.Other)
				if expected, ok := other["task_id"].(string); ok && expected != "" && detail["task_id"] != expected {
					continue
				}
				if adjustment.Group != log.Group || detail["task_id"] == nil {
					continue
				}
				if adjustment.Type == LogTypeRefund {
					net -= adjustment.Quota
				} else if adjustment.Type == LogTypeConsume {
					net += adjustment.Quota
				} else {
					continue
				}
				if typedReserve && adjustment.BillingKey != nil && (*adjustment.BillingKey == "video-accept:"+publicTask || *adjustment.BillingKey == "video-terminal:"+publicTask || *adjustment.BillingKey == "video-delivery-refund:"+publicTask) {
					finalChannel = adjustment.ChannelId
				}
				other["task_id"] = detail["task_id"]
				other["actual_total_tokens"] = detail["actual_total_tokens"]
				if tokens := videoTokenBillingTotalTokens(detail["video_second_billing"]); tokens > 0 {
					prunedTokens = tokens
				} else if tokens := positiveIntFromAny(detail["actual_total_tokens"]); tokens > 0 {
					prunedTokens = tokens
				}
				if rawSB, exists := detail["video_second_billing"]; exists {
					if customerFacing {
						if sbMap, ok := rawSB.(map[string]any); ok {
							if sb := sanitizeVideoSecondBilling(sbMap); sb != nil {
								other["video_second_billing"] = sb
							} else {
								delete(other, "video_second_billing")
							}
						} else {
							delete(other, "video_second_billing")
						}
					} else {
						other["video_second_billing"] = rawSB
					}
				}
				if customerFacing && positiveAnyFloat(detail["billing_shortfall_quota"]) {
					delete(other, "video_second_billing")
				}
				other["task_usage_state"] = "settled"
			}
			if other["task_usage_state"] != nil {
				other["task_reserved_quota"] = log.Quota
				other["task_adjustment_quota"] = net - log.Quota
				log.Quota = net
				if net > 0 && log.CompletionTokens == 0 && prunedTokens > 0 {
					log.CompletionTokens = prunedTokens
				}
				projectTaskUsageChannel(log, other, finalChannel, nil)
				log.Other = common.MapToJsonStr(other)
			} else if otherChanged {
				log.Other = common.MapToJsonStr(other)
			}
			continue
		}
		reserved := log.Quota
		projectTaskUsageChannel(log, other, task.ChannelId, VideoFallbackHistory(task))
		if !customerFacing {
			if pool := strings.TrimSpace(task.PrivateData.ExecPool); pool != "" {
				admin, _ := other["admin_info"].(map[string]interface{})
				if admin == nil {
					admin = map[string]interface{}{}
				}
				admin["exec_pool"] = pool
				other["admin_info"] = admin
			}
		}
		other["task_id"] = task.TaskID
		if official := OfficialVideoTaskID(task); official != "" {
			other["official_task_id"] = official
		}
		if customerFacing {
			if sb := PublicTaskVideoSecondBilling(task); sb != nil {
				other["video_second_billing"] = sb
			} else {
				delete(other, "video_second_billing")
			}
		} else if bc := task.PrivateData.BillingContext; bc != nil && len(bc.VideoSecondBilling) > 0 {
			other["video_second_billing"] = bc.VideoSecondBilling
		} else if sb := PublicTaskVideoSecondBilling(task); sb != nil {
			other["video_second_billing"] = sb
		}
		other["task_usage_state"] = "pending"
		other["task_delivery_state"] = task.PrivateData.VideoDeliveryState
		other["task_reserved_quota"] = reserved
		// Only a submission that is genuinely awaiting provider confirmation is
		// going to be refunded at the deadline. A healthy generation projects as
		// pending too (its reservation is still held), and promising it a refund
		// time would be a lie.
		if task.PrivateData.UpstreamTaskID == "" && (task.Status == TaskStatusSubmitting || task.Status == TaskStatusReconciling) {
			if deadline := VideoTaskReconcileDeadline(task); deadline > 0 {
				other["task_reconcile_deadline"] = deadline
			}
		}
		if task.PrivateData.BillingState == TaskBillingSettled || task.PrivateData.BillingState == TaskBillingRefunded {
			other["task_usage_state"] = "completed"
			if task.Status == TaskStatusFailure {
				other["task_usage_state"] = "failed"
			}
			// The stored delta is only the latest transition (a settled task may
			// subsequently be refunded). Show the cumulative paid adjustment.
			other["billing_shortfall_quota"] = task.PrivateData.BillingShortfallQuota
			log.Quota = task.Quota - int(task.PrivateData.BillingShortfallQuota)
			other["task_adjustment_quota"] = log.Quota - reserved
			if tokens := SettledTaskCompletionTokens(task, other); tokens > 0 {
				log.CompletionTokens = tokens
			}
			if task.FinishTime > task.SubmitTime {
				log.UseTime = int(task.FinishTime - task.SubmitTime)
			}
		}
		log.Other = common.MapToJsonStr(other)
	}
	return nil
}

// Operator metadata is read-only and formatUserLogs removes admin_info. The
// stored reserve/adjustment journal and channel statistics are not rewritten.
func projectTaskUsageChannel(log *Log, other map[string]interface{}, finalChannel int, history []VideoFaceFallback) {
	if finalChannel == log.ChannelId {
		return
	}
	admin, _ := other["admin_info"].(map[string]interface{})
	if admin == nil {
		admin = map[string]interface{}{}
	}
	channels := []int{log.ChannelId}
	if len(history) > 0 && history[0].ChannelID == log.ChannelId {
		for _, attempt := range history[1:] {
			channels = append(channels, attempt.ChannelID)
		}
	}
	admin["use_channel"] = append(channels, finalChannel)
	// These describe the first attempt, not the final channel's key/affinity.
	delete(admin, "is_multi_key")
	delete(admin, "multi_key_index")
	delete(admin, "channel_affinity")
	other["admin_info"] = admin
	log.ChannelId = finalChannel
}

func taskUsageMarket(market string) string {
	if market == "" {
		return WalletMarketDomestic
	}
	return market
}
