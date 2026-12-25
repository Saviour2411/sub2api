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

	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestResellerAsyncSettlement(t *testing.T) {
	dsn := os.Getenv("RESELLER_TEST_DB")
	if dsn == "" {
		t.Skip("需要独立 PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, repository.ApplyMigrations(ctx, db))

	tag := fmt.Sprint(time.Now().UnixNano())
	newUser := func(role, name string) int64 {
		var id int64
		require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO users(email,password_hash,role,balance)
			VALUES($1,'x',$2,50) RETURNING id`, tag+name+"@example.invalid", role).Scan(&id))
		return id
	}
	a := service.ResellerAccess{Admin: true, ActorID: newUser("admin", "admin"), ResellerID: newUser("reseller", "agent")}
	member := newUser("user", "member")
	var binding int64
	require.NoError(t, db.QueryRowContext(ctx, "INSERT INTO reseller_bindings(reseller_id,user_id,remaining) VALUES($1,$2,5) RETURNING id", a.ResellerID, member).Scan(&binding))
	// 专门验证结算明细与快照，避免两万条模拟消费挤占同库日报测试的增量批次。
	seed := func(start, end int) {
		_, e := db.ExecContext(ctx, `INSERT INTO reseller_usage_ledger(reseller_id,binding_id,user_id,api_key_id,request_id,
			group_id,group_name,model,input_tokens,output_tokens,cache_read,cache_write,images,videos,video_seconds,
			subscription,quota,amount,base_rate,cost,share,profit,earning,overdraft,below_cost,booked_at,day,summarized)
			SELECT $1,$2,$3,$3,'async-'||i,1,'test','test',1,0,0,0,0,0,0,false,0,0.02,2,1,100,0.01,0.01,false,false,now(),current_date,true
			FROM generate_series($4::int,$5::int) i`, a.ResellerID, binding, member, start, end)
		require.NoError(t, e)
	}
	seed(1, 20001)
	type task struct {
		Operation int64 `json:"operation_id"`
		Status    string
		ID        int64
		Amount    string
		Message   string
	}
	s := service.NewResellerService(db, nil)
	submit := func(action, key string, in service.ResellerChange) task {
		t.Helper()
		in.Async = true
		req, disconnect := context.WithTimeout(ctx, 2*time.Second)
		defer disconnect()
		data, e := s.Change(req, a, action, tag+key, in)
		require.NoError(t, e)
		var out task
		require.NoError(t, json.Unmarshal(data, &out))
		return out
	}
	status := func(id int64) task {
		t.Helper()
		data, e := s.Report(ctx, a, "settlement-status", service.ResellerFilter{OperationID: id})
		require.NoError(t, e)
		var out task
		require.NoError(t, json.Unmarshal(data, &out))
		return out
	}
	wait := func(job task, want string) task {
		t.Helper()
		require.Equal(t, "pending", job.Status)
		require.Eventually(t, func() bool {
			data, e := s.Report(ctx, a, "settlement-status", service.ResellerFilter{OperationID: job.Operation})
			var out task
			return e == nil && json.Unmarshal(data, &out) == nil && out.Status != "pending"
		}, 10*time.Second, 30*time.Millisecond)
		out := status(job.Operation)
		require.Equal(t, want, out.Status, out.Message)
		return out
	}

	// 请求结束后由另一实例认领。仅提交人能查询自己的任务。
	p := submit("member-preview", "-member", service.ResellerChange{UserID: member, BindingID: binding})
	for _, denied := range []service.ResellerAccess{
		{ActorID: a.ResellerID, ResellerID: a.ResellerID},
		{Admin: true, ActorID: newUser("admin", "other"), ResellerID: a.ResellerID},
		{Admin: true, ActorID: a.ActorID, ResellerID: newUser("reseller", "other-agent")},
	} {
		_, err = s.Report(ctx, denied, "settlement-status", service.ResellerFilter{OperationID: p.Operation})
		require.Error(t, err)
	}
	worker := service.NewResellerService(db, nil)
	worker.Start(dsn)
	defer worker.Stop()
	s = worker
	preview := wait(p, "succeeded")
	require.Equal(t, "200.01", preview.Amount)
	whole := wait(submit("preview", "-whole", service.ResellerChange{}), "succeeded")
	seed(20002, 20002) // 两次预览之后的流水不能混入任何一张单。

	// 故意挡住第二批明细的外键检查。第一批必须不可见，管理员、代理和成员的余额更新均不应排队。
	block, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = block.Rollback() }()
	var pid int
	require.NoError(t, block.QueryRowContext(ctx, `SELECT pg_backend_pid() FROM reseller_usage_ledger
		WHERE binding_id=$1 AND request_id='async-20001' FOR UPDATE`, binding).Scan(&pid))
	waitBlocked := func() {
		t.Helper()
		require.Eventually(t, func() bool {
			var blocked bool
			err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE
				datname=current_database() AND query LIKE '%INSERT INTO reseller_settlement_items%' AND $1=ANY(pg_blocking_pids(pid)))`, pid).Scan(&blocked)
			return err == nil && blocked
		}, 10*time.Second, 30*time.Millisecond)
	}
	checkEmpty := func() {
		t.Helper()
		var empty bool
		require.NoError(t, db.QueryRowContext(ctx, `SELECT available=0 AND paid=0 AND revision=0
			AND NOT EXISTS(SELECT 1 FROM reseller_settlement_items WHERE settlement_id=$2)
			AND NOT EXISTS(SELECT 1 FROM reseller_balance_ledger WHERE reseller_id=$1)
			FROM reseller_profiles WHERE reseller_id=$1`, a.ResellerID, preview.ID).Scan(&empty))
		require.True(t, empty)
	}
	in := service.ResellerChange{SettlementID: preview.ID}
	job := submit("member-settle", "-confirm", in)
	waitBlocked()
	checkEmpty()
	require.Equal(t, job.Operation, status(0).Operation)
	require.Equal(t, job, submit("member-settle", "-confirm", in))
	_, err = s.Change(ctx, a, "settle", tag+"-busy", service.ResellerChange{SettlementID: whole.ID, Async: true})
	require.Error(t, err)
	update, stop := context.WithTimeout(ctx, 2*time.Second)
	_, err = db.ExecContext(update, `UPDATE users SET balance=balance-1 WHERE id IN ($1,$2,$3)`, a.ActorID, a.ResellerID, member)
	stop()
	require.NoError(t, err)
	worker.Stop()
	require.Equal(t, "pending", status(job.Operation).Status)
	checkEmpty()

	// 重启后重新认领。写入期间解绑必须取消全部明细和入账，并把失败保存在原幂等键上。
	s = service.NewResellerService(db, nil)
	s.Start(dsn)
	defer s.Stop()
	waitBlocked()
	_, err = db.ExecContext(ctx, "UPDATE reseller_bindings SET ended_at=now() WHERE id=$1", binding)
	require.NoError(t, err)
	require.NoError(t, block.Rollback())
	failed := wait(job, "failed")
	require.Contains(t, failed.Message, "绑定")
	require.Equal(t, failed, submit("member-settle", "-confirm", in))
	checkEmpty()

	// 同版本的整体预览仍可确认。重复查询或重放不增加一笔资金流水。
	in = service.ResellerChange{SettlementID: whole.ID}
	success := wait(submit("settle", "-final", in), "succeeded")
	require.Equal(t, success, submit("settle", "-final", in))
	require.Zero(t, status(0).Operation)
	var valid bool
	require.NoError(t, db.QueryRowContext(ctx, `SELECT p.available=200.01 AND p.paid=200.01 AND p.revision=1
		AND (SELECT count(*) FROM reseller_balance_ledger WHERE reseller_id=$1 AND kind='settlement')=1
		AND (SELECT count(*) FROM reseller_settlement_items WHERE settlement_id=$2)=20001
		AND NOT EXISTS(SELECT 1 FROM reseller_settlement_items i JOIN reseller_usage_ledger l ON l.id=i.usage_id
			WHERE i.settlement_id=$2 AND l.request_id='async-20002')
		FROM reseller_profiles p WHERE p.reseller_id=$1`, a.ResellerID, whole.ID).Scan(&valid))
	require.True(t, valid)
	audit, err := s.Report(ctx, a, "audit", service.ResellerFilter{})
	require.NoError(t, err)
	var report struct{ Items []task }
	require.NoError(t, json.Unmarshal(audit, &report))
	require.GreaterOrEqual(t, len(report.Items), 2)
	require.Equal(t, "succeeded", report.Items[0].Status)
	require.Equal(t, "failed", report.Items[1].Status)
}
