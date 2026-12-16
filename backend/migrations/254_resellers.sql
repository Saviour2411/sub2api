-- 单级代理。绑定结束时保留原绑定编号，历史收入与当前归属相互独立。
CREATE TABLE reseller_profiles (
    reseller_id bigint PRIMARY KEY REFERENCES users(id),
    available numeric(20,8) NOT NULL DEFAULT 0 CHECK (available >= 0),
    default_cost numeric(10,4) CHECK (default_cost >= 0),
    share numeric(5,2) NOT NULL DEFAULT 35 CHECK (share BETWEEN 0 AND 100),
    paid numeric(28,8) NOT NULL DEFAULT 0,
    settled_exact numeric(40,20) NOT NULL DEFAULT 0,
    revision bigint NOT NULL DEFAULT 0
);
CREATE TABLE reseller_group_costs (
    reseller_id bigint REFERENCES reseller_profiles, group_id bigint REFERENCES groups(id) ON DELETE CASCADE,
    cost numeric(10,4) NOT NULL CHECK (cost >= 0), PRIMARY KEY(reseller_id,group_id)
);
CREATE TABLE reseller_bindings (
    id bigserial PRIMARY KEY, reseller_id bigint NOT NULL REFERENCES reseller_profiles,
    user_id bigint NOT NULL REFERENCES users(id), started_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    ended_at timestamptz, remaining numeric(20,8) NOT NULL DEFAULT 0 CHECK (remaining >= 0),
    CHECK (reseller_id <> user_id)
);
CREATE UNIQUE INDEX reseller_one_owner ON reseller_bindings(user_id) WHERE ended_at IS NULL;
CREATE INDEX reseller_members ON reseller_bindings(reseller_id,user_id) WHERE ended_at IS NULL;
CREATE TABLE reseller_audit_logs (
    id bigserial PRIMARY KEY, reseller_id bigint NOT NULL REFERENCES reseller_profiles,
    actor_id bigint NOT NULL, action text NOT NULL, op_key text NOT NULL, payload jsonb NOT NULL,
    result jsonb, created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(actor_id,op_key)
);
CREATE INDEX reseller_audit_history ON reseller_audit_logs(reseller_id,id DESC);
CREATE TABLE reseller_balance_ledger (
    id bigserial PRIMARY KEY, reseller_id bigint NOT NULL REFERENCES reseller_profiles,
    actor_id bigint NOT NULL, binding_id bigint REFERENCES reseller_bindings, kind text NOT NULL,
    amount numeric(20,8) NOT NULL, before_amount numeric(20,8) NOT NULL, after_amount numeric(20,8) NOT NULL,
    user_before numeric(20,8), user_after numeric(20,8), note text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK (before_amount + amount = after_amount AND after_amount >= 0)
);
CREATE INDEX reseller_money_history ON reseller_balance_ledger(reseller_id,id DESC);
ALTER TABLE batch_image_jobs ADD COLUMN base_group_rate numeric(10,4);
CREATE TABLE reseller_usage_ledger (
    id bigserial PRIMARY KEY, reseller_id bigint NOT NULL REFERENCES reseller_profiles,
    binding_id bigint NOT NULL REFERENCES reseller_bindings, user_id bigint NOT NULL,
    api_key_id bigint NOT NULL, request_id text NOT NULL, UNIQUE(api_key_id,request_id),
    group_id bigint NOT NULL, group_name text NOT NULL, model text NOT NULL,
    input_tokens bigint NOT NULL, output_tokens bigint NOT NULL, cache_read bigint NOT NULL, cache_write bigint NOT NULL,
    images int NOT NULL, videos int NOT NULL, video_seconds int NOT NULL, subscription boolean NOT NULL,
    quota numeric(20,8) NOT NULL, amount numeric(20,8) NOT NULL, base_rate numeric(10,4) NOT NULL,
    cost numeric(10,4) NOT NULL, share numeric(5,2) NOT NULL,
    profit numeric(40,20) NOT NULL, earning numeric(40,20) NOT NULL,
    overdraft boolean NOT NULL, below_cost boolean NOT NULL,
    booked_at timestamptz NOT NULL, day date NOT NULL,
    -- 记录插入事务，汇总更新行版本不改变预览的可见性。
    booked_xid xid8 NOT NULL DEFAULT pg_current_xact_id(), summarized boolean NOT NULL DEFAULT false
);
CREATE INDEX reseller_charges ON reseller_usage_ledger(reseller_id,day DESC,id DESC);
CREATE INDEX reseller_member_charges ON reseller_usage_ledger(binding_id,id DESC);
CREATE INDEX reseller_pending_rollup ON reseller_usage_ledger(id) WHERE NOT summarized;
CREATE TABLE reseller_daily_stats (
    reseller_id bigint NOT NULL, binding_id bigint NOT NULL, user_id bigint NOT NULL, day date NOT NULL,
    group_id bigint NOT NULL, group_name text NOT NULL, base_rate numeric(10,4) NOT NULL, cost numeric(10,4) NOT NULL,
    share numeric(5,2) NOT NULL, requests bigint NOT NULL, tokens numeric NOT NULL, images bigint NOT NULL,
    videos bigint NOT NULL, amount numeric NOT NULL, quota numeric NOT NULL, profit numeric NOT NULL, earning numeric NOT NULL,
    PRIMARY KEY (reseller_id,day,binding_id,group_id,base_rate,cost,share)
);
CREATE TABLE reseller_settlements (
    id bigserial PRIMARY KEY, reseller_id bigint NOT NULL REFERENCES reseller_profiles, actor_id bigint NOT NULL,
    cutoff date, snapshot pg_snapshot NOT NULL, revision bigint NOT NULL,
    amount numeric(20,8) NOT NULL, exact_amount numeric(40,20) NOT NULL,
    spend numeric NOT NULL, users_count bigint NOT NULL, groups_count bigint NOT NULL, requests bigint NOT NULL,
    first_day date NOT NULL, last_day date NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(), confirmed_at timestamptz
);
CREATE INDEX reseller_statements ON reseller_settlements(reseller_id,id DESC);
CREATE TABLE reseller_settlement_items (
    usage_id bigint PRIMARY KEY REFERENCES reseller_usage_ledger,
    settlement_id bigint NOT NULL REFERENCES reseller_settlements
);
CREATE INDEX reseller_statement_details ON reseller_settlement_items(settlement_id,usage_id);

