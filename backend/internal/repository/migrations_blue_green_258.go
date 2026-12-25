package repository

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

const (
	blueGreen258Profile  = "usage-log-image-size-258-v1"
	blueGreen258History  = "4b60b0deb9be43e8763b72825c03e9e5e7ff8b87ad963696e33f4ab3b44b54f3"
	blueGreen258Triggers = "a38cb63cba9124b7dec1aa78579697709a678722bca9e8265e66ce5a1a2fdd04"
	blueGreen258OldCheck = "CHECK (((image_count <= 0) OR ((billing_mode)::text = 'video'::text) OR (COALESCE(video_count, 0) > 0) OR ((image_size IS NOT NULL) AND ((image_size)::text = ANY ((ARRAY['1K'::character varying, '2K'::character varying, '4K'::character varying, 'mixed'::character varying])::text[]))))) NOT VALID"
	blueGreen258NewCheck = "CHECK (((image_count <= 0) OR ((billing_mode)::text = 'video'::text) OR (COALESCE(video_count, 0) > 0) OR ((image_size IS NOT NULL) AND ((image_size)::text = ANY ((ARRAY['1K'::character varying, '2K'::character varying, '4K'::character varying, '8K'::character varying, 'mixed'::character varying])::text[]))))) NOT VALID"
)

var blueGreen258Migration = blueGreenMigration{
	Filename: "258_allow_8k_usage_log_image_size.sql",
	Checksum: "ebd5b1ec2e90adb323e6979e74d5ea62d34066f98274c7cf2e9fee3a3ba0c89e",
	Profile:  blueGreen258Profile,
}

func validateBlueGreen258Policy(policy *blueGreenMigrationPolicy) error {
	for _, entry := range policy.Migrations {
		if entry.Profile == blueGreen258Profile || entry.Filename == blueGreen258Migration.Filename {
			if len(policy.Migrations) != 1 || entry != blueGreen258Migration {
				return fmt.Errorf("蓝绿 258 仅允许唯一的固定用量图片尺寸迁移")
			}
		}
	}
	return nil
}

// NOT VALID 只扩展新写入的约束，不扫描或限制用量大表的大小。
const blueGreen258Baseline = `SELECT
    (SELECT count(*)=2 AND bool_and(c.relkind='r' AND c.relpersistence='p' AND c.reloftype=0
        AND NOT c.relrowsecurity AND NOT c.relforcerowsecurity
        AND NOT EXISTS(SELECT 1 FROM pg_inherits WHERE inhparent=c.oid OR inhrelid=c.oid)
        AND NOT EXISTS(SELECT 1 FROM pg_rewrite WHERE ev_class=c.oid))
     FROM pg_class c WHERE c.oid IN ('public.usage_logs'::regclass,'public.schema_migrations'::regclass))
    AND NOT EXISTS(SELECT 1 FROM pg_event_trigger WHERE evtenabled<>'D')
    AND NOT EXISTS(SELECT 1 FROM pg_trigger WHERE tgrelid='public.schema_migrations'::regclass AND NOT tgisinternal)
    AND (SELECT encode(sha256(convert_to(string_agg(jsonb_build_array(t.tgname,t.tgenabled,
        pg_get_triggerdef(t.oid),pg_get_functiondef(t.tgfoid))::text,chr(10) ORDER BY t.tgname COLLATE "C"),'UTF8')),'hex')
        FROM pg_trigger t WHERE t.tgrelid='public.usage_logs'::regclass AND NOT t.tgisinternal) IS NOT DISTINCT FROM $1
    AND (SELECT encode(sha256(convert_to(string_agg(filename||':'||checksum,',' ORDER BY filename COLLATE "C"),'UTF8')),'hex')
        FROM public.schema_migrations WHERE filename<>$2) IS NOT DISTINCT FROM $3
    AND (SELECT count(*)=4 AND bool_and(format_type(atttypid,atttypmod)=CASE attname
            WHEN 'image_size' THEN 'character varying(10)' WHEN 'billing_mode' THEN 'character varying(20)' ELSE 'integer' END)
         FROM pg_attribute WHERE attrelid='public.usage_logs'::regclass AND NOT attisdropped
         AND attname IN ('image_count','image_size','billing_mode','video_count'))`

