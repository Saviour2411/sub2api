//go:build integration

package repository

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"os/exec"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/stretchr/testify/require"
)

func migration243Fixture(t *testing.T) (*sql.DB, *sql.Conn) {
	t.Helper()
	db, conn, _ := specialMigrationFixture(t)
	for _, target := range blueGreen243Targets {
		_, err := db.Exec(fmt.Sprintf(`CREATE TABLE %s(id integer PRIMARY KEY, provider varchar(20) NOT NULL, name text NOT NULL,
			CONSTRAINT %s_provider_check CHECK (provider IN (%s)));
			INSERT INTO %s VALUES(1,'openai','原数据')`, target.table, target.table, blueGreen243Values, target.table))
		require.NoError(t, err)
	}
	_, err := db.Exec("INSERT INTO schema_migrations(filename,checksum) VALUES($1,$2)", "238_opencode_go_platform.sql", blueGreenPlatform238Checksum)
	require.NoError(t, err)
	return db, conn
}

func migration243GuardSQL(t *testing.T, mode string) string {
	t.Helper()
	output, err := exec.Command("python3", "-B", "../../../deploy/blue-green/monitor243-guard.py", "--sql", mode).CombinedOutput()
	require.NoError(t, err, string(output))
	return string(output)
}

func execMigration243Guard(t *testing.T, db *sql.DB) (sql.Result, error) {
	t.Helper()
	conn, err := db.Conn(context.Background())
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	result, err := conn.ExecContext(context.Background(), migration243GuardSQL(t, "release"))
	if err != nil {
		_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
	}
	return result, err
}

func runMigration243(t *testing.T, db *sql.DB) error {
	t.Helper()
	raw, err := migrations.FS.ReadFile(blueGreen243Migration.Filename)
	require.NoError(t, err)
	return applyMigrationsFSWithPolicy(context.Background(), db,
		fstest.MapFS{blueGreen243Migration.Filename: &fstest.MapFile{Data: raw}},
		&blueGreenMigrationPolicy{Version: 1, Migrations: []blueGreenMigration{blueGreen243Migration}})
}

func TestBlueGreen243ReadWriteRestartAndRetirement(t *testing.T) {
	db, conn := migration243Fixture(t)
	var before, after string
	const files = "SELECT string_agg(relfilenode::text,',' ORDER BY relname) FROM pg_class WHERE oid IN ('channel_monitors'::regclass,'channel_monitor_request_templates'::regclass)"
	require.NoError(t, db.QueryRow(files).Scan(&before))
	var timeoutBefore, timeoutAfter string
	require.NoError(t, conn.QueryRowContext(context.Background(), "SHOW statement_timeout").Scan(&timeoutBefore))
	require.NoError(t, runSpecialMigration(t, conn, blueGreen243Migration))
	require.NoError(t, db.QueryRow(files).Scan(&after))
	require.Equal(t, before, after, "迁移不得重写业务表")
	var report string
	require.NoError(t, db.QueryRow(migration243GuardSQL(t, "check")).Scan(&report))
	require.JSONEq(t, `{"present":2,"valid":true,"migrations":true,"schema":true}`, report)
	for _, target := range blueGreen243Targets {
		_, err := db.Exec(fmt.Sprintf("UPDATE %s SET name='旧版更新' WHERE id=1; INSERT INTO %s VALUES(2,'opencode_go','旧版新增')", target.table, target.table))
		require.NoError(t, err)
		_, err = db.Exec(fmt.Sprintf("INSERT INTO %s VALUES(3,'ollama_cloud','新版新增')", target.table))
		require.ErrorContains(t, err, target.guard)
		var name string
		require.NoError(t, db.QueryRow("SELECT name FROM "+target.table+" WHERE id=1").Scan(&name))
		require.Equal(t, "旧版更新", name)
	}
	require.NoError(t, runMigration243(t, db), "保护存在时允许重复启动但不重放SQL")
	_, err := execMigration243Guard(t, db)
	require.NoError(t, err)
	_, err = execMigration243Guard(t, db)
	require.NoError(t, err, "解除保护可幂等恢复")
	for _, target := range blueGreen243Targets {
		_, err = db.Exec(fmt.Sprintf("INSERT INTO %s VALUES(3,'ollama_cloud','新版新增')", target.table))
		require.NoError(t, err)
	}
	require.NoError(t, runMigration243(t, db), "退役后启动不能重新安装旧版保护")
	require.NoError(t, db.QueryRow(migration243GuardSQL(t, "check")).Scan(&report))
	require.JSONEq(t, `{"present":0,"valid":false,"migrations":true,"schema":true}`, report)
	require.NoError(t, conn.QueryRowContext(context.Background(), "SHOW statement_timeout").Scan(&timeoutAfter))
	require.Equal(t, timeoutBefore, timeoutAfter)
}

