//go:build integration

package resellertest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestResellerGroupPricing(t *testing.T) {
	dsn := os.Getenv("RESELLER_TEST_DB")
	if dsn == "" {
		t.Skip("需要独立 PostgreSQL")
	}
	ctx := context.Background()
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, repository.ApplyMigrations(ctx, db))
	s := service.NewResellerService(db, nil)
	tag := fmt.Sprintf("cost-%d", time.Now().UnixNano())
	exec := func(q string, args ...any) {
		t.Helper()
		_, e := db.Exec(q, args...)
		require.NoError(t, e)
	}
	key := 0
	change := func(a service.ResellerAccess, action string, in service.ResellerChange) json.RawMessage {
		t.Helper()
		key++
		data, e := s.Change(ctx, a, action, fmt.Sprintf("%s-%d", tag, key), in)
		require.NoError(t, e, action)
		return data
	}
	insert := func(q string, args ...any) int64 {
		t.Helper()
		var id int64
		require.NoError(t, db.QueryRow(q+" RETURNING id", args...).Scan(&id))
		return id
	}
	user := func(name, role string) int64 {
		return insert("INSERT INTO users(email,password_hash,role,balance) VALUES($1,'x',$2,200)", tag+name+"@example.invalid", role)
	}
	admin, owner, other := user("admin", "admin"), user("agent", "reseller"), user("other", "reseller")
	low, high, custom, free := user("low", "user"), user("high", "user"), user("custom", "user"), user("free", "user")
	gid := insert("INSERT INTO groups(name,rate_multiplier,is_exclusive) VALUES($1,2,true)", tag)
	second := insert("INSERT INTO groups(name,rate_multiplier,is_exclusive) VALUES($1,1,true)", tag+"-2")
	for _, uid := range []int64{low, high, custom, free} {
		exec("INSERT INTO user_allowed_groups(user_id,group_id) VALUES($1,$2)", uid, gid)
		exec("INSERT INTO user_group_rate_multipliers(user_id,group_id,rate_multiplier,rpm_override) VALUES($1,$2,1.1,17)", uid, gid)
	}
	exec("UPDATE user_group_rate_multipliers SET rate_multiplier=1.8 WHERE user_id=$1", high)
	global := service.ResellerAccess{ActorID: admin, Admin: true}
	a := service.ResellerAccess{ActorID: admin, Admin: true, ResellerID: owner}
	b := service.ResellerAccess{ActorID: admin, Admin: true, ResellerID: other}
	self := service.ResellerAccess{ActorID: owner, ResellerID: owner}
	// 旧档案保留的默认值必须完全失效。新代理没有默认成本也能绑定。
	exec("UPDATE reseller_profiles SET default_cost=0.1 WHERE reseller_id=$1", owner)
	change(a, "bind", service.ResellerChange{Targets: []service.ResellerTarget{{UserID: low}, {UserID: high}}})
	change(b, "bind", service.ResellerChange{Targets: []service.ResellerTarget{{UserID: custom}}})
	var binding int64
	require.NoError(t, db.QueryRow("SELECT id FROM reseller_bindings WHERE user_id=$1", low).Scan(&binding))
	rate := service.ResellerChange{UserID: low, BindingID: binding, GroupID: gid, Rate: "2"}
	rates := repository.NewUserGroupRateRepository(db)
	keys := service.NewAPIKeyService(nil, nil, nil, nil, rates, nil, nil)
	checkRate := func(uid int64, want float64) {
		t.Helper()
		got, e := rates.GetByUserAndGroup(ctx, uid, gid)
		require.NoError(t, e)
		visible, e := keys.GetUserGroupRates(ctx, uid)
		require.NoError(t, e)
		if want == 0 {
			require.Nil(t, got)
			require.NotContains(t, visible, gid)
		} else {
			require.NotNil(t, got)
			require.Equal(t, want, *got)
			require.Equal(t, want, visible[gid])
		}
		rpm, e := rates.GetRPMOverrideByUserAndGroup(ctx, uid, gid)
		require.NoError(t, e)
		require.NotNil(t, rpm)
		require.Equal(t, 17, *rpm)
	}
	checkRate(low, 0)
	checkRate(free, 1.1)
	_, err = s.Change(ctx, self, "rate", tag, rate)
	require.Error(t, err)
	report, err := s.Report(ctx, self, "rates", service.ResellerFilter{UserID: low})
	require.NoError(t, err)
	require.Contains(t, string(report), `"total" : 0`)
	report, err = s.Report(ctx, self, "overview", service.ResellerFilter{})
	require.NoError(t, err)
	require.NotContains(t, string(report), "default_cost")
	bills := repository.NewUsageBillingRepository(nil, db)
	charge := func(name string, base float64) {
		t.Helper()
		out, e := bills.Apply(ctx, &service.UsageBillingCommand{UserID: low, APIKeyID: low, RequestID: tag + name, BalanceCost: 11, ResellerUsage: &service.ResellerUsage{GroupID: &gid, BaseRate: base}})
		require.NoError(t, e)
		require.True(t, out.Applied)
	}
	charge("-off", 3)
	prices := func(old, next string) service.ResellerChange {
		return service.ResellerChange{Costs: map[int64]string{gid: next}, PreviousCosts: map[int64]string{gid: old}}
	}
	_, err = s.Change(ctx, self, "global-costs", tag, prices("", "1"))
	require.Error(t, err)
	_, err = s.Report(ctx, self, "groups", service.ResellerFilter{})
	require.Error(t, err)
	change(global, "global-costs", prices("", "1"))
	checkRate(low, 0)
	_, err = db.Exec("UPDATE groups SET rate_multiplier=0.9 WHERE id=$1", gid)
	require.ErrorContains(t, err, "低于已配置的代理成本")
	_, err = s.Change(ctx, a, "configure", tag+"-duplicate", service.ResellerChange{
		Share: "35", GlobalGroups: []int64{gid}, Costs: map[int64]string{gid: "0.8"},
	})
	require.ErrorContains(t, err, "重复")
	checkRate(low, 0)
	change(a, "configure", service.ResellerChange{Share: "35", GlobalGroups: []int64{gid}})
	change(b, "configure", service.ResellerChange{Share: "35", Costs: map[int64]string{gid: "1"}})
	checkRate(low, 1.1)
	charge("-before", 1.1)
	// 尚无该分组权限的绑定用户也随涨价更新原始售价，不给用户增加任何权限。
	dormant := user("dormant", "user")
	exec("INSERT INTO user_group_rate_multipliers(user_id,group_id,rate_multiplier,rpm_override) VALUES($1,$2,1.1,17)", dormant, gid)
	change(a, "bind", service.ResellerChange{Targets: []service.ResellerTarget{{UserID: dormant}}})

	// 同一批中任何一项越界，都要连同已经抬高的报价一起回滚。
	mixed := prices("1", "1.3")
	mixed.Costs[second] = "1.0001"
	mixed.PreviousCosts[second] = ""
	_, err = s.Change(ctx, global, "global-costs", tag, mixed)
	require.Error(t, err)
	checkRate(low, 1.1)
	for range 2 {
		raw, e := s.Change(ctx, global, "global-costs", tag, prices("1", "1.3"))
		require.NoError(t, e)
		var result struct {
			Adjusted int `json:"adjusted_rates"`
		}
		require.NoError(t, json.Unmarshal(raw, &result))
		require.Equal(t, 2, result.Adjusted)
	}
	checkRate(low, 1.3)
	checkRate(high, 1.8)
	checkRate(dormant, 1.3)
	var allowed int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM user_allowed_groups WHERE user_id=$1 AND group_id=$2", dormant, gid).Scan(&allowed))
	require.Zero(t, allowed)
	checkRate(custom, 1.1)
	checkRate(free, 1.1)
	var audit struct {
		Items []struct {
			Result struct {
				Adjusted int `json:"adjusted_rates"`
			}
		}
	}
	report, err = s.Report(ctx, global, "audit", service.ResellerFilter{})
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(report, &audit))
	require.NotEmpty(t, audit.Items)
	require.Equal(t, 2, audit.Items[0].Result.Adjusted)
	rate.Rate = "1.2"
	_, err = s.Change(ctx, self, "rate", tag+"under", rate)
	require.Error(t, err)
	charge("-after", 1.3)
	charge("-inflight", 1.1)
	_, err = db.Exec("UPDATE groups SET rate_multiplier=1.2 WHERE id=$1", gid)
	require.Error(t, err)
	// 两个管理员从同一旧价提交，只有先提交的变更可以生效。
	var wg sync.WaitGroup
	var ok atomic.Int32
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := s.Change(ctx, global, "global-costs", fmt.Sprintf("%s-race-%d", tag, i), prices("1.3", "0"))
			if e == nil {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	require.Equal(t, int32(1), ok.Load())
	checkRate(low, 1.3)
	charge("-zero", 1.3)
	change(global, "global-costs", prices("0", ""))
	checkRate(low, 0)
	checkRate(custom, 1.1)
	charge("-closed", 2)
	var valid bool
	require.NoError(t, db.QueryRow(`SELECT count(*)=6 AND sum(amount)=66 AND sum(earning)=4.2
        AND count(*) FILTER(WHERE below_cost)=1 AND count(*) FILTER(WHERE share=0 AND earning=0 AND profit=0)=2
        AND count(*) FILTER(WHERE cost=1 AND earning=0.35)=1 FROM reseller_usage_ledger WHERE binding_id=$1`, binding).Scan(&valid))
	require.True(t, valid)
	var preview struct{ Amount string }
	require.NoError(t, json.Unmarshal(change(a, "preview", service.ResellerChange{}), &preview))
	require.Equal(t, "4.2", preview.Amount)
	change(a, "unbind", service.ResellerChange{Targets: []service.ResellerTarget{{UserID: low, BindingID: binding, Remaining: "0"}}})
	checkRate(low, 1.3)

	t.Run("成本配置和可调倍率跟随分组管理排序", func(t *testing.T) {
		change(a, "configure", service.ResellerChange{Share: "35", Costs: map[int64]string{gid: "1", second: "0.5"}})
		groups := repository.NewGroupRepository(nil, db)
		checkOrder := func(access service.ResellerAccess, resource string, want ...int64) {
			t.Helper()
			raw, e := s.Report(ctx, access, resource, service.ResellerFilter{UserID: high, Size: 500})
			require.NoError(t, e)
			var result struct {
				Items []struct {
					GroupID int64 `json:"group_id"`
				}
			}
			require.NoError(t, json.Unmarshal(raw, &result))
			var got []int64
			for _, row := range result.Items {
				if row.GroupID == gid || row.GroupID == second {
					got = append(got, row.GroupID)
				}
			}
			require.Equal(t, want, got, resource)
		}
		require.NoError(t, groups.UpdateSortOrders(ctx, []service.GroupSortOrderUpdate{
			{ID: gid, SortOrder: 10}, {ID: second, SortOrder: 0},
		}))
		checkOrder(global, "groups", second, gid)
		checkOrder(a, "groups", second, gid)
		checkOrder(self, "rates", gid)
		exec("INSERT INTO user_allowed_groups(user_id,group_id) VALUES($1,$2)", high, second)
		checkOrder(self, "rates", second, gid)

		// 修改后再次查询立即生效，相同排序值时按分组 ID 升序。
		require.NoError(t, groups.UpdateSortOrders(ctx, []service.GroupSortOrderUpdate{{ID: gid, SortOrder: 0}}))
		checkOrder(global, "groups", gid, second)
		checkOrder(a, "groups", gid, second)
		checkOrder(self, "rates", gid, second)
	})
}
