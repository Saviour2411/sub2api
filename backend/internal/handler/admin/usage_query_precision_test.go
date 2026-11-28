package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type usagePrecisionRepo struct {
	adminUsageRepoCapture
	countCalls   int
	countFilters usagestats.UsageLogFilters
	deadline     time.Time
	countErr     error
}

func (r *usagePrecisionRepo) ListWithFilters(ctx context.Context, p pagination.PaginationParams, f usagestats.UsageLogFilters) ([]service.UsageLog, *pagination.PaginationResult, error) {
	r.listParams, r.listFilters = p, f
	r.deadline, _ = ctx.Deadline()
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	return []service.UsageLog{}, &pagination.PaginationResult{Total: 51, Page: p.Page, PageSize: p.PageSize, Pages: 2, HasMore: true}, nil
}

func (r *usagePrecisionRepo) ListExport(_ context.Context, _ usagestats.ExportPageOptions, f usagestats.UsageLogFilters) ([]service.UsageLog, string, error) {
	r.listFilters = f
	return []service.UsageLog{}, "", nil
}

func (r *usagePrecisionRepo) CountWithFilters(ctx context.Context, f usagestats.UsageLogFilters) (int64, error) {
	r.countCalls++
	r.countFilters = f
	r.deadline, _ = ctx.Deadline()
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	return 120000, r.countErr
}

func newUsagePrecisionRouter(repo *usagePrecisionRepo) *gin.Engine {
	h := NewUsageHandler(service.NewUsageService(repo, nil, nil, nil), nil, nil, nil)
	router := gin.New()
	router.GET("/usage", h.List)
	router.GET("/usage/count", h.Count)
	router.GET("/usage/export", h.Export)
	router.GET("/usage/stats", h.Stats)
	return router
}

func TestAdminUsageSecondPrecisionAcrossReadPaths(t *testing.T) {
	for _, path := range []string{"/usage", "/usage/count", "/usage/export", "/usage/stats"} {
		t.Run(path, func(t *testing.T) {
			repo := &usagePrecisionRepo{}
			router := newUsagePrecisionRouter(repo)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path+"?start_date=2026-11-28T10:15:20&end_date=2026-11-28T12:30:40&timezone=Asia%2FShanghai&nocache=true", nil))
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			filters := repo.listFilters
			if path == "/usage/count" {
				filters = repo.countFilters
			} else if path == "/usage/stats" {
				filters = repo.statsFilters
			}
			require.Equal(t, "2026-11-28T02:15:20Z", filters.StartTime.UTC().Format(time.RFC3339))
			require.Equal(t, "2026-11-28T04:30:40Z", filters.EndTime.UTC().Format(time.RFC3339))
		})
	}
}

func TestAdminUsageUnknownTotalAndDeadline(t *testing.T) {
	repo := &usagePrecisionRepo{}
	rec := httptest.NewRecorder()
	newUsagePrecisionRouter(repo).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/usage?page=1000&page_size=50&user_id=8", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.True(t, repo.listFilters.SkipTotal)
	require.False(t, repo.listFilters.ExactTotal)
	require.Equal(t, 1000, repo.listParams.Page)
	require.WithinDuration(t, time.Now().Add(usageQueryTimeout), repo.deadline, time.Second)
	var body struct {
		Data struct {
			TotalExact bool `json:"total_exact"`
			HasMore    bool `json:"has_more"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.False(t, body.Data.TotalExact)
	require.True(t, body.Data.HasMore)
}

func TestAdminUsageCountCacheIncludesAllFilters(t *testing.T) {
	repo := &usagePrecisionRepo{}
	router := newUsagePrecisionRouter(repo)
	base := "/usage/count?start_date=2026-11-28T10:15:20&end_date=2026-11-28T12:30:40&timezone=UTC"
	request := func(query string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, query, nil))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return rec
	}
	require.Equal(t, "miss", request(base).Header().Get("X-Usage-Count-Cache"))
	require.Equal(t, "hit", request(base+"&page=100&sort_by=model").Header().Get("X-Usage-Count-Cache"))
	require.Equal(t, 1, repo.countCalls)
	for i, filter := range []string{"user_id=1", "api_key_id=2", "account_id=3", "group_id=4", "model=abc", "request_id=req-1", "request_type=stream", "billing_type=1", "billing_mode=token", "upstream_model_mismatch=true", "native_compaction_v2=true"} {
		request(base + "&" + filter)
		require.Equal(t, i+2, repo.countCalls, filter)
	}
	require.WithinDuration(t, time.Now().Add(usageQueryTimeout), repo.deadline, time.Second)
}

func TestAdminUsageQueryTimeoutAndInvalidRange(t *testing.T) {
	for _, path := range []string{"/usage", "/usage/count"} {
		repo := &usagePrecisionRepo{}
		router := newUsagePrecisionRouter(repo)
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		req := httptest.NewRequest(http.MethodGet, path, nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		cancel()
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
		require.Contains(t, rec.Body.String(), "USAGE_QUERY_TIMEOUT")
	}
	for _, path := range []string{"/usage", "/usage/count", "/usage/export", "/usage/stats"} {
		rec := httptest.NewRecorder()
		newUsagePrecisionRouter(&usagePrecisionRepo{}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path+"?start_date=2026-11-28T10:15:20&end_date=2026-11-28T10:15:19", nil))
		require.Equal(t, http.StatusBadRequest, rec.Code, path)
	}
}

func TestAdminUsageCountFailureIsNotCached(t *testing.T) {
	repo := &usagePrecisionRepo{countErr: fmt.Errorf("计数失败")}
	router := newUsagePrecisionRouter(repo)
	for i := 1; i <= 2; i++ {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/usage/count", nil))
		require.Equal(t, http.StatusInternalServerError, rec.Code)
		require.Equal(t, i, repo.countCalls)
	}
}
