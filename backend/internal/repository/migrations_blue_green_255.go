package repository

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

const blueGreen255Profile = "reseller-pricing-guarded-255-v1"

var blueGreen255Migration = blueGreenMigration{
	Filename: "255_reseller_group_pricing.sql",
	Checksum: "a0e991ef146b95eb12ca41aa13a038c6d9f323494440d34b0012e20671aec82c",
	Profile:  blueGreen255Profile,
}

const reseller255Previous = "c8354eb898003d46335b8ccce2bbbf15769806a4c6564a3e4ffae1f2cd0fc891"
const reseller255Expected = "2d4bdb456d3750ae354e85a3fb31d1d90f0008e65791d141a8922a3aad300ada"

// 排除仅供蓝绿重叠期使用的保护约束，启用后仍可校验同一结构。
const reseller255Fingerprint = `WITH objects(item) AS (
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
      WHERE c.relnamespace='public'::regnamespace AND c.relname ~ '^reseller_' AND k.contype<>'n' AND k.conname<>'sub2api_bg255_hold'
    UNION ALL SELECT jsonb_build_array('触发器',pg_get_triggerdef(t.oid),t.tgenabled)
      FROM pg_trigger t JOIN pg_class c ON c.oid=t.tgrelid
      WHERE c.relnamespace='public'::regnamespace AND NOT t.tgisinternal AND
      (c.relname ~ '^reseller_' OR t.tgname ~ '^reseller_')
    UNION ALL SELECT jsonb_build_array('函数',pg_get_functiondef(oid))
      FROM pg_proc WHERE pronamespace='public'::regnamespace AND proname ~ '^reseller_'
    UNION ALL SELECT jsonb_build_array('视图',c.relname,pg_get_viewdef(c.oid)) FROM pg_class c WHERE c.relnamespace='public'::regnamespace AND c.relkind='v' AND c.relname IN ('reseller_rates','effective_user_group_rates')
) SELECT encode(sha256(convert_to(string_agg(item::text, E'\\n' ORDER BY item::text COLLATE "C"),'UTF8')),'hex') FROM objects`

const reseller255State = `SELECT count(*)=1 AND bool_and(
    CASE WHEN enabled THEN NOT EXISTS(SELECT 1 FROM pg_constraint
        WHERE conrelid='public.reseller_pricing_state'::regclass AND conname='sub2api_bg255_hold')
    ELSE EXISTS(SELECT 1 FROM pg_constraint WHERE conrelid='public.reseller_pricing_state'::regclass
        AND conname='sub2api_bg255_hold' AND contype='c' AND convalidated AND conenforced
        AND pg_get_expr(conbin,conrelid)='(NOT enabled)') END)
    FROM public.reseller_pricing_state`

// 原始迁移、保护状态和账本同一事务落库。保护期间新旧实例继续使用相同的旧计价规则。
func guardBlueGreen255(ctx context.Context, conn *sql.Conn, entry blueGreenMigration, content string, applied bool) error {
	if entry != blueGreen255Migration {
		return fmt.Errorf("蓝绿 255 迁移未经批准")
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
		return fmt.Errorf("蓝绿 255 仅支持 PostgreSQL 18")
	}
	for _, q := range []string{"SET LOCAL search_path=public", "SET LOCAL lock_timeout='1s'", "SET LOCAL statement_timeout='5s'", "SET LOCAL transaction_timeout='10s'"} {
		if _, err = tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	if !applied {
		// 只对小型配置表及迁移账本获取短锁，不锁定用户余额或收益明细表。
		if _, err = tx.ExecContext(ctx, "LOCK TABLE ONLY public.reseller_group_costs,public.reseller_audit_logs,public.groups,public.schema_migrations IN ACCESS EXCLUSIVE MODE NOWAIT"); err != nil {
			return fmt.Errorf("蓝绿 255 无法立即获取短事务锁：%w", err)
		}
		var valid bool
		err = tx.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM pg_event_trigger WHERE evtenabled<>'D')
          AND to_regclass('public.effective_user_group_rates') IS NULL
          AND EXISTS(SELECT 1 FROM schema_migrations WHERE filename='254_resellers.sql'
            AND checksum='b3c10907295b0ada3442622ebde05abaf76e3ffcabd1f13e5a7b0c124b3ec4e5')
          AND NOT EXISTS(SELECT 1 FROM schema_migrations WHERE filename=$1)
          AND NOT EXISTS(SELECT 1 FROM pg_class WHERE relnamespace='public'::regnamespace
            AND relname IN ('reseller_group_costs','reseller_audit_logs','groups','schema_migrations')
            AND (relkind<>'r' OR relpersistence<>'p' OR relrowsecurity OR relforcerowsecurity
              OR pg_total_relation_size(oid)>16777216))`, entry.Filename).Scan(&valid)
		if err != nil {
			return err
		}
		if !valid {
			return fmt.Errorf("蓝绿 255 配置表大小或迁移基线不符")
		}
		var digest string
		if err = tx.QueryRowContext(ctx, reseller254Fingerprint).Scan(&digest); err != nil {
			return err
		}
		if digest != reseller255Previous {
			return fmt.Errorf("蓝绿 255 旧代理结构漂移，实际摘要 %s", digest)
		}
		if _, err = tx.ExecContext(ctx, content); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE reseller_pricing_state SET enabled=false;
          ALTER TABLE reseller_pricing_state ADD CONSTRAINT sub2api_bg255_hold CHECK(NOT enabled)`); err != nil {
			return err
		}
	}
	var digest string
	if err = tx.QueryRowContext(ctx, reseller255Fingerprint).Scan(&digest); err != nil {
		return err
	}
	if digest != reseller255Expected {
		return fmt.Errorf("蓝绿 255 新代理结构漂移，实际摘要 %s", digest)
	}
	var valid bool
	if err = tx.QueryRowContext(ctx, reseller255State).Scan(&valid); err != nil {
		return err
	}
	if !valid {
		return fmt.Errorf("蓝绿 255 计价保护状态漂移")
	}
	if !applied {
		if _, err = tx.ExecContext(ctx, "INSERT INTO schema_migrations(filename,checksum) VALUES($1,$2)", entry.Filename, entry.Checksum); err != nil {
			return err
		}
	}
	return tx.Commit()
}
