package repository

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

const blueGreen243Profile = "monitor-provider-guarded-243-v1"
const blueGreen243Values = "'openai', 'anthropic', 'gemini', 'grok', 'antigravity', 'kimi', 'zhipu', 'deepseek', 'minimax', 'opencode_go'"

var blueGreen243Migration = blueGreenMigration{
	Filename: "243_ollama_cloud_channel_monitor_provider.sql",
	Checksum: "6d5c11e66f256cda8bd9faa0ae57cf30f06f62beb9341490a54e81e93c81cf5c",
	Profile:  blueGreen243Profile,
}

var blueGreen243Targets = []struct{ table, guard string }{
	{"channel_monitors", "sub2api_bg243_monitor"},
	{"channel_monitor_request_templates", "sub2api_bg243_template"},
}

func blueGreen243Definition(expanded bool) string {
	values := []string{"openai", "anthropic", "gemini", "grok", "antigravity", "kimi", "zhipu", "deepseek", "minimax", "opencode_go"}
	if expanded {
		values = append(values, "ollama_cloud")
	}
	for i, value := range values {
		values[i] = "'" + value + "'::character varying"
	}
	return "((provider)::text = ANY ((ARRAY[" + strings.Join(values, ", ") + "])::text[]))"
}

func validateBlueGreen243Policy(policy *blueGreenMigrationPolicy) error {
	if entry, ok := policy.find(blueGreen243Migration.Filename); ok && (entry != blueGreen243Migration || len(policy.Migrations) != 1) {
		return fmt.Errorf("蓝绿243只允许唯一的固定监控provider迁移")
	}
	return nil
}

func blueGreen243Transaction(ctx context.Context, tx *sql.Tx) error {
	var version int
	if err := tx.QueryRowContext(ctx, "SELECT current_setting('server_version_num')::int").Scan(&version); err != nil || version/10000 != 18 {
		return fmt.Errorf("蓝绿243只批准PostgreSQL18")
	}
	var ddlTriggers bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pg_event_trigger WHERE evtenabled<>'D')").Scan(&ddlTriggers); err != nil || ddlTriggers {
		return fmt.Errorf("蓝绿243拒绝未审查的DDL触发器")
	}
	for _, statement := range []string{"SET LOCAL lock_timeout='1s'", "SET LOCAL statement_timeout='5s'", "SET LOCAL transaction_timeout='10s'", "SET LOCAL search_path=pg_catalog,public"} {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

func verifyBlueGreen243Schema(ctx context.Context, tx *sql.Tx, expanded, limit bool) (int, error) {
	var ledgerValid bool
	err := tx.QueryRowContext(ctx, `SELECT relkind='r' AND relpersistence='p' AND reloftype=0
        AND NOT relrowsecurity AND NOT relforcerowsecurity AND (NOT $1 OR pg_total_relation_size(oid)<=$2)
        AND NOT EXISTS(SELECT 1 FROM pg_inherits WHERE inhparent=c.oid OR inhrelid=c.oid)
        AND NOT EXISTS(SELECT 1 FROM pg_trigger WHERE tgrelid=c.oid AND NOT tgisinternal)
        AND NOT EXISTS(SELECT 1 FROM pg_rewrite WHERE ev_class=c.oid)
        FROM pg_class c WHERE oid='public.schema_migrations'::regclass`, limit, blueGreenSpecialTableLimit).Scan(&ledgerValid)
	if err != nil || !ledgerValid {
		return 0, fmt.Errorf("蓝绿243账本类型、大小、RLS、规则或触发器不符")
	}
	guards := 0
	for _, target := range blueGreen243Targets {
		var valid bool
		err := tx.QueryRowContext(ctx, `SELECT c.relkind='r' AND c.relpersistence='p' AND c.reloftype=0
            AND NOT c.relrowsecurity AND NOT c.relforcerowsecurity AND (NOT $3 OR pg_total_relation_size(c.oid)<=$2)
            AND NOT EXISTS (SELECT 1 FROM pg_inherits WHERE inhparent=c.oid OR inhrelid=c.oid)
            AND NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid=c.oid AND NOT tgisinternal)
            AND NOT EXISTS (SELECT 1 FROM pg_rewrite WHERE ev_class=c.oid)
            AND NOT EXISTS (SELECT 1 FROM pg_class other WHERE other.relname=c.relname AND other.oid<>c.oid)
            AND a.atttypid='varchar'::regtype AND format_type(a.atttypid,a.atttypmod)='character varying(20)'
            AND a.attnotnull AND NOT a.atthasdef AND a.attidentity='' AND a.attgenerated=''
            FROM pg_class c JOIN pg_attribute a ON a.attrelid=c.oid AND a.attname='provider' AND NOT a.attisdropped
            WHERE c.oid=to_regclass('public.' || $1)`, target.table, blueGreenSpecialTableLimit, limit).Scan(&valid)
		if err != nil || !valid {
			return 0, fmt.Errorf("蓝绿243表或provider列定义漂移、超过16MiB或存在同名表：%s", target.table)
		}
		if err := blueGreen243Constraint(ctx, tx, target.table, target.table+"_provider_check", expanded); err != nil {
			return 0, err
		}
		var present bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pg_constraint WHERE conrelid=to_regclass('public.' || $1) AND conname=$2)", target.table, target.guard).Scan(&present); err != nil {
			return 0, err
		}
		if present {
			if !expanded {
				return 0, fmt.Errorf("蓝绿243发现未解除的旧保护或同名约束")
			}
			if err := blueGreen243Constraint(ctx, tx, target.table, target.guard, false); err != nil {
				return 0, err
			}
			guards++
		}
	}
	if guards != 0 && guards != len(blueGreen243Targets) {
		return 0, fmt.Errorf("蓝绿243兼容保护不完整")
	}
	if err := blueGreen241Ledger(ctx, tx, "238_opencode_go_platform.sql", blueGreenPlatform238Checksum); err != nil {
		return 0, err
	}
	return guards, nil
}

