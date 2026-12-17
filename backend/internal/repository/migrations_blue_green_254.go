package repository

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

const blueGreenResellerProfile = "reseller-guarded-254-v1"

var blueGreenResellerMigration = blueGreenMigration{
	Filename: "254_resellers.sql",
	Checksum: "b3c10907295b0ada3442622ebde05abaf76e3ffcabd1f13e5a7b0c124b3ec4e5",
	Profile:  blueGreenResellerProfile,
}

// 只在 278 → 279 的蓝绿重叠期阻止代理档案落库。原有 users 的角色触发器和
// 代理绑定外键使新建、提升和直接写入绑定均受保护，无须改写用户表的已有行。
const reseller254Block = "ALTER TABLE public.reseller_profiles ADD CONSTRAINT sub2api_bg254_hold CHECK (false)"

const reseller254Baseline = `SELECT
 NOT EXISTS(SELECT 1 FROM pg_event_trigger WHERE evtenabled<>'D')
 AND NOT EXISTS(SELECT 1 FROM pg_class WHERE relnamespace='public'::regnamespace AND relname ~ '^reseller_')
 AND NOT EXISTS(SELECT 1 FROM pg_type WHERE typnamespace='public'::regnamespace AND typname ~ '^_?reseller_')
 AND NOT EXISTS(SELECT 1 FROM pg_proc WHERE pronamespace='public'::regnamespace AND proname ~ '^reseller_')
 AND NOT EXISTS(SELECT 1 FROM public.users WHERE role='reseller')
 AND NOT EXISTS(SELECT 1 FROM public.schema_migrations WHERE filename=$1)
 AND NOT EXISTS(SELECT 1 FROM pg_attribute WHERE attrelid='public.batch_image_jobs'::regclass
    AND attname='base_group_rate' AND NOT attisdropped)
 AND (SELECT count(*)=6 FROM pg_class c WHERE c.relnamespace='public'::regnamespace
    AND c.relname IN ('users','groups','user_allowed_groups','user_group_rate_multipliers','batch_image_jobs','schema_migrations')
    AND c.relkind='r' AND c.relpersistence='p' AND c.reloftype=0 AND NOT c.relrowsecurity AND NOT c.relforcerowsecurity
    AND pg_total_relation_size(c.oid)<=16777216
    AND NOT EXISTS(SELECT 1 FROM pg_rewrite WHERE ev_class=c.oid)
    AND NOT EXISTS(SELECT 1 FROM pg_inherits WHERE inhparent=c.oid OR inhrelid=c.oid)
    AND ARRAY(SELECT tgname::text FROM pg_trigger WHERE tgrelid=c.oid AND NOT tgisinternal ORDER BY tgname)
        = CASE WHEN c.relname IN ('users','groups','user_allowed_groups')
            THEN ARRAY['trg_'||c.relname||'_auth_cache_invalidation'] ELSE ARRAY[]::text[] END
    AND NOT EXISTS(SELECT 1 FROM pg_trigger WHERE tgrelid=c.oid AND NOT tgisinternal AND tgenabled<>'O'))`

