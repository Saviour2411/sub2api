#!/usr/bin/env python3
"""243监控provider保护；只在固定发布的旧实例全部退役后解除。"""
import argparse


PROVIDERS = ('openai', 'anthropic', 'gemini', 'grok', 'antigravity', 'kimi',
             'zhipu', 'deepseek', 'minimax', 'opencode_go')
TARGETS = (('channel_monitors', 'sub2api_bg243_monitor'),
           ('channel_monitor_request_templates', 'sub2api_bg243_template'))
MIGRATIONS = (
    ('238_opencode_go_platform.sql', '6f987e251519bd3759e60da44620a5d777494cceb333b6ce394aa0ea536ef5a2'),
    ('243_ollama_cloud_channel_monitor_provider.sql', '6d5c11e66f256cda8bd9faa0ae57cf30f06f62beb9341490a54e81e93c81cf5c'),
)


def literal(value):
    return "'" + str(value).replace("'", "''") + "'"


def definition(expanded):
    providers = PROVIDERS + (('ollama_cloud',) if expanded else ())
    values = ', '.join(literal(value) + '::character varying' for value in providers)
    return f"((provider)::text = ANY ((ARRAY[{values}])::text[]))"


def check_sql():
    rows = ','.join('(' + ','.join(map(literal, (table, guard, table+'_provider_check', definition(False), definition(True)))) + ')'
                    for table, guard in TARGETS)
    ledgers = ','.join('(' + ','.join(map(literal, row)) + ')' for row in MIGRATIONS)
    return """WITH expected(table_name,guard_name,original_name,legacy_definition,expanded_definition) AS (VALUES """ + rows + """)
    SELECT json_build_object(
        'present', count(g.oid),
        'valid', count(g.oid)=2 AND bool_and(g.contype='c' AND g.convalidated AND g.conenforced AND g.conislocal
            AND g.coninhcount=0 AND NOT g.connoinherit AND NOT g.condeferrable AND NOT g.condeferred
            AND pg_get_expr(g.conbin,g.conrelid)=e.legacy_definition),
        'migrations', (SELECT count(m.filename)=2 FROM (VALUES """ + ledgers + """) required(filename,checksum)
            LEFT JOIN public.schema_migrations m USING(filename,checksum)),
        'schema', count(c.oid)=2 AND coalesce(bool_and(c.relkind='r' AND c.relpersistence='p' AND c.reloftype=0
            AND NOT c.relrowsecurity AND NOT c.relforcerowsecurity AND pg_total_relation_size(c.oid)<=16777216
            AND NOT EXISTS(SELECT 1 FROM pg_inherits WHERE inhparent=c.oid OR inhrelid=c.oid)
            AND NOT EXISTS(SELECT 1 FROM pg_trigger WHERE tgrelid=c.oid AND NOT tgisinternal)
            AND NOT EXISTS(SELECT 1 FROM pg_rewrite WHERE ev_class=c.oid)
            AND NOT EXISTS(SELECT 1 FROM pg_class other WHERE other.relname=c.relname AND other.oid<>c.oid)
            AND a.attnum IS NOT NULL AND a.atttypid='varchar'::regtype
            AND format_type(a.atttypid,a.atttypmod)='character varying(20)'
            AND a.attnotnull AND NOT a.atthasdef AND a.attidentity='' AND a.attgenerated=''
            AND k.oid IS NOT NULL AND k.contype='c' AND k.convalidated AND k.conenforced AND k.conislocal
            AND k.coninhcount=0 AND NOT k.connoinherit AND NOT k.condeferrable AND NOT k.condeferred
            AND pg_get_expr(k.conbin,k.conrelid)=e.expanded_definition),false))
    FROM expected e LEFT JOIN pg_class c ON c.oid=to_regclass('public.' || e.table_name)
    LEFT JOIN pg_attribute a ON a.attrelid=c.oid AND a.attname='provider' AND NOT a.attisdropped
    LEFT JOIN pg_constraint g ON g.conrelid=c.oid AND g.conname=e.guard_name
    LEFT JOIN pg_constraint k ON k.conrelid=c.oid AND k.conname=e.original_name"""


def release_sql():
    locks = '\n'.join('LOCK TABLE ONLY public."' + table + '" IN ACCESS EXCLUSIVE MODE NOWAIT;' for table, _ in TARGETS)
    drops = '\n'.join('ALTER TABLE public."' + table + '" DROP CONSTRAINT IF EXISTS "' + guard + '";' for table, guard in TARGETS)
    return """BEGIN;
SET LOCAL lock_timeout='1s';
SET LOCAL statement_timeout='5s';
SET LOCAL transaction_timeout='10s';
SET LOCAL search_path=pg_catalog,public;
DO $$ BEGIN
    IF current_setting('server_version_num')::int / 10000 <> 18 THEN RAISE EXCEPTION '243只批准PostgreSQL18'; END IF;
    IF EXISTS(SELECT 1 FROM pg_event_trigger WHERE evtenabled<>'D') THEN RAISE EXCEPTION '243拒绝未审查的DDL触发器'; END IF;
    IF NOT pg_try_advisory_xact_lock(694208311321144027) THEN RAISE EXCEPTION '迁移或备份正在执行，保留243保护'; END IF;
END $$;
""" + locks + """
LOCK TABLE ONLY public.schema_migrations IN ACCESS SHARE MODE NOWAIT;
DO $$ DECLARE report json; BEGIN
    SELECT result INTO report FROM (""" + check_sql() + """) AS q(result);
    IF NOT coalesce((report->>'migrations')::boolean,false)
       OR NOT coalesce((report->>'schema')::boolean,false)
       OR ((report->>'present')::int <> 0 AND NOT coalesce((report->>'valid')::boolean,false)) THEN
        RAISE EXCEPTION '243账本、结构或保护发生漂移，拒绝解除';
    END IF;
END $$;
""" + drops + "\nCOMMIT;"


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--sql', choices=('check', 'release'), required=True)
    args = parser.parse_args()
    print(release_sql() if args.sql == 'release' else check_sql())
