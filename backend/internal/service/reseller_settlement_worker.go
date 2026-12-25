package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/lifecycle"
)

const pendingSettlement = `action IN ('preview','member-preview','settle','member-settle') AND result->>'status'='pending'`

func queueResellerSettlement(ctx context.Context, tx *sql.Tx, a ResellerAccess, action string, in ResellerChange, result map[string]any) error {
	// 同一代理只在登记任务时短暂串行。普通消费写流水的外键检查仍可并行。
	var id int64
	if err := tx.QueryRowContext(ctx, "SELECT reseller_id FROM reseller_profiles WHERE reseller_id=$1 FOR NO KEY UPDATE", a.ResellerID).Scan(&id); err != nil {
		return err
	}
	var busy bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM reseller_audit_logs WHERE reseller_id=$1 AND "+pendingSettlement+")", a.ResellerID).Scan(&busy); err != nil {
		return err
	}
	if busy {
		return infraerrors.Conflict("RESELLER_SETTLING", "该代理已有结算任务在处理，请稍后查看结算记录")
	}
	result["status"] = "pending"
	if action == "settle" || action == "member-settle" {
		result["settlement_id"] = in.SettlementID
	}
	return nil
}

// 唤醒只用于降低等待时间。待处理记录保存在数据库中，跨实例或重启后按原幂等键恢复。
func (s *ResellerService) settlementWorker(ctx context.Context) {
	defer s.wg.Done()
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-s.settlementWake:
		}
		next := 15 * time.Second
		if done, ok := lifecycle.Process.BeginBackground(); ok {
			found, err := s.processSettlement(ctx)
			done()
			if err != nil && ctx.Err() == nil {
				slog.Error("处理代理结算任务失败", "error", err)
			} else if found {
				next = 0
			}
		}
		timer.Reset(next)
	}
}

// 只锁本任务的审计行。进程中断时整个事务回滚，其他实例可重新认领；业务失败则回滚至保存点并记录失败。
func (s *ResellerService) processSettlement(ctx context.Context) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var op int64
	var action string
	var payload []byte
	a := ResellerAccess{Admin: true}
	err = tx.QueryRowContext(ctx, `SELECT id,actor_id,reseller_id,action,payload FROM reseller_audit_logs
		WHERE `+pendingSettlement+` ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&op, &a.ActorID, &a.ResellerID, &action, &payload)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, "SET LOCAL statement_timeout = '5min'; SAVEPOINT settlement"); err != nil {
		return false, err
	}
	var in ResellerChange
	var result map[string]any
	if err = json.Unmarshal(payload, &in); err == nil {
		_, err = a.checkChange(ctx, tx, false)
	}
	if err == nil {
		result, err = runResellerSettlement(ctx, tx, a, action, in, op)
	}
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		message := "结算处理失败，请重新预览"
		if infraerrors.Code(err) < 500 {
			message = infraerrors.Message(err)
		} else {
			slog.Error("代理结算执行失败", "operation_id", op, "error", err)
		}
		if _, err = tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT settlement"); err != nil {
			return false, err
		}
		result = map[string]any{"status": "failed", "message": message}
	} else {
		result["status"] = "succeeded"
	}
	result["operation_id"] = op
	if _, err = saveResellerResult(ctx, tx, op, result); err != nil {
		return false, err
	}
	return true, tx.Commit()
}
