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

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

// 传入专用的空测试库及隔离 Redis。按本次唯一标识写入，避免对现有数据执行清理。
func TestResellerLifecycle(t *testing.T) {
	dsn, addr := os.Getenv("RESELLER_TEST_DB"), os.Getenv("RESELLER_TEST_REDIS")
	if dsn == "" || addr == "" {
		t.Skip("需要独立 PostgreSQL 和 Redis")
	}
	ctx := context.Background()
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, repository.ApplyMigrations(ctx, db))
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	defer rdb.Close()
	require.NoError(t, rdb.Ping(ctx).Err())
	cache := repository.NewBillingCache(rdb)
	billing := service.NewBillingCacheService(cache, nil, nil, nil, nil, nil, &config.Config{}, nil)
	defer billing.Stop()
	s := service.NewResellerService(db, billing)
	tag := fmt.Sprint(time.Now().UnixNano())
	var admin, agent, other, member, gid int64
	for _, x := range []struct {
		id   *int64
		role string
		name string
	}{{&admin, "admin", "a"}, {&agent, "reseller", "b"}, {&other, "reseller", "c"}, {&member, "user", "d"}} {
		require.NoError(t, db.QueryRow("INSERT INTO users(email,password_hash,role,balance) VALUES($1,'x',$2,50) RETURNING id", tag+x.name+"@example.invalid", x.role).Scan(x.id))
	}
	require.NoError(t, db.QueryRow("INSERT INTO groups(name,rate_multiplier,is_exclusive) VALUES($1,2,true) RETURNING id", tag).Scan(&gid))
	exec := func(q string, args ...any) { _, e := db.Exec(q, args...); require.NoError(t, e) }
	exec("INSERT INTO user_allowed_groups(user_id,group_id) VALUES($1,$2)", member, gid)
	a := service.ResellerAccess{ActorID: admin, ResellerID: agent, Admin: true}
	b := service.ResellerAccess{ActorID: agent, ResellerID: agent}
	c := service.ResellerAccess{ActorID: other, ResellerID: other}
	change := func(scope service.ResellerAccess, action string, in service.ResellerChange) json.RawMessage {
		data, e := s.Change(ctx, scope, action, fmt.Sprint(time.Now().UnixNano()), in)
		require.NoError(t, e, action)
		return data
	}
	conf := service.ResellerChange{Share: "35", Costs: map[int64]string{gid: "1"}}
	change(a, "configure", conf)
	change(a, "bind", service.ResellerChange{Targets: []service.ResellerTarget{{UserID: member}}})
	var binding int64
	require.NoError(t, db.QueryRow("SELECT id FROM reseller_bindings WHERE user_id=$1", member).Scan(&binding))
	money := service.ResellerChange{UserID: member, BindingID: binding, Amount: "10", GroupID: gid, Rate: "1.5"}
	change(b, "rate", money)
	_, err = s.Change(ctx, c, "rate", tag, money)
	require.Error(t, err)
	_, err = db.Exec("UPDATE groups SET rate_multiplier=1 WHERE id=$1", gid)
	require.Error(t, err)
	change(a, "allocate", service.ResellerChange{Amount: "100"})
	var wg sync.WaitGroup
	var ok atomic.Int32
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, e := s.Change(ctx, b, "balance", fmt.Sprintf("%s-%d", tag, i), money)
			if e == nil {
				ok.Add(1)
			}
		}(i)
	}
	wg.Wait()
	require.Equal(t, int32(10), ok.Load())
	check := func(expected string) {
		var got string
		require.NoError(t, db.QueryRow(`SELECT concat_ws('/',round(p.available,8),u.balance,b.remaining) FROM users u JOIN reseller_bindings b ON b.user_id=u.id JOIN reseller_profiles p ON p.reseller_id=b.reseller_id WHERE b.id=$1`, binding).Scan(&got))
		require.Equal(t, expected, got)
	}
	check("0.00000000/150.00000000/100.00000000")
	cmd := &service.UsageBillingCommand{RequestID: tag, APIKeyID: member, UserID: member, BalanceCost: 30, ResellerUsage: &service.ResellerUsage{GroupID: &gid, BaseRate: 1.5, Model: "public"}}
	bills := repository.NewUsageBillingRepository(nil, db)
	result, err := bills.Apply(ctx, cmd)
	require.NoError(t, err)
	require.True(t, result.Applied)
	result, err = bills.Apply(ctx, cmd)
	require.NoError(t, err)
	require.False(t, result.Applied)
	check("0.00000000/120.00000000/70.00000000")
	money.Amount = "-71"
	_, err = s.Change(ctx, b, "balance", tag, money)
	require.Error(t, err)
	money.Amount = "-20"
	holds := cache.(service.InflightBalanceReservationCache)
	_, _, err = holds.ReserveInflightBalance(ctx, member, tag, 60, 120, time.Minute)
	require.NoError(t, err)
	_, err = s.Change(ctx, b, "balance", tag, money)
	require.Error(t, err)
	require.NoError(t, holds.ReleaseInflightBalance(ctx, member, tag))
	for i := 0; i < 2; i++ {
		_, err = s.Change(ctx, b, "balance", tag, money)
		require.NoError(t, err)
	}
	check("20.00000000/100.00000000/50.00000000")
	var preview struct {
		ID     int64
		Amount string
	}
	require.NoError(t, json.Unmarshal(change(a, "preview", service.ResellerChange{}), &preview))
	require.Equal(t, "3.5", preview.Amount)
	_, err = s.Rollup(ctx)
	require.NoError(t, err)
	cmd.RequestID = tag + "-2"
	_, err = bills.Apply(ctx, cmd)
	require.NoError(t, err)
	settlement := service.ResellerChange{SettlementID: preview.ID}
	change(a, "settle", settlement)
	_, err = s.Change(ctx, a, "settle", tag, settlement)
	require.Error(t, err)
	check("23.50000000/70.00000000/20.00000000")
	for _, resource := range []string{"agents", "totals", "candidates", "groups", "audit", "overview", "members", "rates", "usage", "stats", "items", "funds", "settlements"} {
		data, e := s.Report(ctx, a, resource, service.ResellerFilter{SettlementID: preview.ID, UserID: member})
		require.NoError(t, e, resource)
		var report struct{ Total int }
		require.NoError(t, json.Unmarshal(data, &report))
		require.Positive(t, report.Total, resource)
	}
	for _, dim := range []string{"", "user", "group", "day"} {
		data, e := s.Report(ctx, b, "stats", service.ResellerFilter{Dimension: dim})
		require.NoError(t, e, dim)
		require.Contains(t, string(data), `"earning":7.`)
	}
	_, err = s.Report(ctx, b, "candidates", service.ResellerFilter{})
	require.Error(t, err)
	usage, e := s.Report(ctx, b, "usage", service.ResellerFilter{})
	require.NoError(t, e)
	require.NotContains(t, string(usage), "api_key")
	require.NotContains(t, string(usage), "request_id")
	require.Contains(t, string(usage), `"total" : 2`)
	require.NoError(t, s.RebuildDaily(ctx, agent))
	_, err = db.Exec("UPDATE users SET role='user' WHERE id=$1", agent)
	require.Error(t, err)
	// 前一天的流水按北京时间截止，之后改价、改分成不改旧账。
	exec("UPDATE reseller_usage_ledger SET day=(now() AT TIME ZONE 'Asia/Shanghai')::date-1 WHERE reseller_id=$1 AND request_id=$2", agent, tag+"-2")
	conf.Share = "50"
	change(a, "configure", conf)
	uid := member
	batch := []*service.UsageBillingCommand{
		{UserID: uid, APIKeyID: member, RequestID: tag + "-free", ResellerUsage: cmd.ResellerUsage},
		{UserID: uid, APIKeyID: member, RequestID: tag + "-3", BalanceCost: 3, ResellerUsage: cmd.ResellerUsage},
		{UserID: uid, APIKeyID: member, RequestID: tag + "-4", BalanceCost: 1, ResellerUsage: &service.ResellerUsage{GroupID: &gid, BaseRate: 0.9}},
	}
	for i := 0; i < 2; i++ {
		outcomes, e := bills.ApplyBatch(ctx, batch)
		require.NoError(t, e)
		for _, out := range outcomes {
			require.NoError(t, out.Err)
			require.Equal(t, i == 0, out.Result.Applied)
		}
	}
	check("23.50000000/66.00000000/16.00000000")
	// 带有同一计价快照的冻结和解冻不能被当作消费，冻结期间不能回收已占用金额。
	reserved := tag + "-reserved"
	temp := &service.BatchImageBalanceHoldCommand{UserID: uid, APIKeyID: uid, BatchID: reserved, RequestID: service.BatchImageHoldRequestID(reserved), HoldAmount: 10, ResellerUsage: cmd.ResellerUsage}
	_, err = bills.ReserveBatchImageBalance(ctx, temp)
	require.NoError(t, err)
	money.Amount = "-7"
	_, err = s.Change(ctx, b, "balance", tag+"-frozen", money)
	require.Error(t, err)
	temp.RequestID = service.BatchImageReleaseRequestID(reserved)
	temp.RequestFingerprint = ""
	_, err = bills.ReleaseBatchImageBalance(ctx, temp)
	require.NoError(t, err)
	var unbilled int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM reseller_usage_ledger WHERE api_key_id=$1 AND request_id IN ($2,$3)", uid, service.BatchImageHoldRequestID(reserved), temp.RequestID).Scan(&unbilled))
	require.Zero(t, unbilled)
	check("23.50000000/66.00000000/16.00000000")
	hold := &service.BatchImageBalanceHoldCommand{UserID: uid, APIKeyID: uid, BatchID: tag, RequestID: service.BatchImageHoldRequestID(tag), HoldAmount: 5}
	_, err = bills.ReserveBatchImageBalance(ctx, hold)
	require.NoError(t, err)
	check("23.50000000/61.00000000/16.00000000")
	capture := &service.BatchImageBalanceHoldCommand{UserID: uid, APIKeyID: uid, BatchID: tag, RequestID: service.BatchImageCaptureRequestID(tag), HoldAmount: 5, ActualAmount: 3, ResellerUsage: &service.ResellerUsage{GroupID: &gid, BaseRate: 1.5, Images: 1}}
	_, err = bills.CaptureBatchImageBalance(ctx, capture)
	require.NoError(t, err)
	check("23.50000000/63.00000000/13.00000000")
	yesterday := time.Now().In(time.FixedZone("北京时间", 8*3600)).AddDate(0, 0, -1).Format(time.DateOnly)
	require.NoError(t, json.Unmarshal(change(a, "preview", service.ResellerChange{Cutoff: yesterday}), &preview))
	require.Equal(t, "3.5", preview.Amount)
	ok.Store(0)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, e := s.Change(ctx, a, "settle", fmt.Sprintf("%s-concurrent-%d", tag, i), service.ResellerChange{SettlementID: preview.ID})
			if e == nil {
				ok.Add(1)
			}
		}(i)
	}
	wg.Wait()
	require.Equal(t, int32(1), ok.Load())
	check("27.00000000/63.00000000/13.00000000")
	require.NoError(t, json.Unmarshal(change(a, "preview", service.ResellerChange{}), &preview))
	require.Equal(t, "1", preview.Amount)
	change(a, "settle", service.ResellerChange{SettlementID: preview.ID})
	check("28.00000000/63.00000000/13.00000000")
	change(a, "unbind", service.ResellerChange{Targets: []service.ResellerTarget{{UserID: member, BindingID: binding, Remaining: "13"}}})
	usage, e = s.Report(ctx, b, "usage", service.ResellerFilter{})
	require.NoError(t, e)
	require.Contains(t, string(usage), `"total" : 0`)
	_, err = s.Change(ctx, b, "balance", tag+"after", money)
	require.Error(t, err)
	next := service.ResellerAccess{ActorID: admin, Admin: true, ResellerID: other}
	change(next, "configure", conf)
	change(a, "bind", service.ResellerChange{Targets: []service.ResellerTarget{{UserID: member}}})
	require.NoError(t, db.QueryRow("SELECT id FROM reseller_bindings WHERE user_id=$1 AND ended_at IS NULL", member).Scan(&binding))
	change(next, "transfer", service.ResellerChange{Targets: []service.ResellerTarget{{UserID: member, BindingID: binding, Remaining: "0"}}})
	require.NoError(t, db.QueryRow("SELECT id FROM reseller_bindings WHERE user_id=$1 AND ended_at IS NULL", member).Scan(&binding))
	money.BindingID = binding
	money.Amount = "-1"
	_, err = s.Change(ctx, c, "balance", tag+"recover", money)
	require.Error(t, err)
	cmd.RequestID = tag + "-overdraft"
	cmd.BalanceCost = 100
	cmd.RequestFingerprint = ""
	result, err = bills.Apply(ctx, cmd)
	require.NoError(t, err)
	require.True(t, result.BalanceOverdrafted)
	check("0.00000000/-37.00000000/0.00000000")
	require.NoError(t, json.Unmarshal(change(next, "preview", service.ResellerChange{}), &preview))
	require.Equal(t, "16.66666667", preview.Amount)
	change(a, "allocate", service.ResellerChange{Amount: "-28"})
	exec("UPDATE users SET role='user' WHERE id=$1", agent)
	_, err = s.Report(ctx, b, "overview", service.ResellerFilter{})
	require.Error(t, err)

	t.Run("转绑后并发扣费与分组日报对账", func(t *testing.T) {
		change(next, "settle", service.ResellerChange{SettlementID: preview.ID})
		// 用户自行补款不恢复原绑定的回收额度，也不重复分成。
		exec("UPDATE users SET balance=balance+50 WHERE id=$1", member)
		check("16.66666667/13.00000000/0.00000000")
		var standard, subGroup, subscription int64
		require.NoError(t, db.QueryRow("INSERT INTO groups(name,rate_multiplier,is_exclusive) VALUES($1,2,true) RETURNING id", tag+"-standard").Scan(&standard))
		exec("INSERT INTO user_allowed_groups(user_id,group_id) VALUES($1,$2)", member, standard)
		require.NoError(t, db.QueryRow("INSERT INTO groups(name,subscription_type,is_exclusive) VALUES($1,'subscription',true) RETURNING id", tag+"-sub").Scan(&subGroup))
		require.NoError(t, db.QueryRow("INSERT INTO user_subscriptions(user_id,group_id,starts_at,expires_at) VALUES($1,$2,now(),now()+interval '1 day') RETURNING id", member, subGroup).Scan(&subscription))
		sub := &service.UsageBillingCommand{UserID: member, APIKeyID: member, RequestID: tag + "-sub",
			SubscriptionID: &subscription, BillingType: service.BillingTypeSubscription, SubscriptionCost: 9, InputTokens: 37,
			ResellerUsage: &service.ResellerUsage{GroupID: &subGroup, BaseRate: 2}}
		_, e := bills.Apply(ctx, sub)
		require.NoError(t, e)

		// 两组各 64 笔，分别使用独立成本 1 和跟随全局成本 0.1。限制连接数以模拟应用连接池。
		change(service.ResellerAccess{ActorID: admin, Admin: true}, "global-costs", service.ResellerChange{
			Costs: map[int64]string{standard: "0.1"}, PreviousCosts: map[int64]string{standard: ""},
		})
		conf.GlobalGroups = []int64{standard}
		change(next, "configure", conf)
		db.SetMaxOpenConns(20)
		const count = 128
		var group sync.WaitGroup
		var applied atomic.Int32
		for i := 0; i < count; i++ {
			group.Add(1)
			go func(i int) {
				defer group.Done()
				charge := &service.UsageBillingCommand{UserID: member, APIKeyID: member, RequestID: fmt.Sprintf("%s-load-%d", tag, i),
					BalanceCost: 0.03, ResellerUsage: &service.ResellerUsage{GroupID: &gid, BaseRate: 1.5}}
				if i%2 == 1 {
					charge.BalanceCost = 0.04
					charge.ResellerUsage = &service.ResellerUsage{GroupID: &standard, BaseRate: 2}
				}
				r, err := bills.Apply(ctx, charge)
				if err != nil {
					t.Errorf("第 %d 笔扣费失败 %v", i, err)
				} else if r.Applied {
					applied.Add(1)
				}
			}(i)
		}
		group.Wait()
		require.Equal(t, int32(count), applied.Load())
		check("16.66666667/8.52000000/0.00000000")
		require.NoError(t, json.Unmarshal(change(next, "preview", service.ResellerChange{}), &preview))
		require.Equal(t, "1.536", preview.Amount)
		_, e = s.Rollup(ctx)
		require.NoError(t, e)
		var matches bool
		require.NoError(t, db.QueryRow(`SELECT
			sum(requests) = 130 AND sum(amount) = 104.48 AND sum(tokens) = 37 AND sum(quota) = 9
			AND sum(earning) FILTER (WHERE group_id=$2) = 1.216
			AND sum(earning) FILTER (WHERE group_id=$3) = 0
			AND round(sum(earning),8) = 18.20266667
			FROM reseller_daily_stats WHERE binding_id=$1`, binding, standard, subGroup).Scan(&matches))
		require.True(t, matches)
		change(next, "settle", service.ResellerChange{SettlementID: preview.ID})
		check("18.20266667/8.52000000/0.00000000")
	})
}
