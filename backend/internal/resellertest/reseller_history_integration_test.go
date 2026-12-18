//go:build integration

package resellertest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestResellerBalanceHistory(t *testing.T) {
	dsn, addr := os.Getenv("RESELLER_TEST_DB"), os.Getenv("RESELLER_TEST_REDIS")
	if dsn == "" || addr == "" {
		t.Skip("需要独立 PostgreSQL 和 Redis")
	}
	ctx := context.Background()
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, repository.ApplyMigrations(ctx, db))
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	redeems := repository.NewRedeemCodeRepository(client)
	admin := service.NewAdminService(nil, nil, nil, nil, nil, nil, redeems, nil, nil, nil, nil, nil, nil, client,
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	defer rdb.Close()
	billing := service.NewBillingCacheService(repository.NewBillingCache(rdb), nil, nil, nil, nil, nil, &config.Config{}, nil)
	defer billing.Stop()
	s := service.NewResellerService(db, billing)
	tag := fmt.Sprint(time.Now().UnixNano())
	create := func(role, name string) int64 {
		var id int64
		require.NoError(t, db.QueryRow(`INSERT INTO users(email,password_hash,role,balance)
			VALUES($1,'x',$2,5) RETURNING id`, tag+name+"@example.invalid", role).Scan(&id))
		return id
	}
	operator, first, second := create("admin", "a"), create("reseller", "b"), create("reseller", "c")
	user, other := create("user", "d"), create("user", "e")
	change := func(actor, agent int64, action string, in service.ResellerChange) {
		scope := service.ResellerAccess{Admin: actor == operator, ActorID: actor, ResellerID: agent}
		_, err := s.Change(ctx, scope, action, fmt.Sprint(time.Now().UnixNano()), in)
		require.NoError(t, err, action)
	}
	binding := func(uid int64) int64 {
		var id int64
		require.NoError(t, db.QueryRow("SELECT id FROM reseller_bindings WHERE user_id=$1 AND ended_at IS NULL", uid).Scan(&id))
		return id
	}
	exec := func(q string, args ...any) {
		_, err := db.Exec(q, args...)
		require.NoError(t, err)
	}
	for _, agent := range []int64{first, second} {
		change(operator, agent, "allocate", service.ResellerChange{Amount: "100"})
	}
	change(operator, first, "bind", service.ResellerChange{Targets: []service.ResellerTarget{{UserID: user}, {UserID: other}}})
	old := binding(user)
	change(first, first, "balance", service.ResellerChange{UserID: other, BindingID: binding(other), Amount: "9"})
	change(first, first, "balance", service.ResellerChange{UserID: user, BindingID: old, Amount: "50.00000001", Note: "首笔发放"})
	exec("INSERT INTO user_affiliate_ledger(user_id,action,amount) VALUES($1,'transfer',2)", user)
	exec("INSERT INTO redeem_codes(code,type,value,status,used_by,used_at) VALUES($1,'admin_balance',5,'used',$2,now())", tag, user)
	change(first, first, "balance", service.ResellerChange{UserID: user, BindingID: old, Amount: "-1.25", Note: "部分回收"})
	change(operator, second, "transfer", service.ResellerChange{Targets: []service.ResellerTarget{{UserID: user, BindingID: old, Remaining: "48.75000001"}}})
	now := binding(user)
	change(second, second, "balance", service.ResellerChange{UserID: user, BindingID: now, Amount: "2"})
	historyFilter := service.ResellerFilter{UserID: user, BindingID: now}
	current := service.ResellerAccess{ActorID: second, ResellerID: second}
	former := service.ResellerAccess{ActorID: first, ResellerID: first}
	// 新代理能看转绑前的余额记录，旧代理即使知道新绑定编号也没有权限。
	for _, f := range []service.ResellerFilter{historyFilter, {UserID: user, BindingID: old}} {
		_, err = s.Report(ctx, former, "balance-history", f)
		require.Error(t, err)
	}
	for _, f := range []service.ResellerFilter{{}, {UserID: other, BindingID: now}, {UserID: user, BindingID: old}} {
		_, err = s.Report(ctx, current, "balance-history", f)
		require.Error(t, err)
	}
	report, err := s.Report(ctx, current, "balance-history", historyFilter)
	require.NoError(t, err)
	var result struct {
		Items []map[string]any
	}
	require.NoError(t, json.Unmarshal(report, &result))
	require.Len(t, result.Items, 5)
	require.Equal(t, "2.00000000", result.Items[0]["amount"])
	require.Equal(t, map[string]any{
		"created_at": result.Items[1]["created_at"], "kind": "reseller_recover", "amount": "-1.25000000",
		"user_before": "55.00000001", "user_after": "53.75000001",
	}, result.Items[1])
	require.Equal(t, "50.00000001", result.Items[4]["amount"])
	for _, hidden := range []string{tag, "首笔发放", "部分回收", "reseller_id", "actor_id", "binding_id", "notes", "code"} {
		require.NotContains(t, string(report), hidden)
	}
	change(operator, second, "unbind", service.ResellerChange{Targets: []service.ResellerTarget{{UserID: user, BindingID: now, Remaining: "2"}}})
	_, err = s.Report(ctx, current, "balance-history", historyFilter)
	require.Error(t, err)

	read := func(filter string, page, size int, total int64) []service.BalanceHistoryEntry {
		h, err := admin.GetUserBalanceHistory(ctx, user, page, size, filter)
		require.NoError(t, err)
		require.Equal(t, total, h.Total)
		require.Equal(t, 5.0, h.TotalRecharged)
		require.Equal(t, "52.00000001", h.TotalResellerGranted.String())
		require.Equal(t, "1.25", h.TotalResellerRecovered.String())
		return h.Items
	}
	firstPage := read("", 1, 2, 5)
	require.Len(t, firstPage, 2)
	require.Equal(t, second, firstPage[0].Reseller.ID)
	require.Equal(t, "reseller_recover", firstPage[1].Type)
	require.Equal(t, -1.25, firstPage[1].Value)
	require.Equal(t, "部分回收", firstPage[1].Notes)
	require.Equal(t, "55.00000001", firstPage[1].Reseller.UserBefore.String())
	require.Equal(t, "53.75000001", firstPage[1].Reseller.UserAfter.String())
	middle := read("", 2, 2, 5)
	require.Len(t, middle, 2)
	require.Equal(t, "admin_balance", middle[0].Type)
	require.Equal(t, "affiliate_balance", middle[1].Type)
	require.Nil(t, middle[1].Reseller)
	last := read("", 3, 2, 5)
	require.Len(t, last, 1)
	require.Equal(t, "reseller_grant", last[0].Type)
	require.Equal(t, "50.00000001", last[0].Reseller.Delta.String())
	require.Equal(t, tag+"b@example.invalid", last[0].Reseller.Email)
	require.Equal(t, "首笔发放", last[0].Notes)
	require.Equal(t, last, read("reseller_grant", 2, 1, 2))
	require.Equal(t, firstPage[1:], read("reseller_recover", 1, 2, 1))
	require.Empty(t, read("reseller_recover", 2, 2, 1))
	require.Len(t, read("affiliate_balance", 1, 2, 1), 1)
	require.Len(t, read("admin_balance", 1, 2, 1), 1)
	require.Empty(t, read("subscription", 1, 2, 0))
	// 同时刻不同代理的流水按流水编号稳定翻页。
	exec("UPDATE reseller_balance_ledger SET created_at=now() WHERE binding_id IN ($1,$2)", old, now)
	require.Equal(t, second, read("reseller_grant", 1, 1, 2)[0].Reseller.ID)
	require.Equal(t, first, read("reseller_grant", 2, 1, 2)[0].Reseller.ID)
	noMoves, err := admin.GetUserBalanceHistory(ctx, operator, 1, 15, "")
	require.NoError(t, err)
	require.Empty(t, noMoves.Items)
	require.True(t, noMoves.TotalResellerGranted.IsZero())

	// 共享备注与绑定前的余额记录。
	{
		uid := create("user", "history")
		exec("UPDATE users SET notes='管理员填写' WHERE id=$1", uid)
		// 多人兑换仅取本人的使用记录，旧式管理员调账与明细去重，非余额权益不计入。
		exec(`WITH c AS (
			INSERT INTO redeem_codes(code,type,value,status,used_by,used_at,notes)
			SELECT $1||left(kind,5),kind,amount,'used',$2,now(),'内部说明'
			FROM (VALUES ('balance',12.00000001),('admin_balance',-5),('temporary_credit',9),('concurrency',50)) t(kind,amount)
			RETURNING id,type,value
		) INSERT INTO redeem_code_usages(redeem_code_id,user_id,type,value)
			SELECT id,$2,type,value FROM c UNION ALL SELECT id,$3::bigint,type,value FROM c`, tag, uid, other)
		exec(`WITH promo AS (INSERT INTO promo_codes(code) VALUES($1) RETURNING id)
			INSERT INTO promo_code_usages(promo_code_id,user_id,bonus_amount) SELECT id,$2,3 FROM promo`, tag, uid)
		exec(`WITH o AS (INSERT INTO payment_orders(user_id,amount,pay_amount,expires_at) VALUES($1,10,10,now()) RETURNING id)
			INSERT INTO payment_audit_logs(order_id,action,detail) SELECT id::text,'REFUND_SUCCESS','{"balanceDeducted":1.5,"reason":"内部说明"}' FROM o`, uid)
		exec(`WITH k AS (INSERT INTO api_keys(user_id,key,name) VALUES($1,$2,'测试') RETURNING id),
			a AS (INSERT INTO accounts(name,platform,type) VALUES('测试','openai','apikey') RETURNING id)
			INSERT INTO usage_logs(user_id,api_key_id,account_id,model,billing_type,actual_cost)
			SELECT $1,k.id,a.id,'内部模型',kind,cost FROM k,a,(VALUES (0,0.5),(1,2),(0,0)) t(kind,cost)`, uid, tag)
		change(operator, second, "bind", service.ResellerChange{Targets: []service.ResellerTarget{{UserID: uid}}})
		bid := binding(uid)
		members := func(scope service.ResellerAccess, search string) string {
			data, e := s.Report(ctx, scope, "members", service.ResellerFilter{Search: search, UserID: uid})
			require.NoError(t, e)
			return string(data)
		}
		require.Contains(t, members(current, "管理员"), "管理员填写")
		require.NotContains(t, members(former, ""), "管理员填写")
		value := "代理修改\n可检索"
		in := service.ResellerChange{UserID: uid, BindingID: bid, Notes: &value, PreviousNotes: "管理员填写"}
		_, e := s.Change(ctx, former, "notes", tag+"foreign", in)
		require.Error(t, e)
		change(second, second, "notes", in)
		require.Contains(t, members(current, "可检索"), "代理修改")
		require.NotContains(t, members(current, "管理员"), "代理修改")
		var saved string
		require.NoError(t, db.QueryRow("SELECT notes FROM users WHERE id=$1", uid).Scan(&saved))
		require.Equal(t, value, saved)
		in.Notes = new(string)
		_, e = s.Change(ctx, current, "notes", tag+"stale", in)
		require.ErrorContains(t, e, "备注已变更")
		in.PreviousNotes = saved
		change(second, second, "notes", in)
		require.Contains(t, members(current, ""), `"notes":""`)

		get := func(kind string, page, size int, more bool) []string {
			data, e := s.Report(ctx, current, "balance-history", service.ResellerFilter{
				UserID: uid, BindingID: bid, Kind: kind, Page: page, Size: size,
			})
			require.NoError(t, e)
			require.NotContains(t, string(data), "内部")
			require.NotContains(t, string(data), tag)
			var h struct {
				Items []struct{ Kind, Amount string }
				More  bool   `json:"has_more"`
				Total string `json:"total_recharged"`
			}
			require.NoError(t, json.Unmarshal(data, &h))
			require.Equal(t, more, h.More)
			require.Equal(t, "12.00000001", h.Total)
			var kinds []string
			for _, row := range h.Items {
				kinds = append(kinds, row.Kind+" "+row.Amount)
			}
			return kinds
		}
		firstPage := get("", 1, 3, true)
		secondPage := get("", 2, 3, false)
		require.Equal(t, get("", 1, 10, false), append(firstPage, secondPage...))
		require.ElementsMatch(t, []string{"usage -0.50000000", "refund -1.5", "promo_bonus 3.00000000", "temporary_credit 9.00000000",
			"balance 12.00000001", "admin_balance -5.00000000"}, get("", 1, 10, false))
		require.Equal(t, []string{"balance 12.00000001"}, get("balance", 1, 1, false))
		require.Len(t, get("adjustments", 1, 10, false), 5)
		require.Empty(t, get("", 3, 3, false))
		change(operator, second, "unbind", service.ResellerChange{Targets: []service.ResellerTarget{{UserID: uid, BindingID: bid, Remaining: "0"}}})
		in.Notes, in.PreviousNotes = &value, ""
		_, e = s.Change(ctx, current, "notes", tag+"unbound", in)
		require.Error(t, e)
	}
}
