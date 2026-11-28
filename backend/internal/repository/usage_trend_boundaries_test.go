package repository

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/stretchr/testify/require"
)

func TestUsageTrendAggregateBounds(t *testing.T) {
	for _, tc := range []struct {
		name, zone, granularity, start, end, now, lower, upper string
	}{
		{"小时首尾取整", "Asia/Shanghai", "hour", "2024-01-01T02:15:20Z", "2024-01-01T04:30:40Z", "2024-01-02T00:00:00Z", "2024-01-01T03:00:00Z", "2024-01-01T04:00:00Z"},
		{"当前小时查明细", "UTC", "hour", "2024-01-01T02:00:00Z", "2024-01-02T00:00:00Z", "2024-01-01T04:30:40Z", "2024-01-01T02:00:00Z", "2024-01-01T04:00:00Z"},
		{"单桶没有完整汇总", "UTC", "hour", "2024-01-01T02:15:20Z", "2024-01-01T02:30:40Z", "2024-01-02T00:00:00Z", "2024-01-01T03:00:00Z", "2024-01-01T02:00:00Z"},
		{"以服务端时区切分日期", "Asia/Shanghai", "day", "2024-01-01T05:00:00Z", "2024-01-03T05:00:00Z", "2024-01-05T00:00:00Z", "2024-01-01T16:00:00Z", "2024-01-02T16:00:00Z"},
		{"夏令时23小时整日", "America/New_York", "day", "2024-03-10T05:00:00Z", "2024-03-11T04:00:00Z", "2024-03-12T00:00:00Z", "2024-03-10T05:00:00Z", "2024-03-11T04:00:00Z"},
		{"夏令时25小时整日", "America/New_York", "day", "2024-11-03T04:00:00Z", "2024-11-04T05:00:00Z", "2024-11-05T00:00:00Z", "2024-11-03T04:00:00Z", "2024-11-04T05:00:00Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loc, err := time.LoadLocation(tc.zone)
			require.NoError(t, err)
			parse := func(value string) time.Time { v, e := time.Parse(time.RFC3339, value); require.NoError(t, e); return v }
			lower, upper := usageTrendAggregateBounds(parse(tc.start), parse(tc.end), parse(tc.now), tc.granularity, loc)
			require.Equal(t, tc.lower, lower.UTC().Format(time.RFC3339))
			require.Equal(t, tc.upper, upper.UTC().Format(time.RFC3339))
		})
	}
}

func precisionTrendRows(date string, requests int) *sqlmock.Rows {
	return sqlmock.NewRows([]string{"date", "requests", "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens", "total_tokens", "cost", "actual_cost"}).
		AddRow(date, requests, requests*2, requests*3, requests*4, requests*5, requests*14, float64(requests), float64(requests)*0.5)
}

