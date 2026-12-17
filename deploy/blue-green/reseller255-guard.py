#!/usr/bin/env python3
"""新旧实例完全退役前保留旧计价，退役后统一启用分组成本。"""
FINGERPRINT = r"""WITH objects(item) AS (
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
) SELECT encode(sha256(convert_to(string_agg(item::text, E'\\n' ORDER BY item::text COLLATE "C"),'UTF8')),'hex') FROM objects"""
CHECKSUM = "a0e991ef146b95eb12ca41aa13a038c6d9f323494440d34b0012e20671aec82c"
EXPECTED = "2d4bdb456d3750ae354e85a3fb31d1d90f0008e65791d141a8922a3aad300ada"

def check_sql():
    return """SELECT json_build_object(
      'valid', (SELECT count(*)=1 AND bool_and(NOT enabled) FROM public.reseller_pricing_state)
        AND EXISTS(SELECT 1 FROM pg_constraint WHERE conrelid='public.reseller_pricing_state'::regclass
          AND conname='sub2api_bg255_hold' AND contype='c' AND convalidated AND conenforced
          AND pg_get_expr(conbin,conrelid)='(NOT enabled)'),
      'migrations', EXISTS(SELECT 1 FROM public.schema_migrations
          WHERE filename='255_reseller_group_pricing.sql' AND checksum='""" + CHECKSUM + """'),
      'schema', (""" + FINGERPRINT + """)='""" + EXPECTED + """')"""

def release_sql():
    return """BEGIN;
      SET LOCAL search_path=public;
      SET LOCAL lock_timeout='1s';
      SET LOCAL statement_timeout='5s';
      SET LOCAL transaction_timeout='10s';
      LOCK TABLE ONLY public.reseller_pricing_state IN ACCESS EXCLUSIVE MODE NOWAIT;
      DO $guard$
      DECLARE report json;
      BEGIN
        report := (""" + check_sql() + """);
        IF report->>'migrations' IS DISTINCT FROM 'true' OR report->>'schema' IS DISTINCT FROM 'true' THEN
          RAISE EXCEPTION '代理分组成本结构或迁移账本不符';
        END IF;
        IF EXISTS(SELECT 1 FROM pg_constraint WHERE conrelid='public.reseller_pricing_state'::regclass
            AND conname='sub2api_bg255_hold') THEN
          IF report->>'valid' IS DISTINCT FROM 'true' THEN
            RAISE EXCEPTION '代理分组成本保护不符';
          END IF;
          ALTER TABLE public.reseller_pricing_state DROP CONSTRAINT sub2api_bg255_hold;
          UPDATE public.reseller_pricing_state SET enabled=true;
        ELSIF NOT (SELECT count(*)=1 AND bool_and(enabled) FROM public.reseller_pricing_state) THEN
          RAISE EXCEPTION '代理分组成本启用状态不符';
        END IF;
      END $guard$;
      COMMIT;"""
