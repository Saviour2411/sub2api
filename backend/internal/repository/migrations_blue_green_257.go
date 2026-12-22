package repository

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

const (
	blueGreen257Profile = "group-image-price-257-v1"
	// v0.1.285 的 334 条迁移，以及鉴权失效、代理费率和成本上限四个触发器及其函数。
	blueGreen257History  = "4feedac9e0e2139266c914dd975b55e31baa0afd3439a27923bb6fd90aff92b0"
	blueGreen257Triggers = "8cf5305ad080d8c37c6dc01ccd009ef40c45bab99e3a18e70173d50d8a834604"
)

var blueGreen257Migration = blueGreenMigration{
	Filename: "257_group_image_price_8k.sql",
	Checksum: "374502b6fb23349053fa71cb9ee73f51c6ea3f9d1544df1344cf5e374398579c",
	Profile:  blueGreen257Profile,
}

func validateBlueGreen257Policy(policy *blueGreenMigrationPolicy) error {
	for _, entry := range policy.Migrations {
		if entry.Profile == blueGreen257Profile || entry.Filename == blueGreen257Migration.Filename {
			if len(policy.Migrations) != 1 || entry != blueGreen257Migration {
				return fmt.Errorf("蓝绿 257 仅允许唯一的固定分组 8K 单价迁移")
			}
		}
	}
	return nil
}

// 同时检查受影响的两张表。旧版代理触发器必须全部保留，不能沿用 248 的单触发器基线。
const blueGreen257Baseline = `SELECT
    (SELECT count(*)=2 AND bool_and(c.relkind='r' AND c.relpersistence='p' AND c.reloftype=0
        AND NOT c.relrowsecurity AND NOT c.relforcerowsecurity AND pg_total_relation_size(c.oid)<=$1
        AND NOT EXISTS(SELECT 1 FROM pg_inherits WHERE inhparent=c.oid OR inhrelid=c.oid)
        AND NOT EXISTS(SELECT 1 FROM pg_rewrite WHERE ev_class=c.oid))
     FROM pg_class c WHERE c.oid IN ('public.groups'::regclass,'public.schema_migrations'::regclass))
    AND NOT EXISTS(SELECT 1 FROM pg_event_trigger WHERE evtenabled<>'D')
    AND NOT EXISTS(SELECT 1 FROM pg_trigger WHERE tgrelid='public.schema_migrations'::regclass AND NOT tgisinternal)
    AND (SELECT encode(sha256(convert_to(string_agg(jsonb_build_array(t.tgname,t.tgenabled,
        pg_get_triggerdef(t.oid),pg_get_functiondef(t.tgfoid))::text,E'\n' ORDER BY t.tgname COLLATE "C"),'UTF8')),'hex')
        FROM pg_trigger t WHERE t.tgrelid='public.groups'::regclass AND NOT t.tgisinternal) IS NOT DISTINCT FROM $2
    AND (SELECT encode(sha256(convert_to(string_agg(filename||':'||checksum,',' ORDER BY filename COLLATE "C"),'UTF8')),'hex')
        FROM public.schema_migrations WHERE filename<>$3) IS NOT DISTINCT FROM $4
    AND (SELECT count(*)=3 FROM pg_attribute WHERE attrelid='public.groups'::regclass
        AND attname IN ('image_price_1k','image_price_2k','image_price_4k') AND NOT attisdropped
        AND format_type(atttypid,atttypmod)='numeric(20,8)' AND NOT attnotnull AND NOT atthasdef)`

const blueGreen257Column = `SELECT EXISTS (
    SELECT 1 FROM pg_attribute a
    WHERE a.attrelid='public.groups'::regclass AND a.attname='image_price_8k' AND NOT a.attisdropped
      AND format_type(a.atttypid,a.atttypmod)='numeric(20,8)' AND NOT a.attnotnull
      AND NOT a.atthasdef AND NOT a.atthasmissing AND a.attidentity='' AND a.attgenerated=''
      AND col_description(a.attrelid,a.attnum)='8K 分辨率图片生成单价 (USD)'
      AND NOT EXISTS(SELECT 1 FROM pg_constraint WHERE conrelid=a.attrelid AND a.attnum=ANY(conkey))
      AND NOT EXISTS(SELECT 1 FROM pg_index WHERE indrelid=a.attrelid AND a.attnum=ANY(indkey))
)`

func guardBlueGreen257(ctx context.Context, conn *sql.Conn, entry blueGreenMigration, content string, applied bool) error {
	if entry != blueGreen257Migration {
		return fmt.Errorf("蓝绿 257 迁移清单不符")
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
		return fmt.Errorf("蓝绿 257 仅支持 PostgreSQL 18")
	}
	for _, q := range []string{"SET LOCAL search_path=public,pg_temp", "SET LOCAL lock_timeout='1s'", "SET LOCAL statement_timeout='5s'", "SET LOCAL transaction_timeout='10s'"} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	if !applied {
		for _, q := range []string{
			"LOCK TABLE ONLY public.groups IN ACCESS EXCLUSIVE MODE NOWAIT",
			"LOCK TABLE ONLY public.schema_migrations IN SHARE ROW EXCLUSIVE MODE NOWAIT",
		} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return fmt.Errorf("蓝绿 257 无法立即获锁，保留旧实例：%w", err)
			}
		}
	}
	var valid bool
	if err := tx.QueryRowContext(ctx, blueGreen257Baseline, blueGreenSpecialTableLimit, blueGreen257Triggers, entry.Filename, blueGreen257History).Scan(&valid); err != nil {
		return err
	}
	if !valid {
		return fmt.Errorf("蓝绿 257 旧账本、表结构、16 MiB 上限或触发器不符")
	}
	if !applied {
		var before, after int64
		if err := tx.QueryRowContext(ctx, `SELECT pg_relation_filenode('public.groups'),
            NOT EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid='public.groups'::regclass AND attname='image_price_8k' AND NOT attisdropped)
            AND NOT EXISTS (SELECT 1 FROM public.schema_migrations WHERE filename=$1)`, entry.Filename).Scan(&before, &valid); err != nil {
			return err
		}
		if !valid {
			return fmt.Errorf("蓝绿 257 已有同名字段或迁移记录，拒绝覆盖")
		}
		if _, err := tx.ExecContext(ctx, content); err != nil {
			return fmt.Errorf("蓝绿 257 原始迁移失败：%w", err)
		}
		if err := tx.QueryRowContext(ctx, "SELECT pg_relation_filenode('public.groups')").Scan(&after); err != nil || before != after {
			return fmt.Errorf("蓝绿 257 无法确认分组表未重写")
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO public.schema_migrations(filename,checksum) VALUES($1,$2)", entry.Filename, entry.Checksum); err != nil {
			return err
		}
	}
	// 重复启动只核验结构和账本，保留管理员随后设置的 8K 价格。
	if err := tx.QueryRowContext(ctx, blueGreen257Column+" AND EXISTS(SELECT 1 FROM public.schema_migrations WHERE filename=$1 AND checksum=$2)", entry.Filename, entry.Checksum).Scan(&valid); err != nil {
		return err
	}
	if !valid {
		return fmt.Errorf("蓝绿 257 分组 8K 单价定义或账本漂移")
	}
	return tx.Commit()
}
