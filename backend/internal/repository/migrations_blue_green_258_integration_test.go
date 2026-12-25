//go:build integration

package repository

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestBlueGreen258PublicProductionUpgrade(t *testing.T) {
	db, conn, _ := specialMigrationFixture(t)
	run := func(q string) {
		t.Helper()
		_, err := db.Exec(q)
		require.NoError(t, err)
	}
	run("DROP SCHEMA public CASCADE; CREATE SCHEMA public")
	entry := blueGreen258Migration
	historicalBlueGreenUpgrade(t, db, []blueGreenMigration{entry})
	wire, err := json.Marshal(blueGreenMigrationPolicy{Version: 1, Migrations: []blueGreenMigration{entry}})
	require.NoError(t, err)
	t.Setenv("SUB2API_BLUE_GREEN_MIGRATIONS", string(wire))
	// 必须覆盖真实应用启动入口，静态审批通过不能替代运行时支持。
	apply := func() error { return ApplyMigrations(t.Context(), db) }
	unchanged := func() {
		t.Helper()
		var valid bool
		require.NoError(t, db.QueryRow(blueGreen258Constraint, blueGreen258OldCheck).Scan(&valid))
		require.True(t, valid)
		require.NoError(t, db.QueryRow("SELECT NOT EXISTS(SELECT 1 FROM schema_migrations WHERE filename=$1)", entry.Filename).Scan(&valid))
		require.True(t, valid)
	}
	for _, table := range []string{"usage_logs", "schema_migrations"} {
		old, err := db.Begin()
		require.NoError(t, err)
		_, err = old.Exec(fmt.Sprintf("LOCK TABLE %s IN ROW EXCLUSIVE MODE", table))
		require.NoError(t, err)
		start := time.Now()
		err = runSpecialMigration(t, conn, entry)
		elapsed := time.Since(start)
		require.NoError(t, old.Rollback())
		require.ErrorContains(t, err, "无法立即获锁")
		require.Less(t, elapsed, time.Second)
		require.False(t, isTransientDatabaseInitializationError(err))
		unchanged()
	}
	for _, tc := range []struct{ change, restore string }{
		{"ALTER TABLE usage_logs DISABLE TRIGGER usage_logs_group_rollup_invalidate_insert", "ALTER TABLE usage_logs ENABLE TRIGGER usage_logs_group_rollup_invalidate_insert"},
		{"ALTER TABLE usage_logs ENABLE ROW LEVEL SECURITY", "ALTER TABLE usage_logs DISABLE ROW LEVEL SECURITY"},
		{"CREATE TABLE sub258() INHERITS(usage_logs)", "DROP TABLE sub258"},
		{"INSERT INTO schema_migrations(filename,checksum) VALUES ('unknown.sql','unknown')", "DELETE FROM schema_migrations WHERE filename='unknown.sql'"},
		{"ALTER TABLE schema_migrations ADD CONSTRAINT reject258 CHECK(filename<>'258_allow_8k_usage_log_image_size.sql')", "ALTER TABLE schema_migrations DROP CONSTRAINT reject258"},
	} {
		run(tc.change)
		require.Error(t, apply(), tc.change)
		run(tc.restore)
		unchanged()
	}
	var before, after int64
	require.NoError(t, db.QueryRow("SELECT pg_relation_filenode('usage_logs')").Scan(&before))
	require.NoError(t, apply())
	require.NoError(t, db.QueryRow("SELECT pg_relation_filenode('usage_logs')").Scan(&after))
	require.Equal(t, before, after)
	var valid bool
	require.NoError(t, db.QueryRow(blueGreen258Constraint, blueGreen258NewCheck).Scan(&valid))
	require.True(t, valid)
	require.NoError(t, apply())
	var count int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM schema_migrations").Scan(&count))
	require.Equal(t, 336, count)
	run("ALTER TABLE usage_logs DROP CONSTRAINT usage_logs_image_billing_size_check; ALTER TABLE usage_logs ADD CONSTRAINT usage_logs_image_billing_size_check CHECK(true) NOT VALID")
	require.ErrorContains(t, apply(), "约束漂移")
}
