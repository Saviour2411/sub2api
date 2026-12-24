package repository

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUsageLogBacklogFlush(t *testing.T) {
	for _, tc := range []struct {
		name          string
		backlog, join bool
		wait          time.Duration
	}{
		{"普通任务保留批量窗口", false, false, usageLogBestEffortBatchWindow},
		{"积压任务直接写入", true, false, 0},
		{"积压任务唤醒正在等待的批次", true, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				db, mock := newSQLMock(t)
				repo := &usageLogRepository{db: db}
				repo.ensureBestEffortBatcher()
				defer close(repo.bestEffortBatchCh)

				const dbTime = 2 * time.Millisecond
				mock.ExpectExec("INSERT INTO usage_logs").WillDelayFor(dbTime).WillReturnResult(sqlmock.NewResult(1, 1))
				other := make(chan error, 1)
				if tc.join {
					go func() {
						other <- repo.CreateBestEffort(t.Context(), &service.UsageLog{UserID: 2, APIKeyID: 2, RequestID: "b"})
					}()
					synctest.Wait()
				}
				ctx := context.WithValue(t.Context(), ctxkey.UsageRecordBacklog, tc.backlog)
				before := time.Now()
				require.NoError(t, repo.CreateBestEffort(ctx, &service.UsageLog{UserID: 1, APIKeyID: 1, RequestID: "a"}))
				if tc.join {
					require.NoError(t, <-other)
				}
				require.NoError(t, mock.ExpectationsWereMet())
				require.Equal(t, tc.wait+dbTime, time.Since(before), "必须等待数据库确认")
			})
		})
	}
}

func TestUsageLogBacklogFlushBatchesReadyRequests(t *testing.T) {
	db, mock := newSQLMock(t)
	const n = usageLogBestEffortBatchMaxSize + 1
	repo := &usageLogRepository{bestEffortBatchCh: make(chan usageLogBestEffortRequest, n)}
	results := make(chan error, n)
	// 同一请求的重试在批内去重。超过单批上限的最后一笔仍须单独写入并返回结果。
	prepared := prepareUsageLogInsert(&service.UsageLog{UserID: 1, APIKeyID: 1, RequestID: "retry"})
	for range n {
		repo.bestEffortBatchCh <- usageLogBestEffortRequest{
			prepared: prepared, apiKeyID: 1, resultCh: results, flushNow: true,
		}
	}
	close(repo.bestEffortBatchCh)
	for range 2 {
		mock.ExpectExec("INSERT INTO usage_logs").WillReturnResult(sqlmock.NewResult(1, 1))
	}
	repo.runBestEffortBatcher(db)
	require.NoError(t, mock.ExpectationsWereMet())
	require.Len(t, results, n)
	for range n {
		require.NoError(t, <-results)
	}
}
