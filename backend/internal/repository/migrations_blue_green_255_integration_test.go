//go:build integration

package repository

import (
	"context"
	"encoding/json"
	"os/exec"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestBlueGreen255ResellerUpgrade(t *testing.T) {
	db, _, _ := specialMigrationFixture(t)
	_, err := db.Exec("DROP SCHEMA public CASCADE; CREATE SCHEMA public")
	require.NoError(t, err)
	batch := []blueGreenMigration{blueGreen255Migration}
	files := historicalBlueGreenUpgrade(t, db, batch)
	wire, err := json.Marshal(blueGreenMigrationPolicy{Version: 1, Migrations: batch})
	require.NoError(t, err)
	policy, err := parseBlueGreenMigrationPolicy(string(wire))
	require.NoError(t, err)
	ctx := context.Background()
	apply := func() error { return applyMigrationsFSWithPolicy(ctx, db, files, policy) }
	run := func(q string, args ...any) { t.Helper(); _, e := db.Exec(q, args...); require.NoError(t, e) }
	insert := func(q string, args ...any) int64 {
		t.Helper()
		var id int64
		require.NoError(t, db.QueryRow(q+" RETURNING id", args...).Scan(&id))
		return id
	}
	admin := insert("INSERT INTO users(email,password_hash,role) VALUES('255-admin@example.invalid','x','admin')")
	owner := insert("INSERT INTO users(email,password_hash,role) VALUES('255-owner@example.invalid','x','reseller')")
	member := insert("INSERT INTO users(email,password_hash,role,balance) VALUES('255-member@example.invalid','x','user',100)")
	group := insert("INSERT INTO groups(name,rate_multiplier,is_exclusive) VALUES('255-test',2,true)")
	run("UPDATE reseller_profiles SET default_cost=1 WHERE reseller_id=$1", owner)
	run("INSERT INTO user_allowed_groups(user_id,group_id) VALUES($1,$2)", member, group)
	run("INSERT INTO user_group_rate_multipliers(user_id,group_id,rate_multiplier,rpm_override) VALUES($1,$2,1.5,17)", member, group)
	run("INSERT INTO reseller_bindings(reseller_id,user_id) VALUES($1,$2)", owner, member)
	run("CREATE TABLE reseller_collision(id int)")
	require.ErrorContains(t, apply(), "旧代理结构漂移")
	run("DROP TABLE reseller_collision")
	lock, err := db.Begin()
	require.NoError(t, err)
	_, err = lock.Exec("LOCK TABLE reseller_group_costs IN ACCESS EXCLUSIVE MODE")
	require.NoError(t, err)
	require.ErrorContains(t, apply(), "短事务锁")
	require.NoError(t, lock.Rollback())
	require.NoError(t, apply())
	require.NoError(t, apply())
	run("UPDATE users SET balance=balance+1 WHERE id=$1", member)
	rates := NewUserGroupRateRepository(db)
	value, err := rates.GetByUserAndGroup(ctx, member, group)
	require.NoError(t, err)
	require.NotNil(t, value)
	require.Equal(t, 1.5, *value)
	bills := NewUsageBillingRepository(nil, db)
	charge := func(id string, rate float64) {
		t.Helper()
		result, e := bills.Apply(ctx, &service.UsageBillingCommand{UserID: member, APIKeyID: member, RequestID: id, BalanceCost: 15, ResellerUsage: &service.ResellerUsage{GroupID: &group, BaseRate: rate}})
		require.NoError(t, e)
		require.True(t, result.Applied)
	}
	charge("255-legacy", 1.5)
	var legacyEarningValid bool
	require.NoError(t, db.QueryRow("SELECT sum(earning)=1.75 FROM reseller_usage_ledger").Scan(&legacyEarningValid))
	require.True(t, legacyEarningValid)
	s := service.NewResellerService(db, nil)
	access := service.ResellerAccess{ActorID: admin, ResellerID: owner, Admin: true}
	_, err = s.Change(ctx, access, "configure", "255-during-upgrade", service.ResellerChange{Share: "35", Costs: map[int64]string{group: "1"}})
	require.ErrorContains(t, err, "升级中")
	_, err = db.Exec("UPDATE reseller_pricing_state SET enabled=true")
	require.ErrorContains(t, err, "sub2api_bg255_hold")
	python := `import importlib.util
s=importlib.util.spec_from_file_location("guard","../../../deploy/blue-green/reseller255-guard.py")
m=importlib.util.module_from_spec(s)
s.loader.exec_module(m)
print(m.release_sql())`
	sql, e := exec.Command("python3", "-c", python).Output()
	require.NoError(t, e)
	run(string(sql))
	run(string(sql))
	require.NoError(t, apply())
	value, err = rates.GetByUserAndGroup(ctx, member, group)
	require.NoError(t, err)
	require.Nil(t, value)
	rpm, err := rates.GetRPMOverrideByUserAndGroup(ctx, member, group)
	require.NoError(t, err)
	require.Equal(t, 17, *rpm)
	charge("255-new", 2)
	var valid bool
	require.NoError(t, db.QueryRow("SELECT count(*)=2 AND sum(earning)=1.75 FROM reseller_usage_ledger").Scan(&valid))
	require.True(t, valid)
	_, err = s.Change(ctx, access, "configure", "255-after-upgrade", service.ResellerChange{Share: "35", Costs: map[int64]string{group: "1"}})
	require.NoError(t, err)
	run("UPDATE reseller_pricing_state SET enabled=false")
	require.ErrorContains(t, apply(), "保护状态漂移")
	run("UPDATE reseller_pricing_state SET enabled=true")
	run("ALTER TABLE reseller_global_costs ADD COLUMN unexpected boolean")
	require.ErrorContains(t, apply(), "新代理结构漂移")
}