const blueGreen258Constraint = `SELECT count(*)=1 AND bool_and(contype='c' AND NOT convalidated
    AND conislocal AND coninhcount=0 AND NOT connoinherit AND pg_get_constraintdef(oid)=$1)
    FROM pg_constraint WHERE conrelid='public.usage_logs'::regclass AND conname='usage_logs_image_billing_size_check'`

func guardBlueGreen258(ctx context.Context, conn *sql.Conn, entry blueGreenMigration, content string, applied bool) error {
	if entry != blueGreen258Migration {
		return fmt.Errorf("蓝绿 258 迁移清单不符")
	}
	if !applied {
		if err := validateBlueGreenSQL(entry, content); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: applied})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var version int
	if err := tx.QueryRowContext(ctx, "SELECT current_setting('server_version_num')::int").Scan(&version); err != nil || version/10000 != 18 {
		return fmt.Errorf("蓝绿 258 仅支持 PostgreSQL 18")
	}
	for _, q := range []string{"SET LOCAL search_path=public,pg_temp", "SET LOCAL lock_timeout='1s'", "SET LOCAL statement_timeout='5s'", "SET LOCAL transaction_timeout='10s'"} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	if !applied {
		for _, q := range []string{
			"LOCK TABLE ONLY public.usage_logs IN ACCESS EXCLUSIVE MODE NOWAIT",
			"LOCK TABLE ONLY public.schema_migrations IN SHARE ROW EXCLUSIVE MODE NOWAIT",
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return fmt.Errorf("蓝绿 258 无法立即获锁，保留旧实例：%w", err)
			}
		}
	}
	var valid bool
	if err := tx.QueryRowContext(ctx, blueGreen258Baseline, blueGreen258Triggers, entry.Filename, blueGreen258History).Scan(&valid); err != nil {
		return err
	}
	if !valid {
		return fmt.Errorf("蓝绿 258 旧账本、用量表结构或触发器不符")
	}
	expected := blueGreen258OldCheck
	if applied {
		expected = blueGreen258NewCheck
	}
	if err := tx.QueryRowContext(ctx, blueGreen258Constraint, expected).Scan(&valid); err != nil {
		return err
	}
	if !valid {
		return fmt.Errorf("蓝绿 258 图片尺寸约束漂移")
	}
	if !applied {
		var before, after int64
		if err := tx.QueryRowContext(ctx, `SELECT pg_relation_filenode('public.usage_logs'),
            NOT EXISTS(SELECT 1 FROM public.schema_migrations WHERE filename=$1)`, entry.Filename).Scan(&before, &valid); err != nil {
			return err
		}
		if !valid {
			return fmt.Errorf("蓝绿 258 已有迁移记录，拒绝覆盖")
		}
		if _, err := tx.ExecContext(ctx, content); err != nil {
			return fmt.Errorf("蓝绿 258 原始迁移失败：%w", err)
		}
		if err := tx.QueryRowContext(ctx, "SELECT pg_relation_filenode('public.usage_logs')").Scan(&after); err != nil || before != after {
			return fmt.Errorf("蓝绿 258 无法确认用量表未重写")
		}
		if err := tx.QueryRowContext(ctx, blueGreen258Constraint, blueGreen258NewCheck).Scan(&valid); err != nil {
			return err
		}
		if !valid {
			return fmt.Errorf("蓝绿 258 新约束不符")
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO public.schema_migrations(filename,checksum) VALUES($1,$2)", entry.Filename, entry.Checksum); err != nil {
			return err
		}
	}
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM public.schema_migrations WHERE filename=$1 AND checksum=$2)", entry.Filename, entry.Checksum).Scan(&valid); err != nil {
		return err
	}
	if !valid {
		return fmt.Errorf("蓝绿 258 迁移账本漂移")
	}
	return tx.Commit()
}