-- 只根据总资产的净减少消耗发放额。冻结和原额解冻的净变化为零。
CREATE FUNCTION reseller_consume_grant() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE reseller_bindings
       SET remaining=greatest(0,remaining-(OLD.balance+OLD.frozen_balance-NEW.balance-NEW.frozen_balance))
     WHERE user_id=NEW.id AND ended_at IS NULL AND remaining>0;
    RETURN NULL;
END $$;
CREATE TRIGGER reseller_consume AFTER UPDATE OF balance,frozen_balance ON users
FOR EACH ROW WHEN (NEW.balance+NEW.frozen_balance < OLD.balance+OLD.frozen_balance)
EXECUTE FUNCTION reseller_consume_grant();

CREATE FUNCTION reseller_role_guard() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE p reseller_profiles;
BEGIN
    IF NEW.role='reseller' AND NEW.deleted_at IS NULL THEN
        INSERT INTO reseller_profiles(reseller_id) VALUES(NEW.id) ON CONFLICT DO NOTHING;
    END IF;
    IF NEW.role<>'user' OR NEW.deleted_at IS NOT NULL THEN
        IF EXISTS(SELECT 1 FROM reseller_bindings WHERE user_id=NEW.id AND ended_at IS NULL) THEN
            RAISE EXCEPTION '请先解除所属代理关系' USING ERRCODE='P2501';
        END IF;
    END IF;
    IF TG_OP='UPDATE' AND OLD.role='reseller' AND (NEW.role<>'reseller' OR NEW.deleted_at IS NOT NULL) THEN
        SELECT * INTO p FROM reseller_profiles WHERE reseller_id=NEW.id FOR UPDATE;
        IF p.available<>0 OR EXISTS(SELECT 1 FROM reseller_bindings WHERE reseller_id=NEW.id AND ended_at IS NULL)
            OR EXISTS(SELECT 1 FROM reseller_usage_ledger l WHERE l.reseller_id=NEW.id AND l.earning>0
                AND NOT EXISTS(SELECT 1 FROM reseller_settlement_items i WHERE i.usage_id=l.id)) THEN
            RAISE EXCEPTION '请先解除全部绑定、结清收益并清空可分配余额' USING ERRCODE='P2501';
        END IF;
    END IF;
    RETURN NULL;