func TestBlueGreen243LockConflictAndAtomicRollback(t *testing.T) {
	for _, table := range []string{"channel_monitors", "channel_monitor_request_templates", "schema_migrations"} {
		t.Run(table, func(t *testing.T) {
			db, conn := migration243Fixture(t)
			lock, err := db.Begin()
			require.NoError(t, err)
			defer func() { _ = lock.Rollback() }()
			_, err = lock.Exec("LOCK TABLE " + table + " IN ROW EXCLUSIVE MODE")
			require.NoError(t, err)
			started := time.Now()
			err = runSpecialMigration(t, conn, blueGreen243Migration)
			require.ErrorContains(t, err, "立即获锁")
			require.Less(t, time.Since(started), time.Second)
			require.False(t, isTransientDatabaseInitializationError(err))
			var count int
			require.NoError(t, db.QueryRow("SELECT count(*) FROM schema_migrations WHERE filename=$1", blueGreen243Migration.Filename).Scan(&count))
			require.Zero(t, count)
		})
	}
	t.Run("账本失败回滚全部DDL", func(t *testing.T) {
		db, conn := migration243Fixture(t)
		_, err := db.Exec("ALTER TABLE schema_migrations ADD CONSTRAINT reject_243 CHECK(filename<>'243_ollama_cloud_channel_monitor_provider.sql')")
		require.NoError(t, err)
		require.Error(t, runSpecialMigration(t, conn, blueGreen243Migration))
		for _, target := range blueGreen243Targets {
			var definition string
			require.NoError(t, db.QueryRow("SELECT pg_get_expr(conbin,conrelid) FROM pg_constraint WHERE conrelid=to_regclass($1) AND conname=$2", target.table, target.table+"_provider_check").Scan(&definition))
			require.Equal(t, blueGreen243Definition(false), definition)
			var count int
			require.NoError(t, db.QueryRow("SELECT count(*) FROM pg_constraint WHERE conname=$1", target.guard).Scan(&count))
			require.Zero(t, count)
		}
	})
}

func TestBlueGreen243RejectsDriftAndIncompleteGuards(t *testing.T) {
	for _, statement := range []string{
		"ALTER TABLE channel_monitors DROP CONSTRAINT channel_monitors_provider_check",
		"ALTER TABLE channel_monitors ENABLE ROW LEVEL SECURITY",
		"ALTER TABLE channel_monitors ALTER COLUMN provider TYPE varchar(32)",
		"CREATE SCHEMA shadow; CREATE TABLE shadow.channel_monitors(id integer)",
		"UPDATE schema_migrations SET checksum='changed'",
		"ALTER TABLE channel_monitors ADD CONSTRAINT sub2api_bg243_monitor CHECK(provider<>'ollama_cloud')",
	} {
		t.Run(statement, func(t *testing.T) {
			db, conn := migration243Fixture(t)
			_, err := db.Exec(statement)
			require.NoError(t, err)
			require.Error(t, runSpecialMigration(t, conn, blueGreen243Migration))
		})
	}
	t.Run("保护不完整拒绝启动和解除", func(t *testing.T) {
		db, conn := migration243Fixture(t)
		require.NoError(t, runSpecialMigration(t, conn, blueGreen243Migration))
		_, err := db.Exec("ALTER TABLE channel_monitors DROP CONSTRAINT sub2api_bg243_monitor")
		require.NoError(t, err)
		require.ErrorContains(t, runMigration243(t, db), "保护不完整")
		_, err = execMigration243Guard(t, db)
		require.ErrorContains(t, err, "拒绝解除")
	})
	t.Run("解除锁冲突可恢复", func(t *testing.T) {
		db, conn := migration243Fixture(t)
		require.NoError(t, runSpecialMigration(t, conn, blueGreen243Migration))
		lock, err := db.Begin()
		require.NoError(t, err)
		_, err = lock.Exec("LOCK TABLE channel_monitor_request_templates IN ROW EXCLUSIVE MODE")
		require.NoError(t, err)
		_, err = execMigration243Guard(t, db)
		require.Error(t, err)
		require.NoError(t, lock.Rollback())
		require.NoError(t, runMigration243(t, db))
		_, err = execMigration243Guard(t, db)
		require.NoError(t, err)
	})
}

func TestBlueGreen243CompleteOldSchemaUpgrade(t *testing.T) {
	db, _ := migration243Fixture(t)
	_, err := db.Exec("DROP SCHEMA public CASCADE; CREATE SCHEMA public")
	require.NoError(t, err)
	old := fstest.MapFS{}
	names, err := fs.Glob(migrations.FS, "*.sql")
	require.NoError(t, err)
	for _, name := range names {
		if name == blueGreen243Migration.Filename {
			continue
		}
		raw, err := migrations.FS.ReadFile(name)
		require.NoError(t, err)
		old[name] = &fstest.MapFile{Data: raw}
	}
	require.NoError(t, applyMigrationsFS(context.Background(), db, old))
	require.NoError(t, applyMigrationsFSWithPolicy(context.Background(), db, migrations.FS,
		&blueGreenMigrationPolicy{Version: 1, Migrations: []blueGreenMigration{blueGreen243Migration}}))
	require.NoError(t, runMigration243(t, db))
	_, err = execMigration243Guard(t, db)
	require.NoError(t, err)
	require.NoError(t, runMigration243(t, db))
}