func blueGreen243Constraint(ctx context.Context, tx *sql.Tx, table, name string, expanded bool) error {
	var valid bool
	err := tx.QueryRowContext(ctx, `SELECT count(*)=1 AND coalesce(bool_and(contype='c' AND convalidated AND conenforced
        AND conislocal AND coninhcount=0 AND NOT connoinherit AND NOT condeferrable AND NOT condeferred
        AND pg_get_expr(conbin,conrelid)=$3),false)
        FROM pg_constraint WHERE conrelid=to_regclass('public.' || $1) AND conname=$2`, table, name, blueGreen243Definition(expanded)).Scan(&valid)
	if err != nil || !valid {
		return fmt.Errorf("蓝绿243约束缺失或定义漂移：%s", name)
	}
	return nil
}

func applyBlueGreen243(ctx context.Context, conn *sql.Conn, entry blueGreenMigration, content string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := blueGreen243Transaction(ctx, tx); err != nil {
		return err
	}
	// 两张业务表和账本同时立即获锁，避免DDL之后等待写账本而阻塞业务。
	for _, table := range []string{"channel_monitors", "channel_monitor_request_templates", "schema_migrations"} {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`LOCK TABLE ONLY public."%s" IN ACCESS EXCLUSIVE MODE NOWAIT`, table)); err != nil {
			return fmt.Errorf("蓝绿243无法立即获锁，保留旧实例：%w", err)
		}
	}
	if _, err := verifyBlueGreen243Schema(ctx, tx, false, true); err != nil {
		return err
	}
	for _, target := range blueGreen243Targets {
		// 与原SQL使用相同IN语法；重解析pg_get_expr文本会改变数组类型转换的结构。
		statement := fmt.Sprintf(`ALTER TABLE public."%s" ADD CONSTRAINT "%s" CHECK (provider IN (%s))`, target.table, target.guard, blueGreen243Values)
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, content); err != nil {
		return fmt.Errorf("执行蓝绿243原始SQL失败：%w", err)
	}
	if count, err := verifyBlueGreen243Schema(ctx, tx, true, true); err != nil || count != len(blueGreen243Targets) {
		return fmt.Errorf("蓝绿243迁移后约束或保护不完整：%v", err)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations(filename,checksum) VALUES($1,$2)", entry.Filename, entry.Checksum); err != nil {
		return err
	}
	return tx.Commit()
}

func validateBlueGreen243Applied(ctx context.Context, conn *sql.Conn, policy *blueGreenMigrationPolicy, applied map[string]string) error {
	if _, ok := policy.find(blueGreen243Migration.Filename); !ok || applied[blueGreen243Migration.Filename] == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := blueGreen243Transaction(ctx, tx); err != nil {
		return err
	}
	if _, err := verifyBlueGreen243Schema(ctx, tx, true, false); err != nil {
		return err
	}
	return tx.Commit()
}
