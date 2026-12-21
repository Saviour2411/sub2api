//go:build integration

package resellertest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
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

type memberSettlementRow struct {
	UserID     int64   `json:"user_id"`
	BindingID  int64   `json:"binding_id"`
	Earning    float64 `json:"earning"`
	Paid       float64 `json:"paid"`
	Pending    float64 `json:"pending"`
	HasPending bool    `json:"has_pending"`
}

func TestResellerMemberSettlementAndCurrentBindingScope(t *testing.T) {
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
	var admin, agent, member, otherMember, groupID int64
	for _, row := range []struct {
		id     *int64
		role   string
		suffix string
	}{{&admin, "admin", "admin"}, {&agent, "reseller", "agent"}, {&member, "user", "member"}, {&otherMember, "user", "other"}} {
		require.NoError(t, db.QueryRow(`INSERT INTO users(email,password_hash,role,balance)
            VALUES($1,'x',$2,50) RETURNING id`, tag+"-"+row.suffix+"@example.invalid", row.role).Scan(row.id))
	}
	require.NoError(t, db.QueryRow(`INSERT INTO groups(name,rate_multiplier,is_exclusive) VALUES($1,2,true) RETURNING id`, tag).Scan(&groupID))
	for _, userID := range []int64{member, otherMember} {
		_, err = db.Exec("INSERT INTO user_allowed_groups(user_id,group_id) VALUES($1,$2)", userID, groupID)
		require.NoError(t, err)
	}
	adminAccess := service.ResellerAccess{ActorID: admin, ResellerID: agent, Admin: true}
	agentAccess := service.ResellerAccess{ActorID: agent, ResellerID: agent}
	key := atomic.Uint64{}
	change := func(scope service.ResellerAccess, action string, input service.ResellerChange) json.RawMessage {
		data, e := s.Change(ctx, scope, action, tag+"-"+action+"-"+strconv.FormatUint(key.Add(1), 10), input)
		require.NoError(t, e, action)
		return data
	}
	change(adminAccess, "configure", service.ResellerChange{Share: "100", Costs: map[int64]string{groupID: "1"}})
	change(adminAccess, "bind", service.ResellerChange{Targets: []service.ResellerTarget{{UserID: member}, {UserID: otherMember}}})
	var binding, otherBinding int64
	require.NoError(t, db.QueryRow("SELECT id FROM reseller_bindings WHERE user_id=$1 AND ended_at IS NULL", member).Scan(&binding))
	require.NoError(t, db.QueryRow("SELECT id FROM reseller_bindings WHERE user_id=$1 AND ended_at IS NULL", otherMember).Scan(&otherBinding))
	bills := repository.NewUsageBillingRepository(nil, db)
	bill := func(userID int64, suffix string, amount float64) {
		t.Helper()
		_, e := bills.Apply(ctx, &service.UsageBillingCommand{
			UserID: userID, APIKeyID: userID, RequestID: tag + "-" + suffix, BalanceCost: amount,
			ResellerUsage: &service.ResellerUsage{GroupID: &groupID, BaseRate: 2, Model: "public"},
		})
		require.NoError(t, e)
	}
	bill(member, "member-base", 2)
	bill(member, "member-precision", 0.00000002)
	bill(otherMember, "other-base", 2)

	reportMember := func(userID int64) memberSettlementRow {
		t.Helper()
		data, e := s.Report(ctx, agentAccess, "members", service.ResellerFilter{UserID: userID, Page: 1, Size: 20})
		require.NoError(t, e)
		var result struct {
			Items []memberSettlementRow `json:"items"`
			Total int                   `json:"total"`
		}
		require.NoError(t, json.Unmarshal(data, &result))
		require.Equal(t, 1, result.Total)
		require.Len(t, result.Items, 1)
		return result.Items[0]
	}
	require.Equal(t, member, reportMember(member).UserID)
	row := reportMember(member)
	require.InDelta(t, 1.00000001, row.Earning, 0.000000000001)
	require.Zero(t, row.Paid)
	require.InDelta(t, 1.00000001, row.Pending, 0.000000000001)
	require.True(t, row.HasPending)
	_, err = s.Change(ctx, agentAccess, "member-preview", tag+"-agent-denied", service.ResellerChange{UserID: member, BindingID: binding})
	require.Error(t, err)

	var one, whole struct {
		ID     int64  `json:"id"`
		Amount string `json:"amount"`
	}
	require.NoError(t, json.Unmarshal(change(adminAccess, "member-preview", service.ResellerChange{
		UserID: member, BindingID: binding,
	}), &one))
	require.Equal(t, "1.00000001", one.Amount)
	require.NoError(t, json.Unmarshal(change(adminAccess, "preview", service.ResellerChange{}), &whole))
	var successes atomic.Int32
	var wg sync.WaitGroup
	for _, candidate := range []struct {
		action string
		id     int64
	}{{"member-settle", one.ID}, {"settle", whole.ID}} {
		wg.Add(1)
		go func(action string, id int64) {
			defer wg.Done()
			_, e := s.Change(ctx, adminAccess, action, tag+"-race-"+action, service.ResellerChange{SettlementID: id})
			if e == nil {
				successes.Add(1)
			}
		}(candidate.action, candidate.id)
	}
	wg.Wait()
	require.EqualValues(t, 1, successes.Load())
	if row := reportMember(member); row.HasPending || row.Paid < 1 {
		require.NoError(t, json.Unmarshal(change(adminAccess, "preview", service.ResellerChange{}), &whole))
		change(adminAccess, "settle", service.ResellerChange{SettlementID: whole.ID})
	}
	if row := reportMember(otherMember); row.HasPending {
		require.NoError(t, json.Unmarshal(change(adminAccess, "preview", service.ResellerChange{}), &whole))
		change(adminAccess, "settle", service.ResellerChange{SettlementID: whole.ID})
	}
	row = reportMember(member)
	require.False(t, row.HasPending)
	require.InDelta(t, row.Earning, row.Paid, 0.000000000001)
	row = reportMember(otherMember)
	require.False(t, row.HasPending)
	require.InDelta(t, row.Earning, row.Paid, 0.000000000001)

	// 两位成员各产生半个最小入账单位，分别结清后的总入账必须和整单预览相同。
	bill(member, "tiny-first", 0.00000001)
	bill(otherMember, "tiny-second", 0.00000001)
	require.NoError(t, json.Unmarshal(change(adminAccess, "preview", service.ResellerChange{}), &whole))
	require.Equal(t, "0.00000001", whole.Amount)
	for _, part := range []struct {
		userID, bindingID int64
		amount            string
	}{{member, binding, whole.Amount}, {otherMember, otherBinding, "0"}} {
		require.NoError(t, json.Unmarshal(change(adminAccess, "member-preview", service.ResellerChange{
			UserID: part.userID, BindingID: part.bindingID,
		}), &one))
		require.Equal(t, part.amount, one.Amount)
		change(adminAccess, "member-settle", service.ResellerChange{SettlementID: one.ID})
		require.False(t, reportMember(part.userID).HasPending)
	}
	_, err = s.Change(ctx, adminAccess, "settle", tag+"-stale-whole", service.ResellerChange{SettlementID: whole.ID})
	require.Error(t, err)

	change(adminAccess, "unbind", service.ResellerChange{Targets: []service.ResellerTarget{{UserID: member, BindingID: binding, Remaining: "0"}}})
	change(adminAccess, "bind", service.ResellerChange{Targets: []service.ResellerTarget{{UserID: member}}})
	var newBinding int64
	require.NoError(t, db.QueryRow("SELECT id FROM reseller_bindings WHERE user_id=$1 AND ended_at IS NULL", member).Scan(&newBinding))
	require.NotEqual(t, binding, newBinding)
	bill(member, "rebound", 2)
	row = reportMember(member)
	require.Equal(t, newBinding, row.BindingID)
	require.InDelta(t, 1, row.Earning, 0.000000000001)
	require.Zero(t, row.Paid)
	require.InDelta(t, 1, row.Pending, 0.000000000001)
	var reboundSettlement struct {
		ID int64 `json:"id"`
	}
	require.NoError(t, json.Unmarshal(change(adminAccess, "member-preview", service.ResellerChange{
		UserID: member, BindingID: newBinding,
	}), &reboundSettlement))
	change(adminAccess, "member-settle", service.ResellerChange{SettlementID: reboundSettlement.ID})
	for i, expected := range []string{"0.00000001", "0", "0.00000001"} {
		bill(member, fmt.Sprintf("tiny-%d", i), 0.00000001)
		var preview struct {
			ID     int64  `json:"id"`
			Amount string `json:"amount"`
		}
		require.NoError(t, json.Unmarshal(change(adminAccess, "member-preview", service.ResellerChange{
			UserID: member, BindingID: newBinding,
		}), &preview))
		require.Equal(t, expected, preview.Amount)
		change(adminAccess, "member-settle", service.ResellerChange{SettlementID: preview.ID})
	}
	bill(member, "tiny-stale", 0.00000001)
	var stalePreview struct {
		ID     int64  `json:"id"`
		Amount string `json:"amount"`
	}
	require.NoError(t, json.Unmarshal(change(adminAccess, "member-preview", service.ResellerChange{
		UserID: member, BindingID: newBinding,
	}), &stalePreview))
	require.Equal(t, "0", stalePreview.Amount)
	change(adminAccess, "unbind", service.ResellerChange{Targets: []service.ResellerTarget{{UserID: member, BindingID: newBinding, Remaining: "0"}}})
	_, err = s.Change(ctx, adminAccess, "member-settle", tag+"-stale-binding", service.ResellerChange{SettlementID: stalePreview.ID})
	require.Error(t, err)
	require.NoError(t, json.Unmarshal(change(adminAccess, "preview", service.ResellerChange{}), &whole))
	require.Equal(t, "0", whole.Amount)
	change(adminAccess, "settle", service.ResellerChange{SettlementID: whole.ID})
	var balanced bool
	require.NoError(t, db.QueryRow(`SELECT available=3.00000004::numeric AND paid=3.00000004::numeric
        AND settled_exact=3.00000004::numeric FROM reseller_profiles WHERE reseller_id=$1`, agent).Scan(&balanced))
	require.True(t, balanced)
}
