package service

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/lib/pq"
)

func ProvideResellerService(db *sql.DB, cfg *config.Config, auth *APIKeyService, billing *BillingCacheService, gateway *GatewayService, openAI *OpenAIGatewayService) *ResellerService {
	s := NewResellerService(db, billing)
	s.auth = auth
	s.resolvers = []*userGroupRateResolver{gateway.userGroupRateResolver, openAI.userGroupRateResolver}
	s.Start(cfg.Database.DSNWithTimezone(cfg.Timezone))
	return s
}

func NewResellerService(db *sql.DB, billing *BillingCacheService) *ResellerService {
	return &ResellerService{db: db, billing: billing, settlementWake: make(chan struct{}, 1)}
}

func (s *ResellerService) Start(dsn string) {
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.wg.Add(3)
	go s.settlementWorker(ctx)
	go func() {
		defer s.wg.Done()
		listener := pq.NewListener(dsn, time.Second, 30*time.Second, nil)
		defer func() { _ = listener.Close() }()
		if err := listener.Listen("reseller_rates_changed"); err != nil {
			slog.Error("代理倍率监听失败", "error", err)
			return
		}
		for {
			select {
			case <-ctx.Done():
				return
			case _, ok := <-listener.Notify:
				if !ok {
					return
				}
				// 断线重连也会收到通知，淘汰断线期间遗留的本地缓存。
				for _, r := range s.resolvers {
					r.invalidateRates()
				}
			}
		}
	}()
	go func() {
		defer s.wg.Done()
		timer := time.NewTimer(0)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				next := 5 * time.Second
				release, ok := trySharedBackgroundJob(ctx, "reseller-daily")
				if ok {
					run, stop := context.WithTimeout(ctx, 10*time.Second)
					n, err := s.Rollup(run)
					stop()
					release()
					if err != nil && ctx.Err() == nil {
						slog.Error("代理日报汇总失败", "error", err)
					}
					if n > 0 {
						next = 100 * time.Millisecond
					}
				}
				timer.Reset(next)
			}
		}
	}()
}
func (s *ResellerService) Stop() {
	if s != nil && s.cancel != nil {
		s.cancel()
		s.wg.Wait()
	}
}

// 多实例按行认领，标记和汇总原子提交。报表将待处理流水与已汇总记录拼接，避免定时任务延迟。
func (s *ResellerService) Rollup(ctx context.Context) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	// 先取得共享锁，再创建汇总语句的快照，避免重建时删掉刚认领的增量。
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock_shared(254,2)"); err != nil {
		return 0, err
	}
	result, err := tx.ExecContext(ctx, `WITH picked AS (
        SELECT id FROM reseller_usage_ledger WHERE NOT summarized ORDER BY id LIMIT 2000 FOR UPDATE SKIP LOCKED
    ), batch AS (
        UPDATE reseller_usage_ledger l SET summarized=true FROM picked WHERE l.id=picked.id RETURNING l.*
    )
    INSERT INTO reseller_daily_stats AS d
    SELECT reseller_id,binding_id,user_id,day,group_id,max(group_name),base_rate,cost,share,
        count(*),sum(input_tokens+output_tokens+cache_read+cache_write),sum(images),sum(videos),sum(amount),sum(quota),sum(profit),sum(earning)
    FROM batch GROUP BY reseller_id,day,binding_id,group_id,base_rate,cost,share,user_id
    ORDER BY reseller_id,day,binding_id,group_id,base_rate,cost,share
    ON CONFLICT(reseller_id,day,binding_id,group_id,base_rate,cost,share)
    DO UPDATE SET requests=d.requests+excluded.requests,tokens=d.tokens+excluded.tokens,
       images=d.images+excluded.images,videos=d.videos+excluded.videos,amount=d.amount+excluded.amount,
       quota=d.quota+excluded.quota,profit=d.profit+excluded.profit,earning=d.earning+excluded.earning`)
	if err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// RebuildDaily 用于按代理从原始流水重建汇总，不影响结算单。
func (s *ResellerService) RebuildDaily(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(254,2)"); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE reseller_usage_ledger SET summarized=false WHERE reseller_id=$1", id); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM reseller_daily_stats WHERE reseller_id=$1", id); err != nil {
		return err
	}
	return tx.Commit()
}
