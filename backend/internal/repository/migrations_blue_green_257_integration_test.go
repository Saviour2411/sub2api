//go:build integration

package repository

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestBlueGreen257ProductionUpgrade(t *testing.T) {
	db, conn, _ := specialMigrationFixture(t)
	run := func(q string) {
		t.Helper()
		_, err := db.Exec(q)
		require.NoError(t, err)
	}
	run("DROP SCHEMA public CASCADE; CREATE SCHEMA public")
	entry := blueGreen257Migration
	policy := &blueGreenMigrationPolicy{Version: 1, Migrations: []blueGreenMigration{entry}}
	files := historicalBlueGreenUpgrade(t, db, policy.Migrations)
	apply := func() error {
		return applyMigrationsFSWithPolicy(context.Background(), db, files, policy)
	}
	check := func(query string) {
		t.Helper()
		var ok bool
		require.NoError(t, db.QueryRow(query).Scan(&ok))
		require.True(t, ok, query)
	}
	unchanged := func() {
		t.Helper()
		check(`SELECT NOT EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid='groups'::regclass
			AND attname='image_price_8k' AND NOT attisdropped)
			AND NOT EXISTS (SELECT 1 FROM schema_migrations WHERE filename='257_group_image_price_8k.sql')`)
	}
	run("INSERT INTO groups(name,image_price_4k) VALUES ('257-old',0.21234567)")
	for _, table := range []string{"groups", "schema_migrations"} {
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

	// 每个失败场景恢复相同的旧版结构，再验证下一项。
	for _, tc := range []struct{ change, restore string }{
		{"ALTER TABLE groups DISABLE TRIGGER reseller_group_rate", "ALTER TABLE groups ENABLE TRIGGER reseller_group_rate"},
		{"ALTER TABLE groups ENABLE ROW LEVEL SECURITY", "ALTER TABLE groups DISABLE ROW LEVEL SECURITY"},
		{"CREATE TABLE sub257() INHERITS(groups)", "DROP TABLE sub257"},
		{"INSERT INTO schema_migrations(filename,checksum) VALUES ('unknown.sql','unknown')", "DELETE FROM schema_migrations WHERE filename='unknown.sql'"},
		{"ALTER TABLE schema_migrations ADD CONSTRAINT reject257 CHECK(filename<>'257_group_image_price_8k.sql')", "ALTER TABLE schema_migrations DROP CONSTRAINT reject257"},
	} {
		run(tc.change)
		require.Error(t, apply(), tc.change)
		run(tc.restore)
		unchanged()
	}
	run("ALTER TABLE groups ADD COLUMN image_price_8k numeric(20,8)")
	require.ErrorContains(t, apply(), "同名字段")
	run("ALTER TABLE groups DROP COLUMN image_price_8k")
	unchanged()

	var before, after int64
	require.NoError(t, db.QueryRow("SELECT pg_relation_filenode('groups')").Scan(&before))
	require.NoError(t, apply())
	require.NoError(t, db.QueryRow("SELECT pg_relation_filenode('groups')").Scan(&after))
	require.Equal(t, before, after)
	check("SELECT image_price_4k=0.21234567 AND image_price_8k IS NULL FROM groups WHERE name='257-old'")
	run(`UPDATE groups SET image_price_8k=0.34781234 WHERE name='257-old';
		UPDATE groups SET image_price_4k=0.17012345 WHERE name='257-old';
		INSERT INTO groups(name,image_price_4k) VALUES ('257-later',0.21)`)
	require.NoError(t, apply())
	check(`SELECT (SELECT image_price_4k=0.17012345 AND image_price_8k=0.34781234 FROM groups WHERE name='257-old')
		AND (SELECT image_price_8k IS NULL FROM groups WHERE name='257-later')
		AND (SELECT count(*)=335 FROM schema_migrations)`)
	run("ALTER TABLE groups ALTER COLUMN image_price_8k SET DEFAULT 0")
	require.ErrorContains(t, apply(), "漂移")
	run("ALTER TABLE groups ALTER COLUMN image_price_8k DROP DEFAULT")
	run("COMMENT ON COLUMN groups.image_price_8k IS NULL")
	require.ErrorContains(t, apply(), "漂移")
}