// 按稳定名称排序，校验新表、约束、索引、触发器、函数体、视图及既有表的新增字段。
const reseller254Fingerprint = `WITH objects(item) AS (
    SELECT jsonb_build_array('表',relname,relkind,relpersistence,relrowsecurity,relforcerowsecurity)
      FROM pg_class WHERE relnamespace='public'::regnamespace AND relname ~ '^reseller_'
    UNION ALL SELECT jsonb_build_array('字段',c.relname,a.attname,format_type(a.atttypid,a.atttypmod),
          a.attnotnull,a.attidentity,a.attgenerated,pg_get_expr(d.adbin,d.adrelid))
      FROM pg_class c JOIN pg_attribute a ON c.oid=a.attrelid
      LEFT JOIN pg_attrdef d ON d.adrelid=c.oid AND d.adnum=a.attnum
      WHERE c.relnamespace='public'::regnamespace AND a.attnum>0 AND NOT a.attisdropped
      AND ((c.relkind='r' AND c.relname ~ '^reseller_') OR (c.relname='batch_image_jobs' AND a.attname='base_group_rate'))
    UNION ALL SELECT jsonb_build_array('索引',c.relname,pg_get_indexdef(i.indexrelid),i.indisvalid,i.indisready)
      FROM pg_class c JOIN pg_index i ON i.indrelid=c.oid
      WHERE c.relnamespace='public'::regnamespace AND c.relname ~ '^reseller_'
    UNION ALL SELECT jsonb_build_array('约束',c.relname,k.conname,k.convalidated,pg_get_constraintdef(k.oid))
      FROM pg_class c JOIN pg_constraint k ON k.conrelid=c.oid
      WHERE c.relnamespace='public'::regnamespace AND c.relname ~ '^reseller_' AND k.contype<>'n'
    UNION ALL SELECT jsonb_build_array('触发器',pg_get_triggerdef(t.oid),t.tgenabled)
      FROM pg_trigger t JOIN pg_class c ON c.oid=t.tgrelid
      WHERE c.relnamespace='public'::regnamespace AND NOT t.tgisinternal AND
      (c.relname ~ '^reseller_' OR t.tgname ~ '^reseller_')
    UNION ALL SELECT jsonb_build_array('函数',pg_get_functiondef(oid))
      FROM pg_proc WHERE pronamespace='public'::regnamespace AND proname ~ '^reseller_'
    UNION ALL SELECT jsonb_build_array('视图',pg_get_viewdef('public.reseller_rates'::regclass))
) SELECT encode(sha256(convert_to(string_agg(item::text, E'\\n' ORDER BY item::text COLLATE "C"),'UTF8')),'hex') FROM objects`

const reseller254Expected = "7318af0729933ee1ac40af92460d4f5f48a5e2e0708f149cb9a1df22d716eef5"

func guardBlueGreenReseller(ctx context.Context, conn *sql.Conn, entry blueGreenMigration, content string, applied bool) error {
	if entry != blueGreenResellerMigration {
		return fmt.Errorf("蓝绿 254 迁移未经批准")
	}
	if !applied {
		if err := validateBlueGreenSQL(entry, content); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: applied})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var version int
	if err = tx.QueryRowContext(ctx, "SELECT current_setting('server_version_num')::int").Scan(&version); err != nil || version/10000 != 18 {
		return fmt.Errorf("蓝绿 254 仅支持 PostgreSQL 18")
	}
	for _, stmt := range []string{"SET LOCAL search_path=public", "SET LOCAL lock_timeout='1s'", "SET LOCAL statement_timeout='5s'", "SET LOCAL transaction_timeout='10s'"} {
		if _, err = tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	if !applied {
		// 仅批量图片表追加无默认值的可空列。其他表只增加元数据，不在排队时阻塞线上读写。
		for _, stmt := range []string{"LOCK TABLE ONLY public.batch_image_jobs IN ACCESS EXCLUSIVE MODE NOWAIT",
			"LOCK TABLE ONLY public.users,public.groups,public.user_allowed_groups,public.user_group_rate_multipliers,public.schema_migrations IN SHARE ROW EXCLUSIVE MODE NOWAIT"} {
			if _, err = tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("蓝绿 254 无法立即获取短事务锁：%w", err)
			}
		}
		var valid bool
		if err = tx.QueryRowContext(ctx, reseller254Baseline, entry.Filename).Scan(&valid); err != nil {
			return err
		}
		if !valid {
			return fmt.Errorf("蓝绿 254 旧表大小、触发器、结构或代理基线不符")
		}
		if _, err = tx.ExecContext(ctx, content); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, reseller254Block); err != nil {
			return err
		}
	}
	var digest string
	if err = tx.QueryRowContext(ctx, reseller254Fingerprint).Scan(&digest); err != nil {
		return err
	}
	if digest != reseller254Expected {
		return fmt.Errorf("蓝绿 254 代理结构或重叠期保护漂移，实际摘要 %s", digest)
	}
	if !applied {
		if _, err = tx.ExecContext(ctx, "INSERT INTO public.schema_migrations(filename,checksum) VALUES($1,$2)", entry.Filename, entry.Checksum); err != nil {
			return err
		}
	}
	return tx.Commit()
}