END $$;
CREATE TRIGGER reseller_role AFTER INSERT OR UPDATE OF role,deleted_at ON users
FOR EACH ROW EXECUTE FUNCTION reseller_role_guard();

-- 按公开组限制及专属授权计算有效价，和网关使用相同的专属倍率优先级。
CREATE VIEW reseller_rates AS
SELECT b.reseller_id,b.id binding_id,b.user_id,g.id group_id,g.name group_name,
       g.rate_multiplier ceiling,coalesce(r.rate_multiplier,g.rate_multiplier) rate,
       coalesce(c.cost,p.default_cost) cost
FROM reseller_bindings b JOIN users u ON u.id=b.user_id
JOIN reseller_profiles p ON p.reseller_id=b.reseller_id
JOIN groups g ON g.deleted_at IS NULL AND g.status='active' AND g.subscription_type='standard'
LEFT JOIN user_group_rate_multipliers r ON r.user_id=b.user_id AND r.group_id=g.id
LEFT JOIN reseller_group_costs c ON c.reseller_id=b.reseller_id AND c.group_id=g.id
WHERE b.ended_at IS NULL AND ((NOT g.is_exclusive AND NOT u.restrict_public_groups)
    OR EXISTS(SELECT 1 FROM user_allowed_groups a WHERE a.user_id=u.id AND a.group_id=g.id));

-- 调价和授权属于低频配置写入。延迟至事务末尾校验整组替换后的最终状态。
CREATE FUNCTION reseller_validate_rates(uid bigint,gid bigint,rid bigint) RETURNS void LANGUAGE plpgsql AS $$
DECLARE conflicts text;
BEGIN
    PERFORM pg_advisory_xact_lock(254,1);
    SELECT string_agg(format('用户 %s / %s (#%s) 倍率 %s，允许 %s～%s', user_id,group_name,group_id,rate,cost,ceiling),'；')
    INTO conflicts FROM (SELECT * FROM reseller_rates WHERE (uid IS NULL OR user_id=uid)
        AND (gid IS NULL OR group_id=gid) AND (rid IS NULL OR reseller_id=rid)
        AND (cost IS NULL OR rate<cost OR rate>ceiling OR rate<=0) ORDER BY user_id,group_id LIMIT 50) s;
    IF conflicts IS NOT NULL THEN RAISE EXCEPTION '%',conflicts USING ERRCODE='P2501'; END IF;
END $$;
CREATE FUNCTION reseller_check_rate_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify('reseller_rates_changed','');
    IF TG_TABLE_NAME='groups' THEN
        PERFORM reseller_validate_rates(NULL,NEW.id,NULL);
    ELSIF TG_TABLE_NAME='users' THEN
        PERFORM reseller_validate_rates(NEW.id,NULL,NULL);
    ELSE
        PERFORM reseller_validate_rates(coalesce(NEW.user_id,OLD.user_id),coalesce(NEW.group_id,OLD.group_id),NULL);
    END IF;
    RETURN NULL;
END $$;
-- 新建分组尚无专属授权，立即校验公开组，避免留下阻塞同事务后续表结构修复的延迟事件。
CREATE TRIGGER reseller_new_group_rate AFTER INSERT ON groups
FOR EACH ROW EXECUTE FUNCTION reseller_check_rate_change();
CREATE CONSTRAINT TRIGGER reseller_group_rate AFTER UPDATE OF rate_multiplier,is_exclusive,subscription_type,status,deleted_at ON groups
DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reseller_check_rate_change();
CREATE CONSTRAINT TRIGGER reseller_user_access AFTER UPDATE OF restrict_public_groups ON users
DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reseller_check_rate_change();
CREATE CONSTRAINT TRIGGER reseller_allowed AFTER INSERT OR UPDATE OR DELETE ON user_allowed_groups
DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reseller_check_rate_change();
CREATE CONSTRAINT TRIGGER reseller_override AFTER INSERT OR UPDATE OF rate_multiplier OR DELETE ON user_group_rate_multipliers
DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reseller_check_rate_change();
