-- 既有分组成本都是代理单独配置。保留旧档案列供历史版本识别，新版不再读写默认成本。
-- 正常迁移直接启用新规则。生产蓝绿发布器在同一事务内临时关闭，旧实例完全退役后才启用。
CREATE TABLE reseller_pricing_state (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    enabled boolean NOT NULL DEFAULT true
);
INSERT INTO reseller_pricing_state(singleton) VALUES(true);

CREATE TABLE reseller_global_costs (
    group_id bigint PRIMARY KEY REFERENCES groups(id) ON DELETE CASCADE,
    cost numeric(10,4) NOT NULL CHECK (cost >= 0),
    UNIQUE (group_id,cost)
);

-- 跟随关系由复合外键保证同组同价。独立配置的 global_group_id 为空，即使同价也不跟随。
ALTER TABLE reseller_group_costs
    ADD COLUMN global_group_id bigint CHECK (global_group_id = group_id),
    ADD FOREIGN KEY (global_group_id,cost) REFERENCES reseller_global_costs(group_id,cost)
        ON UPDATE CASCADE ON DELETE CASCADE;
CREATE INDEX reseller_cost_group ON reseller_group_costs(group_id);

-- 全局变更与单代理操作共用管理员审计、幂等键。全局操作没有所属代理。
ALTER TABLE reseller_audit_logs
    ALTER COLUMN reseller_id DROP NOT NULL,
    ADD CONSTRAINT reseller_audit_scope CHECK ((reseller_id IS NULL) = (action = 'global-costs'));

-- 仅已配置成本的可用余额分组允许调价。原有延迟校验也使用这份范围。
CREATE OR REPLACE VIEW reseller_rates AS
SELECT b.reseller_id,b.id binding_id,b.user_id,g.id group_id,g.name group_name,
       g.rate_multiplier ceiling,coalesce(r.rate_multiplier,g.rate_multiplier) rate,
       CASE WHEN s.enabled THEN c.cost ELSE coalesce(c.cost,p.default_cost) END AS cost
FROM reseller_bindings b JOIN users u ON u.id=b.user_id
JOIN reseller_profiles p ON p.reseller_id=b.reseller_id
CROSS JOIN reseller_pricing_state s
JOIN groups g ON g.deleted_at IS NULL AND g.status='active' AND g.subscription_type='standard'
LEFT JOIN reseller_group_costs c ON c.reseller_id=b.reseller_id AND c.group_id=g.id
LEFT JOIN user_group_rate_multipliers r ON r.user_id=b.user_id AND r.group_id=g.id
WHERE b.ended_at IS NULL AND (c.cost IS NOT NULL OR (NOT s.enabled AND p.default_cost IS NOT NULL))
  AND ((NOT g.is_exclusive AND NOT u.restrict_public_groups)
    OR EXISTS(SELECT 1 FROM user_allowed_groups a WHERE a.user_id=u.id AND a.group_id=g.id));

-- 名下未参与的余额分组按分组原价计费。只屏蔽专属倍率，保留原始设置和独立 RPM。
CREATE VIEW effective_user_group_rates AS
SELECT r.user_id,r.group_id,r.rate_multiplier
FROM user_group_rate_multipliers r
WHERE r.rate_multiplier IS NOT NULL AND (NOT (SELECT enabled FROM reseller_pricing_state) OR NOT EXISTS (
    SELECT 1 FROM reseller_bindings b
    JOIN groups g ON g.id=r.group_id AND g.subscription_type='standard'
    WHERE b.user_id=r.user_id AND b.ended_at IS NULL
      AND NOT EXISTS (SELECT 1 FROM reseller_group_costs c
                      WHERE c.reseller_id=b.reseller_id AND c.group_id=r.group_id)
));

-- 即使还没有绑定用户，也不能把分组原价降至已配置成本以下。
CREATE FUNCTION reseller_check_cost_ceiling() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_advisory_xact_lock(254,1);
    IF EXISTS (SELECT 1 FROM reseller_global_costs WHERE group_id=NEW.id AND cost>NEW.rate_multiplier)
       OR EXISTS (SELECT 1 FROM reseller_group_costs WHERE group_id=NEW.id AND cost>NEW.rate_multiplier) THEN
        RAISE EXCEPTION '分组 % (#%) 原倍率低于已配置的代理成本，请先调整成本', NEW.name,NEW.id USING ERRCODE='P2501';
    END IF;
    RETURN NULL;
END $$;
CREATE TRIGGER reseller_cost_ceiling AFTER UPDATE OF rate_multiplier ON groups
FOR EACH ROW WHEN (NEW.rate_multiplier < OLD.rate_multiplier AND NEW.subscription_type='standard')
EXECUTE FUNCTION reseller_check_cost_ceiling();

-- 绑定及成本变更可能改变专属倍率是否生效。发放额随消费变化时不触发缓存失效。
CREATE FUNCTION reseller_notify_pricing() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify('reseller_rates_changed','');
    RETURN NULL;
END $$;
CREATE TRIGGER reseller_binding_pricing AFTER INSERT OR UPDATE OF ended_at,reseller_id OR DELETE ON reseller_bindings
FOR EACH STATEMENT EXECUTE FUNCTION reseller_notify_pricing();
CREATE TRIGGER reseller_cost_pricing AFTER INSERT OR UPDATE OR DELETE ON reseller_group_costs
FOR EACH STATEMENT EXECUTE FUNCTION reseller_notify_pricing();
CREATE TRIGGER reseller_state_pricing AFTER UPDATE ON reseller_pricing_state
FOR EACH STATEMENT EXECUTE FUNCTION reseller_notify_pricing();
