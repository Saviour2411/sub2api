//go:build integration

package repository

import (
	"context"
	"database/sql"
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/stretchr/testify/require"
)

// 历史升级的源库和目标库均以该批迁移的最后一个文件为界。后续版本创建的触发器
// 不能提前装入旧库，否则历史上的无触发器门禁会正确拒绝这个并不存在的旧版本。
func historicalBlueGreenUpgrade(t *testing.T, db *sql.DB, batch []blueGreenMigration) fstest.MapFS {
	t.Helper()
	require.NotEmpty(t, batch)
	added := make(map[string]bool, len(batch))
	var last string
	for _, m := range batch {
		added[m.Filename] = true
		last = max(last, m.Filename)
	}
	names, err := fs.Glob(migrations.FS, "*.sql")
	require.NoError(t, err)
	old, target := fstest.MapFS{}, fstest.MapFS{}
	for _, name := range names {
		if name > last {
			continue
		}
		raw, err := migrations.FS.ReadFile(name)
		require.NoError(t, err)
		target[name] = &fstest.MapFile{Data: raw}
		if !added[name] {
			old[name] = target[name]
		}
	}
	require.Len(t, target, len(old)+len(batch))
	require.NoError(t, applyMigrationsFS(context.Background(), db, old))
	return target
}

// 旧发布器的批准范围不包含代理账本。混入 254 时必须在执行任何迁移前整批拒绝。
func TestBlueGreenHistoricalPolicyRejectsResellerMigration(t *testing.T) {
	db, _, _ := specialMigrationFixture(t)
	_, err := db.Exec("DROP SCHEMA public CASCADE; CREATE SCHEMA public")
	require.NoError(t, err)
	batch := []blueGreenMigration{blueGreen248Migration}
	target := historicalBlueGreenUpgrade(t, db, batch)
	const filename = "254_resellers.sql"
	raw, err := migrations.FS.ReadFile(filename)
	require.NoError(t, err)
	target[filename] = &fstest.MapFile{Data: raw}
	err = applyMigrationsFSWithPolicy(context.Background(), db, target,
		&blueGreenMigrationPolicy{Version: 1, Migrations: batch})
	require.ErrorContains(t, err, "蓝绿待执行迁移未获批准："+filename)
	var untouched bool
	require.NoError(t, db.QueryRow(`SELECT to_regclass('reseller_profiles') IS NULL
        AND NOT EXISTS (SELECT 1 FROM schema_migrations WHERE filename IN ($1,$2))`,
		blueGreen248Migration.Filename, filename).Scan(&untouched))
	require.True(t, untouched)
}
