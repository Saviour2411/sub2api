//go:build integration

package repository

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUsageSecondRangeDatabaseConsistency(t *testing.T) {
	for _, granularity := range []string{"hour", "day"} {
		t.Run(granularity, func(t *testing.T) {
			tx := testEntTx(t)
			client := tx.Client()
			repo := newUsageLogRepositoryWithSQL(client, tx)
			ctx := context.Background()
			user := mustCreateUser(t, client, &service.User{Email: fmt.Sprintf("seconds-%s@example.test", granularity)})
			key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, Key: "sk-seconds-" + granularity, Name: "秒级范围测试"})
			account := mustCreateAccount(t, client, &service.Account{Name: "秒级范围测试"})
			start := time.Date(2024, 1, 1, 10, 15, 20, 0, time.UTC)
			end := time.Date(2024, 1, 1, 12, 30, 40, 0, time.UTC)
			if granularity == "day" {
				end = end.AddDate(0, 0, 2)
			}
			lower, upper := usageTrendAggregateBounds(start, end, end.AddDate(0, 0, 1), granularity, time.UTC)
			for i, createdAt := range []time.Time{start.Add(-time.Microsecond), start, start.Add(time.Microsecond), lower, upper, end.Add(-time.Microsecond), end, end.Add(time.Microsecond)} {
				_, err := repo.Create(ctx, &service.UsageLog{
					UserID: user.ID, APIKeyID: key.ID, AccountID: account.ID, RequestID: fmt.Sprintf("seconds-%s-%d", granularity, i),
					Model: "test-model", InputTokens: 10, OutputTokens: 20, TotalCost: 0.1, ActualCost: 0.08, CreatedAt: createdAt,
				})
				require.NoError(t, err)
			}
			filters := UsageLogFilters{StartTime: &start, EndTime: &end, SkipTotal: true}
			count, err := repo.CountWithFilters(ctx, filters)
			require.NoError(t, err)
			require.Equal(t, int64(5), count)
			stats, err := repo.GetStatsWithFilters(ctx, filters)
			require.NoError(t, err)
			require.Equal(t, count, stats.TotalRequests)
			params := pagination.PaginationParams{Page: 1, PageSize: 2, SortBy: "created_at", SortOrder: "desc"}
			logs, page, err := repo.ListWithFilters(ctx, params, filters)
			require.NoError(t, err)
			require.Len(t, logs, 2)
			require.True(t, page.HasMore)
			require.False(t, page.TotalExact)
			require.True(t, logs[0].CreatedAt.Equal(end.Add(-time.Microsecond)))
			params.Page = 3
			logs, page, err = repo.ListWithFilters(ctx, params, filters)
			require.NoError(t, err)
			require.Len(t, logs, 1)
			require.True(t, logs[0].CreatedAt.Equal(start))
			require.True(t, page.TotalExact)
			require.False(t, page.HasMore)
			require.Equal(t, count, page.Total)
			params.Page = 1000
			logs, page, err = repo.ListWithFilters(ctx, params, filters)
			require.NoError(t, err)
			require.Empty(t, logs)
			require.False(t, page.TotalExact)
			require.Zero(t, page.Total)

			agg := newDashboardAggregationRepositoryWithSQL(tx)
			require.NoError(t, agg.AggregateRange(ctx, start.AddDate(0, 0, -1), end.AddDate(0, 0, 1)))
			points, err := repo.GetUsageTrendWithUsageFilters(ctx, start, end, granularity, filters)
			require.NoError(t, err)
			var requests, tokens int64
			for _, point := range points {
				requests += point.Requests
				tokens += point.TotalTokens
			}
			require.Equal(t, count, requests, "完整汇总与首尾明细不能重叠或遗漏")
			require.Equal(t, int64(150), tokens)
		})
	}
}
