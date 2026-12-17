//go:build integration

package resellertest

import (
	"context"
	"database/sql"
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
	change(operator, second, "unbind", service.ResellerChange{Targets: []service.ResellerTarget{{UserID: user, BindingID: now, Remaining: "2"}}})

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
}