func TestUsageTrendSecondBoundariesDoNotOverlap(t *testing.T) {
	useGroupUsageRepositoryTestTimezone(t, "Asia/Shanghai")
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}
	start := time.Date(2024, 1, 1, 10, 15, 20, 0, timezone.Location())
	end := time.Date(2024, 1, 1, 12, 30, 40, 0, timezone.Location())
	lower := time.Date(2024, 1, 1, 11, 0, 0, 0, timezone.Location())
	upper := lower.Add(time.Hour)
	mock.ExpectQuery(`FROM usage_dashboard_hourly\s+WHERE bucket_start >= \$1 AND bucket_start < \$2`).WithArgs(lower, upper).
		WillReturnRows(precisionTrendRows("2024-01-01 11:00", 10))
	mock.ExpectQuery(`FROM usage_logs\s+WHERE created_at >= \$1 AND created_at < \$2`).WithArgs(start, lower).
		WillReturnRows(precisionTrendRows("2024-01-01 10:00", 2))
	mock.ExpectQuery(`FROM usage_logs\s+WHERE created_at >= \$1 AND created_at < \$2`).WithArgs(upper, end).
		WillReturnRows(precisionTrendRows("2024-01-01 12:00", 3))
	points, err := repo.GetUsageTrendWithUsageFilters(context.Background(), start, end, "hour", UsageLogFilters{})
	require.NoError(t, err)
	require.Len(t, points, 3)
	require.Equal(t, int64(2), points[0].Requests)
	require.Equal(t, int64(10), points[1].Requests)
	require.Equal(t, int64(3), points[2].Requests)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageTrendMissingAggregateFallsBackToEntireRange(t *testing.T) {
	useGroupUsageRepositoryTestTimezone(t, "UTC")
	for _, queryFails := range []bool{false, true} {
		db, mock := newSQLMock(t)
		repo := &usageLogRepository{sql: db}
		start := time.Date(2024, 1, 1, 10, 15, 20, 0, time.UTC)
		end := start.Add(3 * time.Hour)
		expected := mock.ExpectQuery(`FROM usage_dashboard_hourly`)
		if queryFails {
			expected.WillReturnError(errors.New("汇总暂不可用"))
		} else {
			expected.WillReturnRows(sqlmock.NewRows([]string{"date"}))
		}
		mock.ExpectQuery(`FROM usage_logs\s+WHERE created_at >= \$1 AND created_at < \$2`).WithArgs(start, end).
			WillReturnRows(precisionTrendRows("2024-01-01 10:00", 4))
		points, err := repo.GetUsageTrendWithUsageFilters(context.Background(), start, end, "hour", UsageLogFilters{})
		require.NoError(t, err)
		require.Len(t, points, 1)
		require.Equal(t, int64(4), points[0].Requests)
		require.NoError(t, mock.ExpectationsWereMet())
	}
}

func TestUsageTrendSingleSecondUsesOnlyDetails(t *testing.T) {
	useGroupUsageRepositoryTestTimezone(t, "UTC")
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}
	start := time.Date(2024, 1, 1, 10, 15, 20, 0, time.UTC)
	end := start.Add(time.Second)
	mock.ExpectQuery(`FROM usage_logs\s+WHERE created_at >= \$1 AND created_at < \$2`).WithArgs(start, end).
		WillReturnRows(precisionTrendRows("2024-01-01 10:00", 1))
	points, err := repo.GetUsageTrendWithUsageFilters(context.Background(), start, end, "hour", UsageLogFilters{})
	require.NoError(t, err)
	require.Len(t, points, 1)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestMergeUsageTrendPoints(t *testing.T) {
	points := mergeUsageTrendPoints([]TrendDataPoint{
		{Date: "b", Requests: 3},
		{Date: "a", Requests: 1, InputTokens: 2, OutputTokens: 3, CacheCreationTokens: 4, CacheReadTokens: 5, TotalTokens: 14, Cost: 1, ActualCost: 0.5},
		{Date: "a", Requests: 1, InputTokens: 2, OutputTokens: 3, CacheCreationTokens: 4, CacheReadTokens: 5, TotalTokens: 14, Cost: 1, ActualCost: 0.5},
	})
	require.Equal(t, []TrendDataPoint{
		{Date: "a", Requests: 2, InputTokens: 4, OutputTokens: 6, CacheCreationTokens: 8, CacheReadTokens: 10, TotalTokens: 28, Cost: 2, ActualCost: 1},
		{Date: "b", Requests: 3},
	}, points)
}

func TestUsageTrendRepeatedLocalHourUsesDetails(t *testing.T) {
	useGroupUsageRepositoryTestTimezone(t, "America/New_York")
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}
	// 此处从第二个 01:00 开始，不能使用同时包含第一个 01:00 的预汇总桶。
	start := time.Date(2024, 11, 3, 6, 0, 0, 0, time.UTC)
	end := start.Add(3 * time.Hour)
	mock.ExpectQuery(`FROM usage_logs\s+WHERE created_at >= \$1 AND created_at < \$2`).WithArgs(start, end).
		WillReturnRows(precisionTrendRows("2024-11-03 01:00", 1))
	points, err := repo.GetUsageTrendWithUsageFilters(context.Background(), start, end, "hour", UsageLogFilters{})
	require.NoError(t, err)
	require.Len(t, points, 1)
	require.NoError(t, mock.ExpectationsWereMet())
}
