package repository

import (
	"context"
	"database/sql/driver"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

func usagePrecisionRows(count int) *sqlmock.Rows {
	columns := strings.Split(usageLogSelectColumns, ", ")
	rows := sqlmock.NewRows(columns)
	for row := 0; row < count; row++ {
		values := make([]driver.Value, len(columns))
		for i, column := range columns {
			values[i] = int64(0)
			switch column {
			case "id":
				values[i] = int64(row + 1)
			case "model", "requested_model":
				values[i] = "test-model"
			case "image_size_breakdown":
				values[i] = nil
			case "created_at":
				values[i] = time.Date(2024, 1, 1, 0, 0, row, 0, time.UTC)
			}
		}
		rows.AddRow(values...)
	}
	return rows
}

func TestUsageFastPaginationMetadata(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		page, rows, wantRows int
		total                int64
		exact, more          bool
	}{
		{"首屏不计数", 1, 3, 2, 3, false, true},
		{"深页不计数", 1000, 3, 2, 2001, false, true},
		{"不足一页确认末页", 3, 1, 1, 5, true, false},
		{"恰好满页确认末页", 3, 2, 2, 6, true, false},
		{"空首屏总数为零", 1, 0, 0, 0, true, false},
		{"空深页不能伪造总数", 1000, 0, 0, 0, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := newSQLMock(t)
			repo := &usageLogRepository{sql: db}
			params := pagination.PaginationParams{Page: tc.page, PageSize: 2, SortBy: "created_at", SortOrder: "desc"}
			mock.ExpectQuery(`SELECT .* FROM usage_logs .*ORDER BY created_at DESC, id DESC LIMIT \$1 OFFSET \$2`).
				WithArgs(3, (tc.page-1)*2).WillReturnRows(usagePrecisionRows(tc.rows))
			logs, page, err := repo.listUsageLogsWithFastPagination(context.Background(), "", nil, params)
			require.NoError(t, err)
			require.Len(t, logs, tc.wantRows)
			require.Equal(t, tc.total, page.Total)
			require.Equal(t, tc.exact, page.TotalExact)
			require.Equal(t, tc.more, page.HasMore)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestUsageCountSharesListFilters(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}
	start := time.Date(2024, 1, 1, 10, 15, 20, 0, time.UTC)
	end := start.Add(time.Second)
	requestType, billingType := int16(2), int8(1)
	enabled := true
	filters := UsageLogFilters{
		UserID: 1, APIKeyID: 2, AccountID: 3, GroupID: 4, Model: "test-model", ModelFilterSource: "requested",
		RequestID: "req-1", RequestType: &requestType, BillingType: &billingType, BillingMode: "token",
		NativeCompactionV2: &enabled, UpstreamModelMismatch: &enabled, StartTime: &start, EndTime: &end, SkipTotal: true,
	}
	where, args := usageLogFilterWhere(filters)
	for _, column := range []string{"user_id", "api_key_id", "account_id", "group_id", "requested_model", "request_id", "request_type", "billing_type", "billing_mode", "native_compaction_v2", "upstream_model_mismatch", "created_at >=", "created_at <"} {
		require.Contains(t, where, column)
	}
	values := make([]driver.Value, len(args))
	for i, arg := range args {
		values[i] = arg
	}
	mock.ExpectQuery(regexp.QuoteMeta("SELECT COUNT(*) FROM usage_logs " + where)).WithArgs(values...).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(12345)))
	total, err := repo.CountWithFilters(context.Background(), filters)
	require.NoError(t, err)
	require.Equal(t, int64(12345), total)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + usageLogSelectColumns + " FROM usage_logs " + where)).
		WithArgs(append(values, 21, 0)...).WillReturnRows(usagePrecisionRows(0))
	_, _, err = repo.ListWithFilters(context.Background(), pagination.PaginationParams{Page: 1, PageSize: 20}, filters)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageSkipTotalIsExplicitAndExactTotalWins(t *testing.T) {
	require.False(t, shouldUseFastUsageLogTotal(UsageLogFilters{UserID: 1}))
	require.True(t, shouldUseFastUsageLogTotal(UsageLogFilters{UserID: 1, SkipTotal: true}))
	require.False(t, shouldUseFastUsageLogTotal(UsageLogFilters{SkipTotal: true, ExactTotal: true}))
}
